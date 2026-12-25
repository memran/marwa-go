// Package events lets modules react to each other without knowing each other.
// There are two ways, for different needs:
//
//   - Publish tells the live subscribers (On) of every running instance, at
//     once and without a guarantee. It suits caches and live views.
//   - Record tells the durable subscribers (OnDurable), as part of a database
//     transaction. Each gets a job of its own, which is repeated until it
//     succeeds, and one instance runs it.
package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nats.go"

	"github.com/memran/marwa-go/queue"
)

// Transport carries live events between instances. Every instance receives
// every event once, also its own.
type Transport interface {
	Publish(name string, data []byte) error
	Subscribe(receive func(name string, data []byte)) error
	Close()
}

type handler func(ctx context.Context, data []byte) error

// Bus connects publishers and subscribers.
type Bus struct {
	transport Transport
	jobs      *queue.Queue
	log       *slog.Logger

	mu      sync.RWMutex
	live    map[string][]handler
	durable map[string][]string // event to kinds of jobs
}

// New creates a bus.
func New(t Transport, jobs *queue.Queue, log *slog.Logger) (*Bus, error) {
	b := &Bus{transport: t, jobs: jobs, log: log, live: map[string][]handler{}, durable: map[string][]string{}}
	return b, t.Subscribe(b.receive)
}

func typed[T any](f func(context.Context, T) error) handler {
	return func(ctx context.Context, data []byte) error {
		var v T
		if err := json.Unmarshal(data, &v); err != nil {
			return err
		}
		return f(ctx, v)
	}
}

// On calls f for every published event with the name.
func On[T any](b *Bus, name string, f func(ctx context.Context, event T) error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.live[name] = append(b.live[name], typed(f))
}

// OnDurable calls f for every recorded event with the name, until it succeeds.
// subscriber identifies it across restarts. Call it before the queue runs.
func OnDurable[T any](b *Bus, name, subscriber string, f func(ctx context.Context, event T) error) {
	kind := "event:" + name + ":" + subscriber
	queue.Handle(b.jobs, kind, queue.Options{}, f)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.durable[name] = append(b.durable[name], kind)
}

// Publish tells the live subscribers.
func (b *Bus) Publish(_ context.Context, name string, event any) error {
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	return b.transport.Publish(name, data)
}

// Record tells the durable subscribers once tx is committed. tx may be nil.
func (b *Bus) Record(ctx context.Context, tx pgx.Tx, name string, event any) error {
	b.mu.RLock()
	kinds := b.durable[name]
	b.mu.RUnlock()
	for _, kind := range kinds {
		if err := b.jobs.EnqueueTx(ctx, tx, kind, event); err != nil {
			return err
		}
	}
	return nil
}

const liveTimeout = 30 * time.Second

func (b *Bus) receive(name string, data []byte) {
	b.mu.RLock()
	handlers := b.live[name]
	b.mu.RUnlock()
	for _, h := range handlers {
		func() {
			ctx, cancel := context.WithTimeout(context.Background(), liveTimeout)
			defer cancel()
			defer func() {
				if p := recover(); p != nil {
					b.log.Error("event subscriber panicked", "event", name, "panic", p, "stack", string(debug.Stack()))
				}
			}()
			if err := h(ctx, data); err != nil {
				b.log.Warn("event subscriber failed", "event", name, "error", err)
			}
		}()
	}
}

// Close disconnects the transport.
func (b *Bus) Close() { b.transport.Close() }

// Local is the Transport within one process. Publish returns after the
// subscribers.
type Local struct{ receive func(string, []byte) }

func (l *Local) Publish(name string, data []byte) error {
	l.receive(name, data)
	return nil
}

func (l *Local) Subscribe(receive func(string, []byte)) error {
	l.receive = receive
	return nil
}

func (l *Local) Close() {}

// NATS is the Transport between instances.
type NATS struct {
	// Conn is for uses beyond events, such as JetStream.
	Conn   *nats.Conn
	prefix string
}

// OpenNATS connects to a server and reconnects forever. Applications with
// different prefixes can share it.
func OpenNATS(url, token, name, prefix string) (*NATS, error) {
	conn, err := nats.Connect(url, nats.Name(name), nats.Token(token), nats.MaxReconnects(-1), nats.ReconnectWait(500*time.Millisecond),
		// Publishing into a buffer while disconnected would only hide the outage.
		nats.ReconnectBufSize(-1))
	if err != nil {
		return nil, fmt.Errorf("nats: %w", err)
	}
	return &NATS{conn, prefix + ".events."}, nil
}

func (n *NATS) Publish(name string, data []byte) error { return n.Conn.Publish(n.prefix+name, data) }

func (n *NATS) Subscribe(receive func(string, []byte)) error {
	if _, err := n.Conn.Subscribe(n.prefix+">", func(m *nats.Msg) { receive(m.Subject[len(n.prefix):], m.Data) }); err != nil {
		return err
	}
	return n.Conn.Flush()
}

// Ping reports whether the connection is up.
func (n *NATS) Ping(context.Context) error {
	if !n.Conn.IsConnected() {
		return errors.New("nats: not connected")
	}
	return nil
}

func (n *NATS) Close() { _ = n.Conn.Drain() }
