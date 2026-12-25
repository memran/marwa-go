// Package cache keeps values for a limited time, in memory or in Valkey (or
// Redis). A cache may forget everything at any moment.
package cache

import (
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// ErrMiss means that a key is not in the cache.
var ErrMiss = errors.New("cache: not found")

// Cache stores bytes. Every entry needs a positive lifetime.
type Cache interface {
	Get(ctx context.Context, key string) ([]byte, error) // or ErrMiss
	Set(ctx context.Context, key string, value []byte, ttl time.Duration) error
	Delete(ctx context.Context, keys ...string) error
	// Increment adds to a counter, which starts at 0 and ends ttl after its
	// first increment, and returns the new value.
	Increment(ctx context.Context, key string, by int64, ttl time.Duration) (int64, error)
	Ping(ctx context.Context) error
	Close()
}

var errTTL = errors.New("cache: entries need a lifetime of at least a millisecond")

var flights singleflight.Group

// Remember returns the cached value of a key, or makes and caches it. Callers
// in this process that miss at the same time share one call of f. If the cache
// does not answer, f does.
func Remember[T any](ctx context.Context, c Cache, key string, ttl time.Duration, f func(context.Context) (T, error)) (T, error) {
	var v T
	b, err := c.Get(ctx, key)
	if err == nil && json.Unmarshal(b, &v) == nil {
		return v, nil
	}
	if err != nil && !errors.Is(err, ErrMiss) {
		slog.WarnContext(ctx, "cache not available", "error", err)
	}
	// The call goes on if the first caller gives up, because others may wait.
	ch := flights.DoChan(fmt.Sprintf("%p %s", c, key), func() (any, error) {
		ctx := context.WithoutCancel(ctx)
		v, err := f(ctx)
		if err != nil {
			return nil, err
		}
		b, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		if err := c.Set(ctx, key, b, ttl); err != nil {
			slog.WarnContext(ctx, "value not cached", "error", err)
		}
		return b, nil
	})
	select {
	case <-ctx.Done():
		return v, ctx.Err()
	case r := <-ch:
		if r.Err != nil {
			return v, r.Err
		}
		// Everybody gets a copy, so that nobody changes the value of others.
		return v, json.Unmarshal(r.Val.([]byte), &v)
	}
}

// Memory is a cache in this process. When it is full, it drops what was not
// used for the longest time.
type Memory struct {
	max   int
	mu    sync.Mutex
	order *list.List // of *entry, the last used first
	byKey map[string]*list.Element
}

type entry struct {
	key     string
	value   []byte
	expires time.Time
}

// NewMemory creates a cache with at most max entries.
func NewMemory(max int) *Memory {
	return &Memory{max: max, order: list.New(), byKey: map[string]*list.Element{}}
}

// find returns a live entry. The caller holds the lock.
func (m *Memory) find(key string) *entry {
	e := m.byKey[key]
	if e == nil {
		return nil
	}
	if !time.Now().Before(e.Value.(*entry).expires) {
		m.drop(e)
		return nil
	}
	m.order.MoveToFront(e)
	return e.Value.(*entry)
}

func (m *Memory) drop(e *list.Element) {
	m.order.Remove(e)
	delete(m.byKey, e.Value.(*entry).key)
}

func (m *Memory) put(key string, value []byte, ttl time.Duration) {
	if e := m.byKey[key]; e != nil {
		m.drop(e)
	}
	for m.order.Len() >= m.max && m.order.Len() > 0 {
		m.drop(m.order.Back())
	}
	m.byKey[key] = m.order.PushFront(&entry{key, value, time.Now().Add(ttl)})
}

func (m *Memory) Get(_ context.Context, key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.find(key); e != nil {
		return append([]byte(nil), e.value...), nil
	}
	return nil, ErrMiss
}

func (m *Memory) Set(_ context.Context, key string, value []byte, ttl time.Duration) error {
	if ttl < time.Millisecond {
		return errTTL
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.put(key, append([]byte(nil), value...), ttl)
	return nil
}

func (m *Memory) Delete(_ context.Context, keys ...string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range keys {
		if e := m.byKey[k]; e != nil {
			m.drop(e)
		}
	}
	return nil
}

func (m *Memory) Increment(_ context.Context, key string, by int64, ttl time.Duration) (int64, error) {
	if ttl < time.Millisecond {
		return 0, errTTL
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.find(key)
	if e == nil {
		m.put(key, strconv.AppendInt(nil, by, 10), ttl)
		return by, nil
	}
	n, err := strconv.ParseInt(string(e.value), 10, 64)
	if err != nil {
		return 0, errors.New("cache: not a counter")
	}
	e.value = strconv.AppendInt(nil, n+by, 10)
	return n + by, nil
}

func (m *Memory) Ping(context.Context) error { return nil }
func (m *Memory) Close()                     {}
