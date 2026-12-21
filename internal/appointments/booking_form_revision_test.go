package appointments

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// Use the version the visitor received. A stale form must not reuse
// personal answers on whatever page happens to be at this address now.
func renderedRevision(t *testing.T, e *env, path, field string) url.Values {
	t.Helper()
	w := bookingForm(e, path, nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "<form") {
		t.Fatalf("no public form, status %d", w.Code)
	}
	out := url.Values{}
	if _, rest, ok := strings.Cut(w.Body.String(), "<input type=\"hidden\" name=\""+field+"\" value=\""); ok {
		v, _, ok := strings.Cut(rest, "\"")
		if !ok || len(v) != 43 {
			t.Fatal("invalid form revision")
		}
		out.Set(field, v)
	} else {
		t.Fatalf("no %s on the confirmation page", field)
	}
	return out
}

func TestBookingOldQuestionForm(t *testing.T) {
	e := newEnv(t)
	u := e.user("mina", "Africa/Lagos")
	p := e.page(u, nil)
	path := "/p/book/" + p.Slug + "/" + strconv.FormatInt(lagos(t, "2026-11-30 09:00").Unix(), 10)
	fields := renderedRevision(t, e, path, "pageRevision")
	fields.Set("name", "Visitor")
	fields.Set("email", "visitor@hearth.test")
	fields.Set("q0", "Private answer")
	in := PageInput{Slug: p.Slug, Title: p.Title, Active: true, CalendarID: p.CalendarID, Rules: p.Rules}
	in.Rules.Questions[0].Label = "Which team?"
	in.Rules.Durations = []int{60}
	if _, err := e.s.UpdatePage(e.ctx, u, p.ID, in); err != nil {
		t.Fatal(err)
	}
	w := bookingForm(e, path, fields)
	if w.Code != http.StatusConflict || strings.Contains(w.Body.String(), "Private answer") ||
		strings.Contains(w.Body.String(), "visitor@") || strings.Contains(w.Body.String(), "<form") ||
		!strings.Contains(w.Body.String(), "Choose another time") {
		t.Fatalf("old form reused or offered to resubmit a private answer, status %d", w.Code)
	}
	if b, err := e.s.Bookings(e.ctx, u); err != nil || len(b) != 0 || len(e.jobs.take(kindMail)) != 0 {
		t.Fatal("old form made a booking or queued an invitation", err)
	}
	current := renderedRevision(t, e, path, "pageRevision")
	fields.Set("pageRevision", current.Get("pageRevision"))
	fields.Set("q0", "Design")
	if w := bookingForm(e, path, fields); w.Code != http.StatusSeeOther {
		t.Fatalf("new form rejected, status %d", w.Code)
	}
}

func TestBookingAddressReused(t *testing.T) {
	e := newEnv(t)
	first := e.user("mina", "Africa/Lagos")
	next := e.user("jon", "Africa/Lagos")
	p := e.page(first, nil)
	path := "/p/book/" + p.Slug + "/" + strconv.FormatInt(lagos(t, "2026-11-30 09:00").Unix(), 10)
	old := renderedRevision(t, e, path, "pageRevision").Get("pageRevision")
	if err := e.s.DeletePage(e.ctx, first, p.ID); err != nil {
		t.Fatal(err)
	}
	e.page(next, func(in *PageInput) { in.Slug = p.Slug })
	current := renderedRevision(t, e, path, "pageRevision").Get("pageRevision")
	for _, versions := range [][]string{{old}, nil, {current, old}, {current, current}} {
		fields := url.Values{"name": {"Visitor"}, "email": {"visitor@hearth.test"}, "q0": {"Private answer"}, "pageRevision": versions}
		w := bookingForm(e, path, fields)
		if w.Code != http.StatusConflict || strings.Contains(w.Body.String(), "Private answer") || strings.Contains(w.Body.String(), "visitor@") {
			t.Fatalf("old or ambiguous answers were reused, status %d", w.Code)
		}
	}
	if b, err := e.s.Bookings(e.ctx, next); err != nil || len(b) != 0 || len(e.jobs.take(kindMail)) != 0 {
		t.Fatal("an old booking reached the new page owner", err)
	}
}

func TestBookingCancelStaleForm(t *testing.T) {
	e := newEnv(t)
	u := e.user("mina", "Africa/Lagos")
	p := e.page(u, nil)
	b, tok, err := e.book(p, "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	path := "/p/booking/" + tok
	fields := renderedRevision(t, e, path+"?cancel=1", "moveRevision")
	before, err := e.s.q.ApptBookingByID(e.ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	at := lagos(t, "2026-11-30 10:00")
	if _, err := e.s.Reschedule(e.ctx, tok, at); err != nil {
		t.Fatal(err)
	}
	e.jobs.take(kindMail)
	w := bookingForm(e, path+"/cancel", fields)
	if w.Code != http.StatusConflict || strings.Contains(w.Body.String(), tok) || strings.Contains(w.Body.String(), "<form") {
		t.Fatalf("old confirmation cancelled the new time, status %d", w.Code)
	}
	if _, err := e.s.cancel(e.ctx, before, false); !errors.Is(err, ErrBookingChanged) {
		t.Fatal("a change between checking the form and taking the owner lock was lost", err)
	}
	if got, _, err := e.s.BookingByToken(e.ctx, tok); err != nil || got.Status != "booked" || !got.Start.Equal(at) || len(e.jobs.take(kindMail)) != 0 {
		t.Fatal("stale cancellation had side effects", err)
	}
	fresh := renderedRevision(t, e, path+"?cancel=1", "moveRevision")
	v := fresh.Get("moveRevision")
	for _, versions := range [][]string{nil, {v, v}, {v, ""}} {
		if w := bookingForm(e, path+"/cancel", url.Values{"moveRevision": versions}); w.Code != http.StatusConflict {
			t.Fatalf("missing or ambiguous cancellation version, status %d", w.Code)
		}
	}
	for range 2 {
		if w := bookingForm(e, path+"/cancel", fresh); w.Code != http.StatusSeeOther {
			t.Fatalf("current or repeated cancellation status %d", w.Code)
		}
	}
	if len(e.jobs.take(kindMail)) != 1 {
		t.Fatal("cancellation did not send exactly once")
	}
}

func TestBookingStaleAfterRoundTrip(t *testing.T) {
	e := newEnv(t)
	u := e.user("mina", "Africa/Lagos")
	p := e.page(u, nil)
	b, tok, err := e.book(p, "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	path := "/p/book/" + p.Slug + "/" + strconv.FormatInt(lagos(t, "2026-11-30 11:00").Unix(), 10) + "?r=" + tok
	old := bookingMoveRevision(t, e, path)
	if _, err := e.s.Reschedule(e.ctx, tok, lagos(t, "2026-11-30 10:00")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Reschedule(e.ctx, tok, b.Start); err != nil {
		t.Fatal(err)
	}
	e.jobs.take(kindMail)
	if w := bookingForm(e, path, url.Values{"moveRevision": {old}}); w.Code != http.StatusConflict || len(e.jobs.take(kindMail)) != 0 {
		t.Fatalf("stale move after return to the first time, status %d", w.Code)
	}
}
