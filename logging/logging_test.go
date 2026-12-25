package logging

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
)

func TestLogger(t *testing.T) {
	var b bytes.Buffer
	log, err := New(Options{Output: &b})
	if err != nil {
		t.Fatal(err)
	}
	ctx := With(context.Background(), slog.String("request_id", "r1"))
	log.With("a", 1).InfoContext(ctx, "hello", "Password", "hunter2", slog.Group("g", "access_token", "abc"))
	out := b.String()
	if !strings.Contains(out, `"request_id":"r1"`) || strings.Contains(out, "hunter2") || strings.Contains(out, "abc") {
		t.Fatal(out)
	}
	if _, err := New(Options{Level: "loud"}); err == nil {
		t.Error("an unknown level was accepted")
	}
}
