package sched

import (
	"testing"
	"time"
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
