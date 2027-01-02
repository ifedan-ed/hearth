package sched

import (
	"strings"
	"testing"
	"time"
)

func calText(body string) string {
	return strings.ReplaceAll("BEGIN:VCALENDAR\nVERSION:2.0\nPRODID:-//t//EN\n"+strings.TrimSpace(body)+"\nEND:VCALENDAR\n", "\n", "\r\n")
}

func at(s string) time.Time {
	t, err := time.Parse("2006-01-02 15:04", s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestNextAlarm(t *testing.T) {
	berlin, _ := time.LoadLocation("Europe/Berlin")
	cases := []struct {
		name, body string
		zone       *time.Location
		after      time.Time
		want       string // UTC "2006-01-02 15:04", or "" for none
		action     string
	}{
		{"before the start", `
BEGIN:VEVENT
UID:a
DTSTART:20261201T090000Z
DURATION:PT1H
BEGIN:VALARM
ACTION:DISPLAY
TRIGGER:-PT15M
END:VALARM
END:VEVENT`, time.UTC, at("2026-11-01 00:00"), "2026-12-01 08:45", actionDisplay},
		{"after the end, by mail", `
BEGIN:VEVENT
UID:a
DTSTART:20261201T090000Z
DURATION:PT1H
BEGIN:VALARM
ACTION:EMAIL
TRIGGER;RELATED=END:PT5M
END:VALARM
END:VEVENT`, time.UTC, at("2026-11-01 00:00"), "2026-12-01 10:05", actionEmail},
		{"absolute", `
BEGIN:VEVENT
UID:a
DTSTART:20261201T090000Z
BEGIN:VALARM
ACTION:DISPLAY
TRIGGER;VALUE=DATE-TIME:20261130T180000Z
END:VALARM
END:VEVENT`, time.UTC, at("2026-11-01 00:00"), "2026-11-30 18:00", actionDisplay},
		{"repeats after the first", `
BEGIN:VEVENT
UID:a
DTSTART:20261201T090000Z
BEGIN:VALARM
ACTION:DISPLAY
TRIGGER:-PT30M
REPEAT:2
DURATION:PT10M
END:VALARM
END:VEVENT`, time.UTC, at("2026-12-01 08:31"), "2026-12-01 08:40", actionDisplay},
		{"the next of a series", `
BEGIN:VEVENT
UID:a
DTSTART:20260105T090000Z
RRULE:FREQ=WEEKLY
BEGIN:VALARM
ACTION:DISPLAY
TRIGGER:-PT10M
END:VALARM
END:VEVENT`, time.UTC, at("2026-11-23 08:55"), "2026-11-30 08:50", actionDisplay},
		{"all day, in the owner's zone", `
BEGIN:VEVENT
UID:a
DTSTART;VALUE=DATE:20261224
BEGIN:VALARM
ACTION:DISPLAY
TRIGGER:-PT15M
END:VALARM
END:VEVENT`, berlin, at("2026-11-01 00:00"), "2026-12-23 22:45", actionDisplay},
		{"acknowledged", `
BEGIN:VEVENT
UID:a
DTSTART:20261201T090000Z
BEGIN:VALARM
ACTION:DISPLAY
TRIGGER:-PT15M
ACKNOWLEDGED:20261201T084600Z
END:VALARM
END:VEVENT`, time.UTC, at("2026-11-01 00:00"), "", ""},
		{"Thunderbird's last acknowledgement and snooze", `
BEGIN:VEVENT
UID:a
DTSTART:20261201T090000Z
X-MOZ-LASTACK:20261201T084600Z
X-MOZ-SNOOZE-TIME:20261201T085500Z
BEGIN:VALARM
ACTION:DISPLAY
TRIGGER:-PT15M
END:VALARM
END:VEVENT`, time.UTC, at("2026-11-01 00:00"), "2026-12-01 08:55", actionDisplay},
		{"a task's due date", `
BEGIN:VTODO
UID:a
DUE:20261201T170000Z
BEGIN:VALARM
ACTION:DISPLAY
TRIGGER;RELATED=END:-PT1H
END:VALARM
END:VTODO`, time.UTC, at("2026-11-01 00:00"), "2026-12-01 16:00", actionDisplay},
		{"a task done reminds no one", `
BEGIN:VTODO
UID:a
DUE:20261201T170000Z
STATUS:COMPLETED
COMPLETED:20261130T100000Z
BEGIN:VALARM
ACTION:DISPLAY
TRIGGER;VALUE=DATE-TIME:20261201T160000Z
END:VALARM
END:VTODO`, time.UTC, at("2026-11-01 00:00"), "", ""},
		{"a task as Reminders writes it: at a moment, due in its zone", `
BEGIN:VTODO
UID:a
DUE;TZID=Europe/Berlin:20261201T090000
BEGIN:VALARM
ACTION:DISPLAY
TRIGGER;VALUE=DATE-TIME:20261201T080000Z
X-WR-ALARMUID:x
END:VALARM
END:VTODO`, berlin, at("2026-11-01 00:00"), "2026-12-01 08:00", actionDisplay},
		{"in the past", `
BEGIN:VEVENT
UID:a
DTSTART:20261001T090000Z
BEGIN:VALARM
ACTION:DISPLAY
TRIGGER:-PT15M
END:VALARM
END:VEVENT`, time.UTC, at("2026-11-01 00:00"), "", ""},
	}
	for _, c := range cases {
		hits := nextAlarms(calText(c.body), c.zone, c.after)
		got, ok := "", len(hits) > 0
		var hit alarmHit
		if ok {
			hit = hits[0]
			got = hit.Fire.UTC().Format("2006-01-02 15:04")
		}
		if got != c.want || (ok && hit.Action != c.action) {
			t.Errorf("%s: got %q %s, want %q %s", c.name, got, hit.Action, c.want, c.action)
		}
	}
}

// A moved occurrence keeps its own reminder time.
func TestAlarmOnOverride(t *testing.T) {
	body := `
BEGIN:VEVENT
UID:a
DTSTART:20261130T090000Z
RRULE:FREQ=DAILY;COUNT=3
BEGIN:VALARM
ACTION:DISPLAY
TRIGGER:-PT10M
END:VALARM
END:VEVENT
BEGIN:VEVENT
UID:a
RECURRENCE-ID:20261201T090000Z
DTSTART:20261201T140000Z
BEGIN:VALARM
ACTION:DISPLAY
TRIGGER:-PT10M
END:VALARM
END:VEVENT`
	hits := nextAlarms(calText(body), time.UTC, at("2026-11-30 09:00"))
	if len(hits) != 1 || hits[0].Fire.UTC().Format("15:04") != "13:50" {
		t.Fatalf("%+v", hits)
	}
}

// An event whose rule is not followed reminds once, at its own start, as
// the calendar shows it.
func TestAlarmOfUnfollowedRule(t *testing.T) {
	body := `
BEGIN:VEVENT
UID:a
DTSTART:20270104T040000Z
RRULE:FREQ=HOURLY;INTERVAL=24;BYHOUR=5
BEGIN:VALARM
ACTION:DISPLAY
TRIGGER:-PT10M
END:VALARM
END:VEVENT`
	hits := nextAlarms(calText(body), time.UTC, at("2027-01-01 00:00"))
	if len(hits) != 1 || !hits[0].Fire.Equal(at("2027-01-04 03:50")) {
		t.Fatalf("%+v", hits)
	}
	if hits = nextAlarms(calText(body), time.UTC, at("2027-01-04 04:00")); len(hits) != 0 {
		t.Fatalf("again: %+v", hits)
	}
}
