package security

import (
	"context"
	"encoding/hex"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/memran/marwa-go/cache"
)

// Limiter counts in a cache. With a shared cache, limits apply to all
// instances together, otherwise to each. If the cache does not answer, it lets
// everybody pass: an outage of the cache should not be one of the application.
type Limiter struct{ Cache cache.Cache }

// Allow reports whether a caller may do something again, at most n times in
// each window, and otherwise how long to wait.
func (l Limiter) Allow(ctx context.Context, key string, n int, window time.Duration) (ok bool, wait time.Duration) {
	now := time.Now()
	slot := now.Truncate(window)
	count, err := l.Cache.Increment(ctx, "limit:"+digest(key)+":"+strconv.FormatInt(slot.Unix(), 36), 1, window)
	if err != nil {
		slog.WarnContext(ctx, "rate limit not checked", "error", err)
		return true, 0
	}
	return count <= int64(n), slot.Add(window).Sub(now)
}

// Guard blocks sources, such as addresses, after repeated failures.
type Guard struct {
	Cache  cache.Cache
	Name   string        // of what is guarded
	Max    int           // failures
	Window time.Duration // after the first failure until all are forgotten
}

func (g Guard) key(source string) string { return "guard:" + g.Name + ":" + digest(source) }

// Blocked reports whether a source has to wait.
func (g Guard) Blocked(ctx context.Context, source string) bool {
	b, err := g.Cache.Get(ctx, g.key(source))
	if err != nil {
		if !errors.Is(err, cache.ErrMiss) {
			slog.WarnContext(ctx, "guard not checked", "guard", g.Name, "error", err)
		}
		return false
	}
	n, _ := strconv.Atoi(string(b))
	return n >= g.Max
}

// Failure counts one.
func (g Guard) Failure(ctx context.Context, source string) {
	if _, err := g.Cache.Increment(ctx, g.key(source), 1, g.Window); err != nil {
		slog.WarnContext(ctx, "failure not counted", "guard", g.Name, "error", err)
	}
}

// digest keeps keys short, and what they are made of out of the cache.
func digest(s string) string { return hex.EncodeToString(HashToken(s)[:16]) }
