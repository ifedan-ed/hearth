package pim

import (
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-ical"
)

// appleTask is a task as Apple's Reminders writes one: its own PRODID,
// X-APPLE- properties, a due with its zone, an alarm with Apple's id, a
// parent.
const appleTask = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Apple Inc.//iOS 18.1//EN\r\nCALSCALE:GREGORIAN\r\n" +
	"BEGIN:VTIMEZONE\r\nTZID:Europe/London\r\nBEGIN:STANDARD\r\nDTSTART:19701025T020000\r\nRRULE:FREQ=YEARLY;BYMONTH=10;BYDAY=-1SU\r\n" +
	"TZNAME:GMT\r\nTZOFFSETFROM:+0100\r\nTZOFFSETTO:+0000\r\nEND:STANDARD\r\nBEGIN:DAYLIGHT\r\nDTSTART:19700329T010000\r\n" +
	"RRULE:FREQ=YEARLY;BYMONTH=3;BYDAY=-1SU\r\nTZNAME:BST\r\nTZOFFSETFROM:+0000\r\nTZOFFSETTO:+0100\r\nEND:DAYLIGHT\r\nEND:VTIMEZONE\r\n" +
	"BEGIN:VTODO\r\nUID:6A1E-APPLE\r\nDTSTAMP:20261201T080000Z\r\nCREATED:20261201T080000Z\r\nLAST-MODIFIED:20261201T080000Z\r\n" +
	"SUMMARY:Bins out\r\nDTSTART;TZID=Europe/London:20261207T070000\r\nDUE;TZID=Europe/London:20261207T070000\r\n" +
	"RRULE:FREQ=WEEKLY;BYDAY=MO\r\nPRIORITY:5\r\nRELATED-TO;RELTYPE=PARENT:HOUSE-1\r\nSTATUS:NEEDS-ACTION\r\n" +
	"X-APPLE-SORT-ORDER:612345678\r\nX-APPLE-STRUCTURED-LOCATION;VALUE=URI;X-TITLE=Home:geo:51.5,-0.12\r\n" +
	"BEGIN:VALARM\r\nX-WR-ALARMUID:AL-1\r\nUID:AL-1\r\nTRIGGER;VALUE=DATE-TIME:20261207T070000Z\r\nACTION:DISPLAY\r\n" +
	"DESCRIPTION:Reminder\r\nX-APPLE-DEFAULT-ALARM:FALSE\r\nEND:VALARM\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"

func mustCal(t *testing.T, s string) *ical.Calendar {
	t.Helper()
	cal, err := ParseICS([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return cal
}

func encode(t *testing.T, cal *ical.Calendar) string {
	t.Helper()
	b, err := EncodeICS(cal)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// What Hearth reads of Apple's task: each part in its field.
func TestTaskFromApple(t *testing.T) {
	task, ok := taskOf(Object{URI: "a.ics", Data: appleTask, UID: "6A1E-APPLE"}, 1, time.UTC)
	if !ok {
		t.Fatal("not read")
	}
	if task.Summary != "Bins out" || task.Due != "2026-12-07T07:00:00Z" || task.RRule != "FREQ=WEEKLY;BYDAY=MO" || task.Priority != 5 ||
		task.Parent != "HOUSE-1" || task.Order == nil || *task.Order != 612345678 || len(task.Alarms) != 1 ||
		task.Alarms[0].Trigger != "20261207T070000Z" || task.Section != "" {
		t.Fatalf("%+v", task)
	}
}

// An edit in Hearth rewrites only what it changes: Apple's properties,
// the alarm's own lines and the zone stay; a section is added as
// X-HEARTH-SECTION; a due moved takes the reminder at its old moment
// along.
func TestTaskEditKeepsTheRest(t *testing.T) {
	cal := mustCal(t, appleTask)
	c := todoOf(cal)
	z := newZones(cal, time.UTC)
	sec, due, title := "Outside", "2026-12-08T08:30:00Z", "Bins and recycling out"
	if err := applyTask(c, TaskEdit{Summary: &title, Section: &sec, Due: &due, Zone: "Europe/London"}, time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC), z); err != nil {
		t.Fatal(err)
	}
	out := encode(t, cal)
	for _, want := range []string{"X-APPLE-SORT-ORDER:612345678", "X-APPLE-STRUCTURED-LOCATION;VALUE=URI;X-TITLE=Home:geo:51.5,-0.12",
		"X-WR-ALARMUID:AL-1", "X-APPLE-DEFAULT-ALARM:FALSE", "RELATED-TO;RELTYPE=PARENT:HOUSE-1", "PRIORITY:5",
		"X-HEARTH-SECTION:Outside", "SUMMARY:Bins and recycling out", "DUE;TZID=Europe/London:20261208T083000",
		"TRIGGER;VALUE=DATE-TIME:20261208T083000Z", "RRULE:FREQ=WEEKLY;BYDAY=MO", "PRODID:-//Apple Inc.//iOS 18.1//EN"} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %s:\n%s", want, out)
		}
	}
	// Alarms set to what they are keep their lines; one added is written.
	alarms := []Alarm{{Action: "DISPLAY", Trigger: "20261208T083000Z"}, {Action: "DISPLAY", Trigger: "-PT15M", RelatedEnd: true}}
	if err := applyTask(c, TaskEdit{Alarms: &alarms}, time.Now(), z); err != nil {
		t.Fatal(err)
	}
	out = encode(t, cal)
	if !strings.Contains(out, "X-WR-ALARMUID:AL-1") || !strings.Contains(out, "TRIGGER;RELATED=END:-PT15M") || strings.Count(out, "BEGIN:VALARM") != 2 {
		t.Fatalf("alarms:\n%s", out)
	}
	// Removing one leaves the other.
	alarms = alarms[1:]
	_ = applyTask(c, TaskEdit{Alarms: &alarms}, time.Now(), z)
	if out = encode(t, cal); strings.Contains(out, "AL-1") || strings.Count(out, "BEGIN:VALARM") != 1 {
		t.Fatalf("removed:\n%s", out)
	}
	// Priority as Apple keeps it: high 1, medium 5, low 9, none removed.
	for _, p := range []int{1, 5, 9} {
		_ = applyTask(c, TaskEdit{Priority: &p}, time.Now(), z)
		if task, _ := taskOf(Object{Data: encode(t, cal)}, 1, time.UTC); task.Priority != p {
			t.Fatalf("priority %d: %d", p, task.Priority)
		}
	}
	none := 0
	_ = applyTask(c, TaskEdit{Priority: &none}, time.Now(), z)
	if strings.Contains(encode(t, cal), "PRIORITY") {
		t.Fatal("priority none stays")
	}
	// An unknown zone is refused, not guessed.
	if err := applyTask(c, TaskEdit{Due: &due, Zone: "Mars/Olympus"}, time.Now(), z); err == nil {
		t.Fatal("unknown zone taken")
	}
}

// read is the task's DUE and its first alarm's trigger, as stored.
func read(t *testing.T, c *ical.Component) (string, string, string) {
	t.Helper()
	due, rule, trig := "", "", ""
	if p := c.Props.Get(ical.PropDue); p != nil {
		due = p.Value
		if tz := p.Params.Get(ical.PropTimezoneID); tz != "" {
			due = tz + ":" + due
		}
	}
	if p := c.Props.Get(ical.PropRecurrenceRule); p != nil {
		rule = p.Value
	}
	for _, a := range c.Children {
		if p := a.Props.Get(ical.PropTrigger); a.Name == ical.CompAlarm && p != nil {
			trig = p.Value
		}
	}
	return due, rule, trig
}

// Completing a repeating task moves it on, as Todoist and Reminders do.
func TestAdvance(t *testing.T) {
	type step struct {
		now              time.Time
		due, rule, alarm string
		more             bool
	}
	london, _ := time.LoadLocation("Europe/London")
	at := func(s string) time.Time {
		tm, err := time.ParseInLocation("2006-01-02 15:04", s, london)
		if err != nil {
			t.Fatal(err)
		}
		return tm
	}
	for name, c := range map[string]struct {
		todo  string
		steps []step
	}{
		// Apple's weekly task: the zone and the wall time are kept across
		// the change of clocks; the alarm at the due moves with it.
		"weekly across summer time": {
			"DTSTART;TZID=Europe/London:20270322T070000\nDUE;TZID=Europe/London:20270322T070000\nRRULE:FREQ=WEEKLY;BYDAY=MO\n" +
				"BEGIN:VALARM\nTRIGGER;VALUE=DATE-TIME:20270322T070000Z\nACTION:DISPLAY\nEND:VALARM",
			[]step{{at("2027-03-22 06:00"), "Europe/London:20270329T070000", "FREQ=WEEKLY;BYDAY=MO", "20270329T060000Z", true}},
		},
		// An overdue daily task skips to today (a day) ...
		"overdue daily day": {
			"DUE;VALUE=DATE:20261125\nRRULE:FREQ=DAILY",
			[]step{{at("2026-12-02 10:00"), "20261202", "FREQ=DAILY", "", true}, {at("2026-12-02 10:05"), "20261203", "FREQ=DAILY", "", true}},
		},
		// ... and to the next time not yet passed (a time).
		"overdue daily time": {
			"DUE:20261125T090000Z\nRRULE:FREQ=DAILY",
			[]step{{at("2026-12-02 10:00"), "20261203T090000Z", "FREQ=DAILY", "", true}},
		},
		// COUNT counts every occurrence used, skipped ones too; the last
		// one leaves a plain task, then completing it ends the series.
		"count": {
			"DUE;VALUE=DATE:20261201\nRRULE:FREQ=DAILY;COUNT=4",
			[]step{{at("2026-12-01 09:00"), "20261202", "FREQ=DAILY;COUNT=3", "", true}, {at("2026-12-03 09:00"), "20261203", "FREQ=DAILY;COUNT=2", "", true},
				{at("2026-12-03 10:00"), "20261204", "", "", true}, {at("2026-12-04 10:00"), "", "", "", false}},
		},
		"until ended": {
			"DUE;VALUE=DATE:20261201\nRRULE:FREQ=WEEKLY;UNTIL=20261205",
			[]step{{at("2026-12-01 09:00"), "20261201", "FREQ=WEEKLY;UNTIL=20261205", "", false}},
		},
		// Floating times stay floating.
		"floating": {
			"DUE:20261201T180000\nRRULE:FREQ=MONTHLY",
			[]step{{at("2026-12-01 09:00"), "20270101T180000", "FREQ=MONTHLY", "", true}},
		},
	} {
		cal := mustCal(t, "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:x\r\nBEGIN:VTODO\r\nUID:r\r\nDTSTAMP:20261101T000000Z\r\nSUMMARY:r\r\n"+
			strings.ReplaceAll(c.todo, "\n", "\r\n")+"\r\nEND:VTODO\r\nEND:VCALENDAR\r\n")
		comp := todoOf(cal)
		for i, s := range c.steps {
			more, err := advance(comp, newZones(cal, london), s.now)
			if err != nil {
				t.Fatalf("%s %d: %v", name, i, err)
			}
			if more != s.more {
				t.Fatalf("%s %d: more %v", name, i, more)
			}
			if !more {
				continue
			}
			due, rule, alarm := read(t, comp)
			if due != s.due || rule != s.rule || alarm != s.alarm {
				t.Fatalf("%s %d: due %s rule %s alarm %s", name, i, due, rule, alarm)
			}
		}
	}
}

// A phone that drops X-HEARTH-SECTION when it writes a task back gets it
// put back; a task that has it, or never had it, is stored as sent.
func TestKeepHearthProps(t *testing.T) {
	old := strings.Replace(appleTask, "STATUS:NEEDS-ACTION\r\n", "STATUS:NEEDS-ACTION\r\nX-HEARTH-SECTION:Outside\r\n", 1)
	sent := strings.Replace(appleTask, "SUMMARY:Bins out", "SUMMARY:Bins out now", 1)
	got := string(keepHearthProps(old, []byte(sent)))
	if !strings.Contains(got, "X-HEARTH-SECTION:Outside") || !strings.Contains(got, "SUMMARY:Bins out now") {
		t.Fatalf("%s", got)
	}
	if string(keepHearthProps(appleTask, []byte(sent))) != sent {
		t.Fatal("changed a task that never had a section")
	}
	moved := strings.Replace(old, "Outside", "Garden", 1)
	if string(keepHearthProps(old, []byte(moved))) != moved {
		t.Fatal("changed a task that names its section")
	}
}
