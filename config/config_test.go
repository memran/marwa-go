package config

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type mail struct {
	Host string `env:"HOST"`
	Pass string `env:"PASS" secret:"true"`
}

type settings struct {
	Addr string        `env:"ADDR" default:":1"`
	Wait time.Duration `env:"WAIT" default:"5s"`
	N    int           `env:"N"`
	List []string      `env:"LIST"`
	Need string        `env:"NEED" required:"true"`
	Mail mail          `prefix:"MAIL_"`
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	dotenv, secret := filepath.Join(dir, ".env"), filepath.Join(dir, "pass")
	_ = os.WriteFile(dotenv, []byte("# comment\nADDR=:2\nexport N=7 # why\nNEED=\"a # b\"\nLIST=x, y\n"), 0o600)
	_ = os.WriteFile(secret, []byte("s3cret\n"), 0o600)
	env := map[string]string{"ADDR": ":3", "MAIL_HOST": "vault://mail#host", "MAIL_PASS_FILE": secret, "N": ""}
	l := Loader{DotEnv: dotenv, Lookup: func(n string) (string, bool) { v, ok := env[n]; return v, ok },
		Resolvers: map[string]Resolver{"vault": func(_ context.Context, ref string) (string, error) { return "resolved " + ref, nil }}}
	var s settings
	if err := l.Load(t.Context(), &s); err != nil {
		t.Fatal(err)
	}
	if s.Addr != ":3" || s.N != 7 || s.Wait != 5*time.Second || s.Need != "a # b" || len(s.List) != 2 || s.List[1] != "y" || s.Mail.Host != "resolved mail#host" || s.Mail.Pass != "s3cret" {
		t.Fatalf("%+v", s)
	}
	for _, d := range Describe(&s) {
		if strings.Contains(d.Value, "s3cret") {
			t.Error("Describe shows a secret")
		}
	}
}

func TestLoadReportsEverything(t *testing.T) {
	env := map[string]string{"N": "x", "WAIT": "soon"}
	var s settings
	err := Loader{Lookup: func(n string) (string, bool) { v, ok := env[n]; return v, ok }}.Load(t.Context(), &s)
	for _, want := range []string{"N:", "WAIT:", "NEED is required"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v does not mention %s", err, want)
		}
	}
}
