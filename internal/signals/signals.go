// Package signals is Hearth's small record of what each person works
// with (docs/plans/one-index.md, step d): a count for every document
// they opened, edited or shared and for every person they mail, meet or
// share with, fading with time. Search uses it for one thing, to rank a
// person's own results: "the budget file" finds the one edited last week
// with a colleague, not an old namesake.
//
// How it is kept:
//
//   - One number a thing (the table signals: person, kind, ref, weight,
//     at). Never a log: when something happens the stored weight is first
//     faded to now, then the event's points are added. A weight halves
//     every HalfLife, so what was used months ago counts for almost
//     nothing and is pruned.
//   - Recording costs the caller nothing: Note and People only add to a
//     map in memory under a mutex. A flusher writes what gathered every
//     few seconds, in one statement, and once more when the server stops.
//     A crash loses a few seconds of counts, which is of no consequence.
//     Several instances each flush their own; the statement adds, so they
//     never overwrite each other.
//   - Private: a row is read only for its own person (Lookup, the
//     ranking's query in internal/index, and Lately for their own recent
//     files), and they go with the account. A person clears theirs (Clear); the admins'
//     switch (On) stops recording and reading altogether.
//
// The package knows no module: callers say what happened in the index's
// own terms (a kind and a ref, as internal/index names documents).
package signals

import (
	"context"
	"encoding/json"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db/store"
	"hearth/internal/jobs"
)

// HalfLife is how long it takes a count to halve. Thirty days: last
// week's work clearly outweighs last quarter's, and one busy day does
// not rule the ranking for a year.
const HalfLife = 30 * 24 * time.Hour

// Points an event adds. Editing and sharing say more than a look.
const (
	Open   = 1
	Edit   = 2
	Share  = 2
	Person = 1
)

// KindPerson is the kind of a row about a person (ref: an address or a
// user name, lower case).
const KindPerson = "person"

// KindFile is the kind files and Notes pages are counted under (a Notes
// page is a file; the index's ref of both is the file's id).
const KindFile = "file"

// floor: a faded weight under this is pruned (an "open" five half-lives
// ago).
const floor = 0.05

// flushEvery is how often what gathered in memory is written.
const flushEvery = 5 * time.Second

// maxPending bounds the memory a flood of events can take before the
// next flush: beyond it new keys are dropped (counts of keys already
// there still add up).
const maxPending = 50000

// kindPrune is the weekly job that removes faded rows.
const kindPrune = "signals.prune"

// Key names one thing.
type Key struct {
	Kind, Ref string
}

// entry is one person's count for one thing, waiting to be written.
type entry struct {
	user int64
	Key
}

// Service records and reads signals. A nil *Service does nothing, so a
// caller needs no check.
type Service struct {
	pool *pgxpool.Pool
	q    *store.Queries
	log  *slog.Logger
	// on says whether the admins' switch is on, asked at each flush and
	// each read (never on a recording call's path).
	on func(context.Context) bool
	// now is the clock (tests set it).
	now func() time.Time

	mu      sync.Mutex
	pending map[entry]float32
}

// New is the service. on is the admins' "Personal ranking" switch
// (internal/index holds the setting).
func New(pool *pgxpool.Pool, log *slog.Logger, on func(context.Context) bool) *Service {
	return &Service{pool: pool, q: store.New(pool), log: log, on: on, now: time.Now, pending: map[entry]float32{}}
}

// RegisterJobs adds the weekly prune.
func (s *Service) RegisterJobs(r *jobs.Runner) {
	r.Register(jobs.Kind{Name: kindPrune, Every: 7 * 24 * time.Hour, Handler: func(ctx context.Context, _ json.RawMessage) error {
		_, err := s.Prune(ctx)
		return err
	}})
}

// Note counts something the person did to a thing (points: Open, Edit or
// Share). Memory only; never blocks, never fails.
func (s *Service) Note(userID int64, kind, ref string, points float64) {
	s.add(userID, Key{kind, ref}, points)
}

// People counts a dealing of the person with each of these people (an
// address or a user name each; case and surrounding space do not
// matter), points each.
func (s *Service) People(userID int64, who []string, points float64) {
	for _, w := range who {
		if w = strings.ToLower(strings.TrimSpace(w)); w != "" {
			s.add(userID, Key{KindPerson, w}, points)
		}
	}
}

// Faded is what points earned at a past moment are worth now: a source
// that learns of old events late (a mailbox read for the first time)
// counts them as if they had been recorded then.
func Faded(points float64, at, now time.Time) float64 {
	if !at.Before(now) {
		return points
	}
	return points * math.Pow(2, -float64(now.Sub(at))/float64(HalfLife))
}

func (s *Service) add(userID int64, k Key, points float64) {
	if s == nil || userID == 0 || k.Ref == "" || points <= 0 {
		return
	}
	e := entry{userID, k}
	s.mu.Lock()
	if _, have := s.pending[e]; have || len(s.pending) < maxPending {
		s.pending[e] += float32(points)
	}
	s.mu.Unlock()
}

// Run flushes every few seconds until ctx ends, then once more.
func (s *Service) Run(ctx context.Context) {
	if s == nil {
		return
	}
	t := time.NewTicker(flushEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			// The server is stopping: what is in memory is written with
			// a context of its own.
			last, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			s.Flush(last)
			cancel()
			return
		case <-t.C:
			s.Flush(ctx)
		}
	}
}

// Flush writes what gathered in memory, in one statement. Switched off,
// it is dropped instead. A failed write is logged and its counts lost.
func (s *Service) Flush(ctx context.Context) {
	if s == nil {
		return
	}
	s.mu.Lock()
	batch := s.pending
	s.pending = map[entry]float32{}
	s.mu.Unlock()
	if len(batch) == 0 || !s.on(ctx) {
		return
	}
	p := store.AddSignalsParams{Now: s.now(), HalfLife: HalfLife.Seconds()}
	for e, w := range batch {
		p.Users, p.Kinds, p.Refs, p.Points = append(p.Users, e.user), append(p.Kinds, e.Kind), append(p.Refs, e.Ref), append(p.Points, w)
	}
	if err := s.q.AddSignals(ctx, p); err != nil {
		s.log.WarnContext(ctx, "signals: counts not written", "count", len(batch), "err", err)
	}
}

// Found is a person's faded weights: of things, and of people.
type Found struct {
	Things map[Key]float64
	People map[string]float64
}

// Lookup reads one person's own faded weights for these things and
// people, in one statement. Switched off, it finds nothing.
func (s *Service) Lookup(ctx context.Context, userID int64, things []Key, people []string) (Found, error) {
	out := Found{Things: map[Key]float64{}, People: map[string]float64{}}
	if s == nil || !s.on(ctx) {
		return out, nil
	}
	p := store.SignalsOfParams{UserID: userID, Now: s.now(), HalfLife: HalfLife.Seconds(), Kinds: []string{}, Refs: []string{}, People: []string{}}
	for _, k := range things {
		p.Kinds, p.Refs = append(p.Kinds, k.Kind), append(p.Refs, k.Ref)
	}
	for _, w := range people {
		p.People = append(p.People, strings.ToLower(strings.TrimSpace(w)))
	}
	rows, err := s.q.SignalsOf(ctx, p)
	if err != nil {
		return out, err
	}
	for _, r := range rows {
		if r.Kind == KindPerson {
			out.People[r.Ref] = r.Faded
		} else {
			out.Things[Key{r.Kind, r.Ref}] = r.Faded
		}
	}
	return out, nil
}

// usedLately is how many of the things used last Lately tells.
const usedLately = 200

// Lately is what the person used last of one kind, by ref, with when: for
// their own lists of recent files. Nothing when the switch is off.
func (s *Service) Lately(ctx context.Context, userID int64, kind string) (map[string]time.Time, error) {
	if s == nil || !s.on(ctx) {
		return nil, nil
	}
	rows, err := s.q.UsedLately(ctx, store.UsedLatelyParams{UserID: userID, Kind: kind, Limit: usedLately})
	out := make(map[string]time.Time, len(rows)+1)
	for _, r := range rows {
		out[r.Ref] = r.At
	}
	// What waits for the next flush was used within the last seconds.
	s.mu.Lock()
	for e := range s.pending {
		if e.user == userID && e.Kind == kind {
			out[e.Ref] = s.now()
		}
	}
	s.mu.Unlock()
	return out, err
}

// Clear deletes everything recorded about one person, what still waits
// in memory included.
func (s *Service) Clear(ctx context.Context, userID int64) error {
	if s == nil {
		return nil
	}
	s.forget(func(e entry) bool { return e.user == userID })
	return s.q.ClearSignals(ctx, userID)
}

// ClearAll deletes everyone's (the admins switched personal ranking
// off).
func (s *Service) ClearAll(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.forget(func(entry) bool { return true })
	return s.q.ClearAllSignals(ctx)
}

// forget drops waiting counts.
func (s *Service) forget(which func(entry) bool) {
	s.mu.Lock()
	for e := range s.pending {
		if which(e) {
			delete(s.pending, e)
		}
	}
	s.mu.Unlock()
}

// Prune deletes rows faded under the floor and says how many.
func (s *Service) Prune(ctx context.Context) (int64, error) {
	return s.q.PruneSignals(ctx, store.PruneSignalsParams{Now: s.now(), HalfLife: HalfLife.Seconds(), Floor: floor})
}
