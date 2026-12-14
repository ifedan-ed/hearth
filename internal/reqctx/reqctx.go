// Package reqctx is what a request's context says about the request for
// its log lines: its id and who it acts as. internal/observe makes one per
// request and logs it; authentication (internal/httpapi, internal/webdav)
// records the account here. A leaf package, so both sides can import it
// without importing each other.
package reqctx

import (
	"context"
	"sync/atomic"
)

// Info is one request's: its id (sent back as X-Request-Id) and the
// account it acts as (0: nobody signed it). The user is atomic because a
// handler may record it from a goroutine of its own.
type Info struct {
	ID string
	// Pattern is the mux's pattern that answered, recorded by the mux's
	// own wrapper (observe.Pattern). A middleware that copies the request
	// (WithContext) before the mux leaves the first copy without one, and
	// the pattern is the route label of the request's line and metrics.
	Pattern string
	user    atomic.Int64
}

// User is the account recorded for the request, or 0.
func (i *Info) User() int64 { return i.user.Load() }

type key struct{}

// With returns ctx carrying info.
func With(ctx context.Context, info *Info) context.Context {
	return context.WithValue(ctx, key{}, info)
}

// From is the request's Info, or nil outside a request.
func From(ctx context.Context) *Info {
	i, _ := ctx.Value(key{}).(*Info)
	return i
}

// SetUser records who the request acts as: the account's id only, never
// a name. A no-op outside a request.
func SetUser(ctx context.Context, id int64) {
	if i := From(ctx); i != nil {
		i.user.Store(id)
	}
}

// ID is the request's id, or "" outside a request.
func ID(ctx context.Context) string {
	if i := From(ctx); i != nil {
		return i.ID
	}
	return ""
}
