// Package scheduler runs tasks at recurring times. With PostgreSQL, one of the
// instances runs each occurrence. Occurrences that pass while no instance is
// up are not made up for.
package scheduler

import (
	"context"
	"embed"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/memran/marwa-go/database"
)

// Migrations create the table of Postgres.
//
//go:embed migrations/*.sql
var Migrations embed.FS

// Claimer decides which instance runs an occurrence.
type Claimer interface {
	Claim(ctx context.Context, name string, slot time.Time) (bool, error)
}

// Alone is the Claimer of a single instance.
type Alone struct{}

// Claim always succeeds.
func (Alone) Claim(context.Context, string, time.Time) (bool, error) { return true, nil }

// Postgres lets the instance run an occurrence that asks first.
type Postgres struct{ DB *database.DB }

// Claim implements Claimer.
func (p Postgres) Claim(ctx context.Context, name string, slot time.Time) (bool, error) {
	tag, err := p.DB.Exec(ctx, `INSERT INTO marwa_schedule AS s (name, slot) VALUES ($1, $2)
		ON CONFLICT (name) DO UPDATE SET slot = excluded.slot WHERE s.slot < excluded.slot`, name, slot)
	return tag.RowsAffected() == 1, err
}

type task struct {
	name, spec string
	schedule   cron.Schedule
	run        func(ctx context.Context) error
}

// Scheduler runs tasks.
type Scheduler struct {
	claimer Claimer
	log     *slog.Logger
	zone    *time.Location
	tasks   []task
}

// New creates a scheduler. Cron times are in the given zone.
func New(c Claimer, log *slog.Logger, zone *time.Location) *Scheduler {
	return &Scheduler{claimer: c, log: log, zone: zone}
}

// every has its times at multiples of the interval, so that all instances
// agree on them.
type every time.Duration

func (e every) Next(t time.Time) time.Time {
	return t.Truncate(time.Duration(e)).Add(time.Duration(e))
}

// Add registers a task. spec has the five fields of cron, or is @hourly,
// @daily, @weekly, @monthly or, for example, "@every 30s". A task that takes
// longer than its interval skips occurrences. Call it before Run.
func (s *Scheduler) Add(name, spec string, run func(ctx context.Context) error) error {
	for _, t := range s.tasks {
		if t.name == name {
			return fmt.Errorf("scheduler: there are two tasks named %q", name)
		}
	}
	t := task{name: name, spec: spec, run: run}
	if interval, ok := strings.CutPrefix(spec, "@every "); ok {
		d, err := time.ParseDuration(interval)
		if err != nil || d < time.Second {
			return fmt.Errorf("scheduler: %s: %q is not an interval of a second or more", name, interval)
		}
		t.schedule = every(d)
	} else {
		var err error
		if t.schedule, err = cron.ParseStandard(spec); err != nil {
			return fmt.Errorf("scheduler: %s: %w", name, err)
		}
	}
	s.tasks = append(s.tasks, t)
	return nil
}

// Tasks lists names and times.
func (s *Scheduler) Tasks() (list [][2]string) {
	for _, t := range s.tasks {
		list = append(list, [2]string{t.name, t.spec})
	}
	return list
}

// RunNow runs a task at once, for tests and commands.
func (s *Scheduler) RunNow(ctx context.Context, name string) error {
	for _, t := range s.tasks {
		if t.name == name {
			return safely(ctx, t.run)
		}
	}
	return fmt.Errorf("scheduler: there is no task %q", name)
}

// Run runs tasks at their times until ctx ends, which also cancels them.
func (s *Scheduler) Run(ctx context.Context) error {
	var wg sync.WaitGroup
	for _, t := range s.tasks {
		wg.Go(func() {
			for {
				slot := t.schedule.Next(time.Now().In(s.zone))
				if slot.IsZero() {
					s.log.WarnContext(ctx, "task has no future occurrence", "task", t.name)
					return
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Until(slot)):
				}
				ok, err := s.claimer.Claim(ctx, t.name, slot)
				if err == nil && ok {
					start := time.Now()
					if err = safely(ctx, t.run); err == nil {
						s.log.DebugContext(ctx, "task done", "task", t.name, "took", time.Since(start).String())
					}
				}
				if err != nil && ctx.Err() == nil {
					s.log.ErrorContext(ctx, "task failed", "task", t.name, "error", err)
				}
			}
		})
	}
	wg.Wait()
	return nil
}

func safely(ctx context.Context, f func(context.Context) error) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v\n%s", p, debug.Stack())
		}
	}()
	return f(ctx)
}
