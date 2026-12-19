package appointments

import (
	"errors"
	"strings"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/pim"
)

// The second Calendar instance captures the commit without running
// Appointments' post-commit hook. A public move in that interval must
// already find the original resource at the new address.
func TestBookingRelocationBeforeHooks(t *testing.T) {
	for _, path := range []string{"rename", "other calendar"} {
		t.Run(path, func(t *testing.T) {
			e := newEnv(t)
			ada := e.user("ada", "Africa/Lagos")
			b, token, err := e.book(e.page(ada, nil), "2026-11-30 09:00", "Sam")
			if err != nil {
				t.Fatal(err)
			}
			from := e.calendar(ada)
			to := from
			if path == "other calendar" {
				to, err = e.p.CreateCollection(e.ctx, ada, pim.NewCollection{Kind: pim.KindCalendar, Name: "Other", Components: []string{pim.CompEvent}})
				if err != nil {
					t.Fatal(err)
				}
			}
			writer := pim.New(pim.Deps{Pool: e.s.pool, Log: e.s.log})
			g := &duringMove{}
			writer.AddHook(g)
			const dst = "relocated.ics"
			moved, err := writer.MoveObject(e.ctx, ada, from, b.EventURI, to, dst)
			if err != nil || !g.written.BookingMove {
				t.Fatal("address and reservation did not commit together", err)
			}
			next := lagos(t, "2026-11-30 10:00")
			got, err := e.s.Reschedule(e.ctx, token, next)
			if err != nil || got.CalendarID != to.ID || got.EventURI != dst || !got.Start.Equal(next) {
				t.Fatal("confirmation at wrong address", err)
			}
			e.s.Changed(e.ctx, g.written)
			row, err := e.s.q.ApptBookingByID(e.ctx, b.ID)
			if err != nil || row.CalendarID == nil || *row.CalendarID != to.ID || row.EventUri != dst || !row.StartsAt.Equal(next) {
				t.Fatal("late calendar arrival changed the slot", err)
			}
			if _, err := e.p.Object(e.ctx, ada, from, b.EventURI); !errors.Is(err, pim.ErrNotFound) {
				t.Fatal("recreated the old event", err)
			}
			obj, err := e.p.Object(e.ctx, ada, to, dst)
			occ, ok := pim.FirstOccurrence([]byte(obj.Data), time.UTC)
			if err != nil || !ok || !occ.Start.Equal(next) || obj.ID != moved.ID {
				t.Fatal("the original calendar item did not follow its booking", err)
			}
			if _, err := e.s.CancelByToken(e.ctx, token); err != nil {
				t.Fatal(err)
			}
			if _, err := e.p.Object(e.ctx, ada, to, dst); !errors.Is(err, pim.ErrNotFound) {
				t.Fatal("cancellation missed the new address", err)
			}
		})
	}
}

// A public request has committed a new slot (or cancellation), with
// Calendar still holding the previous event. A simultaneous MOVE of the
// old event rolls back, leaving the public request free to finish.
func TestBookingRelocationDuringChange(t *testing.T) {
	for _, step := range []string{"move", "cancel", "title"} {
		t.Run(step, func(t *testing.T) {
			e := newEnv(t)
			ada := e.user("ada", "Africa/Lagos")
			b, token, err := e.book(e.page(ada, nil), "2026-11-30 09:00", "Sam")
			if err != nil {
				t.Fatal(err)
			}
			c := e.calendar(ada)
			obj, err := e.p.Object(e.ctx, ada, c, b.EventURI)
			if err != nil {
				t.Fatal(err)
			}
			next := lagos(t, "2026-11-30 10:00")
			called := false
			conflict := func() {
				called = true
				_, err := e.p.MoveObject(e.ctx, ada, c, obj.URI, c, "stale.ics")
				if !errors.Is(err, pim.ErrPrecondition) {
					t.Fatal("stale MOVE succeeded", err)
				}
				if _, err := e.p.Object(e.ctx, ada, c, "stale.ics"); !errors.Is(err, pim.ErrNotFound) {
					t.Fatal("stale MOVE left a copy", err)
				}
			}
			switch step {
			case "cancel":
				if _, err := e.s.q.ApptCancelBooking(e.ctx, b.ID); err != nil {
					t.Fatal(err)
				}
				conflict()
			case "title":
				writer := pim.New(pim.Deps{Pool: e.s.pool, Log: e.s.log})
				g := &duringMove{}
				writer.AddHook(g)
				data := strings.Replace(obj.Data, "Office hours", "Another title", 1)
				if _, _, err := writer.PutObject(e.ctx, ada, c, b.EventURI, []byte(data), pim.Put{IfMatch: obj.ETag}); err != nil || g.written.New == nil || g.written.New.ETag == obj.ETag {
					t.Fatal("setting up title edit", err)
				}
				if _, err := e.s.q.ApptMoveBooking(e.ctx, store.ApptMoveBookingParams{ID: b.ID, StartsAt: next, EndsAt: next.Add(30 * time.Minute)}); err != nil {
					t.Fatal(err)
				}
				e.s.Changed(e.ctx, g.written)
				if row, err := e.s.q.ApptBookingByID(e.ctx, b.ID); err != nil || !row.StartsAt.Equal(next) {
					t.Fatal("late title edit undid reservation", err)
				}
			case "move":
				e.p.AddGuard(&duringMove{before: conflict})
				got, err := e.s.Reschedule(e.ctx, token, next)
				if err != nil || !called || got.EventURI != obj.URI || !got.Start.Equal(next) {
					t.Fatal("original slot change failed", err)
				}
				if occ, ok := pim.FirstOccurrence([]byte(e.eventData(ada, got)), time.UTC); !ok || !occ.Start.Equal(next) {
					t.Fatal("event and confirmation disagree")
				}
			}
		})
	}
}
