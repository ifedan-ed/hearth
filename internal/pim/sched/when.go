package sched

import (
	"strings"
	"time"

	"github.com/emersion/go-ical"

	"hearth/internal/pim"
)

// whenText says when an event is, in words: "Tuesday 1 December 2026,
// 09:00 to 10:00 (Europe/Berlin)", "Tuesday 1 December 2026 (all day)".
// zone is the reader's; nil reads it in the event's own zone.
func whenText(cal *ical.Calendar, zone *time.Location) string {
	occ, ok := pim.FirstOccurrenceOf(cal, time.UTC)
	if !ok || occ.Start.IsZero() {
		return "No date given"
	}
	return occurrenceText(occ, zone) + repeats(cal)
}

// occurrenceText is one occurrence in words.
func occurrenceText(occ pim.Occurrence, zone *time.Location) string {
	if occ.AllDay {
		days := int(occ.End.Sub(occ.Start).Hours()+12) / 24
		if days > 1 {
			return occ.Start.Format("Monday 2 January 2006") + " to " + occ.End.AddDate(0, 0, -1).Format("Monday 2 January 2006") + " (all day)"
		}
		return occ.Start.Format("Monday 2 January 2006") + " (all day)"
	}
	loc := zone
	if loc == nil {
		loc = occ.Start.Location()
	}
	s, e := occ.Start.In(loc), occ.End.In(loc)
	out := s.Format("Monday 2 January 2006, 15:04")
	switch {
	case e.Equal(s):
	case e.YearDay() == s.YearDay() && e.Year() == s.Year():
		out += " to " + e.Format("15:04")
	default:
		out += " to " + e.Format("Monday 2 January 2006, 15:04")
	}
	name := loc.String()
	if name == "Local" {
		name = "UTC"
	}
	return out + " (" + name + ")"
}

// repeats notes a recurring event.
func repeats(cal *ical.Calendar) string {
	for _, c := range items(cal) {
		if ridKey(c) == "" && c.Props.Get(ical.PropRecurrenceRule) != nil {
			return ", repeating"
		}
	}
	return ""
}

// changedDates names the dates of a series that now moves or drops against
// was: "Monday 15 February 2027: now Monday 15 February 2027, 15:00 to
// 16:00 (Europe/Berlin)", "Wednesday 17 February 2027: cancelled". Empty
// when the series itself changed, for a single event and for more dates
// than one reads (five).
func changedDates(was, now *ical.Calendar) string {
	if was == nil || now == nil {
		return ""
	}
	before, after := map[string]*ical.Component{}, map[string]*ical.Component{}
	for _, c := range items(was) {
		before[ridKey(c)] = c
	}
	for _, c := range items(now) {
		after[ridKey(c)] = c
	}
	series := after[""]
	if series == nil || before[""] == nil || series.Props.Get(ical.PropRecurrenceRule) == nil || said(before[""]) != said(series) {
		return ""
	}
	var out []string
	zone := time.UTC
	if occ, ok := pim.FirstOccurrenceOf(now, time.UTC); ok && !occ.AllDay {
		zone = occ.Start.Location()
	}
	day := func(p ical.Prop) string {
		t, err := p.DateTime(zone)
		if err != nil {
			return p.Value
		}
		if len(p.Value) > len("20060102") {
			t = t.In(zone)
		}
		return t.Format("Monday 2 January 2006")
	}
	gone := map[string]bool{}
	for _, p := range before[""].Props[ical.PropExceptionDates] {
		for _, v := range strings.Split(p.Value, ",") {
			gone[v] = true
		}
	}
	for _, p := range series.Props[ical.PropExceptionDates] {
		for _, v := range strings.Split(p.Value, ",") {
			if !gone[v] {
				p.Value = v
				out = append(out, day(p)+": cancelled")
			}
		}
	}
	for _, c := range items(now) {
		rid := c.Props.Get(ical.PropRecurrenceID)
		if rid == nil || before[rid.Value] != nil && said(before[rid.Value]) == said(c) {
			continue
		}
		one := ical.NewCalendar()
		one.Props = now.Props
		for _, z := range now.Children {
			if z.Name == ical.CompTimezone || z == c {
				one.Children = append(one.Children, z)
			}
		}
		occ, ok := pim.FirstOccurrenceOf(one, time.UTC)
		switch {
		case strings.EqualFold(text(c, ical.PropStatus), "CANCELLED"):
			out = append(out, day(*rid)+": cancelled")
		case ok:
			out = append(out, day(*rid)+": now "+occurrenceText(occ, nil))
		}
	}
	if len(out) > 5 {
		return ""
	}
	return strings.Join(out, "; ")
}

// said is what of an event its guests are told.
func said(c *ical.Component) string {
	var b strings.Builder
	for _, n := range []string{ical.PropDateTimeStart, ical.PropDateTimeEnd, ical.PropDuration, ical.PropRecurrenceRule, ical.PropRecurrenceDates,
		ical.PropStatus, ical.PropSummary, ical.PropLocation, ical.PropDescription} {
		for _, p := range c.Props[n] {
			b.WriteString(p.Params.Get(ical.PropTimezoneID) + p.Value)
		}
		b.WriteByte('\n')
	}
	return b.String()
}
