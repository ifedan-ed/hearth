package pim_test

import (
	"errors"
	"testing"

	"hearth/internal/pim"
)

// A series made private after one of its occurrences was changed: the
// changed one keeps the class it had, and is still as private as the
// series to everyone the calendar is shared with. Someone who may write
// there can neither change nor delete it.
func TestPrivateSeriesHidesChangedOccurrences(t *testing.T) {
	e := newEnv(t)
	ada, bob := e.user("ada"), e.user("bob")
	c := e.cal(ada, pim.DefaultCalendar)
	_, _, err := e.p.PutObject(e.ctx, ada, c, "s.ics", []byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//t//EN\r\n"+
		"BEGIN:VEVENT\r\nUID:s\r\nDTSTAMP:20260101T000000Z\r\nDTSTART:20270104T090000Z\r\nDTEND:20270104T100000Z\r\nRRULE:FREQ=WEEKLY;COUNT=3\r\nCLASS:PRIVATE\r\nSUMMARY:Clinic\r\nEND:VEVENT\r\n"+
		"BEGIN:VEVENT\r\nUID:s\r\nDTSTAMP:20260101T000000Z\r\nRECURRENCE-ID:20270111T090000Z\r\nDTSTART:20270111T140000Z\r\nDTEND:20270111T150000Z\r\nSUMMARY:Clinic scan\r\nLOCATION:Ward 9\r\nDESCRIPTION:Fasting\r\n"+
		"ORGANIZER:mailto:ada@example.org\r\nATTENDEE;PARTSTAT=ACCEPTED:mailto:bob@example.org\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"), pim.Put{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.p.ShareWith(e.ctx, ada, c.ID, "user", bob.ID, true); err != nil {
		t.Fatal(err)
	}
	shared, err := e.p.Collection(e.ctx, bob, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	from, to := utc("2027-01-01T00:00:00Z"), utc("2027-02-01T00:00:00Z")
	views, err := e.p.Views(e.ctx, bob, []pim.Collection{shared}, from, to)
	if err != nil || len(views) != 3 {
		t.Fatalf("%d occurrences: %v", len(views), err)
	}
	for _, v := range views {
		if v.Title != "Busy" || v.Location != "" || !v.Private || v.Organizer != "" || v.Invited || v.MyPartStat != "" {
			t.Errorf("a private series shows %+v", v)
		}
	}
	const rid = "2027-01-11T09:00:00Z"
	got, err := e.p.GetEvent(e.ctx, bob, shared, "s.ics", rid)
	if err != nil || got.Title != "Busy" || got.Location != "" || got.Description != "" || got.Class != pim.ClassPrivate || len(got.Attendees) != 0 {
		t.Errorf("the changed occurrence is told: %+v %v", got, err)
	}
	got.Title = "Mine now"
	for _, scope := range []string{pim.ScopeThis, pim.ScopeAll} {
		if _, err := e.p.UpdateEvent(e.ctx, bob, shared, "s.ics", "", scope, rid, got); !errors.Is(err, pim.ErrForbidden) {
			t.Errorf("changed %s: %v", scope, err)
		}
		if err := e.p.DeleteEvent(e.ctx, bob, shared, "s.ics", "", scope, rid); !errors.Is(err, pim.ErrForbidden) {
			t.Errorf("deleted %s: %v", scope, err)
		}
	}
	// The owner sees it all.
	if own, err := e.p.GetEvent(e.ctx, ada, c, "s.ics", rid); err != nil || own.Title != "Clinic scan" {
		t.Errorf("the owner reads %+v %v", own, err)
	}
}
