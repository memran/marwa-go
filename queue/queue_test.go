package queue_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/memran/marwa-go/database"
	"github.com/memran/marwa-go/queue"
	"github.com/memran/marwa-go/testkit"

	"log/slog"
)

func open(t *testing.T) *database.DB {
	db, err := database.Open(t.Context(), database.Options{URL: testkit.Database(t), MaxConns: 10})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	if _, err := db.Migrate(t.Context(), []database.Source{{Module: "queue", Files: queue.Migrations}}); err != nil {
		t.Fatal(err)
	}
	return db
}

var quiet = slog.New(slog.DiscardHandler)

func TestDrivers(t *testing.T) {
	t.Run("memory", func(t *testing.T) { t.Parallel(); suite(t, queue.NewMemory()) })
	t.Run("postgres", func(t *testing.T) { t.Parallel(); suite(t, queue.Postgres{DB: open(t)}) })
}

func suite(t *testing.T, d queue.Driver) {
	ctx := t.Context()
	q := queue.New(d, quiet)
	var tries, limitedNow, limitedMost, ok atomic.Int32
	at := func(int) time.Duration { return 0 }
	queue.Handle(q, "flaky", queue.Options{Backoff: at}, func(_ context.Context, v string) error {
		if v != "x" {
			t.Error(v)
		}
		if tries.Add(1) < 3 {
			panic("not yet")
		}
		return nil
	})
	queue.Handle(q, "bad", queue.Options{MaxAttempts: 2, Backoff: at}, func(context.Context, int) error { return errors.New("no") })
	queue.Handle(q, "final", queue.Options{}, func(context.Context, int) error { return queue.Permanent(errors.New("never")) })
	queue.Handle(q, "ok", queue.Options{}, func(context.Context, int) error { ok.Add(1); return nil })
	queue.Handle(q, "limited", queue.Options{Concurrency: 2}, func(context.Context, int) error {
		n := limitedNow.Add(1)
		for m := limitedMost.Load(); n > m && !limitedMost.CompareAndSwap(m, n); m = limitedMost.Load() {
		}
		time.Sleep(20 * time.Millisecond)
		limitedNow.Add(-1)
		return nil
	})
	enqueue := func(kind string, v any, o ...queue.Option) {
		t.Helper()
		if err := q.Enqueue(ctx, kind, v, o...); err != nil {
			t.Fatal(err)
		}
	}
	if q.Enqueue(ctx, "unknown", 1) == nil {
		t.Error("a job that nothing handles was accepted")
	}
	enqueue("flaky", "x")
	enqueue("bad", 1)
	enqueue("final", 1)
	enqueue("ok", 1, queue.Unique("u"))
	enqueue("ok", 2, queue.Unique("u")) // dropped
	enqueue("ok", 3, queue.After(time.Hour))
	time.Sleep(20 * time.Millisecond) // the clock of the database may differ a little
	if n, err := q.Drain(ctx); err != nil || n != 3+2+1+1 {
		t.Fatal(n, err)
	}
	if tries.Load() != 3 || ok.Load() != 1 {
		t.Error(tries.Load(), ok.Load())
	}
	dead, err := d.Dead(ctx, 10)
	if err != nil || len(dead) != 2 {
		t.Fatal(dead, err)
	}
	if s, err := d.Stats(ctx); err != nil || s.Dead != 2 || s.Waiting != 1 {
		t.Error(s, err)
	}
	if ok, err := d.Revive(ctx, dead[0].ID); err != nil || !ok {
		t.Error(ok, err)
	}
	if n, _ := q.Drain(ctx); n == 0 {
		t.Error("a revived job did not run")
	}

	// A worker that lost its claim must not touch the job of the next.
	enqueue("ok", 4)
	time.Sleep(20 * time.Millisecond)
	first, err := d.Fetch(ctx, []string{"ok"}, 5, time.Millisecond)
	if err != nil || len(first) != 1 {
		t.Fatal(first, err)
	}
	time.Sleep(30 * time.Millisecond)
	second, err := d.Fetch(ctx, []string{"ok"}, 5, time.Minute)
	if err != nil || len(second) != 1 || second[0].Attempt != 2 {
		t.Fatal(second, err)
	}
	_ = d.Done(ctx, first[0])
	if s, _ := d.Stats(ctx); s.Waiting != 2 {
		t.Error("a lost claim removed the job", s)
	}
	_ = d.Done(ctx, second[0])

	// Two workers share the work; stopping waits for running jobs.
	for i := range 40 {
		enqueue("limited", i)
	}
	ok.Store(0)
	for i := range 200 {
		enqueue("ok", i)
	}
	run, stop := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() { _ = q.Run(run, 8, 5*time.Second) })
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if s, _ := d.Stats(ctx); s.Waiting == 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	stop()
	wg.Wait()
	if limitedMost.Load() > 2 || ok.Load() != 200 || limitedNow.Load() != 0 {
		t.Error("limit:", limitedMost.Load(), "done:", ok.Load(), "left running:", limitedNow.Load())
	}
}

func TestTransactionAndRivals(t *testing.T) {
	t.Parallel()
	db := open(t)
	ctx := t.Context()
	var ran sync.Map
	var total atomic.Int32
	workers := make([]*queue.Queue, 3)
	for i := range workers {
		workers[i] = queue.New(queue.Postgres{DB: db}, quiet)
		queue.Handle(workers[i], "once", queue.Options{}, func(_ context.Context, n int) error {
			if _, twice := ran.LoadOrStore(n, true); twice {
				t.Error("ran twice:", n)
			}
			total.Add(1)
			return nil
		})
	}
	undo := errors.New("undo")
	if err := db.InTx(ctx, func(tx database.Tx) error {
		if err := workers[0].EnqueueTx(ctx, tx, "once", -1); err != nil {
			return err
		}
		return undo
	}); !errors.Is(err, undo) {
		t.Fatal(err)
	}
	if err := db.InTx(ctx, func(tx database.Tx) error {
		for n := range 300 {
			if err := workers[0].EnqueueTx(ctx, tx, "once", n); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	run, stop := context.WithTimeout(ctx, 20*time.Second)
	defer stop()
	var wg sync.WaitGroup
	for _, w := range workers {
		wg.Go(func() { _ = w.Run(run, 4, time.Second) })
	}
	for run.Err() == nil && total.Load() < 300 {
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	wg.Wait()
	if _, rolledBack := ran.Load(-1); rolledBack || total.Load() != 300 {
		t.Error(rolledBack, total.Load())
	}
}

func TestShutdownCancelsSlowJobs(t *testing.T) {
	t.Parallel()
	d := queue.NewMemory()
	q := queue.New(d, quiet)
	started := make(chan struct{})
	queue.Handle(q, "slow", queue.Options{}, func(ctx context.Context, _ int) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})
	_ = q.Enqueue(t.Context(), "slow", 1)
	ctx, stop := context.WithCancel(t.Context())
	go func() { <-started; stop() }()
	start := time.Now()
	_ = q.Run(ctx, 1, 100*time.Millisecond)
	if s, _ := d.Stats(t.Context()); time.Since(start) > 3*time.Second || s.Waiting != 1 {
		t.Error("the interrupted job is lost or the queue did not stop", s, time.Since(start))
	}
}
