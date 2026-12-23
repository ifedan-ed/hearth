package sched_test

import (
	"testing"

	"github.com/emersion/go-ical"

	"hearth/internal/audit"
	"hearth/internal/pim"
	"hearth/internal/users"
)

// quoted is a person whose own name has a double quote in it.
func (e *env) quoted() pim.User {
	e.t.Helper()
	u, err := e.us.Create(e.ctx, audit.Actor{}, users.NewUser{Username: "ann", Password: "long enough password", Email: "ann@example.org", DisplayName: `Ann "Annie" Lee`})
	if err != nil {
		e.t.Fatal(err)
	}
	pu, err := e.p.UserByID(e.ctx, u.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	return pu
}

const plainAnn = "Ann 'Annie' Lee"

// An event made here invites people whatever the organizer's or a guest's
// name has in it.
func TestInviteNamesWithQuotes(t *testing.T) {
	e := newEnv(t)
	ann := e.quoted()
	event := pim.Event{Title: "Lunch", Start: "2099-07-01T12:00:00", End: "2099-07-01T13:00:00"}
	event.Attendees = []pim.Attendee{{Email: "bob@example.org", Name: "Bob"}}
	made, err := e.p.CreateEvent(e.ctx, ann, e.personal(ann), event)
	if err != nil {
		t.Errorf("an organizer with a quote in their name: %v", err)
	} else {
		for _, c := range e.get(ann, e.personal(ann), made.URI).Children {
			if p := c.Props.Get(ical.PropOrganizer); p != nil && p.Params.Get(ical.ParamCommonName) != plainAnn {
				t.Errorf("the organizer's name: %q", p.Params.Get(ical.ParamCommonName))
			}
		}
	}
	bob := e.user("bob")
	event.Attendees = []pim.Attendee{{Email: "ann@example.org", Name: "Ann \"Annie\"\nLee"}}
	if _, err := e.p.CreateEvent(e.ctx, bob, e.personal(bob), event); err != nil {
		t.Errorf("a guest with a quote and a line break in their name: %v", err)
	}
}

// An event a calendar app sends with guests and no organizer gets its
// owner as one, whatever their name has in it.
func TestOrganizerAddedWithQuotes(t *testing.T) {
	e := newEnv(t)
	ann := e.quoted()
	c := e.personal(ann)
	if err := e.put(ann, c, "app.ics", "BEGIN:VCALENDAR\nVERSION:2.0\nPRODID:-//t//EN\nBEGIN:VEVENT\nUID:app\nDTSTAMP:20260101T000000Z\nDTSTART:20990701T120000Z\nDURATION:PT1H\nSUMMARY:Lunch\nATTENDEE;CN=Bob:mailto:bob@example.org\nEND:VEVENT\nEND:VCALENDAR\n"); err != nil {
		t.Fatalf("storing it: %v", err)
	}
	for _, x := range e.get(ann, c, "app.ics").Children {
		if x.Name != ical.CompEvent {
			continue
		}
		if p := x.Props.Get(ical.PropOrganizer); p == nil || p.Params.Get(ical.ParamCommonName) != plainAnn {
			t.Errorf("the organizer added: %+v", p)
		}
	}
}
