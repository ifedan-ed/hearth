package pim_test

import (
	"strings"
	"testing"
	"time"

	"hearth/internal/pim"
)

// withZone is a new person in a time zone, and their calendar, which has
// no zone of its own (the first one everyone gets).
func (e *env) withZone(name, zone string) (pim.User, pim.Collection) {
	e.t.Helper()
	u := e.user(name)
	if err := e.p.SetTimeZone(e.ctx, u, zone); err != nil {
		e.t.Fatal(err)
	}
	return u, e.cal(u, pim.DefaultCalendar)
}

// A day off is that day where its owner lives, for who books their time.
func TestDayOffIsBusyInItsOwnersZone(t *testing.T) {
	e := newEnv(t)
	ada, c := e.withZone("ada", "Australia/Sydney")
	e.put(ada, c, "leave", "DTSTART;VALUE=DATE:20270105\nDTEND;VALUE=DATE:20270106\nSUMMARY:Leave")
	from, to := utc("2027-01-01T00:00:00Z"), utc("2027-01-10T00:00:00Z")
	all, err := e.p.FreeBusy(e.ctx, ada, from, to)
	if err != nil {
		t.Fatal(err)
	}
	booked, err := e.p.FreeBusyIn(e.ctx, e.q, ada, []int64{c.ID}, from, to, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, busy := range [][]pim.Busy{all, booked} {
		if len(busy) != 1 || !busy[0].Start.Equal(utc("2027-01-04T13:00:00Z")) || !busy[0].End.Equal(utc("2027-01-05T13:00:00Z")) {
			t.Errorf("busy %+v", busy)
		}
	}
}

// An event without a zone is at its own hour where the person is, and its
// occurrence opens by the name the calendar gave it.
func TestFloatingEventAtThePersonsHour(t *testing.T) {
	e := newEnv(t)
	ada, c := e.withZone("ada", "America/New_York")
	e.put(ada, c, "walk", "DTSTART:20270111T090000\nDTEND:20270111T100000\nRRULE:FREQ=DAILY;COUNT=2\nSUMMARY:Walk")
	from, to := utc("2027-01-01T00:00:00Z"), utc("2027-02-01T00:00:00Z")
	same(t, e.days(ada, c, "2027-01-01T00:00:00Z", "2027-02-01T00:00:00Z"), "2027-01-11T14:00:00Z", "2027-01-12T14:00:00Z")
	views, err := e.p.Views(e.ctx, ada, []pim.Collection{c}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	one, err := e.p.GetEvent(e.ctx, ada, c, "walk.ics", views[1].RecurrenceID)
	if err != nil || one.Start != "2027-01-12T09:00:00" {
		t.Fatalf("opened %q as %+v %v", views[1].RecurrenceID, one, err)
	}
}

// Ticking an overdue daily task brings it to the person's today: at 20:00
// in New York that is not yet the next day.
func TestOverdueTaskGoesToThePersonsToday(t *testing.T) {
	e := newEnvAt(t, func() time.Time { return utc("2027-01-03T01:00:00Z") })
	ada, c := e.withZone("ada", "America/New_York")
	data := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//t//EN\r\nBEGIN:VTODO\r\nUID:pill\r\nDTSTAMP:20260101T000000Z\r\nDUE;VALUE=DATE:20270101\r\nRRULE:FREQ=DAILY\r\nSUMMARY:Pill\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"
	if _, _, err := e.p.PutObject(e.ctx, ada, c, "pill.ics", []byte(data), pim.Put{}); err != nil {
		t.Fatal(err)
	}
	got, err := e.p.CompleteTask(e.ctx, ada, c, "pill.ics", "", true, false)
	if err != nil || len(got) != 1 || got[0].Due != "2027-01-02" {
		t.Fatalf("%+v %v", got, err)
	}
}

// Who a task list is shared with sees its sections, the empty ones too:
// what they add to goes back whole.
func TestSharedListKeepsItsSections(t *testing.T) {
	e := newEnv(t)
	ada, bob := e.user("ada"), e.user("bob")
	c, err := e.p.SetSections(e.ctx, ada, e.cal(ada, pim.DefaultCalendar), []string{"Now", "Later"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.p.ShareWith(e.ctx, ada, c.ID, "user", bob.ID, true); err != nil {
		t.Fatal(err)
	}
	all, err := e.p.Collections(e.ctx, bob, pim.KindCalendar)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range all {
		if x.ID == c.ID {
			same(t, x.Sections, "Now", "Later")
			return
		}
	}
	t.Fatal("the shared list is not there")
}

// Many programs do not escape the commas of a text: it is read whole, and
// saving something else of the event keeps it.
func TestBareCommasKept(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	c := e.cal(a, pim.DefaultCalendar)
	e.put(a, c, "trip", `DTSTART:20270111T090000Z
DTEND:20270111T100000Z
SUMMARY:Zoo, then lunch
DESCRIPTION:Bring books, laptop\, and charger\nC:\\bags`)
	const want = "Bring books, laptop, and charger\nC:\\bags"
	one, err := e.p.GetEvent(e.ctx, a, c, "trip.ics", "")
	if err != nil || one.Title != "Zoo, then lunch" || one.Description != want {
		t.Fatalf("%q %q %v", one.Title, one.Description, err)
	}
	one.End = "2027-01-11T11:00:00"
	if _, err := e.p.UpdateEvent(e.ctx, a, c, "trip.ics", "", pim.ScopeAll, "", one); err != nil {
		t.Fatal(err)
	}
	if one, err = e.p.GetEvent(e.ctx, a, c, "trip.ics", ""); err != nil || one.Title != "Zoo, then lunch" || one.Description != want {
		t.Fatalf("after a save: %q %q %v", one.Title, one.Description, err)
	}
}

// A calendar's file brought into it again by someone it is shared with
// writes nothing over the private events it gave as "Busy".
func TestImportLeavesPrivateEvents(t *testing.T) {
	e := newEnv(t)
	ada, bob := e.user("ada"), e.user("bob")
	c := e.cal(ada, pim.DefaultCalendar)
	e.put(ada, c, "clinic", "DTSTART:20270111T090000Z\nDTEND:20270111T100000Z\nCLASS:PRIVATE\nSUMMARY:Clinic")
	if _, err := e.p.ShareWith(e.ctx, ada, c.ID, "user", bob.ID, true); err != nil {
		t.Fatal(err)
	}
	shared, err := e.p.Collection(e.ctx, bob, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	file, err := e.p.ExportICS(e.ctx, bob, shared)
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.p.ImportICS(e.ctx, bob, shared, file)
	if err != nil || res.Updated != 0 || len(res.Errors) != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if o, err := e.p.Object(e.ctx, ada, c, "clinic.ics"); err != nil || o.Title != "Clinic" {
		t.Fatalf("the private event is now %q %v", o.Title, err)
	}
}

// An item without DTSTAMP, which some clients leave out, is in the export
// and in the busy copy of a private event.
func TestItemWithoutStampIsWritten(t *testing.T) {
	e := newEnv(t)
	ada, bob := e.user("ada"), e.user("bob")
	c := e.cal(ada, pim.DefaultCalendar)
	data := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//t//EN\r\nBEGIN:VEVENT\r\nUID:bare\r\nDTSTART:20270111T090000Z\r\nDTEND:20270111T100000Z\r\nCLASS:PRIVATE\r\nSUMMARY:Clinic\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	if _, _, err := e.p.PutObject(e.ctx, ada, c, "bare.ics", []byte(data), pim.Put{}); err != nil {
		t.Fatal(err)
	}
	file, err := e.p.ExportICS(e.ctx, ada, c)
	if err != nil || !strings.Contains(string(file), "SUMMARY:Clinic") {
		t.Fatalf("%v\n%s", err, file)
	}
	if _, err := e.p.ShareWith(e.ctx, ada, c.ID, "user", bob.ID, false); err != nil {
		t.Fatal(err)
	}
	shared, err := e.p.Collection(e.ctx, bob, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	o, err := e.p.Object(e.ctx, bob, shared, "bare.ics")
	if err != nil {
		t.Fatal(err)
	}
	if got := pim.Shown(shared, o).Data; !strings.Contains(got, "SUMMARY:Busy") || strings.Contains(got, "Clinic") {
		t.Fatalf("the busy copy is %q", got)
	}
}
