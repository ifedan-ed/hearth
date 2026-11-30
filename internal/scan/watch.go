package scan

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// scannerUp is 1 while clamd answers and 0 during an outage, for alerting
// and graphs.
var scannerUp = promauto.NewGauge(prometheus.GaugeOpts{
	Name: "hearth_virus_scanner_up",
	Help: "1 while clamd answers, 0 while it has not answered for longer than uploads wait for it (CLAMAV_RETRY_SECONDS).",
})

// Watch keeps track of whether clamd answers, from every scan's outcome
// and from its own PING while nothing is being scanned.
//
// A pause shorter than Grace is not an outage: clamd stops answering for
// about 25 s on every signature reload and for about 30 s when its
// container restarts, and uploads wait that long (internal/files). Only
// silence beyond Grace, when uploads start being refused, is declared: one
// ERROR line, one OnOutage call, the gauge at 0; and one line and one
// OnRecover call when clamd answers again. Nothing is said per upload.
type Watch struct {
	s     *Scanner
	grace time.Duration
	every time.Duration
	log   *slog.Logger
	// OnOutage and OnRecover tell admins (set by internal/app before Run).
	// They run on the watch's own goroutine, never inside an upload.
	OnOutage  func(ctx context.Context, since time.Time)
	OnRecover func(ctx context.Context, lasted time.Duration)
	// OnSignatures hears of a newer signature database (its number) than
	// the one seen before: the rescans start (set by internal/app).
	OnSignatures func(ctx context.Context, db int)

	mu sync.Mutex
	// failingSince is when clamd first did not answer; zero while it does.
	failingSince time.Time
	// declared is set once the silence has outlasted grace; outageSince
	// keeps when that silence began, for the recovery line.
	declared    bool
	outageSince time.Time
	// changed wakes Run when a scan reports a change.
	changed chan struct{}
	now     func() time.Time
	// db is the signature database's number as last read (0: not yet),
	// dbAt when; read again every dbEvery, so a reload is seen within it.
	db   int
	dbAt time.Time
}

// dbEvery is how often Run reads the signature database's number.
const dbEvery = time.Minute

// NewWatch watches s. grace is how long uploads wait for clamd
// (CLAMAV_RETRY_SECONDS); every is how often Run looks when nothing else
// tells it.
func NewWatch(s *Scanner, grace, every time.Duration, log *slog.Logger) *Watch {
	scannerUp.Set(1)
	return &Watch{s: s, grace: grace, every: every, log: log, changed: make(chan struct{}, 1), now: time.Now}
}

// Observe records a scan's outcome: nil means clamd answered (a verdict,
// clean or not), an error that it did not.
func (w *Watch) Observe(err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	switch {
	case err == nil && !w.failingSince.IsZero():
		w.failingSince = time.Time{}
	case err != nil && w.failingSince.IsZero():
		w.failingSince = w.now()
	default:
		return
	}
	select {
	case w.changed <- struct{}{}:
	default:
	}
}

// Down says clamd has been silent for longer than uploads wait: an upload
// then is refused at once instead of waiting again.
func (w *Watch) Down() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.declared
}

// Run looks at clamd until ctx ends: it PINGs every `every` (clamd answers
// a PING at once even with every scan thread busy; measured), and declares
// or ends an outage as described on Watch.
func (w *Watch) Run(ctx context.Context) {
	t := time.NewTicker(w.every)
	defer t.Stop()
	for {
		pctx, cancel := context.WithTimeout(ctx, w.every)
		err := w.s.Ping(pctx)
		cancel()
		if ctx.Err() != nil {
			return
		}
		w.Observe(err)
		w.settle(ctx)
		if err == nil {
			w.readDB(ctx, false)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-w.changed:
		}
	}
}

// settle turns the current silence (or its end) into a declared outage
// (or a recovery), once each.
func (w *Watch) settle(ctx context.Context) {
	w.mu.Lock()
	now := w.now()
	switch {
	case !w.declared && !w.failingSince.IsZero() && now.Sub(w.failingSince) >= w.grace:
		w.declared, w.outageSince = true, w.failingSince
		since := w.outageSince
		w.mu.Unlock()
		scannerUp.Set(0)
		w.log.ErrorContext(ctx, "virus scanner not answering: uploads are refused until it is back", "since", since)
		if w.OnOutage != nil {
			w.OnOutage(ctx, since)
		}
	case w.declared && w.failingSince.IsZero():
		w.declared = false
		lasted := now.Sub(w.outageSince).Round(time.Second)
		w.mu.Unlock()
		scannerUp.Set(1)
		w.log.InfoContext(ctx, "virus scanner answering again: uploads are accepted", "silent_for", lasted.String())
		if w.OnRecover != nil {
			w.OnRecover(ctx, lasted)
		}
	default:
		w.mu.Unlock()
	}
}

// readDB reads the signature database's number when it is older than
// dbEvery (or always, with force), and tells OnSignatures of a newer one.
func (w *Watch) readDB(ctx context.Context, force bool) (int, error) {
	w.mu.Lock()
	cur, fresh := w.db, w.now().Sub(w.dbAt) < dbEvery
	w.mu.Unlock()
	if fresh && !force && cur > 0 {
		return cur, nil
	}
	vctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	n, err := w.s.DBVersion(vctx)
	if err != nil {
		if cur > 0 {
			// Keep the last one known: verdicts can still be judged.
			return cur, nil
		}
		return 0, err
	}
	w.mu.Lock()
	before := w.db
	w.db, w.dbAt = n, w.now()
	w.mu.Unlock()
	if before > 0 && n > before && w.OnSignatures != nil {
		w.log.InfoContext(ctx, "virus scanner: newer signatures", "database", n, "before", before)
		w.OnSignatures(ctx, n)
	}
	return n, nil
}

// DBVersion is the signature database's number, as read within the last
// minute (asked of clamd when not known yet).
func (w *Watch) DBVersion(ctx context.Context) (int, error) { return w.readDB(ctx, false) }

// State is the scanner as Administration shows it.
type State struct {
	// Answering: clamd answered just now.
	Answering bool `json:"answering"`
	// Down: silent for longer than uploads wait, so uploads are refused.
	Down bool `json:"down"`
	// SilentSince is when clamd last stopped answering, while it is silent.
	SilentSince *time.Time `json:"silentSince,omitempty"`
	// Version is clamd's version and its signatures' number and date.
	Version string `json:"version,omitempty"`
}

// State asks clamd for its version (a few seconds at most) and reports it
// with what the watch knows.
func (w *Watch) State(ctx context.Context) State {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	v, err := w.s.Version(ctx)
	w.mu.Lock()
	defer w.mu.Unlock()
	st := State{Answering: err == nil, Down: w.declared, Version: v}
	if !w.failingSince.IsZero() {
		t := w.failingSince
		st.SilentSince = &t
	}
	return st
}
