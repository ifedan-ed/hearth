package appointments

// The slot maths: which start times a booking page offers, from its
// rules, the owner's busy time and the bookings already made. Pure
// functions over absolute times (no database), so they are tested on
// their own, across summer-time changes and zones (avail_test.go).
//
// Hours are wall-clock times in the page's zone. A start time is made
// from the wall clock of its day (the hours' start plus a whole number
// of steps), never by adding durations to an instant, so 09:00 stays
// 09:00 on the day the clocks change. A wall time that does not exist
// that day (the hour skipped in spring) is left out; one that happens
// twice (the hour repeated in autumn) is offered once, at its first
// occurrence. A meeting's length is real time: 60 minutes are 60 minutes
// even across a change.

import (
	"sort"
	"time"
)

// Interval is a stretch of absolute time, [Start, End).
type Interval struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

// Window is the question asked of Slots.
type Window struct {
	// Now is the clock: minimum notice and the horizon count from it.
	Now time.Time
	// Length is the meeting's length.
	Length time.Duration
	// From and To bound the start times wanted, [From, To); zero for the
	// whole horizon.
	From, To time.Time
	// Busy is when the owner cannot meet: their calendars' busy time and
	// the bookings already made, in any order.
	Busy []Interval
	// PerDay counts this page's bookings by the date in the page's zone
	// ("2006-01-02"), for MaxPerDay.
	PerDay map[string]int
}

// wallTime is minute m of the day of date in loc, and false when that
// wall time does not exist there (skipped by a change of the clocks).
func wallTime(date time.Time, m int, loc *time.Location) (time.Time, bool) {
	y, mo, d := date.Date()
	t := time.Date(y, mo, d, 0, m, 0, 0, loc)
	hour, minute, _ := t.Clock()
	if m != 24*60 && (hour*60+minute != m || t.Day() != d) {
		return t, false
	}
	// time.Date can choose either occurrence of a repeated wall time.
	// If it selected the later one, step back by the actual offset
	// change. Only times near a transition need the previous offset.
	if change, _ := t.ZoneBounds(); !change.IsZero() && t.Sub(change) < 24*time.Hour {
		_, before := change.Add(-time.Second).Zone()
		_, after := t.Zone()
		if overlap := time.Duration(before-after) * time.Second; overlap > 0 && t.Sub(change) < overlap {
			t = t.Add(-overlap)
		}
	}
	return t, true
}

// Horizon is the last instant a booking may start before: the end of the
// Horizon-th day in the page's zone, today being the first.
func (r *Rules) horizonEnd(now time.Time, loc *time.Location) time.Time {
	y, m, d := now.In(loc).Date()
	return time.Date(y, m, d+r.Horizon, 0, 0, 0, 0, loc)
}

// Slots are the start times free for a meeting of w.Length, in order.
func (r *Rules) Slots(w Window) []time.Time {
	loc := zoneOf(r.Zone)
	earliest := w.Now.Add(time.Duration(r.MinNotice) * time.Minute)
	if w.From.After(earliest) {
		earliest = w.From
	}
	end := r.horizonEnd(w.Now, loc)
	if !w.To.IsZero() && w.To.Before(end) {
		end = w.To
	}
	if !earliest.Before(end) || w.Length <= 0 {
		return nil
	}
	busy := mergeIntervals(w.Busy)
	before := time.Duration(r.BufferBefore) * time.Minute
	after := time.Duration(r.BufferAfter) * time.Minute
	var out []time.Time
	// Day by day in the page's zone, from the day of the earliest start
	// (noon names the day: it exists on every day, whatever the clocks do).
	y, m, d := earliest.In(loc).Date()
	for day := time.Date(y, m, d, 12, 0, 0, 0, loc); ; day = time.Date(day.Year(), day.Month(), day.Day()+1, 12, 0, 0, 0, loc) {
		if midnight, _ := wallTime(day, 0, loc); !midnight.Before(end) {
			break
		}
		if r.MaxPerDay > 0 && w.PerDay[day.Format(time.DateOnly)] >= r.MaxPerDay {
			continue
		}
		for _, sp := range r.hoursOn(day) {
			from, _ := minutes(sp.From)
			to, _ := minutes(sp.To)
			stop, _ := wallTime(day, to, loc)
			for mm := from; mm < to; mm += r.Step {
				start, ok := wallTime(day, mm, loc)
				if !ok {
					continue // skipped by the clocks this day
				}
				finish := start.Add(w.Length)
				if finish.After(stop) {
					break
				}
				if start.Before(earliest) || !start.Before(end) {
					continue
				}
				if n := len(out); n > 0 && !start.After(out[n-1]) {
					continue // the repeated hour: offered once
				}
				if overlaps(busy, start.Add(-before), finish.Add(after)) {
					continue
				}
				out = append(out, start)
			}
		}
	}
	return out
}

// Free says whether start is one of the slots: on the step within the
// hours, after the notice, inside the horizon, clear of busy time with
// its buffers, and on a day under its limit.
func (r *Rules) Free(w Window, start time.Time) bool {
	w.From, w.To = start, start.Add(time.Second)
	for _, s := range r.Slots(w) {
		if s.Equal(start) {
			return true
		}
	}
	return false
}

// mergeIntervals sorts and joins overlapping or touching intervals.
func mergeIntervals(in []Interval) []Interval {
	out := make([]Interval, 0, len(in))
	for _, iv := range in {
		if iv.End.After(iv.Start) {
			out = append(out, iv)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start.Before(out[j].Start) })
	n := 0
	for _, iv := range out {
		if n > 0 && !iv.Start.After(out[n-1].End) {
			if iv.End.After(out[n-1].End) {
				out[n-1].End = iv.End
			}
			continue
		}
		out[n] = iv
		n++
	}
	return out[:n]
}

// overlaps says whether [s, e) meets any of the merged, sorted intervals.
func overlaps(busy []Interval, s, e time.Time) bool {
	// The first interval ending after s; it overlaps if it starts before e.
	i := sort.Search(len(busy), func(i int) bool { return busy[i].End.After(s) })
	return i < len(busy) && busy[i].Start.Before(e)
}

// zoneOf loads a zone checked by Rules.Check (UTC if it went missing from
// the zone database since).
func zoneOf(name string) *time.Location {
	if l, err := time.LoadLocation(name); err == nil {
		return l
	}
	return time.UTC
}

// localDate is the date of t in the page's zone, as PerDay keys it.
func localDate(t time.Time, zone string) string { return t.In(zoneOf(zone)).Format(time.DateOnly) }
