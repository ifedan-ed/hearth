package appointments

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/pim"
	"hearth/internal/talk"
)

type duringBookingInsert struct{ run func() }

func (g *duringBookingInsert) BeforeStore(_ context.Context, _ pim.User, _ pim.Collection, old *pim.Object, data []byte, _ string) ([]byte, error) {
	if run := g.run; old == nil && run != nil {
		g.run = nil
		run()
	}
	return data, nil
}

func (g *duringBookingInsert) Changed(_ context.Context, c pim.Change) {
	if run := g.run; c.Old == nil && c.New != nil && run != nil {
		g.run = nil
		run()
	}
}

// The owner sees the committed reservation before the first calendar
// write. A cancellation during a calendar guard or hook must win.
func TestBookingCancelledDuringFirstCalendarWrite(t *testing.T) {
	for _, step := range []string{"guard", "hook", "public form"} {
		t.Run(step, func(t *testing.T) { cancelBookingInsert(t, step) })
	}
}

func cancelBookingInsert(t *testing.T, step string) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	m := talk.New(talk.Deps{Pool: e.s.pool, Origin: "https://hearth.test", LiveKit: &talk.LiveKit{}})
	e.s.SetMeetings(m)
	p := e.page(ada, func(in *PageInput) { in.Rules.Link, in.Rules.TalkMeeting = "", true })
	var original Booking
	var meeting string
	g := &duringBookingInsert{run: func() {
		rows, err := e.s.Bookings(e.ctx, ada)
		if err != nil || len(rows) != 1 {
			t.Fatal("reservation was not visible to its owner", err)
		}
		original = rows[0]
		row, err := e.s.q.ApptBookingByID(e.ctx, original.ID)
		if err != nil || row.Meeting == nil {
			t.Fatal("meeting was not committed with the reservation", err)
		}
		meeting = *row.Meeting
		if cancelled, err := e.s.CancelOwn(e.ctx, ada, original.ID); err != nil || cancelled.Status != "cancelled" {
			t.Fatal("owner cancellation failed", err)
		}
	}}
	if step == "guard" {
		e.p.AddGuard(g)
	} else {
		e.p.AddHook(g)
	}
	const at = "2026-11-30 09:00"
	if step == "public form" {
		path := "/p/book/" + p.Slug + "/" + strconv.FormatInt(lagos(t, at).Unix(), 10)
		revision := renderedRevision(t, e, path, "pageRevision").Get("pageRevision")
		w := bookingForm(e, path, url.Values{"pageRevision": {revision}, "name": {"Sam"}, "email": {"sam@hearth.test"}, "q0": {"Plans"}})
		body := w.Body.String()
		if w.Code != http.StatusConflict || !strings.Contains(body, "Booking not confirmed") || !strings.Contains(body, `data-zone="UTC" data-fixed>`) ||
			!strings.Contains(body, "Contact the organiser") || strings.Contains(body, "booking link") ||
			strings.Contains(body, "<form") || strings.Contains(body, "sam@hearth.test") || strings.Contains(body, meeting) {
			t.Fatal("cancelled submission offered a retry or disclosed contact or meeting details")
		}
	} else {
		b, token, err := e.book(p, at, "Sam")
		if !errors.Is(err, ErrBookingChanged) || b.ID != 0 || token != "" || original.ID == 0 {
			t.Fatal("booking confirmed after cancellation", err)
		}
	}
	if row, err := e.s.q.ApptBookingByID(e.ctx, original.ID); err != nil || row.Status != "cancelled" {
		t.Fatal("lost the owner's cancellation", err)
	}
	if _, err := e.p.Object(e.ctx, ada, e.calendar(ada), original.EventURI); !errors.Is(err, pim.ErrNotFound) {
		t.Fatal("cancelled booking left an event", err)
	}
	if row, err := e.s.q.TalkMeetingByToken(e.ctx, meeting); err != nil || row.EndedAt == nil || row.RoomID != nil {
		t.Fatal("cancelled booking retained a meeting", err)
	}
	e.jobs.run(t, kindMail)
	mail := e.mail.take()
	if len(mail) != 1 || mail[0].Method != "CANCEL" || len(e.jobs.take(kindReminder)) != 0 || len(e.notes.got) != 0 {
		t.Fatal("expected only the owner's cancellation notice")
	}
}

// Hold the winning move just after its reservation commits. The older
// create now fails its guard before either event has been written.
func TestBookingCleanupAfterSupersedingMove(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	m := talk.New(talk.Deps{Pool: e.s.pool, Origin: "https://hearth.test", LiveKit: &talk.LiveKit{}})
	e.s.SetMeetings(m)
	p := e.page(ada, func(in *PageInput) { in.Rules.Link, in.Rules.TalkMeeting = "", true })
	start := lagos(t, "2026-11-30 11:00")
	var moved store.ApptBooking
	e.p.AddGuard(&duringBookingInsert{run: func() {
		rows, err := e.s.Bookings(e.ctx, ada)
		if err != nil || len(rows) != 1 {
			t.Fatal("missing reservation", err)
		}
		err = e.s.tx(e.ctx, func(q *store.Queries) error {
			if err := q.ApptLockOwner(e.ctx, ada.ID); err != nil {
				return err
			}
			var err error
			moved, err = q.ApptMoveBooking(e.ctx, store.ApptMoveBookingParams{ID: rows[0].ID, StartsAt: start, EndsAt: start.Add(30 * time.Minute)})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}})
	if _, tok, err := e.book(p, "2026-11-30 09:00", "Sam"); !errors.Is(err, ErrBookingChanged) || tok != "" || moved.Meeting == nil {
		t.Fatal("older create was not rejected", err)
	}
	if latest, err := e.s.q.ApptBookingByID(e.ctx, moved.ID); err != nil || latest.Status != "booked" || !latest.StartsAt.Equal(start) {
		t.Fatal("failed create released the newer reservation", err)
	}
	if meeting, err := e.s.q.TalkMeetingByToken(e.ctx, *moved.Meeting); err != nil || meeting.EndedAt != nil || meeting.RoomID == nil {
		t.Fatal("failed create closed the newer meeting", err)
	}
	o, err := e.s.offerBySlug(e.ctx, p.Slug)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.moveEvent(e.ctx, o, moved); err != nil {
		t.Fatal(err)
	}
	if occ, ok := pim.FirstOccurrence([]byte(e.eventData(ada, bookingOf(moved))), time.UTC); !ok || !occ.Start.Equal(start) || len(e.jobs.take(kindMail)) != 0 {
		t.Fatal("winning move did not retain the slot or the original time was announced")
	}
}
