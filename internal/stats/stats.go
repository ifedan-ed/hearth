// Package stats keeps the few figures the weekly summary for admins needs
// and Hearth did not keep before: request times by route, ERROR lines by
// message, which build each instance runs, and a daily count of accounts
// and storage to work out the week's change.
//
// Every instance tallies its own requests and errors in memory
// (internal/tally) and adds them to Postgres every few minutes, so the
// figures cover the whole week across deploys and instances. Prometheus has
// the same request times, but from each process's start only, and only on
// a deploy that runs it.
package stats

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db/store"
	"hearth/internal/tally"
)

// FlushEvery is how often an instance adds its tally to Postgres: what a
// crash can lose, and how fresh the instance list is.
const FlushEvery = 5 * time.Minute

// Keep is how long the kept figures stay (the summary reads one week;
// the rest leaves room for a look back).
const Keep = 90 * 24 * time.Hour

// Recorder writes this instance's tally and marks it as running.
type Recorder struct {
	pool    *pgxpool.Pool
	log     *slog.Logger
	worker  string
	release string
	started time.Time
}

// New makes the Recorder of this instance, started now, running release
// (observe.Release).
func New(pool *pgxpool.Pool, log *slog.Logger, release string) *Recorder {
	host, _ := os.Hostname()
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return &Recorder{pool: pool, log: log, worker: host + "-" + hex.EncodeToString(b), release: release, started: time.Now()}
}

// Run flushes every FlushEvery until ctx ends, and once more then, so a
// deploy loses nothing.
func (r *Recorder) Run(ctx context.Context) {
	r.flushLogged(ctx)
	t := time.NewTicker(FlushEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			final, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			r.flushLogged(final)
			cancel()
			return
		case <-t.C:
			r.flushLogged(ctx)
		}
	}
}

func (r *Recorder) flushLogged(ctx context.Context) {
	if err := r.Flush(ctx); err != nil {
		// WARN, not ERROR: an ERROR line would count itself.
		r.log.WarnContext(ctx, "stats: not written; kept for the next try", "err", err)
	}
}

// Flush adds the tally to today's rows and marks the instance seen. On an
// error the tally is put back for the next flush.
func (r *Recorder) Flush(ctx context.Context) error {
	taken := tally.Take()
	day := Day(time.Now())
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		tally.PutBack(taken)
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := store.New(tx)
	err = q.StatsSeen(ctx, store.StatsSeenParams{Worker: r.worker, Release: r.release, StartedAt: r.started})
	for k, t := range taken.Routes {
		if err != nil {
			break
		}
		err = q.StatsAddRoute(ctx, store.StatsAddRouteParams{Day: day, Route: k.Route, Method: k.Method, N: t.N, TotalMs: t.TotalMS, Buckets: t.Buckets})
	}
	for msg, n := range taken.Errors {
		if err != nil {
			break
		}
		err = q.StatsAddErrors(ctx, store.StatsAddErrorsParams{Day: day, Msg: msg, N: n})
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		tally.PutBack(taken)
	}
	return err
}

// RecordDay measures today's accounts and storage (the stats.daily job)
// and drops figures older than Keep.
func RecordDay(ctx context.Context, pool *pgxpool.Pool, now time.Time) error {
	q := store.New(pool)
	if err := q.StatsRecordDay(ctx, Day(now)); err != nil {
		return err
	}
	return q.StatsPrune(ctx, Day(now.Add(-Keep)))
}

// Day is t's date in UTC, as the stats tables keep days.
func Day(t time.Time) pgtype.Date {
	t = t.UTC()
	return pgtype.Date{Time: time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC), Valid: true}
}
