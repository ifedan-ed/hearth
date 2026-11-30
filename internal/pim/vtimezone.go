package pim

// VTIMEZONE blocks for the zones the web app writes. RFC 5545 3.6.5 wants
// one for every TZID a calendar uses, and Apple's and Thunderbird's clients
// read times through it rather than through the name. The block is built
// from Go's zone database: the yearly rule (month, nth weekday, local time)
// of the zone's current summer-time changes, or one fixed offset for a
// zone without them.

import (
	"bytes"
	"fmt"
	"strconv"
	"time"

	"github.com/emersion/go-ical"
)

// transition is one change of offset in a year.
type transition struct {
	at         time.Time // the instant
	from, to   int       // offsets, seconds east of UTC
	toName     string    // abbreviation after
	dst        bool      // summer time after
	localStart time.Time // wall time when it happens, in the offset before
}

// transitions lists a zone's offset changes in a year, found by stepping
// a day at a time and narrowing each change down to the second.
func transitions(loc *time.Location, year int) []transition {
	var out []transition
	t := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(year+1, 1, 1, 0, 0, 0, 0, time.UTC)
	_, off := t.In(loc).Zone()
	for t.Before(end) {
		next := t.Add(24 * time.Hour)
		if _, o := next.In(loc).Zone(); o != off {
			lo, hi := t, next
			for hi.Sub(lo) > time.Second {
				mid := lo.Add(hi.Sub(lo) / 2)
				if _, mo := mid.In(loc).Zone(); mo == off {
					lo = mid
				} else {
					hi = mid
				}
			}
			name, to := hi.In(loc).Zone()
			out = append(out, transition{at: hi, from: off, to: to, toName: name, dst: hi.In(loc).IsDST(),
				localStart: hi.In(time.FixedZone("", off))})
			off = to
		}
		t = next
	}
	return out
}

// offsetText writes seconds east of UTC as "+0100".
func offsetText(s int) string {
	sign := '+'
	if s < 0 {
		sign, s = '-', -s
	}
	if s%60 != 0 {
		return fmt.Sprintf("%c%02d%02d%02d", sign, s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%c%02d%02d", sign, s/3600, s/60%60)
}

var weekdays = [...]string{"SU", "MO", "TU", "WE", "TH", "FR", "SA"}

// VTimezone builds the VTIMEZONE block of an IANA zone, with the rules in
// force in the given year.
func VTimezone(loc *time.Location, year int) *ical.Component {
	tz := ical.NewComponent(ical.CompTimezone)
	id := ical.NewProp(ical.PropTimezoneID)
	id.Value = loc.String()
	tz.Props.Set(id)
	lic := ical.NewProp("X-LIC-LOCATION")
	lic.Value = loc.String()
	tz.Props.Set(lic)
	tr := transitions(loc, year)
	add := func(kind string, start time.Time, from, to int, name, rule string) {
		c := ical.NewComponent(kind)
		set := func(n, v string) {
			p := ical.NewProp(n)
			p.Value = v
			c.Props.Set(p)
		}
		set(ical.PropDateTimeStart, start.Format(fmtDateTime))
		set(ical.PropTimezoneOffsetFrom, offsetText(from))
		set(ical.PropTimezoneOffsetTo, offsetText(to))
		if name != "" {
			set(ical.PropTimezoneName, name)
		}
		if rule != "" {
			set(ical.PropRecurrenceRule, rule)
		}
		tz.Children = append(tz.Children, c)
	}
	if len(tr) == 0 {
		name, off := time.Date(year, 6, 1, 0, 0, 0, 0, time.UTC).In(loc).Zone()
		add(ical.CompTimezoneStandard, time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC), off, off, name, "")
		return tz
	}
	for _, t := range tr {
		ls := t.localStart
		// The nth weekday of the month, or the last when it is in the
		// month's final week (as "last Sunday of March").
		n := (ls.Day()-1)/7 + 1
		if ls.AddDate(0, 0, 7).Month() != ls.Month() {
			n = -1
		}
		rule := fmt.Sprintf("FREQ=YEARLY;BYMONTH=%d;BYDAY=%d%s", int(ls.Month()), n, weekdays[ls.Weekday()])
		kind := ical.CompTimezoneStandard
		if t.dst {
			kind = ical.CompTimezoneDaylight
		}
		// The first onset of the rule: the same weekday rule in 1970, so
		// every earlier event a client reads gets it too.
		first := nthWeekday(1970, ls.Month(), ls.Weekday(), n).Add(time.Duration(ls.Hour())*time.Hour + time.Duration(ls.Minute())*time.Minute + time.Duration(ls.Second())*time.Second)
		add(kind, first, t.from, t.to, t.toName, rule)
	}
	return tz
}

// nthWeekday is the date of the nth (or last, n = -1) weekday of a month.
func nthWeekday(year int, m time.Month, wd time.Weekday, n int) time.Time {
	if n < 0 {
		last := time.Date(year, m+1, 0, 0, 0, 0, 0, time.UTC)
		return last.AddDate(0, 0, -((int(last.Weekday()) - int(wd) + 7) % 7))
	}
	first := time.Date(year, m, 1, 0, 0, 0, 0, time.UTC)
	return first.AddDate(0, 0, (int(wd)-int(first.Weekday())+7)%7+7*(n-1))
}

// ensureVTimezone adds the block for a zone unless the calendar has one.
func ensureVTimezone(cal *ical.Calendar, loc *time.Location, year int) {
	for _, c := range cal.Children {
		if c.Name == ical.CompTimezone {
			if p := c.Props.Get(ical.PropTimezoneID); p != nil && p.Value == loc.String() {
				return
			}
		}
	}
	// Zones go first, as most writers put them.
	cal.Children = append([]*ical.Component{VTimezone(loc, year)}, cal.Children...)
}

// completeTimezones adds the missing VTIMEZONE of each IANA zone an
// object's times name (TZID=Europe/London) but whose block it lacks:
// Android's calendar provider knows only the zone's name, so its sync
// adapters send none, and Apple's clients read times through the block.
// A block the client sent stays as it is; a TZID that is no IANA name
// (no block can be built for it) is left to the client. The data comes
// back unchanged when nothing is missing, and the parse is skipped for
// a text that names no zone at all. A text that does not parse or encode
// is handed back as it came, for check to refuse with its reason.
func completeTimezones(data []byte) []byte {
	if !bytes.Contains(data, []byte("TZID=")) {
		return data
	}
	cal, err := ParseICS(data)
	if err != nil {
		return data
	}
	have := map[string]bool{}
	for _, c := range cal.Children {
		if c.Name == ical.CompTimezone {
			if p := c.Props.Get(ical.PropTimezoneID); p != nil {
				have[p.Value] = true
			}
		}
	}
	// Each zone named, with the year of its first use (the block's
	// rules are the ones in force then).
	need := map[string]int{}
	var order []string
	var walk func(c *ical.Component)
	walk = func(c *ical.Component) {
		if c.Name == ical.CompTimezone {
			return
		}
		for _, props := range c.Props {
			for _, p := range props {
				tz := p.Params.Get(ical.ParamTimezoneID)
				if tz == "" || have[tz] {
					continue
				}
				if _, seen := need[tz]; !seen {
					order = append(order, tz)
					need[tz] = yearOf(p.Value)
				}
			}
		}
		for _, ch := range c.Children {
			walk(ch)
		}
	}
	walk(cal.Component)
	added := false
	for _, tz := range order {
		// Only a true IANA name: the block's TZID is the zone's own
		// name, which must be the text the times carry.
		if l := LoadZone(tz); l != nil && l.String() == tz && tz != "UTC" {
			ensureVTimezone(cal, l, need[tz])
			added = true
		}
	}
	if !added {
		return data
	}
	out, err := EncodeICS(cal)
	if err != nil {
		return data
	}
	return out
}

// yearOf is the year a DATE or DATE-TIME value starts with; the current
// year for anything else (a list of periods, say).
func yearOf(v string) int {
	if len(v) >= 4 {
		if y, err := strconv.Atoi(v[:4]); err == nil && y > 0 {
			return y
		}
	}
	return time.Now().Year()
}
