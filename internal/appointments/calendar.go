package appointments

// The month a booking page shows: which days have free times, one day's
// times, and the way to the months beside it. Only the month shown is
// read from the owner's calendars, never the whole horizon, so the first
// answer stays quick however far ahead the page books.

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db/store"
)

// calendarView is the calendar and the chosen day's times, as the
// template draws them.
type calendarView struct {
	Month                string
	PrevMonth, NextMonth string
	Weekdays             []weekdayView
	Weeks                [][]cell
	// None: the month has no free time.
	None bool
	// Day names the chosen day; Times are its free starts.
	Day   string
	Times []slotView
	// Base and Query are what the script builds a chosen time's
	// addresses from: Base?d=...&t=...&Query and Base/<t>?Query.
	Base, Query string
}

type weekdayView struct{ Short, Long string }

// cell is one square of the calendar; N 0 is a square of another month.
type cell struct {
	N int
	// Date is the day as in the address (2026-12-03).
	Date string
	// URL and Label are a day's with free times; Times its times for the
	// script, "unix=09:00|unix=09:30".
	URL, Label, Times string
	Today, On         bool
}

// slotView is one start time. URL chooses it, Next goes on to the
// details.
type slotView struct {
	Unix             int64
	Label, URL, Next string
	On               bool
}

// picked is what the address says is chosen. A start alone names its day,
// a day its month; nothing at all is the first month with a free time.
type picked struct {
	month, day, start time.Time
}

// pickedOf reads the address: m=2026-12, d=2026-12-03, t=<unix>. What
// cannot be read counts as not said.
func pickedOf(q url.Values, v visitor) picked {
	var p picked
	if n, err := strconv.ParseInt(q.Get("t"), 10, 64); err == nil && n > 0 && n < 1<<40 {
		p.start = time.Unix(n, 0).In(v.loc)
	}
	if d, err := time.ParseInLocation(time.DateOnly, q.Get("d"), v.loc); err == nil {
		p.day = d
	}
	if m, err := time.ParseInLocation("2006-01", q.Get("m"), v.loc); err == nil {
		p.month = m
	}
	return p
}

// monthsLooked bounds how many months with nothing free are skipped to find
// the first to show.
const monthsLooked = 3

// calendar fills in d's calendar: the month p asks for with its free
// days, and the chosen day's times. keep are the parameters every address
// on it carries.
func (s *Service) calendar(ctx context.Context, d *view, o offer, v visitor, minutes int, p picked, mv *store.ApptBooking, keep url.Values) error {
	if p.day.IsZero() && !p.start.IsZero() {
		p.day = v.midnight(p.start.Date())
	}
	if !p.day.IsZero() {
		p.month = p.day
	}
	now := s.now().In(v.loc)
	monthOf := func(t time.Time) time.Time { return v.midnight(t.Year(), t.Month(), 1) }
	this := monthOf(now)
	last := monthOf(o.rules.horizonEnd(now, zoneOf(o.rules.Zone)).Add(-time.Second).In(v.loc))
	month, search := this, p.month.IsZero()
	if !search {
		if month = monthOf(p.month); month.Before(this) {
			month = this
		} else if month.After(last) {
			month = last
		}
	}
	after := func(m time.Time) time.Time { return v.midnight(m.Year(), m.Month()+1, 1) }
	free, err := s.slots(ctx, o, minutes, month, after(month), mv)
	for i, m := 0, month; err == nil && search && len(free) == 0 && i < monthsLooked && m.Before(last); i++ {
		m = after(m)
		if free, err = s.slots(ctx, o, minutes, m, after(m), mv); len(free) > 0 {
			month = m
		}
	}
	if err != nil {
		return err
	}
	byDay := map[int][]time.Time{}
	for _, t := range free {
		n := t.In(v.loc).Day()
		byDay[n] = append(byDay[n], t.In(v.loc))
	}
	d.Base = "/p/book/" + o.page.Slug
	d.Query = strings.TrimPrefix(v.with("", keep), "?")
	at := func(more url.Values) string {
		for k, x := range keep {
			more[k] = x
		}
		return v.with(d.Base, more)
	}
	d.Month, d.None = month.Format("January 2006"), len(free) == 0
	if month.After(this) {
		d.PrevMonth = at(url.Values{"m": {v.midnight(month.Year(), month.Month()-1, 1).Format("2006-01")}})
	}
	if month.Before(last) {
		d.NextMonth = at(url.Values{"m": {after(month).Format("2006-01")}})
	}
	for i := range 7 {
		day := time.Weekday((int(v.weekStart) + i) % 7).String()
		d.Weekdays = append(d.Weekdays, weekdayView{Short: day[:3], Long: day})
	}
	chosen := 0
	if !p.day.IsZero() && monthOf(p.day).Equal(month) {
		chosen = p.day.Day()
	}
	lead := (int(month.Weekday()) - int(v.weekStart) + 7) % 7
	week := make([]cell, lead, 7)
	for n, days := 1, after(month).AddDate(0, 0, -1).Day(); n <= days; n++ {
		// Noon is on its own day whatever the clocks do.
		noon := time.Date(month.Year(), month.Month(), n, 12, 0, 0, 0, v.loc)
		c := cell{N: n, Date: noon.Format(time.DateOnly), On: n == chosen, Today: noon.Format(time.DateOnly) == now.Format(time.DateOnly)}
		if times := byDay[n]; len(times) > 0 {
			c.Label = noon.Format("Monday 2 January")
			if c.Today {
				c.Label += ", today"
			}
			if len(times) == 1 {
				c.Label += ", 1 free time"
			} else {
				c.Label += fmt.Sprintf(", %d free times", len(times))
			}
			// On a phone the times are under the calendar: a page loaded
			// afresh (no script, a sent link) opens at them.
			c.URL = at(url.Values{"d": {c.Date}}) + "#day"
			all := make([]string, len(times))
			for i, t := range times {
				all[i] = strconv.FormatInt(t.Unix(), 10) + "=" + v.slot(t)
			}
			c.Times = strings.Join(all, "|")
		}
		if week = append(week, c); len(week) == 7 {
			d.Weeks, week = append(d.Weeks, week), nil
		}
	}
	if len(week) > 0 {
		d.Weeks = append(d.Weeks, append(week, make([]cell, 7-len(week))...))
	}
	if chosen == 0 {
		return nil
	}
	d.Wide, d.Day = true, p.day.Format("Monday 2 January")
	date := p.day.Format(time.DateOnly)
	for _, t := range byDay[chosen] {
		unix := strconv.FormatInt(t.Unix(), 10)
		d.Times = append(d.Times, slotView{Unix: t.Unix(), Label: v.slot(t), On: t.Equal(p.start),
			URL: at(url.Values{"d": {date}, "t": {unix}}) + "#chosen", Next: d.Base + "/" + unix + "?" + d.Query})
	}
	return nil
}
