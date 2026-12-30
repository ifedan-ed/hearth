package db

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"hearth/internal/telemetry"
)

// queries counts the statements every pool of this process has sent: one
// atomic add per statement, so it can stay on in production. Tests that
// pin how many statements an operation costs read it (QueryCount), so a
// listing that starts asking once per entry cannot slip in unnoticed.
var queries atomic.Int64

// QueryCount is the number of statements sent so far by every pool Open
// made.
func QueryCount() int64 { return queries.Load() }

// tracer is the pools' query tracer: it counts, and draws each statement
// into the timeline it belongs to (internal/telemetry).
type tracer struct{}

// stepKey holds a statement's step from its start to its end.
type stepKey struct{}

func (tracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	queries.Add(1)
	if !telemetry.On(ctx) {
		return ctx
	}
	step := telemetry.Step(ctx, queryName(d.SQL))
	step.SetAttributes(attribute.String("db.system.name", "postgresql"))
	return context.WithValue(ctx, stepKey{}, step)
}

func (tracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryEndData) {
	step, ok := ctx.Value(stepKey{}).(trace.Span)
	if !ok {
		return
	}
	if d.Err != nil {
		telemetry.Fail(step)
		var pe *pgconn.PgError
		if errors.As(d.Err, &pe) {
			step.SetAttributes(attribute.String("db.response.status_code", pe.Code))
		}
	}
	step.End()
}

// queryName is what a timeline calls a statement: the name it has in
// queries/ (sqlc leaves it in front of the text), or for one written in Go
// its first word. Never its text, which may have a value written into it.
func queryName(sql string) string {
	if rest, ok := strings.CutPrefix(sql, "-- name: "); ok {
		name, _, _ := strings.Cut(rest, " ")
		return name
	}
	sql = strings.TrimSpace(sql)
	end := strings.IndexFunc(sql, func(r rune) bool { return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') })
	if end < 0 {
		end = len(sql)
	}
	if end == 0 {
		return "statement"
	}
	return strings.ToUpper(sql[:end])
}
