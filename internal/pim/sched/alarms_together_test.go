package sched

import (
	"fmt"
	"testing"
	"time"

	"github.com/emersion/go-ical"

	"hearth/internal/pim"
)

// Two reminders at one moment (a notification and a mail) both go.
func TestRemindersAtOneMoment(t *testing.T) {
	hits := nextAlarms(calText(`
BEGIN:VEVENT
UID:a
DTSTART:20261201T090000Z
BEGIN:VALARM
ACTION:DISPLAY
TRIGGER:-PT15M
END:VALARM
BEGIN:VALARM
ACTION:EMAIL
TRIGGER:-PT15M
END:VALARM
END:VEVENT`), time.UTC, at("2026-11-01 00:00"))
	if len(hits) != 2 || hits[0].Action == hits[1].Action || !hits[0].Fire.Equal(hits[1].Fire) {
		t.Fatalf("%+v", hits)
	}
}

// Nobody is reminded of an event that was cancelled.
func TestCancelledEventRemindsNoOne(t *testing.T) {
	hits := nextAlarms(calText(`
BEGIN:VEVENT
UID:a
DTSTART:20261201T090000Z
STATUS:CANCELLED
BEGIN:VALARM
ACTION:DISPLAY
TRIGGER:-PT15M
END:VALARM
END:VEVENT`), time.UTC, at("2026-11-01 00:00"))
	if len(hits) != 0 {
		t.Fatalf("%+v", hits)
	}
}

// "1 day before" is the same time the day before, also over the change
// of the clocks (RFC 5545, 3.3.6: a day in a duration is a calendar day).
func TestDayBeforeOverClockChange(t *testing.T) {
	berlin, _ := time.LoadLocation("Europe/Berlin")
	hits := nextAlarms(calText(`
BEGIN:VEVENT
UID:a
DTSTART;TZID=Europe/Berlin:20270328T090000
BEGIN:VALARM
ACTION:DISPLAY
TRIGGER:-P1D
END:VALARM
END:VEVENT`), berlin, at("2026-11-01 00:00"))
	if len(hits) != 1 || hits[0].Fire.In(berlin).Format("2006-01-02 15:04") != "2027-03-27 09:00" {
		t.Fatalf("%+v", hits)
	}
}

// A snooze on a series is of one occurrence, not of each: Thunderbird
// writes it on the series, with the occurrence in its name.
func TestSnoozeOfASeriesOnce(t *testing.T) {
	for _, name := range []string{fmt.Sprintf("X-MOZ-SNOOZE-TIME-%d", at("2026-12-02 09:00").UnixMicro()), "X-MOZ-SNOOZE-TIME"} {
		hits := nextAlarms(calText(`
BEGIN:VEVENT
UID:a
DTSTART:20261125T090000Z
RRULE:FREQ=DAILY
`+name+`:20261202T120000Z
END:VEVENT`), time.UTC, at("2026-12-02 09:30"))
		if len(hits) != 1 || !hits[0].Occ.Start.Equal(at("2026-12-02 09:00")) || !hits[0].Fire.Equal(at("2026-12-02 12:00")) {
			t.Fatalf("%s: %d reminders, %+v", name, len(hits), hits)
		}
	}
}

// A change to single dates of a series names them; a change to the series
// itself does not.
func TestChangedDates(t *testing.T) {
	series := func(extra, more string) *ical.Calendar {
		cal, err := pim.ParseICS([]byte(calText(`
BEGIN:VEVENT
UID:a
DTSTAMP:20261201T090000Z
DTSTART;TZID=Europe/Berlin:20270202T100000
DTEND;TZID=Europe/Berlin:20270202T110000
RRULE:FREQ=DAILY;BYDAY=MO,TU,WE,TH,FR` + extra + `
SUMMARY:Series
END:VEVENT` + more)))
		if err != nil {
			t.Fatal(err)
		}
		return cal
	}
	moved := `
BEGIN:VEVENT
UID:a
DTSTAMP:20261201T090000Z
RECURRENCE-ID;TZID=Europe/Berlin:20270215T100000
DTSTART;TZID=Europe/Berlin:20270215T150000
DTEND;TZID=Europe/Berlin:20270215T160000
SUMMARY:Series
END:VEVENT`
	dropped := "\nEXDATE;TZID=Europe/Berlin:20270217T100000"
	for _, c := range []struct {
		was, now *ical.Calendar
		want     string
	}{
		{series("", ""), series("", moved), "Monday 15 February 2027: now Monday 15 February 2027, 15:00 to 16:00 (Europe/Berlin)"},
		{series("", moved), series(dropped, moved), "Wednesday 17 February 2027: cancelled"},
		{series("", ""), series(";COUNT=30", ""), ""},
		{series("", moved), series("", moved), ""},
	} {
		if got := changedDates(c.was, c.now); got != c.want {
			t.Errorf("%q, want %q", got, c.want)
		}
	}
}
