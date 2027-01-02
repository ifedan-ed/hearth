// Package jobs runs scheduled work at its time: a mail snoozed until 9:00
// comes back at 9:00:01, not at the next tick of a
// five-minute timer. Jobs are rows in Postgres (table jobs); every instance runs a
// Runner that sleeps until the earliest due job, woken early by a Postgres
// NOTIFY whenever a job is scheduled sooner, claims due jobs with
// FOR UPDATE SKIP LOCKED (so each runs once, whatever the number of
// instances, with no leader), runs them with a timeout, and retries
// failures with exponential backoff. A job whose instance died is taken over
// when its lease runs out.
//
// Recurring work (trash expiry, upload clean-up, the files scan) is a job
// with the key "recurring" that schedules its own next run when it
// finishes, aligned to its period, so it never drifts.
//
// Background work with a lot to do (Photos' stages) runs in lanes
// instead (lanes.go): a fixed width across instances, priorities, and a
// backlog that pauses while the machine is busy. Lanes have their own
// loops and index, so timed jobs keep their second.
package jobs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	mrand "math/rand/v2"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"go.opentelemetry.io/otel/trace"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/telemetry"
)

// channel is the Postgres NOTIFY channel that wakes every Runner.
const channel = "hearth_jobs"

// RecurringKey is the key of a kind's recurring job.
const RecurringKey = "recurring"

// Handler does one job. An error retries it (with backoff) until its
// attempts run out; Permanent(err) fails it at once.
type Handler func(ctx context.Context, payload json.RawMessage) error

// Kind is one registered kind of job.
type Kind struct {
	Name    string
	Handler Handler
	// Timeout bounds one run (default 5 minutes). A separate renewable
	// lease lets another instance take over if this one dies.
	Timeout time.Duration
	// MaxAttempts before the job is marked failed (default 5).
	MaxAttempts int
	// Every makes the kind recurring: it runs every Every, aligned.
	Every time.Duration
	// OnFail, when set, hears of a job that failed for good (attempts
	// used up, or a permanent error), so the person it was for can be
	// told: a mail that could not be sent must not fail in silence.
	OnFail func(ctx context.Context, payload json.RawMessage, err error)
	// Lane runs the kind in a lane (lanes.go; AddLane first); empty: a
	// timed job.
	Lane string
	// Forget drops a job's row as soon as it is done, for kinds whose
	// record lives elsewhere (a photo's stage row): a backlog of a
	// hundred thousand leaves no rows. Failures are kept for Admin.
	Forget bool
	// ReplaceWaitingOnly coalesces keyed messages until a worker claims
	// one. The next message gets its own job and keeps the key. For
	// one-off timed jobs only. The two handlers may run concurrently.
	ReplaceWaitingOnly bool
}

type permanent struct{ err error }

func (p permanent) Error() string { return p.err.Error() }
func (p permanent) Unwrap() error { return p.err }
func (permanent) Permanent() bool { return true }

// Permanent marks an error that retrying cannot fix.
func Permanent(err error) error { return permanent{err} }

// IsPermanent says whether err is one Permanent marked, or one that says
// so itself (Permanent() bool: a recipient the mail server refuses for
// good, mail.Refused): the runner fails such a job at once, whatever
// attempts it has left.
func IsPermanent(err error) bool {
	var p interface{ Permanent() bool }
	return errors.As(err, &p) && p.Permanent()
}

type atMost struct {
	error
	tries int
}

func (a atMost) Unwrap() error { return a.error }

// AtMost marks an error worth only so many tries of its job in all, when
// the kind's attempts are for failures of another sort (a server that is
// away for a while).
func AtMost(tries int, err error) error { return atMost{err, tries} }

// worthTrying says whether a job that failed with err is tried again.
func worthTrying(j store.Job, err error) bool {
	most := j.MaxAttempts
	var a atMost
	if errors.As(err, &a) {
		most = min(most, int32(a.tries))
	}
	return !IsPermanent(err) && j.Attempts < most
}

// yield is a laned job giving its place back (Yield).
type yield struct{ priority int }

func (y yield) Error() string { return "the job gave its place back" }

// Yield, returned by a laned kind's handler, ends this turn without a
// result: the job is due again at once, behind the lane's jobs already
// waiting at that priority, and its attempt is not counted. A long job
// that goes on from where it stopped (a person's backup) uses it to take
// turns with the others in its lane, so one large job never holds the
// lane while others wait. The job keeps its key and payload.
func Yield(priority int) error { return yield{priority} }

var (
	ran = promauto.NewCounterVec(prometheus.CounterOpts{Name: "hearth_jobs_total", Help: "Jobs run, by kind and result (done, retry, failed, yielded)."},
		[]string{"kind", "result"})
	lateness = promauto.NewHistogramVec(prometheus.HistogramOpts{Name: "hearth_job_lateness_seconds",
		Help: "How long after its time a job started.", Buckets: []float64{.05, .1, .25, .5, 1, 2, 5, 10, 30, 60, 300}}, []string{"kind"})
)

// Runner schedules and runs jobs.
type Runner struct {
	pool    *pgxpool.Pool
	log     *slog.Logger
	worker  string
	mu      sync.RWMutex
	kinds   map[string]Kind
	wake    chan struct{}
	slots   chan struct{}
	running sync.WaitGroup
	// lanes are the background lanes (lanes.go); load says when the
	// machine is too busy for their backlog.
	lanes map[string]*laneRun
	load  Load
	// lease is how long a claimed job stays this instance's without a
	// heartbeat (DefaultLease); grace how long running jobs may finish on
	// shutdown before they are stopped and released (DefaultGrace).
	lease, grace time.Duration
	// ensureEvery is how often every recurring kind is seen to have a run
	// waiting.
	ensureEvery time.Duration
	// jobsCtx is what running jobs run under (Run sets it): cancelled a
	// grace after the runner is asked to stop.
	jobsCtx context.Context
	// abandoned: the instance is gone without a word (tests stand for a
	// killed process with it, export_test.go): no heartbeats, no release.
	abandoned atomic.Bool
}

// Leases (decisions.md, "Job leases"): a claimed job is held for a short
// lease that its instance renews every third of it while the job runs.
// A killed instance's jobs are free again within one lease; a long job
// (a six-hour conversion) is never taken over while its instance lives.
// On a graceful stop (a deploy's SIGTERM) running jobs get a grace to
// finish and are then stopped and released, due at once on the next
// instance.
const (
	DefaultLease = time.Minute
	DefaultGrace = 5 * time.Second
)

// New makes a Runner that runs up to concurrency jobs at once.
func New(pool *pgxpool.Pool, log *slog.Logger, concurrency int) *Runner {
	host, _ := os.Hostname()
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	if concurrency < 1 {
		concurrency = 1
	}
	return &Runner{pool: pool, log: log, worker: host + "-" + hex.EncodeToString(b), kinds: map[string]Kind{},
		wake: make(chan struct{}, 1), slots: make(chan struct{}, concurrency), lanes: map[string]*laneRun{},
		lease: DefaultLease, grace: DefaultGrace, ensureEvery: 10 * time.Minute}
}

// Register adds a kind. Register every kind before Run (and its lane
// before it).
func (r *Runner) Register(k Kind) {
	if k.ReplaceWaitingOnly && (k.Lane != "" || k.Every > 0) {
		panic("jobs: ReplaceWaitingOnly requires a one-off timed kind: " + k.Name)
	}
	if k.Lane != "" {
		r.mu.RLock()
		_, ok := r.lanes[k.Lane]
		r.mu.RUnlock()
		if !ok {
			panic("jobs: kind " + k.Name + " names unknown lane " + k.Lane)
		}
	}
	if k.Timeout <= 0 {
		k.Timeout = 5 * time.Minute
	}
	if k.MaxAttempts <= 0 {
		k.MaxAttempts = 5
	}
	r.mu.Lock()
	r.kinds[k.Name] = k
	r.mu.Unlock()
}

// Enqueue schedules a job of kind at runAt. With a key, a job of that kind
// and key already waiting is moved instead of a second one made; one that
// is running runs again at runAt, once its run is over. It wakes
// every instance, so a job due sooner than anything else runs on time.
// A laned kind's job gets PriorityNormal (EnqueueAt sets another).
func (r *Runner) Enqueue(ctx context.Context, kind, key string, payload any, runAt time.Time) (int64, error) {
	return r.EnqueueAt(ctx, kind, key, payload, runAt, PriorityNormal)
}

// EnqueueAt is Enqueue with a priority (only laned kinds use it). A laned
// job enqueued again keeps the higher priority and the earlier time.
func (r *Runner) EnqueueAt(ctx context.Context, kind, key string, payload any, runAt time.Time, priority int) (int64, error) {
	k, err := r.kind(kind)
	if err != nil {
		return 0, err
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}
	if payload == nil {
		raw = []byte("{}")
	}
	var keyp *string
	if key != "" {
		keyp = &key
	}
	if k.Lane == "" {
		priority = 0
	}
	var id int64
	if k.ReplaceWaitingOnly && keyp != nil {
		id, err = r.enqueueWaiting(ctx, store.EnqueueWaitingJobParams{Kind: kind, Key: keyp, Payload: raw,
			RunAt: runAt.UTC(), MaxAttempts: int32(k.MaxAttempts)})
	} else {
		var j store.Job
		j, err = store.New(r.pool).EnqueueJob(ctx, store.EnqueueJobParams{Kind: kind, Key: keyp, Payload: raw, RunAt: runAt.UTC(),
			MaxAttempts: int32(k.MaxAttempts), Lane: k.Lane, Priority: int32(priority)})
		id = j.ID
	}
	if err != nil {
		return 0, err
	}
	r.notify(ctx)
	return id, nil
}

// enqueueWaiting leaves a claimed message with its worker. ON CONFLICT
// locks the running row even when its WHERE clause prevents the update.
// Hand its key to the next job under that lock. The worker finishes or
// retries by id and still has its original payload.
func (r *Runner) enqueueWaiting(ctx context.Context, p store.EnqueueWaitingJobParams) (int64, error) {
	var id int64
	err := db.InTx(ctx, r.pool, func(q *store.Queries) error {
		var err error
		id, err = q.EnqueueWaitingJob(ctx, p)
		if !db.NotFound(err) {
			return err
		}
		if err := q.ClearRunningJobKey(ctx, store.ClearRunningJobKeyParams{Kind: p.Kind, Key: p.Key}); err != nil {
			return err
		}
		id, err = q.EnqueueWaitingJob(ctx, p)
		return err
	})
	return id, err
}

// Batch is one job of an EnqueueMany.
type Batch struct {
	Key     string
	Payload any
}

// EnqueueMany schedules many keyed jobs of one laned kind, due now, in
// one statement: a rescan's backlog of thousands costs one round trip,
// not two each. Each behaves as EnqueueAt, except that the backlog's
// (PriorityBulk and under) never hurry a job waiting to be tried again.
func (r *Runner) EnqueueMany(ctx context.Context, kind string, priority int, items []Batch) error {
	k, err := r.kind(kind)
	if err != nil {
		return err
	}
	if k.Lane == "" {
		return fmt.Errorf("jobs: %s is not a laned kind", kind)
	}
	for len(items) > 0 {
		n := min(len(items), 5000)
		keys := make([]string, n)
		payloads := make([][]byte, n)
		for i, it := range items[:n] {
			if it.Key == "" {
				return errors.New("jobs: EnqueueMany needs keys")
			}
			keys[i] = it.Key
			raw, err := json.Marshal(it.Payload)
			if err != nil {
				return err
			}
			if it.Payload == nil {
				raw = []byte("{}")
			}
			payloads[i] = raw
		}
		if _, err := store.New(r.pool).EnqueueJobs(ctx, store.EnqueueJobsParams{Kind: kind, MaxAttempts: int32(k.MaxAttempts),
			Lane: k.Lane, Priority: int32(priority), Keys: keys, Payloads: payloads}); err != nil {
			return err
		}
		items = items[n:]
	}
	r.notify(ctx)
	return nil
}

func (r *Runner) kind(name string) (Kind, error) {
	r.mu.RLock()
	k, ok := r.kinds[name]
	r.mu.RUnlock()
	if !ok {
		return Kind{}, fmt.Errorf("jobs: unknown kind %q", name)
	}
	return k, nil
}

// notify wakes every instance's runner and lanes.
func (r *Runner) notify(ctx context.Context) {
	if _, err := r.pool.Exec(ctx, "SELECT pg_notify($1, '')", channel); err != nil {
		r.log.WarnContext(ctx, "jobs: wake-up not sent", "err", err)
	}
}

// nextRun is the next aligned time of a recurring kind after t.
func nextRun(t time.Time, every time.Duration) time.Time {
	return t.Truncate(every).Add(every)
}

// Run claims and runs jobs until ctx ends, then waits for the jobs it
// started (each bounded by its timeout).
func (r *Runner) Run(ctx context.Context) error {
	// Every recurring kind has its job waiting (enqueue moves an existing
	// one only when it is not running).
	r.mu.RLock()
	var recurring []Kind
	for _, k := range r.kinds {
		if k.Every > 0 {
			recurring = append(recurring, k)
		}
	}
	r.mu.RUnlock()
	r.registerLaneMetrics()
	for _, k := range recurring {
		if err := r.ensureRecurring(ctx, k); err != nil {
			return err
		}
	}
	ensured := time.Now()
	// Listen before the first claim: a job enqueued between that claim
	// and LISTEN (its NOTIFY heard by no one) would otherwise wait for the
	// next safety-net wake-up, up to a minute. Under load the LISTEN took
	// seconds, and the jobs tests' first job missed its start that way.
	listening := make(chan struct{})
	go r.listen(ctx, listening)
	select {
	case <-listening:
	case <-ctx.Done():
	}
	// Running jobs outlive ctx by the grace, then are stopped (and
	// released, runOne).
	jobsCtx, stopJobs := context.WithCancel(context.WithoutCancel(ctx))
	defer stopJobs()
	go func() {
		<-ctx.Done()
		select {
		case <-time.After(r.grace):
		case <-jobsCtx.Done():
		}
		stopJobs()
	}()
	r.jobsCtx = jobsCtx
	defer r.running.Wait()
	r.mu.RLock()
	for _, l := range r.lanes {
		// A lane can still be finishing a claim when shutdown starts.
		// Count the loop before it can register handlers with this group.
		r.running.Go(func() { r.runLane(ctx, l) })
	}
	r.mu.RUnlock()
	for ctx.Err() == nil {
		// A next run that could not be written, or was removed in
		// Administration, is made again.
		if time.Since(ensured) >= r.ensureEvery {
			ensured = time.Now()
			for _, k := range recurring {
				if err := r.ensureRecurring(ctx, k); err != nil {
					r.log.WarnContext(ctx, "jobs: next run not checked", "kind", k.Name, "err", err)
					break
				}
			}
		}
		if err := r.claimAndRun(ctx); err != nil && ctx.Err() == nil {
			r.log.ErrorContext(ctx, "jobs: claiming failed", "err", err)
		}
		next, err := store.New(r.pool).NextDue(ctx)
		wait := time.Until(next)
		if err != nil {
			wait = 5 * time.Second
		}
		// A safety net: never sleep more than a minute, in case a wake-up
		// was missed (a dropped LISTEN connection).
		wait = max(0, min(wait, time.Minute))
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
		case <-r.wake:
			t.Stop()
		case <-t.C:
		}
	}
	return nil
}

// ensureRecurring makes sure a recurring kind has a job waiting; it keeps
// an existing one's time.
func (r *Runner) ensureRecurring(ctx context.Context, k Kind) error {
	_, err := r.pool.Exec(ctx, `INSERT INTO jobs (kind, key, run_at, max_attempts) VALUES ($1, $2, $3, $4)
		ON CONFLICT (kind, key) WHERE state IN ('pending', 'running') AND key IS NOT NULL DO NOTHING`,
		k.Name, RecurringKey, nextRun(time.Now().UTC(), k.Every), k.MaxAttempts)
	return err
}

// listen wakes the Runner on every NOTIFY, reconnecting after errors.
// It closes ready once the first LISTEN is in place, or has failed (the
// Runner then goes on, its safety-net wake-ups standing in until a retry
// succeeds).
func (r *Runner) listen(ctx context.Context, ready chan<- struct{}) {
	var once sync.Once
	signalReady := func() { once.Do(func() { close(ready) }) }
	defer signalReady()
	for ctx.Err() == nil {
		conn, err := r.pool.Acquire(ctx)
		if err == nil {
			_, err = conn.Exec(ctx, "LISTEN "+channel)
			signalReady()
			for err == nil {
				_, err = conn.Conn().WaitForNotification(ctx)
				if err == nil {
					select {
					case r.wake <- struct{}{}:
					default:
					}
					r.wakeLanes()
				}
			}
			// The connection may hold LISTEN state: close it, not return it.
			_ = conn.Hijack().Close(context.Background())
		}
		signalReady()
		if ctx.Err() != nil {
			return
		}
		r.log.WarnContext(ctx, "jobs: listening lost; retrying", "err", err)
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
		}
	}
}

// claimAndRun claims what is due, as many as there are free slots, and
// starts each.
func (r *Runner) claimAndRun(ctx context.Context) error {
	free := cap(r.slots) - len(r.slots)
	if free == 0 || r.abandoned.Load() {
		return nil
	}
	jobs, err := store.New(r.pool).ClaimJobs(ctx, store.ClaimJobsParams{Worker: r.worker, LeaseSeconds: r.leaseSeconds(), Lim: int32(free)})
	if err != nil {
		return err
	}
	for _, j := range jobs {
		r.slots <- struct{}{}
		r.running.Add(1)
		go func(j store.Job) {
			defer func() { <-r.slots; r.running.Done(); r.signal() }()
			r.runOne(j)
		}(j)
	}
	return nil
}

// leaseSeconds is the lease claims take, whole seconds (at least one).
func (r *Runner) leaseSeconds() int32 { return int32(max(r.lease, time.Second) / time.Second) }

// heartbeat renews a running job's lease every third of it until stop.
func (r *Runner) heartbeat(id int64, stop <-chan struct{}) {
	t := time.NewTicker(max(r.lease/3, 100*time.Millisecond))
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			if r.abandoned.Load() {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), r.lease/3)
			n, err := store.New(r.pool).ExtendJob(ctx, store.ExtendJobParams{ID: id, LockedBy: r.worker, LeaseSeconds: r.leaseSeconds()})
			cancel()
			if err != nil {
				r.log.Warn("jobs: lease not renewed", "job", id, "err", err)
			} else if n == 0 {
				return // no longer ours (finished, or taken over after a stall)
			}
		}
	}
}

func (r *Runner) signal() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// MailAttempts is how often a kind that hands a mail to the mail server
// tries while that server cannot be reached or says "later": for about a
// day (backoff: ten tries in the first hour and a half, then hourly). An
// address refused for good is tried once (mail.Refused).
const MailAttempts = 33

// lostRuns is how many runs of a job may end with their server (a crash or
// a power cut, never a restart, which gives the attempt back) before the job
// fails: one that itself ends the process would be taken up without end.
const lostRuns = 5

// backoff is the wait before attempt n+1: 5 s doubling, at most an hour,
// with a little jitter so many failures do not retry in step.
//
// The doubling is only worked out while it is under the hour (attempt
// 10 waits 2560 s; from 11 on it is the hour). Doubled without that
// limit, attempt 33 was past what a Duration holds: a negative wait, a
// panic in Int64N, and the whole jobs process down and restarting for
// as long as such a job was due (the deploy rehearsal of 2026-12-08:
// virus checks retried for hours with the scanner away).
func backoff(attempt int32) time.Duration {
	d := time.Hour
	if attempt <= 10 {
		d = 5 * time.Second << (max(attempt, 1) - 1)
	}
	return d + time.Duration(mrand.Int64N(int64(d/5)+1))
}

// runOne runs a claimed job under the runner's jobs context, its lease
// kept alive meanwhile, and records how it ended. Database writes use a
// context that the shutdown does not cancel, so the ending is recorded.
func (r *Runner) runOne(j store.Job) {
	base := r.jobsCtx
	if base == nil {
		base = context.Background()
	}
	base, span := telemetry.Begin(base, "job "+j.Kind, trace.SpanKindConsumer)
	defer span.End()
	ctx := context.WithoutCancel(base)
	stop := make(chan struct{})
	defer close(stop)
	go r.heartbeat(j.ID, stop)
	q := store.New(r.pool)
	r.mu.RLock()
	k, ok := r.kinds[j.Kind]
	r.mu.RUnlock()
	if !ok {
		n, err := q.FailJob(ctx, store.FailJobParams{ID: j.ID, LockedBy: r.worker, RunAt: j.RunAt, LastError: "no handler for this kind"})
		r.ended(ctx, j, n, err)
		return
	}
	lateness.WithLabelValues(j.Kind).Observe(max(0, time.Since(j.RunAt).Seconds()))
	runCtx, cancel := context.WithTimeout(base, k.Timeout)
	began := time.Now()
	var err error
	if j.Attempts > max(j.MaxAttempts, lostRuns) {
		err = Permanent(errors.New("every run ended with the server"))
	} else {
		err = safeRun(runCtx, k.Handler, j.Payload)
	}
	took := time.Since(began)
	cancel()
	ms := took.Milliseconds()
	if r.abandoned.Load() {
		return // a dead instance records nothing
	}
	if err != nil && base.Err() != nil {
		// Stopped by the shutdown, not failed: due again at once on the
		// next instance, the attempt not counted.
		n, rerr := q.ReleaseJob(ctx, store.ReleaseJobParams{ID: j.ID, LockedBy: r.worker, RunAt: j.RunAt})
		r.ended(ctx, j, n, rerr)
		r.log.InfoContext(ctx, "jobs: released on shutdown", "kind", j.Kind, "job", j.ID)
		r.notify(ctx) // another instance takes it now, not at its next wake-up
		return
	}
	// again: the job was asked for once more while it ran, and waits.
	again := false
	var y yield
	if err != nil && !errors.As(err, &y) {
		telemetry.Fail(span)
	}
	switch {
	case errors.As(err, &y) && j.Lane != "":
		if yerr := q.YieldJob(ctx, store.YieldJobParams{ID: j.ID, LockedBy: r.worker, Priority: int32(y.priority)}); yerr != nil {
			r.log.ErrorContext(ctx, "jobs: could not give the place back", "job", j.ID, "err", yerr)
		}
		ran.WithLabelValues(j.Kind, "yielded").Inc()
		jobSeconds.WithLabelValues(j.Kind, "yielded").Observe(took.Seconds())
		r.log.LogAttrs(ctx, slog.LevelInfo, "job yielded", slog.String("kind", j.Kind), slog.String("lane", j.Lane),
			slog.Int64("job", j.ID), slog.Int64("ms", ms), slog.String("result", "yielded"))
		r.notify(ctx) // the next in the lane starts now, on any instance
		return
	case err == nil:
		finish := q.FinishJob
		if k.Forget {
			finish = func(ctx context.Context, p store.FinishJobParams) (int64, error) {
				return q.DropFinishedJob(ctx, store.DropFinishedJobParams(p))
			}
		}
		n, ferr := finish(ctx, store.FinishJobParams{ID: j.ID, LockedBy: r.worker, RunAt: j.RunAt})
		again = r.ended(ctx, j, n, ferr)
		ran.WithLabelValues(j.Kind, "done").Inc()
		jobSeconds.WithLabelValues(j.Kind, "done").Observe(took.Seconds())
		// One line per job (kind, lane, time, result), as per request: what
		// a job worked on is in its payload, never in the line.
		r.log.LogAttrs(ctx, slog.LevelInfo, "job done", slog.String("kind", j.Kind), slog.String("lane", j.Lane),
			slog.Int64("job", j.ID), slog.Int64("ms", ms), slog.String("result", "done"))
	case !worthTrying(j, err):
		jobSeconds.WithLabelValues(j.Kind, "failed").Observe(took.Seconds())
		r.log.ErrorContext(ctx, "job failed", "kind", j.Kind, "lane", j.Lane, "job", j.ID, "attempts", j.Attempts, "ms", ms, "result", "failed", "err", err)
		n, ferr := q.FailJob(ctx, store.FailJobParams{ID: j.ID, LockedBy: r.worker, RunAt: j.RunAt, LastError: truncate(err.Error())})
		again = r.ended(ctx, j, n, ferr)
		ran.WithLabelValues(j.Kind, "failed").Inc()
		if k.OnFail != nil {
			k.OnFail(ctx, j.Payload, err)
		}
	default:
		jobSeconds.WithLabelValues(j.Kind, "retry").Observe(took.Seconds())
		r.log.WarnContext(ctx, "job will be retried", "kind", j.Kind, "lane", j.Lane, "job", j.ID, "attempt", j.Attempts, "ms", ms, "result", "retry", "err", err)
		n, ferr := q.RetryJob(ctx, store.RetryJobParams{ID: j.ID, LockedBy: r.worker, RunAt: j.RunAt, Next: time.Now().Add(backoff(j.Attempts)),
			LastError: truncate(err.Error())})
		r.ended(ctx, j, n, ferr)
		ran.WithLabelValues(j.Kind, "retry").Inc()
		return
	}
	if k.Every > 0 && j.Key != nil && *j.Key == RecurringKey && !again {
		// The next run, aligned to the period, after this one.
		if _, eerr := r.Enqueue(ctx, k.Name, RecurringKey, nil, nextRun(time.Now().UTC(), k.Every)); eerr != nil {
			r.log.ErrorContext(ctx, "jobs: next run not scheduled", "kind", k.Name, "err", eerr)
		}
	}
}

// ended follows the statement that wrote how a run ended (n rows, or its
// error). None written: the job was enqueued again under its key while it
// ran (or is no longer this instance's), so it goes back to waiting for
// the time it was then given. It answers whether it did.
func (r *Runner) ended(ctx context.Context, j store.Job, n int64, err error) bool {
	if err == nil && n == 0 {
		n, err = store.New(r.pool).ReopenJob(ctx, store.ReopenJobParams{ID: j.ID, LockedBy: r.worker})
		if err == nil && n > 0 {
			r.notify(ctx)
			return true
		}
	}
	if err != nil {
		r.log.ErrorContext(ctx, "jobs: the end of a run was not recorded", "job", j.ID, "err", err)
	}
	return false
}

// safeRun turns a handler's panic into an error, so one bad job cannot
// take the process down.
func safeRun(ctx context.Context, h Handler, payload json.RawMessage) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v", p)
		}
	}()
	return h(ctx, payload)
}

// truncate is an error's text as the jobs table takes it: cut, and
// without what Postgres refuses in a text (a server's answer in another
// encoding, a letter cut in two), which would leave the run's end
// unrecorded and the job running again every minute.
func truncate(s string) string {
	if len(s) > 2000 {
		s = s[:2000]
	}
	return strings.ReplaceAll(strings.ToValidUTF8(s, ""), "\x00", "")
}

// ---------------------------------------------------------------- admin --

// Job is one job as admins see it.
type Job struct {
	ID          int64      `json:"id"`
	Kind        string     `json:"kind"`
	Key         string     `json:"key"`
	Lane        string     `json:"lane,omitempty"`
	State       string     `json:"state"`
	RunAt       time.Time  `json:"runAt"`
	Attempts    int32      `json:"attempts"`
	MaxAttempts int32      `json:"maxAttempts"`
	LastError   string     `json:"lastError"`
	FinishedAt  *time.Time `json:"finishedAt,omitempty"`
}

// Listed is a page of jobs, how many the list has in all, and how many are
// in each state.
type Listed struct {
	Jobs   []Job
	Total  int64
	Counts map[string]int64
}

// List shows a page of jobs, waiting first by time, then finished newest
// first: of one state, and with words in the kind, the key or the error,
// when given.
func (r *Runner) List(ctx context.Context, state, words string, offset, limit int32) (Listed, error) {
	q := store.New(r.pool)
	words = strings.TrimSpace(words)
	rows, err := q.ListJobs(ctx, store.ListJobsParams{State: state, Words: words, Off: offset, Lim: limit})
	if err != nil {
		return Listed{}, err
	}
	total, err := q.CountJobs(ctx, store.CountJobsParams{State: state, Words: words})
	if err != nil {
		return Listed{}, err
	}
	out := make([]Job, len(rows))
	for i, j := range rows {
		out[i] = Job{ID: j.ID, Kind: j.Kind, Lane: j.Lane, State: j.State, RunAt: j.RunAt, Attempts: j.Attempts, MaxAttempts: j.MaxAttempts,
			LastError: j.LastError, FinishedAt: j.FinishedAt}
		if j.Key != nil {
			out[i].Key = *j.Key
		}
	}
	counts := map[string]int64{"pending": 0, "running": 0, "done": 0, "failed": 0}
	cs, err := q.JobCounts(ctx)
	if err != nil {
		return Listed{}, err
	}
	for _, c := range cs {
		counts[c.State] = c.N
	}
	return Listed{Jobs: out, Total: total, Counts: counts}, nil
}

// Retry runs a failed job again now.
func (r *Runner) Retry(ctx context.Context, id int64) (bool, error) {
	q := store.New(r.pool)
	n, err := q.RequeueJob(ctx, id)
	if db.IsUniqueViolation(err) {
		// Its next run waits under the same key (or is running now).
		n, err = 1, q.RunWaitingTwinNow(ctx, id)
	}
	if err == nil && n > 0 {
		r.notify(ctx)
	}
	return n > 0, err
}

// Delete removes a job that is not running.
func (r *Runner) Delete(ctx context.Context, id int64) (bool, error) {
	n, err := store.New(r.pool).DeleteJob(ctx, id)
	return n > 0, err
}

// Waiting is one waiting job with its payload, for features that list
// their own timed work (a mailbox's snoozes and scheduled sends).
type Waiting struct {
	Kind    string          `json:"kind"`
	Key     string          `json:"key"`
	RunAt   time.Time       `json:"runAt"`
	Payload json.RawMessage `json:"payload"`
}

// WaitingByPrefix lists the waiting jobs of the given kinds whose keys
// start with prefix, soonest first.
func (r *Runner) WaitingByPrefix(ctx context.Context, prefix string, kinds ...string) ([]Waiting, error) {
	rows, err := store.New(r.pool).WaitingJobsByKeyPrefix(ctx, store.WaitingJobsByKeyPrefixParams{Prefix: prefix, Kinds: kinds})
	if err != nil {
		return nil, err
	}
	out := make([]Waiting, len(rows))
	for i, j := range rows {
		out[i] = Waiting{Kind: j.Kind, RunAt: j.RunAt, Payload: j.Payload}
		if j.Key != nil {
			out[i].Key = *j.Key
		}
	}
	return out, nil
}

// Cancel removes the waiting job of kind and key; false when there was
// none (it ran already, or never existed).
func (r *Runner) Cancel(ctx context.Context, kind, key string) (bool, error) {
	n, err := store.New(r.pool).DeleteWaitingJobByKey(ctx, store.DeleteWaitingJobByKeyParams{Kind: kind, Key: &key})
	return n > 0, err
}

// TakeWaiting removes the waiting job of kind and key and answers its
// payload; ok false when none waits (it ran or is running already, or
// never existed).
func (r *Runner) TakeWaiting(ctx context.Context, kind, key string) (payload json.RawMessage, ok bool, err error) {
	p, err := store.New(r.pool).TakeWaitingJob(ctx, store.TakeWaitingJobParams{Kind: kind, Key: &key})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return p, true, nil
}

// Queued says whether a job of kind and key waits or runs: what a
// screen asks to show that work it asked for is under way (Fill & Sign's
// Recognise text). One look-up in the (kind, key) index of jobs not
// finished.
func (r *Runner) Queued(ctx context.Context, kind, key string) (bool, error) {
	var ok bool
	err := r.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM jobs WHERE kind = $1 AND key = $2 AND state IN ('pending', 'running'))`, kind, key).Scan(&ok)
	return ok, err
}

// RunNow makes the waiting job of kind and key due at once and wakes the
// runners; false when there is none.
func (r *Runner) RunNow(ctx context.Context, kind, key string) (bool, error) {
	n, err := store.New(r.pool).RunWaitingJobNow(ctx, store.RunWaitingJobNowParams{Kind: kind, Key: &key})
	if err == nil && n > 0 {
		r.notify(ctx)
	}
	return n > 0, err
}

// PurgeKind is the built-in recurring clean-up of finished jobs (kept a
// week for the admin screen).
func (r *Runner) PurgeKind() Kind {
	return Kind{Name: "jobs.purge", Every: 6 * time.Hour, Handler: func(ctx context.Context, _ json.RawMessage) error {
		before := time.Now().Add(-7 * 24 * time.Hour)
		_, err := store.New(r.pool).PurgeFinishedJobs(ctx, &before)
		return err
	}}
}
