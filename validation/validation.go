// Package validation checks structs by their "validate" tags; see
// github.com/go-playground/validator for the rules. Problems come back as an
// apperr.Error that names the fields as they are called in JSON.
package validation

import (
	"errors"
	"reflect"
	"regexp"
	"strings"
	"sync"

	"github.com/go-playground/validator/v10"

	"github.com/memran/marwa-go/apperr"
)

var slug = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

var engine = sync.OnceValue(func() *validator.Validate {
	v := validator.New(validator.WithRequiredStructEnabled())
	v.RegisterTagNameFunc(func(f reflect.StructField) string {
		for _, tag := range []string{"json", "query", "path"} {
			if name, _, _ := strings.Cut(f.Tag.Get(tag), ","); name != "" && name != "-" {
				return name
			}
		}
		return f.Name
	})
	_ = v.RegisterValidation("slug", func(f validator.FieldLevel) bool { return slug.MatchString(f.Field().String()) })
	return v
})

// Rule adds a rule for "validate" tags. Call it before the first validation,
// for example from an init function.
func Rule(name string, valid func(value reflect.Value) bool) {
	if err := engine().RegisterValidation(name, func(f validator.FieldLevel) bool { return valid(f.Field()) }); err != nil {
		panic(err) // a mistake in the program
	}
}

// Struct checks a struct or a pointer to one. Other values pass.
func Struct(v any) error {
	if t := reflect.Indirect(reflect.ValueOf(v)); !t.IsValid() || t.Kind() != reflect.Struct {
		return nil
	}
	err := engine().Struct(v)
	var list validator.ValidationErrors
	if !errors.As(err, &list) {
		return err
	}
	fields := make(map[string]string, len(list))
	for _, f := range list {
		_, name, _ := strings.Cut(f.Namespace(), ".") // without the name of the struct
		fields[name] = explain(f)
	}
	return apperr.InvalidFields(fields)
}

func explain(f validator.FieldError) string {
	unit := ""
	switch f.Kind() {
	case reflect.String:
		unit = " characters"
	case reflect.Slice, reflect.Map, reflect.Array:
		unit = " entries"
	}
	switch f.Tag() {
	case "required", "required_if", "required_with", "required_without":
		return "is required"
	case "email":
		return "must be an email address"
	case "url", "http_url":
		return "must be a web address"
	case "uuid":
		return "must be a UUID"
	case "slug":
		return "may have lower case letters, digits and single hyphens"
	case "oneof":
		return "must be one of: " + strings.ReplaceAll(f.Param(), " ", ", ")
	case "min", "gte":
		return "must be at least " + f.Param() + unit
	case "max", "lte":
		return "must be at most " + f.Param() + unit
	case "len":
		return "must be exactly " + f.Param() + unit
	case "gt":
		return "must be more than " + f.Param() + unit
	case "lt":
		return "must be less than " + f.Param() + unit
	}
	return "does not satisfy the rule " + f.Tag()
}
