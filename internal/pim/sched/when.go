package sched

import (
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
