// Package queue runs jobs in the background, with retries. With PostgreSQL,
// jobs survive crashes and can be enqueued in the transaction that they belong
// to: they exist exactly if it is committed.
//
// A job runs at least once. It runs again if its process dies, so handlers
// have to cope with repetitions.
package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"runtime/debug"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// Job is a job as it is stored.
type Job struct {
	ID          int64
	Kind        string
	Payload     json.RawMessage
	Attempt     int // the current one, from 1
	MaxAttempts int
	RunAt       time.Time
	UniqueKey   string
	LastError   string
	DeadAt      *time.Time
	CreatedAt   time.Time
}

// Driver stores jobs. A job that was fetched belongs to the caller for the
// time of the lease. ID and Attempt together identify the claim, so that a
// worker that lost it cannot disturb the next.
type Driver interface {
	Push(ctx context.Context, tx pgx.Tx, j Job) error // tx may be nil
	Fetch(ctx context.Context, kinds []string, n int, lease time.Duration) ([]Job, error)
	Extend(ctx context.Context, j Job, lease time.Duration) error
	Done(ctx context.Context, j Job) error
	Retry(ctx context.Context, j Job, at time.Time, reason string) error
	Bury(ctx context.Context, j Job, reason string) error
	Dead(ctx context.Context, limit int) ([]Job, error)
	Revive(ctx context.Context, id int64) (bool, error)
	Stats(ctx context.Context) (Stats, error)
}

// Stats describe a queue.
type Stats struct {
	Waiting int64         // due or scheduled or running
	Dead    int64         // given up
	Lag     time.Duration // how long the oldest due job has been waiting
}

// Options are those of a kind of jobs.
type Options struct {
	MaxAttempts int                             // default 10
	Timeout     time.Duration                   // of one attempt; default 1 minute
	Concurrency int                             // at a time in this process; default: no limit of its own
	Backoff     func(attempt int) time.Duration // default: exponential, 5 s to 6 h, with jitter
}

type handler struct {
	Options
	run func(ctx context.Context, payload json.RawMessage) error
}

// Queue enqueues jobs and runs them.
type Queue struct {
	driver   Driver
	log      *slog.Logger
	handlers map[string]handler
	wake     chan struct{}
	// Observe, if set, is told about every attempt; result is done, retry or dead.
	Observe func(kind, result string, took time.Duration)

	mu      sync.Mutex
	running map[string]int
}

// New creates a queue.
func New(d Driver, log *slog.Logger) *Queue {
	return &Queue{driver: d, log: log, handlers: map[string]handler{}, wake: make(chan struct{}, 1), running: map[string]int{}}
}

// Driver returns where the jobs are.
func (q *Queue) Driver() Driver { return q.driver }

// Handle sets what runs jobs of a kind. Call it before Run.
func Handle[T any](q *Queue, kind string, o Options, f func(ctx context.Context, payload T) error) {
	if _, ok := q.handlers[kind]; ok {
		panic("queue: two handlers for " + kind)
	}
	if o.MaxAttempts == 0 {
		o.MaxAttempts = 10
	}
	if o.Timeout == 0 {
		o.Timeout = time.Minute
	}
	if o.Backoff == nil {
		o.Backoff = Backoff
	}
	q.handlers[kind] = handler{o, func(ctx context.Context, payload json.RawMessage) error {
		var v T
		if err := json.Unmarshal(payload, &v); err != nil {
			return Permanent(err)
		}
		return f(ctx, v)
	}}
}

// Backoff is the default time between attempts: 5 s, 10 s, 20 s and so on up
// to 6 hours, each up to a quarter longer.
func Backoff(attempt int) time.Duration {
	d := min(5*time.Second<<min(attempt-1, 20), 6*time.Hour)
	return d + rand.N(d/4)
}

type permanent struct{ error }

func (p permanent) Unwrap() error { return p.error }

// Permanent marks an error that another attempt would not change.
func Permanent(err error) error { return permanent{err} }

// Option changes how a job is enqueued.
type Option func(*Job)

// After delays a job.
func After(d time.Duration) Option { return func(j *Job) { j.RunAt = j.RunAt.Add(d) } }

// Unique drops the job if another with the same key is waiting or running.
func Unique(key string) Option { return func(j *Job) { j.UniqueKey = key } }

// Enqueue adds a job.
func (q *Queue) Enqueue(ctx context.Context, kind string, payload any, opts ...Option) error {
	return q.EnqueueTx(ctx, nil, kind, payload, opts...)
}

// EnqueueTx adds a job as part of a transaction.
func (q *Queue) EnqueueTx(ctx context.Context, tx pgx.Tx, kind string, payload any, opts ...Option) error {
	h, ok := q.handlers[kind]
	if !ok {
		return fmt.Errorf("queue: nothing handles jobs of the kind %q", kind)
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	j := Job{Kind: kind, Payload: b, MaxAttempts: h.MaxAttempts, RunAt: time.Now()}
	for _, o := range opts {
		o(&j)
	}
	if err := q.driver.Push(ctx, tx, j); err != nil {
		return err
	}
	select {
	case q.wake <- struct{}{}:
	default:
	}
	return nil
}

const (
	lease     = time.Minute
	pollEvery = 500 * time.Millisecond
)

// Run works on up to concurrency jobs at a time until ctx ends. Then it waits
// up to grace for the running ones before it cancels them.
func (q *Queue) Run(ctx context.Context, concurrency int, grace time.Duration) error {
	jobs, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	slots := make(chan struct{}, concurrency)
	freed := make(chan struct{}, 1)
	var wg sync.WaitGroup
	for ctx.Err() == nil {
		n, err := 0, error(nil)
		if free := concurrency - len(slots); free > 0 {
			n, err = q.start(ctx, jobs, free, func(run func()) {
				slots <- struct{}{}
				wg.Go(func() {
					defer func() {
						<-slots
						select {
						case freed <- struct{}{}:
						default:
						}
					}()
					run()
				})
			})
			if err != nil && ctx.Err() == nil {
				q.log.WarnContext(ctx, "jobs not fetched, will repeat", "error", err)
			}
		}
		if n > 0 && err == nil {
			continue // there may be more
		}
		select {
		case <-ctx.Done():
		case <-q.wake:
		case <-freed:
		case <-time.After(pollEvery):
		}
	}
	timer := time.AfterFunc(grace, cancel)
	defer timer.Stop()
	wg.Wait()
	return nil
}

// Drain runs due jobs one after the other until none is left, and returns how
// many ran. It is for tests and commands.
func (q *Queue) Drain(ctx context.Context) (n int, err error) {
	for {
		started, err := q.start(ctx, ctx, 1, func(run func()) { run() })
		if err != nil || started == 0 {
			return n, err
		}
		n += started
	}
}

// start fetches up to n jobs and passes each to spawn.
func (q *Queue) start(ctx, jobs context.Context, n int, spawn func(run func())) (started int, err error) {
	// Kinds with a limit of their own are fetched one by one, so that nothing
	// is claimed that cannot run at once.
	var open []string
	type limited struct {
		kinds []string
		n     int
	}
	var fetches []limited
	q.mu.Lock()
	for kind, h := range q.handlers {
		if h.Concurrency == 0 {
			open = append(open, kind)
		} else if room := h.Concurrency - q.running[kind]; room > 0 {
			fetches = append(fetches, limited{[]string{kind}, room})
		}
	}
	q.mu.Unlock()
	if len(open) > 0 {
		fetches = append(fetches, limited{open, n})
	}
	for _, f := range fetches {
		if n-started <= 0 {
			break
		}
		list, err := q.driver.Fetch(ctx, f.kinds, min(f.n, n-started), lease)
		if err != nil {
			return started, err
		}
		for _, j := range list {
			started++
			q.count(j.Kind, 1)
			spawn(func() {
				defer q.count(j.Kind, -1)
				q.work(jobs, j)
			})
		}
	}
	return started, nil
}

func (q *Queue) count(kind string, n int) {
	q.mu.Lock()
	q.running[kind] += n
	q.mu.Unlock()
}

func (q *Queue) work(ctx context.Context, j Job) {
	h := q.handlers[j.Kind]
	start := time.Now()
	var err error
	if j.Attempt > j.MaxAttempts { // the last attempt never came to an end
		err = Permanent(errors.New("the worker died during the last attempt"))
	} else {
		err = q.attempt(ctx, h, j)
	}
	// The result has to be stored also when the job was cancelled.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	log := q.log.With("kind", j.Kind, "job", j.ID, "attempt", j.Attempt)
	result, stored := "done", error(nil)
	_, final := errors.AsType[permanent](err)
	switch {
	case err == nil:
		stored = q.driver.Done(ctx, j)
	case final || j.Attempt >= j.MaxAttempts:
		result = "dead"
		log.ErrorContext(ctx, "job given up", "error", err)
		stored = q.driver.Bury(ctx, j, err.Error())
	default:
		result = "retry"
		wait := h.Backoff(j.Attempt)
		log.WarnContext(ctx, "job failed, will repeat", "error", err, "in", wait.Round(time.Second).String())
		stored = q.driver.Retry(ctx, j, time.Now().Add(wait), err.Error())
	}
	if stored != nil {
		log.ErrorContext(ctx, "result of a job not stored; it will run again", "error", stored)
	}
	if q.Observe != nil {
		q.Observe(j.Kind, result, time.Since(start))
	}
}

func (q *Queue) attempt(ctx context.Context, h handler, j Job) (err error) {
	ctx, cancel := context.WithTimeout(ctx, h.Timeout)
	defer cancel()
	stop := make(chan struct{})
	defer close(stop)
	go func() { // keeps the lease while the job runs
		t := time.NewTicker(lease / 3)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				if err := q.driver.Extend(ctx, j, lease); err != nil && ctx.Err() == nil {
					q.log.WarnContext(ctx, "lease of a job not extended", "job", j.ID, "error", err)
				}
			}
		}
	}()
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v\n%s", p, debug.Stack())
		}
	}()
	return h.run(ctx, j.Payload)
}
