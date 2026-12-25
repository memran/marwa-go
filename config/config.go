// Package config fills structs from environment variables.
//
//	type Config struct {
//		Addr   string        `env:"HTTP_ADDR" default:":8080"`
//		Key    string        `env:"API_KEY" required:"true" secret:"true"`
//		Wait   time.Duration `env:"WAIT" default:"5s"`
//		Mail   MailConfig    `prefix:"MAIL_"`
//	}
//
// The environment wins over the .env file. NAME_FILE may name a file that has
// the value of NAME, as container platforms mount secrets. All problems are
// reported at once.
package config

import (
	"bufio"
	"context"
	"encoding"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"strconv"
	"strings"
	"time"
)

// Resolver fetches a secret from an external store. ref is what follows
// "scheme://" in the value.
type Resolver func(ctx context.Context, ref string) (string, error)

// Loader reads configuration. The zero value reads the environment only.
type Loader struct {
	// DotEnv is a file with NAME=value lines; it does not have to exist.
	DotEnv string
	// Lookup replaces os.LookupEnv, for tests.
	Lookup func(name string) (string, bool)
	// Resolvers fetch values such as "vault://secret/app#key" by scheme.
	Resolvers map[string]Resolver
}

// Load fills target, a pointer to a struct, from the environment and .env.
func Load(target any) error { return Loader{DotEnv: ".env"}.Load(context.Background(), target) }

// Load fills target, a pointer to a struct.
func (l Loader) Load(ctx context.Context, target any) error {
	file, err := readDotEnv(l.DotEnv)
	if err != nil {
		return err
	}
	lookup := l.Lookup
	if lookup == nil {
		lookup = os.LookupEnv
	}
	// An empty value counts as absent: compose files pass empty strings on.
	raw := func(name string) string {
		if v, _ := lookup(name); v != "" {
			return v
		}
		return file[name]
	}
	var problems []error
	walk(reflect.ValueOf(target).Elem(), "", func(f field) {
		value := raw(f.name)
		if path := raw(f.name + "_FILE"); value == "" && path != "" {
			b, err := os.ReadFile(path)
			if err != nil {
				problems = append(problems, fmt.Errorf("%s_FILE: %w", f.name, err))
				return
			}
			value = strings.TrimRight(string(b), "\r\n")
		}
		if scheme, ref, ok := strings.Cut(value, "://"); ok && l.Resolvers[scheme] != nil {
			v, err := l.Resolvers[scheme](ctx, ref)
			if err != nil {
				problems = append(problems, fmt.Errorf("%s: %w", f.name, err))
				return
			}
			value = v
		}
		if value == "" {
			value = f.def
		}
		if value == "" {
			if f.required {
				problems = append(problems, fmt.Errorf("%s is required", f.name))
			}
			return
		}
		if err := set(f.value, value); err != nil {
			if f.secret {
				err = errors.New("not valid") // the details could repeat the value
			}
			problems = append(problems, fmt.Errorf("%s: %w", f.name, err))
		}
	})
	if err := errors.Join(problems...); err != nil {
		return fmt.Errorf("configuration: %w", err)
	}
	return nil
}

// Setting describes one variable.
type Setting struct {
	Name, Value, Default, About string
	Required                    bool
}

// Describe lists the settings of a loaded struct. Secrets are masked.
func Describe(target any) []Setting {
	var list []Setting
	walk(reflect.ValueOf(target).Elem(), "", func(f field) {
		s := Setting{Name: f.name, Value: fmt.Sprint(f.value.Interface()), Default: f.def, About: f.about, Required: f.required}
		if f.secret && !f.value.IsZero() {
			s.Value = "(set)"
		}
		list = append(list, s)
	})
	return list
}

type field struct {
	value            reflect.Value
	name, def, about string
	required, secret bool
}

func walk(v reflect.Value, prefix string, visit func(field)) {
	for i := range v.NumField() {
		t := v.Type().Field(i)
		if !t.IsExported() {
			continue
		}
		name := t.Tag.Get("env")
		if name == "" {
			if t.Type.Kind() == reflect.Struct {
				walk(v.Field(i), prefix+t.Tag.Get("prefix"), visit)
			}
			continue
		}
		visit(field{v.Field(i), prefix + name, t.Tag.Get("default"), t.Tag.Get("about"), t.Tag.Get("required") == "true", t.Tag.Get("secret") == "true"})
	}
}

func set(v reflect.Value, s string) error {
	if u, ok := v.Addr().Interface().(encoding.TextUnmarshaler); ok {
		return u.UnmarshalText([]byte(s))
	}
	if v.Type() == reflect.TypeFor[time.Duration]() {
		d, err := time.ParseDuration(s)
		v.SetInt(int64(d))
		return err
	}
	switch v.Kind() {
	case reflect.String:
		v.SetString(s)
	case reflect.Bool:
		b, err := strconv.ParseBool(s)
		v.SetBool(b)
		return err
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := strconv.ParseInt(s, 10, v.Type().Bits())
		v.SetInt(n)
		return err
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, err := strconv.ParseUint(s, 10, v.Type().Bits())
		v.SetUint(n)
		return err
	case reflect.Float32, reflect.Float64:
		n, err := strconv.ParseFloat(s, v.Type().Bits())
		v.SetFloat(n)
		return err
	case reflect.Slice:
		parts := strings.Split(s, ",")
		list := reflect.MakeSlice(v.Type(), len(parts), len(parts))
		for i, p := range parts {
			if err := set(list.Index(i), strings.TrimSpace(p)); err != nil {
				return err
			}
		}
		v.Set(list)
	default:
		return fmt.Errorf("settings cannot have the type %s", v.Type())
	}
	return nil
}

func readDotEnv(path string) (map[string]string, error) {
	values := map[string]string{}
	if path == "" {
		return values, nil
	}
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return values, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	lines := bufio.NewScanner(f)
	for n := 1; lines.Scan(); n++ {
		line := strings.TrimSpace(lines.Text())
		if line == "" || line[0] == '#' {
			continue
		}
		name, value, ok := strings.Cut(strings.TrimPrefix(line, "export "), "=")
		if !ok {
			return nil, fmt.Errorf("%s:%d: expected NAME=value", path, n)
		}
		value = strings.TrimSpace(value)
		if quote := value; len(quote) > 1 && (quote[0] == '"' || quote[0] == '\'') && quote[len(quote)-1] == quote[0] {
			value = quote[1 : len(quote)-1]
		} else if i := strings.Index(value, " #"); i >= 0 {
			value = strings.TrimSpace(value[:i])
		}
		values[strings.TrimSpace(name)] = value
	}
	return values, lines.Err()
}
