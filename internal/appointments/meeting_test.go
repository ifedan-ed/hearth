package appointments

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"hearth/internal/talk"
)

// fakeMeetings stands in for Talk's meetings: it records each meeting
// made with its times, and those ended.
type fakeMeetings struct {
	made  []fakeMeeting
	ended []string
	// dial is Talk's dial-in line for every meeting ("" without dial-in).
	dial string
}

type fakeMeeting struct {
	owner      int64
	title      string
	start, end time.Time
}

func (f *fakeMeetings) CreateMeeting(_ context.Context, owner int64, title string, start time.Time, end *time.Time) (talk.Meeting, error) {
	f.made = append(f.made, fakeMeeting{owner, title, start, *end})
	tok := strings.Repeat("m", 21) + string(rune('a'+len(f.made)))
	return talk.Meeting{Token: tok, Link: f.MeetingLink(tok)}, nil
}

func (f *fakeMeetings) EndMeetingOf(_ context.Context, _ int64, token string) error {
	f.ended = append(f.ended, token)
	return nil
}

func (f *fakeMeetings) MeetingLink(token string) string { return "https://hearth.test/meet/" + token }

func (f *fakeMeetings) MeetingDialIn(context.Context, string) string { return f.dial }

// A page with Talk meetings on: each booking gets its own, made for its
// times; the link is in the owner's event (with the token the calendar's
// hook follows), in the booker's mail and its invitation, and on the
// booking's page; the event and the mail still carry the page's own place.
// A page without the switch makes none.
func TestBookingTalkMeeting(t *testing.T) {
	e := newEnv(t)
	m := &fakeMeetings{}
	e.s.SetMeetings(m)
	ada := e.user("ada", "Africa/Lagos")
	p := e.page(ada, func(in *PageInput) { in.Rules.Link, in.Rules.TalkMeeting = "", true })
	b, token, err := e.book(p, "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.made) != 1 || m.made[0].owner != ada.ID || m.made[0].title != "Office hours: Sam" ||
		!m.made[0].start.Equal(b.Start) || !m.made[0].end.Equal(b.End) {
		t.Fatalf("meetings made: %+v", m.made)
	}
	tok := strings.Repeat("m", 21) + "b"
	link := m.MeetingLink(tok)
	data := e.eventData(ada, b)
	for _, want := range []string{"X-HEARTH-TALK-MEETING:" + tok, "URL:" + link, "Join the Talk meeting: " + link, "LOCATION:Room 4"} {
		if !strings.Contains(strings.ReplaceAll(data, "\r\n ", ""), want) {
			t.Fatalf("event lacks %q:\n%s", want, data)
		}
	}
	e.jobs.run(t, kindMail)
	mail := e.mail.take()[0]
	cal := strings.ReplaceAll(string(mail.Calendar), "\r\n ", "")
	if !strings.Contains(mail.Text, "Join: "+link) || !strings.Contains(mail.HTML, `href="`+link+`"`) ||
		!strings.Contains(cal, "Join the Talk meeting: "+link) || strings.Contains(cal, "X-HEARTH-TALK-MEETING") ||
		strings.Contains(mail.Text, "phone") || strings.Contains(cal, "phone") || strings.Contains(data, "phone") {
		t.Fatalf("mail:\n%s\n%s", mail.Text, cal)
	}
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/p/booking/"+token, nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `href="`+link+`"`) {
		t.Fatalf("booking page %d:\n%s", w.Code, w.Body.String())
	}
	// The cancellation mail offers no link to a meeting that ended.
	if _, err := e.s.CancelByToken(e.ctx, token); err != nil {
		t.Fatal(err)
	}
	e.jobs.run(t, kindMail)
	if c := e.mail.take()[0]; strings.Contains(c.Text, link) {
		t.Fatalf("cancel mail names the meeting:\n%s", c.Text)
	}

	// Without the switch: no meeting.
	q := e.page(ada, func(in *PageInput) { in.Title, in.Rules.TalkMeeting = "Walk-ins", false })
	if _, _, err := e.book(q, "2026-11-30 10:00", "Bo"); err != nil {
		t.Fatal(err)
	}
	if len(m.made) != 1 {
		t.Fatalf("a page without meetings made one: %+v", m.made)
	}
}

// With Talk's dial-in on, a booking's meeting carries how to join by
// phone: in the owner's event under the link, in the booker's mail as a
// fact and in its invitation's description.
func TestBookingTalkMeetingDialIn(t *testing.T) {
	e := newEnv(t)
	line := "Join by phone: +15550100000 (United States), PIN 123 456 789 then #"
	m := &fakeMeetings{dial: line}
	e.s.SetMeetings(m)
	ada := e.user("ada", "Africa/Lagos")
	p := e.page(ada, func(in *PageInput) { in.Rules.Link, in.Rules.TalkMeeting = "", true })
	b, _, err := e.book(p, "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	link := m.MeetingLink(strings.Repeat("m", 21) + "b")
	unfold := func(s string) string {
		return strings.NewReplacer("\r\n ", "", "\\n", "\n", "\\,", ",").Replace(s)
	}
	if data := unfold(e.eventData(ada, b)); !strings.Contains(data, "Join the Talk meeting: "+link+"\n"+line) {
		t.Fatalf("event lacks the dial-in line:\n%s", data)
	}
	e.jobs.run(t, kindMail)
	mail := e.mail.take()[0]
	if !strings.Contains(mail.Text, "By phone: +15550100000 (United States), PIN 123 456 789 then #") ||
		!strings.Contains(unfold(string(mail.Calendar)), "Join the Talk meeting: "+link+"\n"+line) {
		t.Fatalf("mail:\n%s\n%s", mail.Text, mail.Calendar)
	}
}
