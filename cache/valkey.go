package cache

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/valkey-io/valkey-go"
)

const valkeyTimeout = time.Second

// Valkey is a cache that all instances share.
type Valkey struct {
	// Client is for commands that Cache does not offer.
	Client valkey.Client
	prefix string
	retry  atomic.Int64 // when to ask again after a failure, in Unix nanoseconds
}

const pause = 2 * time.Second

var errAway = errors.New("valkey: not available a moment ago")

// try runs a command. After a failure of the server the next ones fail at once
// for a moment, so that an outage does not make every request wait.
func (v *Valkey) try(ctx context.Context, f func(ctx context.Context) error) error {
	if time.Now().UnixNano() < v.retry.Load() {
		return errAway
	}
	limit, cancel := context.WithTimeout(ctx, valkeyTimeout)
	defer cancel()
	err := f(limit)
	_, refused := valkey.IsValkeyErr(err)
	if err != nil && !refused && !valkey.IsValkeyNil(err) && ctx.Err() == nil { // no answer at all
		v.retry.Store(time.Now().Add(pause).UnixNano())
	}
	return err
}

// ValkeyOptions locate a server.
type ValkeyOptions struct {
	Addresses string // separated by commas
	Sentinel  string // name of the group if the addresses are those of sentinels
	Password  string
	Prefix    string // of all keys, so that applications can share a server
}

// OpenValkey connects to a server.
func OpenValkey(o ValkeyOptions) (*Valkey, error) {
	c := valkey.ClientOption{InitAddress: strings.Split(o.Addresses, ","), Password: o.Password, DisableCache: true}
	if o.Sentinel != "" {
		c.Sentinel = valkey.SentinelOption{MasterSet: o.Sentinel, Password: o.Password}
	}
	client, err := valkey.NewClient(c)
	if err != nil {
		return nil, fmt.Errorf("valkey: %w", err)
	}
	return &Valkey{Client: client, prefix: o.Prefix}, nil
}

func (v *Valkey) Get(ctx context.Context, key string) (b []byte, err error) {
	err = v.try(ctx, func(ctx context.Context) error {
		b, err = v.Client.Do(ctx, v.Client.B().Get().Key(v.prefix+key).Build()).AsBytes()
		return err
	})
	if valkey.IsValkeyNil(err) {
		return nil, ErrMiss
	}
	return b, err
}

func (v *Valkey) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	if ttl < time.Millisecond {
		return errTTL
	}
	return v.try(ctx, func(ctx context.Context) error {
		return v.Client.Do(ctx, v.Client.B().Set().Key(v.prefix+key).Value(valkey.BinaryString(value)).Px(ttl).Build()).Error()
	})
}

func (v *Valkey) Delete(ctx context.Context, keys ...string) error {
	for _, k := range keys { // one by one, because a cluster may keep them apart
		if err := v.try(ctx, func(ctx context.Context) error {
			return v.Client.Do(ctx, v.Client.B().Del().Key(v.prefix+k).Build()).Error()
		}); err != nil {
			return err
		}
	}
	return nil
}

// Both steps have to happen together: a counter without an end would block
// somebody for good.
var increment = valkey.NewLuaScript(`local n = redis.call('INCRBY', KEYS[1], ARGV[1])
if redis.call('PTTL', KEYS[1]) < 0 then redis.call('PEXPIRE', KEYS[1], ARGV[2]) end
return n`)

func (v *Valkey) Increment(ctx context.Context, key string, by int64, ttl time.Duration) (n int64, err error) {
	if ttl < time.Millisecond {
		return 0, errTTL
	}
	err = v.try(ctx, func(ctx context.Context) error {
		n, err = increment.Exec(ctx, v.Client, []string{v.prefix + key}, []string{strconv.FormatInt(by, 10), strconv.FormatInt(ttl.Milliseconds(), 10)}).AsInt64()
		return err
	})
	return n, err
}

func (v *Valkey) Ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, valkeyTimeout)
	defer cancel()
	return v.Client.Do(ctx, v.Client.B().Ping().Build()).Error()
}

func (v *Valkey) Close() { v.Client.Close() }
