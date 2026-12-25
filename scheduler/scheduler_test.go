package scheduler_test

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/memran/marwa-go/database"
	"github.com/memran/marwa-go/scheduler"
	"github.com/memran/marwa-go/testkit"
)

func TestOneInstanceRunsEachOccurrence(t *testing.T) {
	t.Parallel()
	db, err := database.Open(t.Context(), database.Options{URL: testkit.Database(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Migrate(t.Context(), []database.Source{{Module: "s", Files: scheduler.Migrations}}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3500*time.Millisecond)
	defer cancel()
	var mu sync.Mutex
	slots := map[int64]int{}
	var runs atomic.Int32
	var wg sync.WaitGroup
	for range 4 {
		s := scheduler.New(scheduler.Postgres{DB: db}, slog.New(slog.DiscardHandler), time.UTC)
		if err := s.Add("tick", "@every 1s", func(context.Context) error {
			mu.Lock()
			slots[time.Now().Unix()]++
			mu.Unlock()
			runs.Add(1)
			panic("must not stop the others")
		}); err != nil {
			t.Fatal(err)
		}
		wg.Go(func() { _ = s.Run(ctx) })
	}
	wg.Wait()
	if n := runs.Load(); n < 3 || n > 4 {
		t.Errorf("%d runs in 3.5 s", n)
	}
	for slot, n := range slots {
		if n > 1 {
			t.Errorf("%d runs in the second %d", n, slot)
		}
	}
}

func TestSpecs(t *testing.T) {
	s := scheduler.New(scheduler.Alone{}, slog.Default(), time.UTC)
	nothing := func(context.Context) error { return nil }
	for i, spec := range []string{"*/5 * * * *", "@daily", "@every 90s"} {
		if err := s.Add(string(rune('a'+i)), spec, nothing); err != nil {
			t.Error(err)
		}
	}
	for _, spec := range []string{"often", "@every 1ms", "61 * * * *"} {
		if s.Add(spec, spec, nothing) == nil {
			t.Error("accepted", spec)
		}
	}
	if s.Add("a", "@daily", nothing) == nil {
		t.Error("accepted a second task with the same name")
	}
}
