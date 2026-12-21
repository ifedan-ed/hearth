package sched_test

import (
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/emersion/go-ical"

	"hearth/internal/pim"
	"hearth/internal/pim/sched"
)

// heldBookingChange pauses delivery after the first calendar commit.
type heldBookingChange struct{ change pim.Change }

func (h *heldBookingChange) Changed(_ context.Context, c pim.Change) { h.change = c }

// A later note has no cancellation of its own to send. The earlier edit
// must still reach guests who lost their invitation, without replacing
// the later note or changing the remaining booking.
func TestBookingGuestDelayedCancellation(t *testing.T) {
	for _, action := range []string{"remove then note", "cancel then metadata"} {
		t.Run(action, func(t *testing.T) {
			r := reserve(t, true)
			bob := r.user("bob")
			initial := r.invite(t, bob.Email, extraGuest)
			r.sent(t, sched.MethodRequest)

			writer := pim.New(pim.Deps{Pool: r.pool, Log: slog.Default()})
			writer.AddGuard(r.s)
			var held heldBookingChange
			writer.AddHook(&held)
			cal := r.get(r.owner, r.calendar, initial.New.URI)
			wantStatus := "booked"
			for _, c := range cal.Children {
				if c.Name != ical.CompEvent {
					continue
				}
				if action == "cancel then metadata" {
					c.Props.SetText(ical.PropStatus, "CANCELLED")
					wantStatus = "cancelled"
				} else {
					visitor := attendee(cal, r.booking.Email)
					if visitor == nil {
						t.Fatal("missing visitor")
					}
					c.Props[ical.PropAttendee] = []ical.Prop{*visitor}
				}
			}
			data, err := pim.EncodeICS(cal)
			if err != nil {
				t.Fatal(err)
			}
			first, _, err := writer.PutObject(r.ctx, r.owner, r.calendar, initial.New.URI, data, pim.Put{Origin: "dav", IfMatch: initial.New.ETag})
			if err != nil || held.change.New == nil || held.change.Old == nil {
				t.Fatal("first calendar edit did not commit", err)
			}
			later := r.edit(t, func(c *ical.Component) {
				if action == "cancel then metadata" {
					c.Props.SetText("X-PRIVATE", "OwnerNotes")
				} else {
					c.Props.SetText(ical.PropComment, "OwnerNotes")
				}
			})
			if later.Old.ETag != first.ETag || later.New.ETag == first.ETag {
				t.Fatal("second client did not save its note")
			}
			r.s.Changed(r.ctx, held.change)
			r.service.Changed(r.ctx, held.change)

			live, err := r.p.Object(r.ctx, r.owner, r.calendar, first.URI)
			if err != nil || live.ETag != later.New.ETag {
				t.Fatal("late hook changed the latest calendar edit", err)
			}
			b, _, err := r.service.BookingByToken(r.ctx, r.token)
			if err != nil || b.Status != wantStatus {
				t.Fatal("late hook changed the booking status", b.Status, err)
			}
			inbox, err := r.p.Inbox(r.ctx, bob)
			if err != nil || len(inbox) != 2 || inbox[0].Method != sched.MethodRequest || inbox[1].Method != sched.MethodCancel {
				t.Error("local guest needs the invitation and one cancellation", len(inbox), err)
			}
			copies, err := r.p.CopiesOf(r.ctx, bob.ID, first.UID)
			if err != nil || len(copies) != 1 || !strings.Contains(copies[0].Data, "STATUS:CANCELLED") {
				t.Error("local guest kept an active invitation", err)
			}
			r.sent(t, sched.MethodCancel)
		})
	}
}
