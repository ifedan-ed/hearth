package appointments

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"hearth/internal/pim"
)

// The owner clears an old event out of Calendar: the appointment was held,
// so the booking stays as it was and its visitor hears nothing.
func TestPastBookingEventDeleted(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	b, _, err := e.book(e.page(ada, nil), "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	e.jobs.take(kindMail)
	e.now = b.End.Add(24 * time.Hour)
	if err := e.p.DeleteObject(e.ctx, ada, e.calendar(ada), b.EventURI, pim.Put{Origin: "web"}); err != nil {
		t.Fatal(err)
	}
	if n := len(e.jobs.take(kindMail)); n != 0 {
		t.Fatalf("%d mails about an appointment that was held", n)
	}
	if got := one(t, "past", e.past(ada), nil); got.Status != "booked" {
		t.Fatalf("a held booking became %s", got.Status)
	}
}

// Once its time has passed, a booking is neither moved nor cancelled from
// the visitor's link, by the page or by a form left open.
func TestPastBookingStaysAsItWas(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	p := e.page(ada, nil)
	b, token, err := e.book(p, "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	self := "/p/booking/" + token
	form := renderedRevision(t, e, self+"?cancel=1", "moveRevision")
	if html := bookingForm(e, self, nil).Body.String(); !strings.Contains(html, ">Reschedule</a>") || !strings.Contains(html, ">Cancel</a>") {
		t.Fatal("a coming booking offers no change")
	}
	before := e.eventData(ada, b)
	e.jobs.take(kindMail)
	e.now = b.End.Add(time.Minute)

	for _, path := range []string{self, self + "?cancel=1"} {
		html := bookingForm(e, path, nil).Body.String()
		if strings.Contains(html, ">Reschedule</a>") || strings.Contains(html, ">Cancel</a>") || strings.Contains(html, "Cancel booking") {
			t.Errorf("%s offers a change to a booking that is over", path)
		}
	}
	if w := bookingForm(e, self+"/cancel", url.Values{"moveRevision": {form.Get("moveRevision")}}); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), errorText(ErrOver)) {
		t.Errorf("cancelling: %d", w.Code)
	}
	if w := bookingForm(e, "/p/book/"+p.Slug+"?r="+token, nil); w.Code != http.StatusConflict {
		t.Errorf("choosing another time: %d", w.Code)
	}
	if _, err := e.s.CancelByToken(e.ctx, token); !errors.Is(err, ErrOver) {
		t.Errorf("cancel: %v", err)
	}
	if _, err := e.s.Reschedule(e.ctx, token, lagos(t, "2026-12-01 09:00")); !errors.Is(err, ErrOver) {
		t.Errorf("move: %v", err)
	}
	if e.eventData(ada, b) != before || len(e.jobs.take(kindMail)) != 0 {
		t.Error("the event changed, or somebody was mailed")
	}
	if got := one(t, "past", e.past(ada), nil); got.Status != "booked" || !got.Start.Equal(b.Start) {
		t.Errorf("the record changed: %+v", got)
	}
}

// A booking whose page was deleted keeps its reminder when the owner moves
// the event.
func TestReminderAfterPageDeleted(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	p := e.page(ada, nil)
	b, _, err := e.book(p, "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.s.DeletePage(e.ctx, ada, p.ID); err != nil {
		t.Fatal(err)
	}
	data := e.eventData(ada, b)
	moved := strings.NewReplacer("20261130T090000", "20261201T100000", "20261130T093000", "20261201T103000").Replace(data)
	if _, _, err := e.p.PutObject(e.ctx, ada, e.calendar(ada), b.EventURI, []byte(moved), pim.Put{Origin: "web"}); err != nil {
		t.Fatal(err)
	}
	e.now = lagos(t, "2026-11-30 08:00")
	e.jobs.run(t, kindReminder)
	e.jobs.run(t, kindMail)
	e.mail.take()
	js := e.jobs.take(kindReminder)
	if len(js) != 1 || !js[0].at.Equal(lagos(t, "2026-12-01 09:00")) {
		t.Fatalf("planned for the new time: %+v", js)
	}
	e.now = js[0].at
	if err := e.jobs.kinds[kindReminder].Handler(e.ctx, js[0].payload); err != nil {
		t.Fatal(err)
	}
	e.jobs.run(t, kindMail)
	if ms := e.mail.take(); len(ms) != 1 || !strings.HasPrefix(ms[0].Subject, "Reminder:") {
		t.Fatalf("reminder: %+v", ms)
	}
}

// A disabled account's poll is closed to visitors, as its booking page is,
// and there again when the account is.
func TestPollOfDisabledAccount(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	_, p := planningPoll(t, e, ada, e.calendar(ada))
	path := "/p/poll/" + p.Token
	e.exec(`UPDATE users SET disabled_at = now() WHERE id = $1`, ada.ID)
	for _, form := range []url.Values{nil, {"name": {"Sam"}}} {
		if w := bookingForm(e, path, form); w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), p.Title) {
			t.Errorf("disabled: %d", w.Code)
		}
	}
	e.exec(`UPDATE users SET disabled_at = NULL WHERE id = $1`, ada.ID)
	if w := bookingForm(e, path, nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), p.Title) {
		t.Errorf("enabled again: %d", w.Code)
	}
}

// Lengths are counted in characters, as the fields and the table count
// them, whatever the script.
func TestLengthsInCharacters(t *testing.T) {
	o := offer{rules: Rules{Durations: []int{30}, Zone: "UTC", Questions: []Question{{Label: "Why?"}}}}
	in := func(name, answer int) *BookInput {
		return &BookInput{Minutes: 30, Name: strings.Repeat("王", name), Email: "sam@hearth.test", Answers: []string{strings.Repeat("ب", answer)}}
	}
	if err := in(200, 5000).clean(o); err != nil {
		t.Errorf("as long as the form allows: %v", err)
	}
	if in(201, 1).clean(o) == nil || in(1, 5001).clean(o) == nil {
		t.Error("longer than the form allows was taken")
	}
}
