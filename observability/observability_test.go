package observability

import (
	"context"
	"errors"
	"testing"
)

func TestHealth(t *testing.T) {
	var h Health
	var problem error
	h.Add("database", func(context.Context) error { return problem })
	h.Watch("cache", func(context.Context) error { return errors.New("away") })
	if ready, r := h.Run(t.Context()); !ready || r["cache"] != "away" || r["database"] != "ok" {
		t.Error("something optional makes the instance unready", r)
	}
	problem = errors.New("away")
	if ready, _ := h.Run(t.Context()); ready {
		t.Error("ready without a database")
	}
	problem = nil
	h.Drain()
	if ready, _ := h.Run(t.Context()); ready {
		t.Error("ready while stopping")
	}
}
