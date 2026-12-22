package appointments

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"hearth/internal/pim"
	"hearth/internal/talk"
)

// one is the only booking of a list, which it must be.
func one(t *testing.T, what string, list []Booking, err error) Booking {
	t.Helper()
	if err != nil || len(list) != 1 {
		t.Fatalf("%s: %d bookings, %v", what, len(list), err)
	}
	return list[0]
}

func (e *env) past(u pim.User) []Booking {
	e.t.Helper()
	list, next, err := e.s.PastBookings(e.ctx, u, "")
	if err != nil || next != "" {
		e.t.Fatalf("past bookings: next %q, %v", next, err)
	}
	return list
}

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.s.pool.Exec(e.ctx, sql, args...); err != nil {
		e.t.Fatal(err)
	}
}

// A booking moves from the coming list to the past one when it is over,
// with who, the answers, the place and its link. The link is offered to
// join by only while it works: a meeting of Hearth's as its own row says
// (the organiser may end it early or keep it open), and its page only
// while the row is there; a typed address until an hour after the end.
// Nobody but the owner sees any of it, and a deleted page changes
// nothing.
func TestPastBookingLinks(t *testing.T) {
	e := newEnv(t)
	m := talk.New(talk.Deps{Pool: e.s.pool, Origin: "https://hearth.test", LiveKit: &talk.LiveKit{}})
	e.s.SetMeetings(m)
	ada, bo := e.user("ada", "Africa/Lagos"), e.user("bo", "Africa/Lagos")
	p := e.page(ada, func(in *PageInput) { in.Rules.Link, in.Rules.TalkMeeting = "", true })
	b, _, err := e.book(p, "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	var token string
	if err := e.s.pool.QueryRow(e.ctx, `SELECT meeting FROM appt_bookings WHERE id = $1`, b.ID).Scan(&token); err != nil {
		t.Fatal(err)
	}

	if err := e.s.DeletePage(e.ctx, ada, p.ID); err != nil {
		t.Fatal(err)
	}
	list, err := e.s.Bookings(e.ctx, ada)
	up := one(t, "coming", list, err)
	if up.JoinState != "open" || up.Meeting != token || up.JoinURL != m.MeetingLink(token) || up.Location != "Room 4" || up.PageID != 0 {
		t.Fatalf("coming, its page deleted: %+v", up)
	}
	if len(e.past(ada)) != 0 {
		t.Fatal("a coming booking is not past")
	}

	e.now = b.End.Add(time.Minute)
	if list, err := e.s.Bookings(e.ctx, ada); err != nil || len(list) != 0 {
		t.Fatalf("an over booking still coming: %+v %v", list, err)
	}
	over := one(t, "past", e.past(ada), nil)
	if over.JoinState != "open" || over.Meeting != token || over.Name != "Sam" || over.Email != "sam@hearth.test" || over.Title != up.Title ||
		over.Status != "booked" || len(over.Answers) != 1 || over.Answers[0].Answer != "The plan" || over.Location != "Room 4" {
		t.Fatalf("just over: %+v", over)
	}
	if len(e.past(bo)) != 0 {
		t.Fatal("someone else sees the booking")
	}
	check := func(what, state, page string) {
		t.Helper()
		got := one(t, what, e.past(ada), nil)
		if got.JoinState != state || got.Meeting != page || got.JoinURL != m.MeetingLink(token) {
			t.Fatalf("%s: %+v", what, got)
		}
	}
	e.now = b.End.Add(2 * time.Hour)
	check("expired, not ended yet", "ended", token)
	e.exec(`UPDATE talk_meetings SET expires_at = $2 WHERE token = $1`, token, e.now.Add(time.Hour))
	check("kept open by the organiser", "open", token)
	e.exec(`UPDATE talk_meetings SET ended_at = now(), room_id = NULL WHERE token = $1`, token)
	check("ended", "ended", token)
	e.exec(`DELETE FROM talk_meetings WHERE token = $1`, token)
	check("forgotten", "ended", "")
}

// A typed address, and a cancelled booking: listed as cancelled at once,
// though its time is still to come, and never joinable.
func TestPastBookingTypedLinkAndCancelled(t *testing.T) {
	const link = "https://meet.hearth.test/room"
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	p := e.page(ada, func(in *PageInput) { in.Rules.Link = link })
	first, _, err := e.book(p, "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := e.book(p, "2026-12-01 09:00", "Kim")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.CancelOwn(e.ctx, ada, second.ID); err != nil {
		t.Fatal(err)
	}
	c := one(t, "cancelled", e.past(ada), nil)
	if c.ID != second.ID || c.Status != "cancelled" || c.JoinState != "ended" || c.JoinURL != link || c.Meeting != "" {
		t.Fatalf("cancelled: %+v", c)
	}
	for _, tc := range []struct {
		after time.Duration
		state string
	}{{30 * time.Minute, "open"}, {61 * time.Minute, "ended"}} {
		e.now = first.End.Add(tc.after)
		list := e.past(ada)
		if len(list) != 2 || list[0].ID != second.ID || list[1].ID != first.ID || list[1].JoinState != tc.state || list[1].JoinURL != link {
			t.Fatalf("%v after the end: %+v", tc.after, list)
		}
	}
}

// Bookings from before each kept its own place and link still show them:
// from their page, from what the page leaves them when it is deleted, or,
// when it was deleted before that, from their event.
func TestOldBookingsKeepTheirLinks(t *testing.T) {
	const link = "https://meet.hearth.test/room"
	for _, how := range []string{"page", "page deleted", "page long gone", "no place"} {
		t.Run(how, func(t *testing.T) {
			e := newEnv(t)
			ada := e.user("ada", "Africa/Lagos")
			where := "Room 4"
			p := e.page(ada, func(in *PageInput) {
				in.Rules.Link = link
				if how == "no place" {
					in.Rules.Location, where = "", ""
				}
			})
			b, _, err := e.book(p, "2026-11-30 09:00", "Sam")
			if err != nil {
				t.Fatal(err)
			}
			e.exec(`UPDATE appt_bookings SET booked_location = NULL, booked_link = NULL WHERE id = $1`, b.ID)
			switch how {
			case "page deleted":
				err = e.s.DeletePage(e.ctx, ada, p.ID)
			case "page long gone", "no place":
				e.exec(`DELETE FROM appt_pages WHERE id = $1`, p.ID)
			}
			if err != nil {
				t.Fatal(err)
			}
			list, err := e.s.Bookings(e.ctx, ada)
			if got := one(t, "coming", list, err); got.JoinURL != link || got.Location != where || got.JoinState != "open" {
				t.Fatalf("coming: %+v", got)
			}
			e.now = b.End.Add(3 * time.Hour)
			if got := one(t, "past", e.past(ada), nil); got.JoinURL != link || got.Location != where || got.JoinState != "ended" {
				t.Fatalf("past: %+v", got)
			}
		})
	}
}

// The past comes newest first, a page at a time, over and cancelled
// together, each booking once, also where several start at one instant.
func TestPastBookingsPages(t *testing.T) {
	e := newEnv(t)
	ada, bo := e.user("ada", "Africa/Lagos"), e.user("bo", "Africa/Lagos")
	const n = 2*pastPage + 3
	for _, u := range []pim.User{ada, bo} {
		// Four at each start; every fourth is cancelled.
		e.exec(`INSERT INTO appt_bookings (owner_id, title, starts_at, ends_at, name, email, zone, status, token_hash, event_uid, event_uri)
			SELECT $1::bigint, 'T', $2::timestamptz - (g / 4) * interval '1 day', $2::timestamptz - (g / 4) * interval '1 day' + interval '30 minutes',
				'N' || g, 'n@hearth.test', 'UTC', CASE WHEN g % 4 = 3 THEN 'cancelled' ELSE 'booked' END,
				sha256(($1::bigint || '-' || g)::bytea), 'u' || $1::bigint || '-' || g, 'u.ics'
			FROM generate_series(0, $3::int - 1) g`, u.ID, testNow.Add(-24*time.Hour), n)
	}
	var seen []Booking
	after := ""
	for i, want := range []int{pastPage, pastPage, 3} {
		list, next, err := e.s.PastBookings(e.ctx, ada, after)
		if err != nil || len(list) != want || (next == "") != (i == 2) {
			t.Fatalf("page %d: %d bookings, next %q, %v", i, len(list), next, err)
		}
		seen, after = append(seen, list...), next
	}
	ids := map[int64]bool{}
	for i, b := range seen {
		ids[b.ID] = true
		if i > 0 && (b.Start.After(seen[i-1].Start) || b.Start.Equal(seen[i-1].Start) && b.ID >= seen[i-1].ID) {
			t.Fatalf("out of order at %d", i)
		}
	}
	if len(ids) != n || !slices.ContainsFunc(seen, func(b Booking) bool { return b.Status == "cancelled" }) {
		t.Fatalf("%d different bookings, want %d", len(ids), n)
	}
	for _, bad := range []string{"x", "1", "_", "1_x", "-5_1", fmt.Sprintf("%d_1", int64(1)<<62)} {
		if _, _, err := e.s.PastBookings(e.ctx, ada, bad); err == nil {
			t.Fatalf("cursor %q taken", bad)
		}
	}
}
