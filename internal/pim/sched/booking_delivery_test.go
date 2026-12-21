package sched_test

import (
	"log/slog"
	"strconv"
	"testing"
	"time"

	"github.com/emersion/go-ical"

	"hearth/internal/pim"
	"hearth/internal/pim/sched"
)

// Start with a real UTC booking. A calendar client saves its wall times
// without Z or TZID. In the first calendar that leaves the slot unchanged.
// Moving the object to Lagos changes the instant without changing the text.
func TestBookingGuestFloatingMove(t *testing.T) {
	r := reserve(t, false)
	bob := r.user("bob")
	r.edit(t, func(c *ical.Component) {
		for name, at := range map[string]time.Time{ical.PropDateTimeStart: r.booking.Start, ical.PropDateTimeEnd: r.booking.End} {
			p := ical.NewProp(name)
			p.Value = at.UTC().Format("20060102T150405")
			c.Props.Set(p)
		}
	})
	change := r.invite(t, bob.Email, extraGuest)
	initial := r.sent(t, sched.MethodRequest)
	occ, ok := pim.FirstOccurrence(initial.Calendar, time.UTC)
	if !ok || !occ.Start.Equal(r.booking.Start) {
		t.Fatal("making the UTC event floating changed its first slot")
	}
	to, err := r.p.CreateCollection(r.ctx, r.owner, pim.NewCollection{Kind: pim.KindCalendar, Name: "Lagos", TimeZone: "Africa/Lagos"})
	if err != nil {
		t.Fatal(err)
	}
	obj, err := r.p.MoveObject(r.ctx, r.owner, r.calendar, r.booking.EventURI, to, "office-hours.ics")
	if err != nil || obj.ID != change.New.ID {
		t.Fatal("did not move the original booking", err)
	}
	want := r.booking.Start.Add(-time.Hour)
	b, _, err := r.service.BookingByToken(r.ctx, r.token)
	if err != nil || b.CalendarID != to.ID || b.EventURI != obj.URI || !b.Start.Equal(want) || !b.End.Equal(want.Add(30*time.Minute)) {
		t.Fatal("the booking did not follow its floating time into Lagos", err)
	}
	copies, err := r.p.CopiesOf(r.ctx, bob.ID, obj.UID)
	if err != nil || len(copies) != 1 {
		t.Fatal("lost the local attendee's calendar entry", err)
	}
	saved, err := r.p.GetEvent(r.ctx, r.owner, to, obj.URI, "")
	if err != nil {
		t.Fatal(err)
	}
	local, ok := pim.FirstOccurrence([]byte(copies[0].Data), time.UTC)
	if !ok || !local.Start.Equal(b.Start) || !local.End.Equal(b.End) {
		t.Error("the local guest still has the old UTC time")
	}
	r.checkGuest(t, copies[0].Data)
	m := r.sent(t, sched.MethodRequest)
	update, ok := pim.FirstOccurrence(m.Calendar, time.UTC)
	if !ok || !update.Start.Equal(b.Start) || !update.End.Equal(b.End) {
		t.Fatal("the mailed invitation missed the new slot")
	}
	if saved.Sequence < 1 || update.Component.Props.Get(ical.PropSequence).Value != strconv.Itoa(saved.Sequence) ||
		local.Component.Props.Get(ical.PropSequence).Value != strconv.Itoa(saved.Sequence) ||
		occ.Component.Props.Get(ical.PropSequence).Value != strconv.Itoa(saved.Sequence-1) {
		t.Fatal("a calendar move that changed time must advance all copies together")
	}
}

// A fresh jobs process starts after a mail outage. Its clock has passed
// the booking's end. The queued invitation is stale, but the cancellation
// still belongs in a guest's calendar.
func TestBookingGuestExpiredQueue(t *testing.T) {
	r := reserve(t, false)
	r.invite(t, extraGuest)
	worker := sched.New(sched.Deps{Pool: r.pool, PIM: pim.New(pim.Deps{Pool: r.pool, Log: slog.Default()}),
		Mailer: r.mail, Jobs: r.jobs, Log: slog.Default(), Origin: "https://hearth.test",
		MasterKey: []byte("0123456789abcdef0123456789abcdef"), Now: func() time.Time { return r.booking.End.Add(time.Hour) }})
	worker.Register()
	if n := r.jobs.run(t, "pim.imip"); n != 1 {
		t.Fatalf("expected one queued Calendar request, got %d", n)
	}
	if sent := r.mail.take(); len(sent) != 0 {
		t.Error("an expired request left the delayed worker")
	}
	if _, err := r.service.CancelByToken(r.ctx, r.token); err != nil {
		t.Fatal(err)
	}
	r.sent(t, sched.MethodCancel)
}
