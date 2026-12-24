package publink

// The one control on a public page (Maintainer: one essential control, not a
// pile): each link takes at most Limit submissions in Window, counted in
// Valkey so every instance shares the count. A busy page of a real person
// gets nowhere near it; a script filling a form stops at it. No CAPTCHA,
// no per-address counts. Appointments' booking pages and polls use it
// too, under their own name.

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"time"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/kv"
)

// The limit per link.
const (
	Limit  = 30
	Window = 10 * time.Minute
)

// Limiter counts submissions per link in Valkey, under one module's name.
type Limiter struct {
	kv     valkey.Client
	prefix string
	limit  int64
	window time.Duration
}

// NewLimiter makes a limiter whose keys are the module's own (appt for
// Appointments, link for public_links), at Limit in Window.
func NewLimiter(c valkey.Client, module string) *Limiter {
	return NewLimiterOf(c, module, Limit, Window)
}

// NewLimiterOf makes a limiter with its own count and window, for what
// comes faster than forms by its nature (a chat's messages, a bot's
// posts).
func NewLimiterOf(c valkey.Client, module string, limit int64, window time.Duration) *Limiter {
	return &Limiter{kv: c, prefix: kv.Prefix + module + ":rl:", limit: limit, window: window}
}

// Allow counts one submission to key and says whether it is within the
// limit. The window starts at the first (NX: later ones do not extend it).
func (l *Limiter) Allow(ctx context.Context, key string) (bool, error) {
	k := l.prefix + key
	res := l.kv.DoMulti(ctx, l.kv.B().Incr().Key(k).Build(), l.kv.B().Pexpire().Key(k).Milliseconds(l.window.Milliseconds()).Nx().Build())
	n, err := res[0].AsInt64()
	if err != nil {
		return true, err
	}
	return n <= l.limit, nil
}

// What people without an account can be mailed at one address, over every
// app that writes to addresses it was only given (Appointments' bookers,
// Meetings' interview days, counted together): more than anybody booking,
// moving and cancelling a few appointments a day needs.
const (
	AddressMails  = 10
	AddressWindow = 24 * time.Hour
)

// NewAddressLimiter is the count AddressMails names, by AddressKey.
func NewAddressLimiter(c valkey.Client) *Limiter {
	return NewLimiterOf(c, "apptmail", AddressMails, AddressWindow)
}

// AddressKey names a mailbox to the counter: a hash, so no address goes to
// it. The part after a "+" names the same mailbox. "" for what is no
// address.
func AddressKey(address string) string {
	name, host, _ := strings.Cut(strings.ToLower(strings.TrimSpace(address)), "@")
	if host == "" {
		return ""
	}
	name, _, _ = strings.Cut(name, "+")
	sum := sha256.Sum256([]byte(name + "@" + host))
	return base64.RawURLEncoding.EncodeToString(sum[:16])
}
