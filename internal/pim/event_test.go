package pim_test

import (
	"strings"
	"testing"
	"time"

	"hearth/internal/pim"
)

func utc(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

// A timed event in Berlin is stored with its zone and the zone's block,
// read back as written, and found at the right instant.
func TestEventRoundTrip(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	c := e.cal(a, pim.DefaultCalendar)
	ev, err := e.p.CreateEvent(e.ctx, a, c, pim.Event{Title: "Dentist", Start: "2026-07-01T09:30:00", End: "2026-07-01T10:15:00",
		TimeZone: "Europe/Berlin", Location: "Main St", Alarms: []pim.Alarm{{Action: "DISPLAY", Trigger: "-PT15M"}}})
	if err != nil {
		t.Fatal(err)
	}
	if ev.TimeZone != "Europe/Berlin" || ev.Start != "2026-07-01T09:30:00" || ev.End != "2026-07-01T10:15:00" || len(ev.Alarms) != 1 {
		t.Fatalf("%+v", ev)
	}
	o, _ := e.p.Object(e.ctx, a, c, ev.URI)
	for _, want := range []string{"DTSTART;TZID=Europe/Berlin:20260701T093000", "BEGIN:VTIMEZONE", "BEGIN:DAYLIGHT", "BYMONTH=3;BYDAY=-1SU", "TRIGGER:-PT15M"} {
		if !strings.Contains(o.Data, want) {
			t.Errorf("stored text lacks %q", want)
		}
	}
	vs, err := e.p.Views(e.ctx, a, []pim.Collection{c}, utc("2026-07-01T00:00:00Z"), utc("2026-07-02T00:00:00Z"))
	if err != nil || len(vs) != 1 || !vs[0].Start.Equal(utc("2026-07-01T07:30:00Z")) || vs[0].TimeZone != "Europe/Berlin" {
		t.Fatalf("%+v %v", vs, err)
	}
	// What the web does not model survives an edit.
	data := strings.Replace(o.Data, "SUMMARY:Dentist", "SUMMARY:Dentist\r\nX-OTHER-CLIENT:keep me", 1)
	if _, _, err := e.p.PutObject(e.ctx, a, c, ev.URI, []byte(data), pim.Put{}); err != nil {
		t.Fatal(err)
	}
	cur, _ := e.p.GetEvent(e.ctx, a, c, ev.URI, "")
	cur.Title = "Dentist (moved)"
	cur.Start, cur.End = "2026-07-01T11:00:00", "2026-07-01T11:45:00"
	up, err := e.p.UpdateEvent(e.ctx, a, c, ev.URI, cur.ETag, pim.ScopeAll, "", cur)
	if err != nil || up.Sequence != 1 {
		t.Fatalf("%+v %v", up, err)
	}
	o, _ = e.p.Object(e.ctx, a, c, ev.URI)
	if !strings.Contains(o.Data, "X-OTHER-CLIENT:keep me") {
		t.Fatal("an unknown property was lost")
	}
	if _, err := e.p.UpdateEvent(e.ctx, a, c, ev.URI, ev.ETag, pim.ScopeAll, "", cur); err == nil {
		t.Fatal("a stale etag was accepted")
	}
}

// Recurring series: one occurrence moved, one deleted, then the series
// split from a later occurrence on.
func TestEventSeries(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	c := e.cal(a, pim.DefaultCalendar)
	ev, err := e.p.CreateEvent(e.ctx, a, c, pim.Event{Title: "Standup", Start: "2026-03-02T09:00:00", End: "2026-03-02T09:15:00",
		TimeZone: "Europe/Berlin", RRule: "FREQ=WEEKLY;COUNT=8"})
	if err != nil {
		t.Fatal(err)
	}
	from, to := utc("2026-03-01T00:00:00Z"), utc("2026-05-01T00:00:00Z")
	vs, _ := e.p.Views(e.ctx, a, []pim.Collection{c}, from, to)
	if len(vs) != 8 {
		t.Fatalf("%d occurrences", len(vs))
	}
	// Move the third (16 March) to the afternoon, this one only.
	rid := vs[2].RecurrenceID
	one, _ := e.p.GetEvent(e.ctx, a, c, ev.URI, rid)
	if one.Start != "2026-03-16T09:00:00" {
		t.Fatalf("occurrence read as %s", one.Start)
	}
	one.Start, one.End, one.Title = "2026-03-16T15:00:00", "2026-03-16T15:30:00", "Standup (late)"
	if _, err := e.p.UpdateEvent(e.ctx, a, c, ev.URI, "", pim.ScopeThis, rid, one); err != nil {
		t.Fatal(err)
	}
	// Delete the fourth.
	if err := e.p.DeleteEvent(e.ctx, a, c, ev.URI, "", pim.ScopeThis, vs[3].RecurrenceID); err != nil {
		t.Fatal(err)
	}
	vs2, _ := e.p.Views(e.ctx, a, []pim.Collection{c}, from, to)
	if len(vs2) != 7 || vs2[2].Title != "Standup (late)" || !vs2[2].Start.Equal(utc("2026-03-16T14:00:00Z")) {
		t.Fatalf("%+v", vs2[2])
	}
	// From the sixth on: half an hour later (after summer time started,
	// so still 09:30 local).
	six, _ := e.p.GetEvent(e.ctx, a, c, ev.URI, vs[5].RecurrenceID)
	six.Start, six.End = "2026-04-06T09:30:00", "2026-04-06T09:45:00"
	nu, err := e.p.UpdateEvent(e.ctx, a, c, ev.URI, "", pim.ScopeFollowing, vs[5].RecurrenceID, six)
	if err != nil {
		t.Fatal(err)
	}
	if nu.URI == ev.URI || !strings.Contains(nu.RRule, "COUNT=3") {
		t.Fatalf("new series %+v", nu)
	}
	vs3, _ := e.p.Views(e.ctx, a, []pim.Collection{c}, from, to)
	if len(vs3) != 7 {
		t.Fatalf("after split: %d", len(vs3))
	}
	last := vs3[len(vs3)-1]
	if !last.Start.Equal(utc("2026-04-20T07:30:00Z")) || last.URI != nu.URI {
		t.Fatalf("last %+v", last)
	}
	// Deleting from the seventh on ends the new series there.
	if err := e.p.DeleteEvent(e.ctx, a, c, nu.URI, "", pim.ScopeFollowing, vs3[5].RecurrenceID); err != nil {
		t.Fatal(err)
	}
	vs4, _ := e.p.Views(e.ctx, a, []pim.Collection{c}, from, to)
	if len(vs4) != 5 {
		t.Fatalf("after deleting following: %d", len(vs4))
	}
}

// All-day events keep their dates whatever the zone.
func TestAllDay(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	c := e.cal(a, pim.DefaultCalendar)
	ev, err := e.p.CreateEvent(e.ctx, a, c, pim.Event{Title: "Holiday", AllDay: true, Start: "2026-08-10", End: "2026-08-13"})
	if err != nil || ev.Start != "2026-08-10" || ev.End != "2026-08-13" {
		t.Fatalf("%+v %v", ev, err)
	}
	vs, _ := e.p.Views(e.ctx, a, []pim.Collection{c}, utc("2026-08-12T00:00:00Z"), utc("2026-08-12T12:00:00Z"))
	if len(vs) != 1 || vs[0].Day != "2026-08-10" || vs[0].EndDay != "2026-08-13" || !vs[0].AllDay {
		t.Fatalf("%+v", vs)
	}
}

// Answering an invitation changes only one's own PARTSTAT.
func TestRespond(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	c := e.cal(a, pim.DefaultCalendar)
	ics := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:x\r\nBEGIN:VEVENT\r\nUID:inv1\r\nDTSTAMP:20260101T000000Z\r\nDTSTART:20261201T090000Z\r\nDTEND:20261201T100000Z\r\nSUMMARY:Review\r\n" +
		"ORGANIZER;CN=Bob:mailto:bob@example.org\r\nATTENDEE;PARTSTAT=ACCEPTED:mailto:bob@example.org\r\nATTENDEE;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:ada@example.org\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	if _, _, err := e.p.PutObject(e.ctx, a, c, "inv1.ics", []byte(ics), pim.Put{}); err != nil {
		t.Fatal(err)
	}
	vs, _ := e.p.Views(e.ctx, a, []pim.Collection{c}, utc("2026-12-01T00:00:00Z"), utc("2026-12-02T00:00:00Z"))
	if len(vs) != 1 || vs[0].MyPartStat != "NEEDS-ACTION" || vs[0].Organizer != "bob@example.org" {
		t.Fatalf("%+v", vs)
	}
	ev, err := e.p.Respond(e.ctx, a, c, "inv1.ics", "", "", "accepted")
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range ev.Attendees {
		if at.Email == "ada@example.org" && at.PartStat != "ACCEPTED" || at.Email == "bob@example.org" && at.PartStat != "ACCEPTED" {
			t.Fatalf("%+v", ev.Attendees)
		}
	}
	s := e.user("sam")
	sc := e.cal(s, pim.DefaultCalendar)
	if _, _, err := e.p.PutObject(e.ctx, s, sc, "inv1.ics", []byte(ics), pim.Put{}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.p.Respond(e.ctx, s, sc, "inv1.ics", "", "", "DECLINED"); err == nil {
		t.Fatal("someone not invited answered")
	}
}

// Import groups components by UID (overrides with their series), takes
// the zones along, refuses what is broken item by item; export gives it
// all back as one file that imports again.
func TestImportExport(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	c := e.cal(a, pim.DefaultCalendar)
	ics := strings.ReplaceAll(`BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//Other//EN
METHOD:PUBLISH
BEGIN:VTIMEZONE
TZID:W. Europe Standard Time
BEGIN:STANDARD
DTSTART:16010101T030000
TZOFFSETFROM:+0200
TZOFFSETTO:+0100
RRULE:FREQ=YEARLY;BYDAY=-1SU;BYMONTH=10
END:STANDARD
BEGIN:DAYLIGHT
DTSTART:16010101T020000
TZOFFSETFROM:+0100
TZOFFSETTO:+0200
RRULE:FREQ=YEARLY;BYDAY=-1SU;BYMONTH=3
END:DAYLIGHT
END:VTIMEZONE
BEGIN:VEVENT
UID:series-1
DTSTART;TZID=W. Europe Standard Time:20261102T100000
DTEND;TZID=W. Europe Standard Time:20261102T110000
RRULE:FREQ=DAILY;COUNT=3
SUMMARY:Course
END:VEVENT
BEGIN:VEVENT
UID:series-1
RECURRENCE-ID;TZID=W. Europe Standard Time:20261103T100000
DTSTART;TZID=W. Europe Standard Time:20261103T140000
DTEND;TZID=W. Europe Standard Time:20261103T150000
SUMMARY:Course (afternoon)
END:VEVENT
BEGIN:VEVENT
UID:plain-2
DTSTAMP:20260101T000000Z
DTSTART;VALUE=DATE:20261105
SUMMARY:Day off
END:VEVENT
BEGIN:VEVENT
UID:broken-3
DTSTAMP:20260101T000000Z
DTSTART:20261106T100000Z
DTEND:20261106T090000Z
SUMMARY:Ends before it starts
END:VEVENT
END:VCALENDAR
`, "\n", "\r\n")
	res, err := e.p.ImportICS(e.ctx, a, c, []byte(ics))
	if err != nil || res.Created != 2 || len(res.Errors) != 1 || res.Errors[0].UID != "broken-3" {
		t.Fatalf("%+v %v", res, err)
	}
	vs, _ := e.p.Views(e.ctx, a, []pim.Collection{c}, utc("2026-11-01T00:00:00Z"), utc("2026-11-08T00:00:00Z"))
	if len(vs) != 4 || vs[1].Title != "Course (afternoon)" || !vs[1].Start.Equal(utc("2026-11-03T13:00:00Z")) {
		t.Fatalf("%+v", vs)
	}
	// Importing the same again updates, creates nothing.
	if res, _ := e.p.ImportICS(e.ctx, a, c, []byte(ics)); res.Created != 0 || res.Updated != 0 {
		// Unchanged text is "not new", stored again as is.
		if res.Created != 0 {
			t.Fatalf("again: %+v", res)
		}
	}
	out, err := e.p.ExportICS(e.ctx, a, c)
	if err != nil || strings.Count(string(out), "BEGIN:VTIMEZONE") != 1 || strings.Count(string(out), "BEGIN:VEVENT") != 3 {
		t.Fatalf("%s %v", out, err)
	}
	w, _ := e.p.CreateCollection(e.ctx, a, pim.NewCollection{Kind: pim.KindCalendar, Name: "Copy"})
	if res, err := e.p.ImportICS(e.ctx, a, w, out); err != nil || res.Created != 2 || len(res.Errors) != 0 {
		t.Fatalf("re-import %+v %v", res, err)
	}
}

func TestVTimezoneRules(t *testing.T) {
	for zone, want := range map[string][]string{
		"Europe/Berlin":    {"BYMONTH=3;BYDAY=-1SU", "BYMONTH=10;BYDAY=-1SU", "TZOFFSETTO:+0200"},
		"America/New_York": {"BYMONTH=3;BYDAY=2SU", "BYMONTH=11;BYDAY=1SU", "TZOFFSETTO:-0400"},
		"Africa/Lagos":     {"TZOFFSETTO:+0100"},
	} {
		l, _ := time.LoadLocation(zone)
		c := pim.VTimezone(l, 2026)
		var b strings.Builder
		for _, ch := range c.Children {
			for n, ps := range ch.Props {
				for _, p := range ps {
					b.WriteString(n + ":" + p.Value + "\n")
				}
			}
		}
		for _, w := range want {
			if !strings.Contains(strings.ReplaceAll(b.String(), "RRULE:FREQ=YEARLY;", ""), w) {
				t.Errorf("%s lacks %s:\n%s", zone, w, b.String())
			}
		}
	}
}
