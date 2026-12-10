package sched_test

import (
	"strings"
	"testing"

	"hearth/internal/pim"
)

// An invitation changes or cancels only the copies its sender organizes.
// The UID of a meeting is known to everyone invited to it, so without
// this check one guest (Mallory) could, by organizing an event of her
// own under that UID, rewrite or cancel the meeting in every other
// attendee's calendar, and in the organizer's own (security review B,
// 2026-12-07).
func TestInvitationFromAnotherOrganizerLeavesCopiesAlone(t *testing.T) {
	e := newEnv(t)
	ada, bob, mallory := e.user("ada"), e.user("bob"), e.user("mallory")
	adaCal, bobCal, malCal := e.personal(ada), e.personal(bob), e.personal(mallory)

	if err := e.put(ada, adaCal, "m.ics", event("20261201T090000Z", "Planning", "bob@example.org")); err != nil {
		t.Fatal(err)
	}
	copies, _ := e.p.CopiesOf(e.ctx, bob.ID, "meet-1")
	if len(copies) != 1 {
		t.Fatalf("bob's copies %+v", copies)
	}
	bobURI := copies[0].URI
	bobInbox, _ := e.p.Inbox(e.ctx, bob)
	adaInbox, _ := e.p.Inbox(e.ctx, ada)

	// Mallory organizes "meet-1" herself, inviting Bob and Ada.
	forged := strings.Replace(event("20261224T230000Z", "Moved to midnight", "bob@example.org", "ada@example.org"),
		"ORGANIZER;CN=Ada:mailto:ada@example.org", "ORGANIZER;CN=Mallory:mailto:mallory@example.org", 1)
	if err := e.put(mallory, malCal, "f.ics", forged); err != nil {
		t.Fatal(err)
	}
	check := func(when string) {
		t.Helper()
		for _, c := range []struct {
			who  pim.User
			coll pim.Collection
			uri  string
		}{{bob, bobCal, bobURI}, {ada, adaCal, "m.ics"}} {
			cal := e.get(c.who, c.coll, c.uri)
			ev := cal.Children[0]
			org := ev.Props.Get("ORGANIZER")
			st := ev.Props.Get("STATUS")
			if ev.Props.Get("SUMMARY").Value != "Planning" || ev.Props.Get("DTSTART").Value != "20261201T090000Z" ||
				org == nil || !strings.Contains(strings.ToLower(org.Value), "ada@example.org") || (st != nil && st.Value == "CANCELLED") {
				enc, _ := pim.EncodeICS(cal)
				t.Fatalf("%s: %s's copy was changed by Mallory:\n%s", when, c.who.Username, enc)
			}
		}
		if in, _ := e.p.Inbox(e.ctx, bob); len(in) != len(bobInbox) {
			t.Fatalf("%s: Mallory's message reached Bob's inbox: %+v", when, in)
		}
		if in, _ := e.p.Inbox(e.ctx, ada); len(in) != len(adaInbox) {
			t.Fatalf("%s: Mallory's message reached Ada's inbox: %+v", when, in)
		}
	}
	check("request")

	// Mallory deletes hers: the cancellation leaves the others' copies too.
	if err := e.p.DeleteObject(e.ctx, mallory, malCal, "f.ics", pim.Put{Origin: "dav"}); err != nil {
		t.Fatal(err)
	}
	check("cancel")

	// Ada's own changes still reach Bob.
	if err := e.put(ada, adaCal, "m.ics", event("20261202T090000Z", "Planning", "bob@example.org")); err != nil {
		t.Fatal(err)
	}
	if v := e.get(bob, bobCal, bobURI).Children[0].Props.Get("DTSTART").Value; v != "20261202T090000Z" {
		t.Fatalf("Ada's move did not reach Bob: %s", v)
	}
}
