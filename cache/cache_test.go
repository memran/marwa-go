package cache_test

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/memran/marwa-go/cache"
	"github.com/memran/marwa-go/security"
	"github.com/memran/marwa-go/testkit"
)

func TestCaches(t *testing.T) {
	t.Run("memory", func(t *testing.T) { t.Parallel(); suite(t, cache.NewMemory(1000)) })
	t.Run("valkey", func(t *testing.T) {
		t.Parallel()
		c, err := cache.OpenValkey(cache.ValkeyOptions{Addresses: testkit.Service(t, "TEST_VALKEY_ADDR"), Prefix: security.NewKey()})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		suite(t, c)
	})
}

func suite(t *testing.T, c cache.Cache) {
	ctx := t.Context()
	if _, err := c.Get(ctx, "x"); !errors.Is(err, cache.ErrMiss) {
		t.Fatal(err)
	}
	if err := c.Set(ctx, "x", []byte("1\x00"), 300*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if b, err := c.Get(ctx, "x"); err != nil || string(b) != "1\x00" {
		t.Fatal(b, err)
	}
	for want := int64(2); want <= 4; want += 2 {
		if n, err := c.Increment(ctx, "n", 2, 300*time.Millisecond); err != nil || n != want {
			t.Fatal(n, err)
		}
	}
	time.Sleep(400 * time.Millisecond)
	if _, err := c.Get(ctx, "x"); !errors.Is(err, cache.ErrMiss) {
		t.Error("the entry did not expire", err)
	}
	if n, _ := c.Increment(ctx, "n", 1, time.Minute); n != 1 {
		t.Error("the counter did not expire", n)
	}
	if err := c.Delete(ctx, "n", "none"); err != nil {
		t.Fatal(err)
	}
	if err := c.Set(ctx, "x", nil, 0); err == nil {
		t.Error("an entry without an end was accepted")
	}

	var calls atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			v, err := cache.Remember(ctx, c, "r", time.Minute, func(context.Context) ([]int, error) {
				calls.Add(1)
				time.Sleep(50 * time.Millisecond)
				return []int{1, 2}, nil
			})
			if err != nil || len(v) != 2 {
				t.Error(v, err)
			}
		})
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Errorf("%d calls", calls.Load())
	}
}

func TestMemoryDropsOldest(t *testing.T) {
	c := cache.NewMemory(2)
	for _, k := range []string{"a", "b"} {
		_ = c.Set(t.Context(), k, nil, time.Minute)
	}
	_, _ = c.Get(t.Context(), "a")
	_ = c.Set(t.Context(), "c", nil, time.Minute)
	if _, err := c.Get(t.Context(), "a"); err != nil {
		t.Error("the entry used last was dropped")
	}
	if _, err := c.Get(t.Context(), "b"); err == nil {
		t.Error("the cache grows without limit")
	}
}

// An outage of the server must not make every caller wait.
func TestValkeyOutage(t *testing.T) {
	addr := testkit.Service(t, "TEST_VALKEY_ADDR")
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var open []net.Conn
	go func() { // passes everything on
		for {
			in, err := l.Accept()
			if err != nil {
				return
			}
			out, err := net.Dial("tcp", addr)
			if err != nil {
				in.Close()
				return
			}
			mu.Lock()
			open = append(open, in, out)
			mu.Unlock()
			go func() { _, _ = io.Copy(in, out) }()
			go func() { _, _ = io.Copy(out, in) }()
		}
	}()
	c, err := cache.OpenValkey(cache.ValkeyOptions{Addresses: l.Addr().String(), Prefix: security.NewKey()})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Set(t.Context(), "k", nil, time.Minute); err != nil {
		t.Fatal(err)
	}
	l.Close()
	mu.Lock()
	for _, x := range open {
		x.Close()
	}
	mu.Unlock()
	start := time.Now()
	for range 50 {
		if _, err := c.Get(t.Context(), "k"); err == nil || errors.Is(err, cache.ErrMiss) {
			t.Fatal("an outage looks like an answer:", err)
		}
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("50 calls took %s", took)
	}
}
