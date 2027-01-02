package appointments

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"hearth/internal/mail"
	"hearth/internal/pim"
	"hearth/internal/talk"
)

// clinic is a second calendar of u's, beside the one everyone has.
func (e *env) clinic(u pim.User) pim.Collection {
	e.t.Helper()
	e.calendar(u)
	c, err := e.p.CreateCollection(e.ctx, u, pim.NewCollection{Kind: pim.KindCalendar, Name: "Clinic", Components: []string{pim.CompEvent}})
	if err != nil {
		e.t.Fatal(err)
	}
	return c
}

func (e *env) mustBook(p Page, at, name string) (Booking, string) {
	e.t.Helper()
	b, tok, err := e.book(p, at, name)
	if err != nil {
		e.t.Fatal(err)
	}
	return b, tok
}

func (e *env) status(id int64) string {
	e.t.Helper()
	b, err := e.s.q.ApptBookingByID(e.ctx, id)
	if err != nil {
		e.t.Fatal(err)
	}
	return b.Status
}

// told delivers what is queued and answers the mails by their reader.
func (e *env) told() map[string][]mail.Message {
	e.t.Helper()
	e.jobs.run(e.t, kindMail)
	e.jobs.run(e.t, "pim.imip")
	out := map[string][]mail.Message{}
	for _, m := range e.mail.take() {
		out[m.To] = append(out[m.To], m)
	}
	return out
}

// Deleting a calendar cancels what is still to come in it, as deleting
// each event would, and nothing else.
func TestCalendarDeletedCancelsBookings(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	cal := e.clinic(ada)
	p := e.page(ada, func(in *PageInput) { in.CalendarID = cal.ID })
	elsewhere := e.page(ada, nil)

	past, _ := e.mustBook(p, "2026-11-30 09:00", "Past")
	first, _ := e.mustBook(p, "2026-12-01 09:00", "Sam")
	moved, tok := e.mustBook(p, "2026-12-01 10:00", "Mo")
	if _, err := e.s.Reschedule(e.ctx, tok, lagos(t, "2026-12-02 11:00")); err != nil {
		t.Fatal(err)
	}
	// Moved to another calendar by the owner: no longer this one's.
	away, _ := e.mustBook(p, "2026-12-01 11:00", "Kim")
	if _, err := e.p.MoveObject(e.ctx, ada, cal, away.EventURI, e.calendar(ada), ""); err != nil {
		t.Fatal(err)
	}
	other, _ := e.mustBook(elsewhere, "2026-12-03 09:00", "Lee")
	// One whose event is missing.
	bare, _ := e.mustBook(p, "2026-12-03 10:00", "Bo")
	if _, err := e.s.pool.Exec(e.ctx, "DELETE FROM pim_objects WHERE uri = $1", bare.EventURI); err != nil {
		t.Fatal(err)
	}

	e.now = lagos(t, "2026-11-30 12:00")
	e.told()
	if n, err := e.p.Upcoming(e.ctx, ada, cal.ID); err != nil || n != (pim.Upcoming{Bookings: 3}) {
		t.Fatalf("%+v to come, %v", n, err)
	}
	if err := e.p.DeleteCollection(e.ctx, ada, cal.ID); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		b    Booking
		want string
	}{{past, "booked"}, {first, "cancelled"}, {moved, "cancelled"}, {away, "booked"}, {other, "booked"}, {bare, "cancelled"}} {
		if got := e.status(c.b.ID); got != c.want {
			t.Errorf("%s: %s, want %s", c.b.Name, got, c.want)
		}
	}
	told := e.told()
	if len(told) != 3 {
		t.Fatalf("told %d people", len(told))
	}
	for _, to := range []string{"sam@hearth.test", "mo@hearth.test", "bo@hearth.test"} {
		ms := told[to]
		if len(ms) != 1 || ms[0].Subject != "Cancelled: Office hours with Ada" || ms[0].Method != "CANCEL" {
			t.Fatalf("%s was told %+v", to, ms)
		}
		// The page has no calendar now: no way to book again on it.
		if strings.Contains(ms[0].Text, "/p/book/") {
			t.Errorf("offered a page that takes no bookings: %s", ms[0].Text)
		}
	}
	if !strings.Contains(told["mo@hearth.test"][0].Text, "2 December 2026, 15:30") {
		t.Errorf("not the time it was moved to: %s", told["mo@hearth.test"][0].Text)
	}
	// Only the reminders of what stays still go out.
	e.jobs.run(t, kindReminder)
	e.jobs.run(t, kindMail)
	for _, m := range e.mail.take() {
		if m.To != "kim@hearth.test" && m.To != "lee@hearth.test" && m.To != "past@hearth.test" {
			t.Errorf("%s was reminded", m.To)
		}
	}
}

// A guest the owner added in Calendar hears too, and the booking's real
// meeting ends.
func TestCalendarDeletedTellsGuests(t *testing.T) {
	e := newEnv(t)
	live := talk.New(talk.Deps{Pool: e.s.pool, Origin: "https://hearth.test", LiveKit: &talk.LiveKit{}})
	e.s.SetMeetings(live)
	ada := e.user("ada", "Africa/Lagos")
	cal := e.clinic(ada)
	p := e.page(ada, func(in *PageInput) { in.CalendarID, in.Rules.Link, in.Rules.TalkMeeting = cal.ID, "", true })
	b, _ := e.mustBook(p, "2026-12-01 09:00", "Sam")
	ended, _ := e.mustBook(p, "2026-12-01 10:00", "Early")
	bare, _ := e.mustBook(p, "2026-12-01 11:00", "Bo")
	if _, err := e.s.pool.Exec(e.ctx, "DELETE FROM pim_objects WHERE uri = $1", bare.EventURI); err != nil {
		t.Fatal(err)
	}
	data := strings.Replace(e.eventData(ada, b), "END:VEVENT", "ATTENDEE:mailto:guest@elsewhere.test\r\nEND:VEVENT", 1)
	if _, _, err := e.p.PutObject(e.ctx, ada, cal, b.EventURI, []byte(data), pim.Put{Origin: "web"}); err != nil {
		t.Fatal(err)
	}
	// A booking whose meeting was ended is over: nobody hears of it again.
	if r, err := e.s.q.ApptBookingByID(e.ctx, ended.ID); err != nil {
		t.Fatal(err)
	} else if err := live.EndMeetingOf(e.ctx, ada.ID, *r.Meeting); err != nil {
		t.Fatal(err)
	}
	if got := e.told(); len(got["guest@elsewhere.test"]) != 1 {
		t.Fatalf("the guest was not invited: %v", got)
	}
	if err := e.p.DeleteCollection(e.ctx, ada, cal.ID); err != nil {
		t.Fatal(err)
	}
	told := e.told()
	if len(told) != 3 || len(told["bo@hearth.test"]) != 1 || len(told["sam@hearth.test"]) != 1 || len(told["guest@elsewhere.test"]) != 1 || told["guest@elsewhere.test"][0].Method != "CANCEL" {
		t.Fatalf("told %v", told)
	}
	// Also the meeting of the booking whose event was missing.
	for _, b := range []Booking{b, bare} {
		if r, err := e.s.q.ApptBookingByID(e.ctx, b.ID); err != nil {
			t.Fatal(err)
		} else if m, err := e.s.q.TalkMeetingByToken(e.ctx, *r.Meeting); err != nil || m.EndedAt == nil {
			t.Fatalf("%s's meeting is still open: %v", b.Name, err)
		}
	}
}

// A deletion that fails tells nobody and cancels nothing.
func TestCalendarNotDeletedTellsNobody(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	cal := e.calendar(ada)
	p := e.page(ada, nil)
	b, _ := e.mustBook(p, "2026-12-01 09:00", "Sam")
	e.told()
	quiet := func(why string) {
		t.Helper()
		if got := e.told(); len(got) != 0 || e.status(b.ID) != "booked" {
			t.Fatalf("%s: %s, told %v", why, e.status(b.ID), got)
		}
	}
	if err := e.p.DeleteCollection(e.ctx, ada, cal.ID); !errors.Is(err, pim.ErrLastOne) {
		t.Fatal(err)
	}
	quiet("the last calendar")
	e.clinic(ada)
	for _, q := range []string{
		"CREATE FUNCTION no_delete() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'injected'; END $$",
		"CREATE TRIGGER no_delete AFTER DELETE ON pim_collections FOR EACH ROW EXECUTE FUNCTION no_delete()",
	} {
		if _, err := e.s.pool.Exec(e.ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _, _ = e.s.pool.Exec(e.ctx, "DROP FUNCTION no_delete CASCADE") })
	if err := e.p.DeleteCollection(e.ctx, ada, cal.ID); err == nil {
		t.Fatal("deleted")
	}
	quiet("a failed deletion")
}

// A booking page may book into a calendar someone shares with its owner.
func TestSharedCalendarDeletedOrLeft(t *testing.T) {
	e := newEnv(t)
	ada, bo := e.user("ada", "Africa/Lagos"), e.user("bo", "Africa/Lagos")
	cal := e.clinic(bo)
	share := func() {
		if _, err := e.p.ShareWith(e.ctx, bo, cal.ID, "user", ada.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	share()
	p := e.page(ada, func(in *PageInput) { in.CalendarID = cal.ID })
	b, _ := e.mustBook(p, "2026-12-01 09:00", "Sam")
	e.told()
	// Leaving it deletes nothing.
	if n, err := e.p.Upcoming(e.ctx, ada, cal.ID); err != nil || n != (pim.Upcoming{Bookings: 0}) {
		t.Fatal(n, err)
	}
	if err := e.p.DeleteCollection(e.ctx, ada, cal.ID); err != nil {
		t.Fatal(err)
	}
	if got := e.told(); len(got) != 0 || e.status(b.ID) != "booked" {
		t.Fatalf("leaving a calendar: %s, told %v", e.status(b.ID), got)
	}
	share()
	if n, err := e.p.Upcoming(e.ctx, bo, cal.ID); err != nil || n != (pim.Upcoming{Bookings: 1}) {
		t.Fatal(n, err)
	}
	if err := e.p.DeleteCollection(e.ctx, bo, cal.ID); err != nil {
		t.Fatal(err)
	}
	if got := e.told()["sam@hearth.test"]; len(got) != 1 || !strings.HasSuffix(got[0].Subject, "with Ada") || e.status(b.ID) != "cancelled" {
		t.Fatalf("its owner deleted it: %s, told %v", e.status(b.ID), got)
	}
}

// Three hundred bookings, of which some mails cannot even be queued.
func TestCalendarDeletedWithManyBookings(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	cal := e.clinic(ada)
	p := e.page(ada, func(in *PageInput) { in.CalendarID = cal.ID })
	b, _ := e.mustBook(p, "2026-12-01 09:00", "Sam")
	e.told()
	for _, q := range []string{
		`INSERT INTO pim_objects (collection_id, uri, uid, etag, component, data, size, first_start, last_end, title)
		 SELECT collection_id, uid || '-' || i || '.ics', uid || '-' || i, etag || i, component, replace(data, uid, uid || '-' || i), size, first_start, last_end, title
		 FROM pim_objects, generate_series(1, 299) i WHERE uri = $1`,
		`INSERT INTO appt_bookings (page_id, owner_id, title, starts_at, ends_at, name, email, zone, token_hash, event_uid, calendar_id, event_uri)
		 SELECT page_id, owner_id, title, starts_at + i * interval '1 hour', ends_at + i * interval '1 hour', name, 'v' || i || '@hearth.test', zone,
		        sha256(i::text::bytea), event_uid || '-' || i, calendar_id, event_uid || '-' || i || '.ics'
		 FROM appt_bookings, generate_series(1, 299) i WHERE event_uri = $1`,
	} {
		if tag, err := e.s.pool.Exec(e.ctx, q, b.EventURI); err != nil || tag.RowsAffected() != 299 {
			t.Fatal(tag, err)
		}
	}
	mails := 0
	e.jobs.refuse = func(kind string) error {
		if kind != kindMail {
			return nil
		}
		if mails++; mails%3 == 0 {
			return errors.New("injected")
		}
		return nil
	}
	start := time.Now()
	if err := e.p.DeleteCollection(e.ctx, ada, cal.ID); err != nil {
		t.Fatal(err)
	}
	t.Logf("deleted with 300 bookings in %s", time.Since(start))
	var left int
	if err := e.s.pool.QueryRow(e.ctx, "SELECT count(*) FROM appt_bookings WHERE status = 'booked'").Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d left booked, %v", left, err)
	}
	if got := e.told(); mails != 300 || len(got) != 200 {
		t.Fatalf("%d mails tried, %d people told", mails, len(got))
	}
}

// A page whose calendar is gone offers no times, refuses what was already
// on someone's screen, and tells its owner.
func TestPageWithoutItsCalendar(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	cal := e.clinic(ada)
	p := e.page(ada, func(in *PageInput) { in.CalendarID = cal.ID })
	if err := e.p.DeleteCollection(e.ctx, ada, cal.ID); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/p/book/"+p.Slug, nil))
	if !strings.Contains(w.Body.String(), "Not taking bookings") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	at := lagos(t, "2026-12-01 09:00")
	form := url.Values{"name": {"Sam"}, "email": {"sam@hearth.test"}, "a0": {"The plan"}}
	r := httptest.NewRequest(http.MethodPost, "/p/book/"+p.Slug+"/"+strconv.FormatInt(at.Unix(), 10), strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	e.mux.ServeHTTP(httptest.NewRecorder(), r)
	if _, _, err := e.book(p, "2026-12-01 09:00", "Sam"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("booked into nothing: %v", err)
	}
	var n int
	if err := e.s.pool.QueryRow(e.ctx, "SELECT count(*) FROM appt_bookings").Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d bookings, %v", n, err)
	}
	if ps, err := e.s.Pages(e.ctx, ada); err != nil || len(ps) != 1 || ps[0].CalendarID != 0 || !ps[0].Active {
		t.Fatalf("%+v %v", ps, err)
	}
}

// A page whose calendar is no longer shared with its owner, or only to
// read, offers no times and says so to its owner, until it is shared again.
func TestPageOfUnsharedCalendar(t *testing.T) {
	e := newEnv(t)
	ada, bo := e.user("ada", "Africa/Lagos"), e.user("bo", "Africa/Lagos")
	cal := e.clinic(bo)
	share := func(writable bool) {
		t.Helper()
		if _, err := e.p.ShareWith(e.ctx, bo, cal.ID, "user", ada.ID, writable); err != nil {
			t.Fatal(err)
		}
	}
	share(true)
	p := e.page(ada, func(in *PageInput) { in.CalendarID = cal.ID })
	check := func(when string, want bool) {
		t.Helper()
		o, err := e.s.offerBySlug(e.ctx, p.Slug)
		if err != nil || o.bookable() != want {
			t.Errorf("%s: bookable %v, %v", when, o.bookable(), err)
		}
		pages, err := e.s.Pages(e.ctx, ada)
		if err != nil || len(pages) != 1 || (pages[0].CalendarID != 0) != want {
			t.Errorf("%s: the owner sees %+v, %v", when, pages, err)
		}
	}
	check("shared", true)
	share(false)
	check("read only", false)
	if err := e.p.DeleteCollection(e.ctx, ada, cal.ID); err != nil {
		t.Fatal(err)
	}
	check("not shared", false)
	share(true)
	check("shared again", true)
}
