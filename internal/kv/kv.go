// Package kv connects to Valkey, which holds what is short-lived or shared
// between instances: sessions, sign-in throttling counters, passkey
// challenges and the live event stream.
package kv

import (
	"context"
	"fmt"

	"github.com/valkey-io/valkey-go"
)

// Prefix starts every key Hearth writes, so the database can be shared or
// inspected without guessing which keys are whose.
const Prefix = "hearth:"

// Open connects to url (redis://host:port/db) and checks it answers.
func Open(ctx context.Context, url string) (valkey.Client, error) {
	opt, err := valkey.ParseURL(url)
	if err != nil {
		return nil, fmt.Errorf("VALKEY_URL: %w", err)
	}
	// Client-side caching needs RESP3 tracking; Hearth reads few keys
	// repeatedly from one process, so it is not worth the memory.
	opt.DisableCache = true
	c, err := valkey.NewClient(opt)
	if err != nil {
		return nil, fmt.Errorf("valkey: %w", err)
	}
	if err := c.Do(ctx, c.B().Ping().Build()).Error(); err != nil {
		c.Close()
		return nil, fmt.Errorf("valkey: %w", err)
	}
	return c, nil
}
