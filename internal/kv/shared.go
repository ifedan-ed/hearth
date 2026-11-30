package kv

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/valkey-io/valkey-go"
)

// Pacer spaces requests to an outside service evenly at a rate shared by
// every Hearth instance (NCBI allows 3 or 10 a second per key, Crossref
// 10): one Valkey key holds the earliest time the next request may go,
// and each caller takes the next slot atomically and sleeps until it.
// Even spacing, not a counter per second, so two instances never send a
// burst of twice the rate across a second's edge.
type Pacer struct {
	c        valkey.Client
	key      string
	interval time.Duration
}

// NewPacer paces requests under name at perSecond.
func NewPacer(c valkey.Client, name string, perSecond int) *Pacer {
	return NewPacerEvery(c, name, time.Second/time.Duration(max(perSecond, 1)))
}

// NewPacerEvery paces requests under name one per interval, for services
// slower than one a second (arXiv asks for one every three seconds).
func NewPacerEvery(c valkey.Client, name string, interval time.Duration) *Pacer {
	return &Pacer{c: c, key: Prefix + "pace:" + name, interval: interval}
}

// takeSlot returns how long the caller must wait, in microseconds, and
// books the slot after it. Times are Valkey's own clock, so instances
// with drifting clocks still agree.
var takeSlot = valkey.NewLuaScript(`
local t = redis.call('TIME')
local now = tonumber(t[1]) * 1000000 + tonumber(t[2])
local next = tonumber(redis.call('GET', KEYS[1]) or '0')
local at = math.max(now, next)
local interval = tonumber(ARGV[1])
redis.call('SET', KEYS[1], tostring(at + interval), 'PX', math.ceil((at + interval - now) / 1000) + 1000)
return at - now
`)

// Wait blocks until the caller's slot. When Valkey cannot be reached it
// waits one interval and lets the request go: pacing is a courtesy that
// a short Valkey outage must not turn into a failed search.
func (p *Pacer) Wait(ctx context.Context) error {
	wait := p.interval
	if us, err := takeSlot.Exec(ctx, p.c, []string{p.key}, []string{itoa(p.interval.Microseconds())}).AsInt64(); err == nil {
		wait = time.Duration(us) * time.Microsecond
	}
	if wait <= 0 {
		return nil
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Cache keeps byte values under a name for a time, shared by every
// instance. A failing Valkey is a miss, never an error: callers fetch
// again.
type Cache struct {
	c      valkey.Client
	prefix string
}

// NewCache is a cache whose keys start with name.
func NewCache(c valkey.Client, name string) *Cache {
	return &Cache{c: c, prefix: Prefix + "cache:" + name + ":"}
}

// Get reads a value.
func (c *Cache) Get(ctx context.Context, key string) ([]byte, bool) {
	b, err := c.c.Do(ctx, c.c.B().Get().Key(c.prefix+key).Build()).AsBytes()
	if err != nil {
		return nil, false
	}
	return b, true
}

// Set stores a value for ttl.
func (c *Cache) Set(ctx context.Context, key string, value []byte, ttl time.Duration) {
	_ = c.c.Do(ctx, c.c.B().Set().Key(c.prefix+key).Value(valkey.BinaryString(value)).Px(ttl).Build()).Error()
}

// Fingerprint names a secret in a key without showing it (a person's
// API key's own pace): the first 16 hex digits of its SHA-256.
func Fingerprint(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:8])
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
