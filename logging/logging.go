// Package logging sets up structured logs. Attributes attached to a context
// with With appear in every record logged with that context, and values of
// attributes with telling names, such as "password", are never written.
package logging

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
)

// Options configure a logger.
type Options struct {
	Level  string    // debug, info, warn or error
	Format string    // json or text
	Output io.Writer // default: standard output
}

// New creates a logger.
func New(o Options) (*slog.Logger, error) {
	var level slog.Level
	if err := level.UnmarshalText([]byte(o.Level)); o.Level != "" && err != nil {
		return nil, fmt.Errorf("logging: unknown level %q", o.Level)
	}
	if o.Output == nil {
		o.Output = os.Stdout
	}
	h := &slog.HandlerOptions{Level: level, ReplaceAttr: redact}
	switch o.Format {
	case "", "json":
		return slog.New(handler{slog.NewJSONHandler(o.Output, h)}), nil
	case "text":
		return slog.New(handler{slog.NewTextHandler(o.Output, h)}), nil
	}
	return nil, fmt.Errorf("logging: unknown format %q", o.Format)
}

type key struct{}

// With attaches attributes to a context.
func With(ctx context.Context, attrs ...slog.Attr) context.Context {
	old, _ := ctx.Value(key{}).([]slog.Attr)
	return context.WithValue(ctx, key{}, append(slices.Clip(old), attrs...))
}

type handler struct{ slog.Handler }

func (h handler) Handle(ctx context.Context, r slog.Record) error {
	if attrs, _ := ctx.Value(key{}).([]slog.Attr); len(attrs) > 0 {
		r = r.Clone()
		r.AddAttrs(attrs...)
	}
	return h.Handler.Handle(ctx, r)
}
func (h handler) WithAttrs(a []slog.Attr) slog.Handler { return handler{h.Handler.WithAttrs(a)} }
func (h handler) WithGroup(name string) slog.Handler   { return handler{h.Handler.WithGroup(name)} }

var sensitive = []string{"password", "secret", "token", "authorization", "cookie", "api_key", "apikey"}

func redact(_ []string, a slog.Attr) slog.Attr {
	name := strings.ToLower(a.Key)
	if a.Value.Kind() != slog.KindGroup && slices.ContainsFunc(sensitive, func(s string) bool { return strings.Contains(name, s) }) {
		return slog.String(a.Key, "[hidden]")
	}
	return a
}
