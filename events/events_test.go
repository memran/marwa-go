package events_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/memran/marwa-go/events"
	"github.com/memran/marwa-go/queue"
	"github.com/memran/marwa-go/security"
	"github.com/memran/marwa-go/testkit"
)

type note struct{ ID int }

var quiet = slog.New(slog.DiscardHandler)

func TestLocalAndDurable(t *testing.T) {
	q := queue.New(queue.NewMemory(), quiet)
	b, err := events.New(&events.Local{}, q, quiet)
	if err != nil {
		t.Fatal(err)
	}
	live, first, second := 0, 0, 0
	events.On(b, "made", func(context.Context, note) error { panic("must not hurt the others") })
	events.On(b, "made", func(_ context.Context, n note) error { live += n.ID; return nil })
	events.OnDurable(b, "made", "first", func(_ context.Context, n note) error { first += n.ID; return nil })
	events.OnDurable(b, "made", "second", func(context.Context, note) error { second++; return errors.New("later") })
	if err := b.Publish(t.Context(), "made", note{3}); err != nil || live != 3 || first != 0 {
		t.Fatal(err, live, first)
	}
	if err := b.Record(t.Context(), nil, "made", note{5}); err != nil {
		t.Fatal(err)
	}
	if n, err := q.Drain(t.Context()); err != nil || n != 2 || first != 5 || second != 1 || live != 3 {
		t.Fatal(n, err, first, second, live)
	}
}

func TestNATSReachesEveryInstance(t *testing.T) {
	url, prefix := testkit.Service(t, "TEST_NATS_URL"), "t"+security.NewKey()[:8]
	got := make(chan int, 10)
	var buses []*events.Bus
	for range 2 {
		n, err := events.OpenNATS(url, "", "test", prefix)
		if err != nil {
			t.Fatal(err)
		}
		b, err := events.New(n, queue.New(queue.NewMemory(), quiet), quiet)
		if err != nil {
			t.Fatal(err)
		}
		defer b.Close()
		events.On(b, "note.made", func(_ context.Context, n note) error { got <- n.ID; return nil })
		buses = append(buses, b)
	}
	if err := buses[0].Publish(t.Context(), "note.made", note{7}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		select {
		case id := <-got:
			if id != 7 {
				t.Error(id)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("an instance did not get the event")
		}
	}
}
