package pim

import (
	"testing"
	"time"
)

// An event's start line as stored, read for the content index: the day
// it opens on for a person in a zone.
func TestStartOfLine(t *testing.T) {
	ny, _ := time.LoadLocation("America/New_York")
	tokyo, _ := time.LoadLocation("Asia/Tokyo")
	for _, c := range []struct {
		line     string
		z        *time.Location
		day      string
		wantFail bool
	}{
		{line: "DTSTART;TZID=Europe/London:20261208T100000", z: time.UTC, day: "2026-12-08"},
		{line: "DTSTART;TZID=Europe/London:20261208T100000\r", z: ny, day: "2026-12-08"},
		{line: "DTSTART;TZID=Europe/London:20261208T233000", z: tokyo, day: "2026-12-09"},
		{line: "DTSTART;TZID=\"/mozilla.org/20050126_1/Europe/Berlin\":20261208T100000", z: time.UTC, day: "2026-12-08"},
		{line: "DTSTART:20261208T020000Z", z: ny, day: "2026-12-07"},
		// All day and floating: the same day wherever one is.
		{line: "DTSTART;VALUE=DATE:20261208", z: ny, day: "2026-12-08"},
		{line: "DTSTART:20261208T010000", z: ny, day: "2026-12-08"},
		{line: "", wantFail: true},
		{line: "DTSTART;TZID=Europe/London:2026120", wantFail: true},
	} {
		st, ok := startOfLine(c.line)
		if ok == c.wantFail {
			t.Fatalf("%q: ok %v", c.line, ok)
		}
		if ok && st.Day(c.z) != c.day {
			t.Fatalf("%q in %v: %s, want %s", c.line, c.z, st.Day(c.z), c.day)
		}
	}
}

// StartOf reads the screens' event the same way.
func TestStartOf(t *testing.T) {
	st, ok := StartOf(Event{Start: "2026-12-08T10:00:00", TimeZone: "Europe/London"})
	if !ok || !st.At.Equal(time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)) || st.Local {
		t.Fatalf("zoned: %v %v", st, ok)
	}
	st, ok = StartOf(Event{AllDay: true, Start: "2026-12-08"})
	if !ok || !st.Local || st.Day(time.UTC) != "2026-12-08" {
		t.Fatalf("all day: %v %v", st, ok)
	}
}
