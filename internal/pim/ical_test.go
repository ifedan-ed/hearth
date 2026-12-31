package pim

import (
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-ical"
)

func cal(body string) string {
	return "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//test//EN\r\n" + strings.ReplaceAll(strings.TrimSpace(body), "\n", "\r\n") + "\r\nEND:VCALENDAR\r\n"
}

func mustObject(t *testing.T, data string) *object {
	t.Helper()
	c, err := ParseICS([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	o, err := readObject(c, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

// A weekly meeting in Berlin across the change to summer time: always at
// 10:00 local, so 09:00 UTC in winter and 08:00 UTC in summer; one week
// cancelled (EXDATE), one moved (an override).
func TestWeeklyAcrossDST(t *testing.T) {
	o := mustObject(t, cal(`
BEGIN:VEVENT
UID:weekly-1
DTSTART;TZID=Europe/Berlin:20260312T100000
DTEND;TZID=Europe/Berlin:20260312T110000
RRULE:FREQ=WEEKLY;COUNT=5
EXDATE;TZID=Europe/Berlin:20260319T100000
SUMMARY:Standup
END:VEVENT
BEGIN:VEVENT
UID:weekly-1
RECURRENCE-ID;TZID=Europe/Berlin:20260402T100000
DTSTART;TZID=Europe/Berlin:20260402T150000
DTEND;TZID=Europe/Berlin:20260402T160000
SUMMARY:Standup (moved)
END:VEVENT`))
	occ := o.Occurrences(day(2026, 3, 1), day(2026, 5, 1), 0)
	var got []string
	for _, x := range occ {
		got = append(got, x.Start.UTC().Format("01-02 15:04"))
	}
	want := []string{"03-12 09:00", "03-26 09:00", "04-02 13:00", "04-09 08:00"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("occurrences %v, want %v", got, want)
	}
	if s, _ := occ[2].Component.Props.Text("SUMMARY"); s != "Standup (moved)" {
		t.Fatalf("the moved one is %q", s)
	}
	first, last := o.bounds()
	if first == nil || last == nil || first.After(day(2026, 3, 12)) || last.Before(time.Date(2026, 4, 9, 9, 0, 0, 0, time.UTC)) {
		t.Fatalf("bounds %v %v", first, last)
	}
}

// A rule with no end has no last end: it is in every later range.
func TestForever(t *testing.T) {
	o := mustObject(t, cal(`
BEGIN:VEVENT
UID:bday
DTSTART;VALUE=DATE:19900615
RRULE:FREQ=YEARLY
SUMMARY:Birthday
END:VEVENT`))
	first, last := o.bounds()
	if first == nil || last != nil {
		t.Fatalf("bounds %v %v", first, last)
	}
	occ := o.Occurrences(day(2030, 1, 1), day(2031, 1, 1), 0)
	if len(occ) != 1 || !occ[0].AllDay || occ[0].Start.Format("2006-01-02") != "2030-06-15" || occ[0].End.Format("2006-01-02") != "2030-06-16" {
		t.Fatalf("got %+v", occ)
	}
}

// The zone names Outlook and old Thunderbird write, and a zone only the
// calendar's own VTIMEZONE knows.
func TestForeignZones(t *testing.T) {
	for tzid, want := range map[string]string{
		"W. Europe Standard Time":             "Europe/Berlin",
		"/mozilla.org/20050126_1/Europe/Rome": "Europe/Rome",
		"Africa/Lagos":                        "Africa/Lagos",
	} {
		l := LoadZone(tzid)
		if l == nil || l.String() != want {
			t.Errorf("%s: %v", tzid, l)
		}
	}
	o := mustObject(t, cal(`
BEGIN:VTIMEZONE
TZID:Custom Lagos
BEGIN:STANDARD
DTSTART:19700101T000000
TZOFFSETFROM:+0100
TZOFFSETTO:+0100
END:STANDARD
END:VTIMEZONE
BEGIN:VEVENT
UID:custom
DTSTART;TZID=Custom Lagos:20261201T090000
DURATION:PT1H
END:VEVENT`))
	occ := o.Occurrences(day(2026, 12, 1), day(2026, 12, 2), 0)
	if len(occ) != 1 || occ[0].Start.UTC().Hour() != 8 || occ[0].End.Sub(occ[0].Start) != time.Hour {
		t.Fatalf("got %+v", occ)
	}
}

// Tasks: one with no dates is in every range; one with a due date only is
// there at its due time.
func TestTasks(t *testing.T) {
	o := mustObject(t, cal(`
BEGIN:VTODO
UID:t1
SUMMARY:Someday
END:VTODO`))
	if f, l := o.bounds(); f != nil || l != nil {
		t.Fatal("a dateless task has an open span")
	}
	if len(o.Occurrences(day(2026, 1, 1), day(2026, 1, 2), 0)) != 1 {
		t.Fatal("a dateless task is in every range")
	}
	o = mustObject(t, cal(`
BEGIN:VTODO
UID:t2
DUE:20261130T170000Z
SUMMARY:Report
END:VTODO`))
	if len(o.Occurrences(day(2026, 11, 30), day(2026, 12, 1), 0)) != 1 || len(o.Occurrences(day(2026, 12, 1), day(2026, 12, 2), 0)) != 0 {
		t.Fatal("a task with a due date sits at it")
	}
}

// What a CalDAV server must refuse.
func TestRefused(t *testing.T) {
	for name, body := range map[string]string{
		"two uids": `
BEGIN:VEVENT
UID:a
DTSTART:20260101T100000Z
END:VEVENT
BEGIN:VEVENT
UID:b
DTSTART:20260101T100000Z
END:VEVENT`,
		"two kinds": `
BEGIN:VEVENT
UID:a
DTSTART:20260101T100000Z
END:VEVENT
BEGIN:VTODO
UID:a
END:VTODO`,
		"no uid": `
BEGIN:VEVENT
DTSTART:20260101T100000Z
END:VEVENT`,
		"no start": `
BEGIN:VEVENT
UID:a
END:VEVENT`,
		"end before start": `
BEGIN:VEVENT
UID:a
DTSTART:20260101T100000Z
DTEND:20260101T090000Z
END:VEVENT`,
		"bad rule": `
BEGIN:VEVENT
UID:a
DTSTART:20260101T100000Z
RRULE:FREQ=SOMETIMES
END:VEVENT`,
	} {
		c, err := ParseICS([]byte(cal(body)))
		if err != nil {
			continue // refused even earlier
		}
		if _, err := readObject(c, time.UTC); err == nil {
			t.Errorf("%s: accepted", name)
		} else if _, ok := AsInvalid(err); !ok {
			t.Errorf("%s: %v is not an Invalid", name, err)
		}
	}
}

// A runaway rule stops at the cap instead of running for ever.
func TestRunawayRule(t *testing.T) {
	o := mustObject(t, cal(`
BEGIN:VEVENT
UID:fast
DTSTART:20260101T000000Z
RRULE:FREQ=SECONDLY
END:VEVENT`))
	start := time.Now()
	occ := o.Occurrences(day(2026, 1, 1), day(2027, 1, 1), 0)
	if len(occ) != maxOccurrences || time.Since(start) > 2*time.Second {
		t.Fatalf("%d occurrences in %v", len(occ), time.Since(start))
	}
}

func TestBusyMerge(t *testing.T) {
	h := func(x int) time.Time { return day(2026, 1, 1).Add(time.Duration(x) * time.Hour) }
	got := mergeBusy([]Busy{{h(1), h(3), "BUSY"}, {h(2), h(4), "BUSY"}, {h(5), h(6), "BUSY"}, {h(2), h(3), "BUSY-TENTATIVE"}})
	if len(got) != 3 || !got[0].End.Equal(h(4)) {
		t.Fatalf("%+v", got)
	}
}

func TestSlug(t *testing.T) {
	for in, want := range map[string]string{"Work & Life": "work-life", "  Team  ": "team", "inbox": "", "Ünïcode": "ncode"} {
		got := slug(in)
		if want == "" {
			if !strings.HasPrefix(got, "c-") {
				t.Errorf("%q: %q", in, got)
			}
			continue
		}
		if got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// A daily series that began long ago is still found in today's range.
func TestOldSeries(t *testing.T) {
	o := mustObject(t, cal(`
BEGIN:VEVENT
UID:old
DTSTART:19950101T080000Z
DTEND:19950101T083000Z
RRULE:FREQ=DAILY
END:VEVENT`))
	occ := o.Occurrences(day(2026, 6, 1), day(2026, 6, 3), 0)
	if len(occ) != 2 {
		t.Fatalf("got %d occurrences", len(occ))
	}
}

// A CR in any text, as every browser's text box sends, is no reason to
// refuse the calendar.
func TestEncodeICSTakesCRLF(t *testing.T) {
	c := ical.NewCalendar()
	c.Props.SetText(ical.PropVersion, "2.0")
	c.Props.SetText(ical.PropProductID, "-//Hearth//Test//EN")
	ev := ical.NewEvent()
	ev.Props.SetText(ical.PropUID, "cr@hearth.test")
	ev.Props.SetDateTime(ical.PropDateTimeStamp, time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC))
	ev.Props.SetDateTime(ical.PropDateTimeStart, time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC))
	ev.Props.SetText(ical.PropDescription, "one\r\ntwo")
	c.Children = append(c.Children, ev.Component)
	out, err := EncodeICS(c)
	if err != nil || !strings.Contains(string(out), `DESCRIPTION:one\ntwo`) {
		t.Fatalf("%v\n%s", err, out)
	}
}

// A text of components inside components is refused before it is decoded:
// the decoder calls itself for each one, and a few MB of them (a subscribed
// calendar, an invitation) used up the stack and ended the server.
func TestNestedTooDeeply(t *testing.T) {
	for name, line := range map[string]string{"plain": "BEGIN:X\r\n", "small letters": "begin:X\n", "folded": "BEG\r\n IN:X\r\n", "parameter": "BEGIN;A=B:X\n"} {
		data := []byte(strings.Repeat(line, 1000) + strings.Repeat("END:X\r\n", 1000))
		if _, err := ParseICS(data); err == nil || !strings.Contains(err.Error(), "nested") {
			t.Errorf("%s: ParseICS: %v", name, err)
		}
		if _, err := ParseICSAll(data); err == nil || !strings.Contains(err.Error(), "nested") {
			t.Errorf("%s: ParseICSAll: %v", name, err)
		}
	}
	// A long calendar is not a deep one, and text that only looks like a
	// BEGIN (a folded description) does not count.
	many := cal(strings.Repeat("BEGIN:VEVENT\nUID:a\nDTSTAMP:20260101T000000Z\nDTSTART:20260101T000000Z\nDESCRIPTION:x\n BEGIN:Y\nEND:VEVENT\n", 1000))
	c, err := ParseICS([]byte(many))
	if err != nil || len(c.Children) != 1000 {
		t.Fatalf("a long calendar: %v", err)
	}
}
