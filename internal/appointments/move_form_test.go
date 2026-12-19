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
)

func bookingForm(e *env, path string, fields url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, path, nil)
	if fields != nil {
		r = httptest.NewRequest(http.MethodPost, path, strings.NewReader(fields.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, r)
	return w
}

func bookingMoveRevision(t *testing.T, e *env, path string) string {
	t.Helper()
	w := bookingForm(e, path, nil)
	body := w.Body.String()
	_, tail, ok := strings.Cut(body, `<input type="hidden" name="moveRevision" value="`)
	stamp, _, closed := strings.Cut(tail, `"`)
	if w.Code != 200 || !ok || !closed || len(stamp) != 43 || !strings.Contains(body, ">Move here</button>") {
		t.Fatal("expected a move form for the original slot")
	}
	return stamp
}

func TestBookingMoveStaleForm(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	p := e.page(ada, nil)
	b, token, err := e.book(p, "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	e.jobs.take(kindMail)
	first, second := lagos(t, "2026-11-30 10:00"), lagos(t, "2026-11-30 11:00")
	form := func(slot time.Time) string {
		return "/p/book/" + p.Slug + "/" + strconv.FormatInt(slot.Unix(), 10) + "?r=" + token
	}
	opened := bookingMoveRevision(t, e, form(first))
	stale, err := e.s.q.ApptBookingByToken(e.ctx, tokenHash(token))
	if err != nil {
		t.Fatal(err)
	}
	if opened != moveRevision(stale) || opened != bookingMoveRevision(t, e, form(second)) {
		t.Fatal("the form must name the original reservation independently of the proposed start")
	}
	send := url.Values{"moveRevision": {opened}}
	if w := bookingForm(e, form(second), send); w.Code != 303 {
		t.Fatalf("fresh move status %d", w.Code)
	}
	if w := bookingForm(e, form(first), send); w.Code != 409 || !strings.Contains(w.Body.String(), ErrBookingChanged.Message) ||
		strings.Contains(w.Body.String(), token) || strings.Contains(w.Body.String(), opened) {
		t.Fatal("stale tab submitted a move or revealed the booking link")
	}
	// A move that commits after form validation must also win the lock.
	if _, err := e.s.rescheduleBooking(e.ctx, token, stale, first); !errors.Is(err, ErrBookingChanged) {
		t.Fatal("accepted a superseded reservation under lock", err)
	}
	if got, _, err := e.s.BookingByToken(e.ctx, token); err != nil || got.ID != b.ID || !got.Start.Equal(second) || len(e.jobs.take(kindMail)) != 1 {
		t.Fatal("stale tab replaced a confirmed move or sent a second message", err)
	}
	// A form sent by an older client has the token but no revision.
	if w := bookingForm(e, form(first), url.Values{"tz": {"UTC"}}); w.Code != 303 {
		t.Fatalf("legacy move status %d", w.Code)
	}
	if got, _, err := e.s.BookingByToken(e.ctx, token); err != nil || !got.Start.Equal(first) {
		t.Fatal("legacy move failed", err)
	}
}

func TestBookingMoveInvalidLink(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	p, other := e.page(ada, nil), e.page(ada, nil)
	_, token, err := e.book(p, "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	slot := "/" + strconv.FormatInt(lagos(t, "2026-11-30 10:00").Unix(), 10)
	base := "/p/book/" + p.Slug
	stamp := bookingMoveRevision(t, e, base+slot+"?r="+token)
	// Supply a complete new-booking form too. An unusable change link
	// cannot fall back to a second reservation.
	fields := url.Values{"name": {"Bo"}, "email": {"bo@hearth.test"}, "q0": {"Project"}}
	refuse := func(path string, body url.Values) {
		t.Helper()
		w := bookingForm(e, path, body)
		if w.Code != 409 || strings.Contains(w.Body.String(), token) || strings.Contains(w.Body.String(), "<form") {
			t.Fatalf("invalid move link offered a booking or exposed its token, status %d", w.Code)
		}
	}
	for _, bad := range []string{"/p/book/" + other.Slug + "%s?r=" + token, base + "%s?r=unknown", base + "%s?r="} {
		refuse(strings.Replace(bad, "%s", "", 1), nil)
		refuse(strings.Replace(bad, "%s", slot, 1), fields)
	}
	if _, err := e.s.CancelByToken(e.ctx, token); err != nil {
		t.Fatal(err)
	}
	refuse(base+slot+"?r="+token, fields)
	fields.Set("moveRevision", stamp)
	refuse(base+slot, fields)
	refuse(base+slot+"?r="+token, fields)
	if rows, err := e.s.Bookings(e.ctx, ada); err != nil || len(rows) != 0 {
		t.Fatal("stale move created a new reservation", err)
	}
}

func TestBookingMoveRemovedSlot(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	p := e.page(ada, nil)
	b, token, err := e.book(p, "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	path := "/p/book/" + p.Slug + "/" + strconv.FormatInt(lagos(t, "2026-11-30 11:00").Unix(), 10) + "?r=" + token
	stamp := bookingMoveRevision(t, e, path)
	p.Rules.Weekly[time.Monday] = []Span{{"09:00", "10:00"}}
	if _, err := e.s.UpdatePage(e.ctx, ada, p.ID, PageInput{Title: p.Title, Slug: p.Slug, Active: true, CalendarID: p.CalendarID, Rules: p.Rules}); err != nil {
		t.Fatal(err)
	}
	w := bookingForm(e, path, url.Values{"moveRevision": {stamp}})
	if w.Code != 409 || !strings.Contains(w.Body.String(), "Choose another time") {
		t.Fatalf("withdrawn start status %d", w.Code)
	}
	if got, _, err := e.s.BookingByToken(e.ctx, token); err != nil || !got.Start.Equal(b.Start) {
		t.Fatal("withdrawn start changed the booking", err)
	}
}
