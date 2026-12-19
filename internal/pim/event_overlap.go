package pim

import (
	"time"

	"hearth/internal/fault"
)

// ResolveNewEventTime rejects skipped times on a new one-off and aligns
// repeated times with the first occurrence shown in the Calendar editor.
// Resolve before checking a provider's meeting window and write ambiguous
// events in UTC so readers agree on their duration.
// Imports, updates, floating times and series keep their own zone rules.
func (e *Event) ResolveNewEventTime() error {
	if e.AllDay || e.TimeZone == "" || e.UID != "" || e.URI != "" || e.ETag != "" ||
		e.RRule != "" || e.RecurrenceID != "" || e.Exceptions != 0 {
		return nil
	}
	if e.TimeZone == "UTC" && (e.EndTimeZone == "" || e.EndTimeZone == "UTC") {
		return nil
	}
	start, err := parseMoment(e.Start, false, e.TimeZone, time.UTC)
	if err != nil {
		return nil // leave invalid input to the usual event validation
	}
	endZone := e.EndTimeZone
	if endZone == e.TimeZone {
		endZone = ""
	}
	// Reuse the loaded location when both endpoints have the same zone.
	end, err := parseMoment(e.End, false, endZone, start.t.Location())
	if err != nil {
		return nil
	}
	from, repeatedStart, err := calendarWallTime(start.t, e.Start, "start")
	if err != nil {
		return err
	}
	to, repeatedEnd, err := calendarWallTime(end.t, e.End, "end")
	if err != nil {
		return err
	}
	if !repeatedStart && !repeatedEnd {
		return nil
	}
	const wall = "2006-01-02T15:04:05.999999999"
	e.Start, e.End = from.UTC().Format(wall), to.UTC().Format(wall)
	e.TimeZone, e.EndTimeZone = "UTC", ""
	return nil
}

// calendarWallTime resolves an endpoint near a clock change. A backward
// change by d repeats the times in the d before and after the transition.
func calendarWallTime(t time.Time, raw, field string) (time.Time, bool, error) {
	first, last := t.ZoneBounds()
	for _, change := range [...]time.Time{first, last} {
		if change.IsZero() {
			continue
		}
		elapsed := t.Sub(change)
		if elapsed < -24*time.Hour || elapsed >= 24*time.Hour {
			continue
		}
		_, before := change.Add(-time.Second).Zone()
		_, after := change.Zone()
		overlap := time.Duration(before-after) * time.Second
		if overlap < 0 && elapsed >= overlap && elapsed < -overlap {
			// A clock skipped forward. ParseInLocation silently moves a
			// missing time either way. Check the original wall reading.
			requested, err := parseMoment(raw, false, "UTC", time.UTC)
			_, offset := t.Zone()
			if err == nil && !requested.t.Equal(t.Add(time.Duration(offset)*time.Second)) {
				return t, false, fault.Invalid("calendar_time_gap", "The "+field+" time is skipped when the clocks change. Choose another time.")
			}
		}
		if overlap > 0 && elapsed >= -overlap && elapsed < overlap {
			if elapsed >= 0 {
				t = t.Add(-overlap)
			}
			return t, true, nil
		}
	}
	return t, false, nil
}
