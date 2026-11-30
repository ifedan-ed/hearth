package db

import (
	"context"
	"sync/atomic"

	"github.com/jackc/pgx/v5"
)

// queries counts the statements every pool of this process has sent: one
// atomic add per statement, so it can stay on in production. Tests that
// pin how many statements an operation costs read it (QueryCount), so a
// listing that starts asking once per entry cannot slip in unnoticed.
var queries atomic.Int64

// QueryCount is the number of statements sent so far by every pool Open
// made.
func QueryCount() int64 { return queries.Load() }

// counter is the pools' query tracer.
type counter struct{}

func (counter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	queries.Add(1)
	return ctx
}

func (counter) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}
