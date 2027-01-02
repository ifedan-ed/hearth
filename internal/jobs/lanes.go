package jobs

// Lanes: background work that must never load the server.
//
// A timed job (a snoozed mail) runs the moment it is due; that path is
// untouched by anything here. Background work (reading a hundred thousand
// photos, making their thumbnails; later the Copilot's indexer) is
// different: there is a lot of it, nobody is waiting for most of it, and
// a shared server must keep room for the people using it. So such work
// runs in a lane:
//
//   - A width, across every instance: at most Width jobs of the lane run
//     at once, however many hearth processes there are. The claim takes a
//     Postgres advisory lock on the lane and counts what is running, in
//     one transaction, so the width is exact (not per process). A lane,
//     not a worker count, because the limit that matters is "at most two
//     decoders on this machine", which a per-process count cannot keep.
//   - Priorities: someone waiting on a picture (PriorityInteractive)
//     before a change a person just made (PriorityNormal, a new upload)
//     before the backlog (PriorityBulk, a rescan or an import), then the
//     earliest.
//   - The backlog only, and never what a person is waiting for, is held
//     back further: it pauses while the machine is busy (Load: memory at
//     80 % or the processors at 90 %, Maintainer's limits for this server, the
//     same that loadwait applies) and runs at most Rate jobs a minute,
//     a rate that may be higher at night (DayNight).
//
// Each lane has its own loop and its own wake-ups, so a lane that is
// paused or full never delays a timed job, and timed jobs never take a
// lane's places.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"hearth/internal/db/store"
)

// Priorities inside a lane, highest first.
const (
	// PriorityRework is work done again to do it better (pages read
	// again by a better reader): after the backlog, held back as it is.
	PriorityRework = -10
	// PriorityBulk is the backlog: rescans, imports, previews made ahead.
	// Paused under load and capped by the lane's rate.
	PriorityBulk = 0
	// PriorityNormal is a change a person just made (an upload): it runs
	// as soon as the lane has room, under load too.
	PriorityNormal = 50
	// PriorityInteractive is something a person is looking at now.
	PriorityInteractive = 100
)

// Lane is a named queue of background work with a fixed width.
type Lane struct {
	// Name, as kinds name it (Kind.Lane): lower case, digits and dashes.
	Name string
	// Width is how many of its jobs may run at once across all instances.
	Width int
	// Rate is how many bulk jobs may start in the minute that contains
	// now; 0 holds the backlog back for now. nil: no cap.
	Rate func(now time.Time) int
}

// Load says whether the machine is too busy for background work, and why
// (for Admin, Jobs: "memory 86 %").
type Load interface {
	Busy() (bool, string)
}

// DayNight is a rate that is higher in a night window: the backlog runs
// whenever the server has room, faster at night (Maintainer, 2026-11-24:
// "heavy work at night or whenever the server has room; prefer nights").
type DayNight struct {
	Day, Night int
	Window     Hours
}

// At is the rate at t.
func (d DayNight) At(t time.Time) int {
	if d.Window.Contains(t) {
		return d.Night
	}
	return d.Day
}

// Hours is a daily window in a time zone, such as 01:00-07:00; it may
// cross midnight (22:00-06:00). The zero value contains no time.
type Hours struct {
	From, To time.Duration // since midnight
	Zone     *time.Location
}

// ParseHours reads "HH:MM-HH:MM" ("" and "off" are no window).
func ParseHours(s string, zone *time.Location) (Hours, error) {
	if s == "" || s == "off" {
		return Hours{}, nil
	}
	from, to, ok := strings.Cut(s, "-")
	if !ok {
		return Hours{}, fmt.Errorf("jobs: hours %q: want HH:MM-HH:MM", s)
	}
	f, err1 := clock(from)
	t, err2 := clock(to)
	if err := errors.Join(err1, err2); err != nil {
		return Hours{}, fmt.Errorf("jobs: hours %q: %w", s, err)
	}
	if f == t {
		return Hours{}, fmt.Errorf("jobs: hours %q: empty window", s)
	}
	if zone == nil {
		zone = time.UTC
	}
	return Hours{From: f, To: t, Zone: zone}, nil
}

func clock(s string) (time.Duration, error) {
	h, m, ok := strings.Cut(strings.TrimSpace(s), ":")
	hh, err1 := strconv.Atoi(h)
	mm, err2 := strconv.Atoi(m)
	if !ok || err1 != nil || err2 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 || len(m) != 2 {
		return 0, fmt.Errorf("%q is not a time of day", s)
	}
	return time.Duration(hh)*time.Hour + time.Duration(mm)*time.Minute, nil
}

// Contains reports whether t falls in the window.
func (h Hours) Contains(t time.Time) bool {
	if h.Zone == nil || h.From == h.To {
		return false
	}
	lt := t.In(h.Zone)
	since := time.Duration(lt.Hour())*time.Hour + time.Duration(lt.Minute())*time.Minute + time.Duration(lt.Second())*time.Second
	if h.From < h.To {
		return since >= h.From && since < h.To
	}
	return since >= h.From || since < h.To
}

// laneRun is one lane's loop state in this process.
type laneRun struct {
	Lane
	wake  chan struct{}
	slots chan struct{}

	mu   sync.Mutex
	held string // why the backlog is held back now ("" when it is not)
	// shown is the reason last written to job_lane_held, shownAt when.
	shown   string
	shownAt time.Time
}

// heldRenew is how often a lane still held writes its reason again, so
// Admin, Jobs (which keeps a reason two minutes) knows a process holds it.
const heldRenew = 30 * time.Second

// AddLane adds a lane. Add every lane before Run; kinds name it in
// Kind.Lane.
func (r *Runner) AddLane(l Lane) {
	if l.Width < 1 {
		l.Width = 1
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lanes[l.Name] = &laneRun{Lane: l, wake: make(chan struct{}, 1), slots: make(chan struct{}, l.Width)}
}

// SetLoad sets what decides "the machine is busy" (internal/app gives the
// real one, tests their own). Without one the backlog never pauses.
func (r *Runner) SetLoad(l Load) { r.load = l }

// Busy says whether the machine is too busy for the backlog now, and
// why, as the lanes judge it (false without a Load). A long job of the
// backlog (a book read page by page) asks between its steps and waits
// while it holds, as the lane would before starting it.
func (r *Runner) Busy() (bool, string) {
	if r.load == nil {
		return false, ""
	}
	return r.load.Busy()
}

// LaneWaiting is how many of a lane's jobs are due and waiting now (not
// counting those running): a long job asks it before it gives its place
// back (Yield), which is pointless with nobody behind it.
func (r *Runner) LaneWaiting(ctx context.Context, lane string) (int64, error) {
	due, err := store.New(r.pool).LaneDue(ctx, store.LaneDueParams{Lane: lane, MinPriority: PriorityNormal})
	return due.Total, err
}

// LoadReadings are the machine's memory and processor use, percent, as
// the lanes last read them (ok false when the load is not read here).
func (r *Runner) LoadReadings() (memory, cpu float64, ok bool) {
	if l, is := r.load.(interface{ Readings() (float64, float64) }); is {
		m, c := l.Readings()
		return m, c, true
	}
	return 0, 0, false
}

// wakeLanes nudges every lane loop (a NOTIFY arrived).
func (r *Runner) wakeLanes() {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, l := range r.lanes {
		select {
		case l.wake <- struct{}{}:
		default:
		}
	}
}

// laneHeldRecheck is how often a held-back backlog looks again at the
// machine's load (the plan's 30 s).
const laneHeldRecheck = 30 * time.Second

// Include bulk and rework in both the claim and its next wake-up.
const allLanePriorities = -1 << 30

type lanePause uint8

const (
	laneReady lanePause = iota
	laneHeld            // load or rate holds the backlog
	laneFull            // another instance owns the remaining places
)

// runLane claims and runs one lane's jobs until ctx ends.
func (r *Runner) runLane(ctx context.Context, l *laneRun) {
	for ctx.Err() == nil {
		n, pause, err := r.claimLane(ctx, l)
		if err != nil && ctx.Err() == nil {
			r.log.ErrorContext(ctx, "jobs: lane claim failed", "lane", l.Name, "err", err)
		}
		if len(l.slots) == cap(l.slots) {
			// Only a local completion can free a local slot. It always
			// wakes this loop, even if it beats us to the select.
			select {
			case <-ctx.Done():
				return
			case <-l.wake:
				continue
			}
		}
		if n > 0 {
			continue // there may be more, and room for it
		}
		wait := time.Minute
		if err != nil {
			wait = 5 * time.Second
		} else if pause == laneFull {
			// A job due now tells us nothing about the next free place.
			// Its owner wakes on completion. Recheck in case the owner
			// stopped or its lease expired without a notification.
			wait = 500 * time.Millisecond
		} else {
			due := store.LaneNextDueParams{Lane: l.Name, MinPriority: allLanePriorities}
			if pause == laneHeld {
				// Only urgent work can preempt the load or rate recheck.
				due.MinPriority = PriorityNormal
				wait = min(laneHeldRecheck, time.Until(time.Now().Truncate(time.Minute).Add(time.Minute)))
			}
			if next, err := store.New(r.pool).LaneNextDue(ctx, due); err == nil {
				wait = min(wait, time.Until(next))
			} else {
				wait = min(wait, 5*time.Second)
			}
		}
		wait = max(wait, 10*time.Millisecond)
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
		case <-l.wake:
			t.Stop()
		case <-t.C:
		}
	}
}

// claimLane claims what the lane may start now and starts it. It reports
// how many it started and what prevented it from starting more.
func (r *Runner) claimLane(ctx context.Context, l *laneRun) (int, lanePause, error) {
	free := cap(l.slots) - len(l.slots)
	if free == 0 || r.abandoned.Load() {
		return 0, laneReady, nil
	}
	// The machine's load is read outside the transaction: it can take a
	// moment, and the lock must be held briefly.
	why := ""
	if r.load != nil {
		if busy, reason := r.load.Busy(); busy {
			why = HeldBusy + reason
		}
	}
	var claimed []store.Job
	pause := laneReady
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return 0, laneReady, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	err = func() error {
		q := store.New(tx)
		if err := q.LockLane(ctx, l.Name); err != nil {
			return err
		}
		running, err := q.LaneRunning(ctx, l.Name)
		if err != nil {
			return err
		}
		room := min(free, l.Width-int(running))
		if room <= 0 {
			pause = laneFull
			return nil
		}
		lease := r.leaseSeconds()
		// First what people are waiting for, which only the width holds.
		urgent, err := q.ClaimLaneJobs(ctx, store.ClaimLaneJobsParams{Worker: r.worker, LeaseSeconds: lease, Lane: l.Name,
			MinPriority: PriorityNormal, Lim: int32(room)})
		if err != nil {
			return err
		}
		claimed = urgent
		room -= len(urgent)
		if room <= 0 {
			return nil
		}
		backlog, err := q.LaneBacklogDue(ctx, store.LaneBacklogDueParams{Lane: l.Name, Below: PriorityNormal})
		if err != nil {
			return err
		}
		if !backlog {
			return nil // no backlog due
		}
		// Then the backlog, if the machine has room and the rate allows.
		if why == "" && l.Rate != nil {
			used, err := q.LaneRateUsed(ctx, l.Name)
			if err != nil {
				return err
			}
			allowed := l.Rate(time.Now()) - int(used)
			if allowed <= 0 {
				why = "rate: " + strconv.Itoa(l.Rate(time.Now())) + " a minute"
			} else {
				room = min(room, allowed)
			}
		}
		if why != "" {
			pause = laneHeld
			return nil
		}
		bulk, err := q.ClaimLaneJobs(ctx, store.ClaimLaneJobsParams{Worker: r.worker, LeaseSeconds: lease, Lane: l.Name,
			MinPriority: allLanePriorities, Lim: int32(room)})
		if err != nil {
			return err
		}
		claimed = append(claimed, bulk...)
		if l.Rate != nil && len(bulk) > 0 {
			return q.AddLaneRateUsed(ctx, store.AddLaneRateUsedParams{Lane: l.Name, Used: int32(len(bulk))})
		}
		return nil
	}()
	if err != nil {
		return 0, laneReady, err
	}
	if err := ctx.Err(); err != nil {
		return 0, laneReady, err
	}
	// Once COMMIT is sent, cancelling the wait for its reply can leave
	// a running claim without a handler. Let shutdown finish this short
	// handoff. A lost connection is still covered by lease recovery.
	commitCtx := ctx
	if len(claimed) > 0 {
		var cancel context.CancelFunc
		commitCtx, cancel = context.WithTimeout(context.WithoutCancel(ctx), min(5*time.Second, r.lease/2))
		defer cancel()
	}
	if err := tx.Commit(commitCtx); err != nil {
		return 0, laneReady, err
	}
	if pause != laneHeld {
		why = ""
	}
	r.showHeld(ctx, l, why)
	for _, j := range claimed {
		l.slots <- struct{}{}
		r.running.Add(1)
		go func(j store.Job) {
			defer func() {
				<-l.slots
				r.running.Done()
				select {
				case l.wake <- struct{}{}:
				default:
				}
			}()
			r.runOne(j)
			if ctx.Err() != nil && !r.abandoned.Load() {
				// Our loop has stopped taking work. Wake the replacement
				// even when this job finished successfully in the grace.
				wakeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
				r.notify(wakeCtx)
				cancel()
			}
		}(j)
	}
	return len(claimed), pause, nil
}

// HeldBusy begins a lane's Held when the machine's load holds its
// backlog back (the rest is Load's reason, "memory 86 %").
const HeldBusy = "server busy: "

// showHeld records why the lane's backlog is held back now, in this
// process and in job_lane_held, which Admin, Jobs reads: the process that
// answers Admin may run no lane at all (HEARTH_ROLE=web). The row is
// written when the reason changes and every heldRenew while it stands,
// never on every claim.
func (r *Runner) showHeld(ctx context.Context, l *laneRun, why string) {
	l.mu.Lock()
	l.held = why
	write := why != l.shown || (why != "" && time.Since(l.shownAt) >= heldRenew)
	l.mu.Unlock()
	if !write {
		return
	}
	if err := store.New(r.pool).SetLaneHeld(ctx, store.SetLaneHeldParams{Lane: l.Name, Held: why}); err != nil {
		if ctx.Err() == nil {
			r.log.WarnContext(ctx, "jobs: lane state not recorded", "lane", l.Name, "err", err)
		}
		return
	}
	l.mu.Lock()
	l.shown, l.shownAt = why, time.Now()
	l.mu.Unlock()
}

// LaneState is one lane as Admin, Jobs shows it.
type LaneState struct {
	Name    string `json:"name"`
	Width   int    `json:"width"`
	Running int64  `json:"running"`
	Waiting int64  `json:"waiting"`
	Failed  int64  `json:"failed"`
	// Rate is how many backlog jobs may start this minute (-1: no cap).
	Rate int `json:"rate"`
	// Held says why the backlog is held back now, as the process running
	// the lane last saw it ("server busy: memory 86 %", "rate: 60 a
	// minute"); empty when it runs.
	Held string `json:"held"`
}

// Lanes lists the lanes with their counts.
func (r *Runner) Lanes(ctx context.Context) ([]LaneState, error) {
	q := store.New(r.pool)
	rows, err := q.LaneCounts(ctx)
	if err != nil {
		return nil, err
	}
	heldRows, err := q.LanesHeld(ctx)
	if err != nil {
		return nil, err
	}
	held := make(map[string]string, len(heldRows))
	for _, h := range heldRows {
		held[h.Lane] = h.Held
	}
	r.mu.RLock()
	out := make([]LaneState, 0, len(r.lanes))
	byName := map[string]int{}
	for _, l := range r.lanes {
		st := LaneState{Name: l.Name, Width: l.Width, Rate: -1}
		if l.Rate != nil {
			st.Rate = l.Rate(time.Now())
		}
		st.Held = held[l.Name]
		byName[l.Name] = len(out)
		out = append(out, st)
	}
	r.mu.RUnlock()
	for _, row := range rows {
		i, ok := byName[row.Lane]
		if !ok {
			continue
		}
		switch row.State {
		case "pending":
			out[i].Waiting = row.N
		case "running":
			out[i].Running = row.N
		case "failed":
			out[i].Failed = row.N
		}
	}
	slices.SortFunc(out, func(a, b LaneState) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}
