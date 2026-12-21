package appointments

import (
	"context"
	"errors"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/pim"
)

// Interleave a second request either after reading the calendar ETag or
// after its guarded write commits. Neither hook holds a database lock.
type duringMove struct {
	before, after func()
	written       pim.Change
}

func (g *duringMove) BeforeStore(_ context.Context, _ pim.User, _ pim.Collection, old *pim.Object, data []byte, _ string) ([]byte, error) {
	if run := g.before; old != nil && run != nil {
		g.before = nil
		run()
	}
	return data, nil
}

func (g *duringMove) Changed(_ context.Context, c pim.Change) {
	g.written = c
	if run := g.after; c.Old != nil && c.New != nil && run != nil {
		g.after = nil
		run()
	}
}

// An earlier write's ETag is still current between the next reservation
// commit and its calendar write. Do not copy its slot back to the row.
func TestBookingMoveDelayedHook(t *testing.T) {
	for _, path := range []string{"existing", "restored"} {
		t.Run(path, func(t *testing.T) {
			e := newEnv(t)
			ada := e.user("ada", "Africa/Lagos")
			p := e.page(ada, nil)
			b, tok, err := e.book(p, "2026-11-30 09:00", "Sam")
			if err != nil {
				t.Fatal(err)
			}
			if path == "restored" {
				// Remove the event without firing the cancellation hook.
				obj, err := e.p.Object(e.ctx, ada, e.calendar(ada), b.EventURI)
				if err != nil {
					t.Fatal(err)
				}
				n, err := e.s.q.DeleteObject(e.ctx, store.DeleteObjectParams{CollectionID: b.CalendarID, ID: obj.ID, Uri: b.EventURI, PreviousTag: obj.ETag})
				if err != nil || n != 1 {
					t.Fatal("failed to remove test event", err)
				}
			}
			g := &duringMove{}
			e.p.AddHook(g)
			if _, err := e.s.Reschedule(e.ctx, tok, lagos(t, "2026-11-30 10:00")); err != nil {
				t.Fatal(err)
			}
			if !g.written.BookingMove || g.written.New == nil || (g.written.Old == nil) != (path == "restored") {
				t.Fatal("calendar write did not preserve the booking origin")
			}
			next := lagos(t, "2026-11-30 11:00")
			err = e.s.tx(e.ctx, func(q *store.Queries) error {
				if err := q.ApptLockOwner(e.ctx, ada.ID); err != nil {
					return err
				}
				_, err := q.ApptMoveBooking(e.ctx, store.ApptMoveBookingParams{ID: b.ID, StartsAt: next, EndsAt: next.Add(30 * time.Minute)})
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			e.jobs.take(kindReminder)
			e.s.Changed(e.ctx, g.written)
			if latest, err := e.s.q.ApptBookingByID(e.ctx, b.ID); err != nil || !latest.StartsAt.Equal(next) || len(e.jobs.take(kindReminder)) != 0 {
				t.Fatal("delayed hook rolled back the next reservation", err)
			}
		})
	}
}

func TestBookingMoveSuperseded(t *testing.T) {
	for _, step := range []string{"before write", "after write", "cancel before write", "cancel after write"} {
		t.Run(step, func(t *testing.T) {
			e := newEnv(t)
			ada := e.user("ada", "Africa/Lagos")
			p := e.page(ada, nil)
			b, token, err := e.book(p, "2026-11-30 09:00", "Sam")
			if err != nil {
				t.Fatal(err)
			}
			e.jobs.take(kindMail)
			e.jobs.take(kindReminder)
			notes := len(e.notes.got)
			o, err := e.s.offerBySlug(e.ctx, p.Slug)
			if err != nil {
				t.Fatal(err)
			}
			cancel := step == "cancel before write" || step == "cancel after write"
			first, last := lagos(t, "2026-11-30 10:00"), lagos(t, "2026-11-30 11:00")
			var stale store.ApptBooking
			second := func() {
				current, err := e.s.q.ApptBookingByID(e.ctx, b.ID)
				if err != nil || !current.StartsAt.Equal(first) {
					t.Fatal("first reservation did not commit", err)
				}
				stale = current
				if cancel {
					_, err = e.s.CancelByToken(e.ctx, token)
				} else {
					_, err = e.s.Reschedule(e.ctx, token, last)
				}
				if err != nil {
					t.Fatal("second request failed", err)
				}
			}
			g := &duringMove{}
			if step == "before write" || step == "cancel before write" {
				g.before = second
				e.p.AddGuard(g)
			} else {
				g.after = second
				e.p.AddHook(g)
			}
			if _, err := e.s.Reschedule(e.ctx, token, first); !errors.Is(err, ErrBookingChanged) || stale.ID != b.ID {
				t.Fatal("older request confirmed its time", err)
			}
			// A delayed writer can even read the second request's fresh
			// ETag. Its original reservation must still be checked.
			if _, err := e.s.moveEvent(e.ctx, o, stale); !errors.Is(err, ErrBookingChanged) {
				t.Fatal("stale write accepted after the second request", err)
			}
			now, err := e.s.q.ApptBookingByID(e.ctx, b.ID)
			if err != nil || len(e.jobs.take(kindMail)) != 1 || len(e.notes.got) != notes+1 {
				t.Fatal("unexpected confirmation or owner notification", err)
			}
			reminders := e.jobs.take(kindReminder)
			if cancel {
				if now.Status != "cancelled" || len(reminders) != 0 {
					t.Fatal("cancelled booking revived")
				}
				if _, err := e.p.Object(e.ctx, ada, e.calendar(ada), b.EventURI); !errors.Is(err, pim.ErrNotFound) {
					t.Fatal("cancelled event was recreated", err)
				}
				return
			}
			occ, ok := pim.FirstOccurrence([]byte(e.eventData(ada, b)), time.UTC)
			if !ok || !occ.Start.Equal(last) || !now.StartsAt.Equal(last) || len(reminders) != 1 || !reminders[0].at.Equal(last.Add(-time.Hour)) {
				t.Fatal("older request changed the calendar, reservation or reminder")
			}
		})
	}
}
