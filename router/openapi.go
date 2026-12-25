package router

import (
	"encoding"
	"encoding/json"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type object = map[string]any

var pathValue = regexp.MustCompile(`\{([^}.]+)(\.\.\.)?\}`)

// OpenAPI describes the routes as an OpenAPI 3.1 document.
func (r *Router) OpenAPI(title, version string) map[string]any {
	paths := object{}
	for _, rt := range r.routes {
		op := object{"summary": rt.Summary, "responses": object{}}
		if rt.Tag != "" {
			op["tags"] = []string{rt.Tag}
		}
		if a := rt.Meta[Access]; a == "public" {
			op["security"] = []object{}
		} else if a != "" {
			op["description"] = "Access: " + a
		}
		var params []object
		query := map[string]reflect.StructField{}
		in := reflect.TypeOf(rt.In)
		types := map[string]reflect.StructField{}
		addressFields(in, types, query)
		for _, m := range pathValue.FindAllStringSubmatch(rt.Path, -1) {
			s := object{"type": "string"}
			if f, ok := types[m[1]]; ok {
				s = fieldSchema(f)
			}
			params = append(params, object{"name": m[1], "in": "path", "required": true, "schema": s})
		}
		for _, name := range sortedKeys(query) {
			_, required := rules(query[name])["required"]
			params = append(params, object{"name": name, "in": "query", "required": required, "schema": fieldSchema(query[name])})
		}
		if params != nil {
			op["parameters"] = params
		}
		if in != nil && rt.Method != "GET" && rt.Method != "DELETE" {
			if s := schema(in, nil); s["properties"] != nil {
				op["requestBody"] = object{"required": true, "content": object{"application/json": object{"schema": s}}}
			}
		}
		ok := object{"description": "Success"}
		status := strconv.Itoa(rt.Success)
		if _, none := rt.Out.(None); none {
			status = "204"
		} else if rt.Out != nil {
			ok["content"] = object{"application/json": object{"schema": schema(reflect.TypeOf(rt.Out), nil)}}
		}
		op["responses"] = object{status: ok, "default": object{"description": "Error", "content": object{"application/json": object{"schema": object{"$ref": "#/components/schemas/Problem"}}}}}
		path := pathValue.ReplaceAllString(rt.Path, "{$1}")
		if paths[path] == nil {
			paths[path] = object{}
		}
		paths[path].(object)[strings.ToLower(rt.Method)] = op
	}
	return object{"openapi": "3.1.0", "info": object{"title": title, "version": version}, "paths": paths,
		"security": []object{{"bearer": []string{}}, {"session": []string{}}},
		"components": object{"schemas": object{"Problem": schema(reflect.TypeFor[Problem](), nil)},
			"securitySchemes": object{"bearer": object{"type": "http", "scheme": "bearer"}, "session": object{"type": "apiKey", "in": "cookie", "name": "session"}}}}
}

func addressFields(t reflect.Type, path, query map[string]reflect.StructField) {
	if t == nil || t.Kind() != reflect.Struct {
		return
	}
	for i := range t.NumField() {
		f := t.Field(i)
		if f.Anonymous && f.Type.Kind() == reflect.Struct {
			addressFields(f.Type, path, query)
		} else if name := f.Tag.Get("path"); name != "" {
			path[name] = f
		} else if name := f.Tag.Get("query"); name != "" {
			query[name] = f
		}
	}
}

func rules(f reflect.StructField) map[string]string {
	m := map[string]string{}
	for r := range strings.SplitSeq(f.Tag.Get("validate"), ",") {
		if r == "dive" {
			break // what follows is about the entries
		}
		name, value, _ := strings.Cut(r, "=")
		m[name] = value
	}
	return m
}

func fieldSchema(f reflect.StructField) object {
	s := schema(f.Type, nil)
	return describe(s, f)
}

func describe(s object, f reflect.StructField) object {
	for rule, value := range rules(f) {
		n, err := strconv.Atoi(value)
		kind, _ := s["type"].(string)
		if list, ok := s["type"].([]string); ok {
			kind = list[0] // or null
		}
		suffix := map[string]string{"string": "Length", "array": "Items"}[kind]
		switch {
		case (rule == "min" || rule == "max") && err == nil && suffix != "":
			s[rule+suffix] = n
		case (rule == "min" || rule == "gte") && err == nil:
			s["minimum"] = n
		case (rule == "max" || rule == "lte") && err == nil:
			s["maximum"] = n
		case rule == "oneof":
			s["enum"] = strings.Fields(value)
		case rule == "email" || rule == "uuid":
			s["format"] = rule
		case rule == "url" || rule == "http_url":
			s["format"] = "uri"
		}
	}
	return s
}

func schema(t reflect.Type, above []reflect.Type) object {
	switch {
	case t == nil || t.Kind() == reflect.Interface:
		return object{}
	case t.Kind() == reflect.Pointer:
		s := schema(t.Elem(), above)
		if name, ok := s["type"].(string); ok {
			s["type"] = []string{name, "null"}
		}
		return s
	case t == reflect.TypeFor[time.Time]():
		return object{"type": "string", "format": "date-time"}
	case t == reflect.TypeFor[json.RawMessage]():
		return object{}
	case t.Implements(reflect.TypeFor[encoding.TextMarshaler]()):
		return object{"type": "string"}
	}
	switch t.Kind() {
	case reflect.Bool:
		return object{"type": "boolean"}
	case reflect.Float32, reflect.Float64:
		return object{"type": "number"}
	case reflect.String:
		return object{"type": "string"}
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Uint8 {
			return object{"type": "string", "contentEncoding": "base64"}
		}
		return object{"type": "array", "items": schema(t.Elem(), above)}
	case reflect.Map:
		return object{"type": "object", "additionalProperties": schema(t.Elem(), above)}
	case reflect.Struct:
		for _, a := range above {
			if a == t {
				return object{"type": "object"} // contains itself
			}
		}
		properties, required := object{}, []string{}
		structFields(t, append(above, t), properties, &required)
		s := object{"type": "object"}
		if len(properties) > 0 {
			s["properties"] = properties
		}
		if len(required) > 0 {
			s["required"] = required
		}
		return s
	}
	return object{"type": "integer"}
}

func structFields(t reflect.Type, above []reflect.Type, properties object, required *[]string) {
	for i := range t.NumField() {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if f.Anonymous && name == "" && f.Type.Kind() == reflect.Struct {
			structFields(f.Type, above, properties, required)
			continue
		}
		if !f.IsExported() || name == "-" || f.Tag.Get("path") != "" || f.Tag.Get("query") != "" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		properties[name] = describe(schema(f.Type, above), f)
		if _, ok := rules(f)["required"]; ok {
			*required = append(*required, name)
		}
	}
}

func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }
