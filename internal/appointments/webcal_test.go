package appointments

import (
	"net/url"
	"strings"
	"testing"
)

// The web calendars' links say the title, the time in UTC and where to
// meet, on the booking's page and in its mail; the mails about a booking
// that is off, and a reminder, have none.
func TestWebCalendars(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	p := e.page(ada, nil)
	b, token, err := e.book(p, "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	links := calendarLinks("Office hours with Ada", "Room 4", "https://meet.example.net/abc", "", b.Start, b.End)
	if len(links) != 4 {
		t.Fatal(links)
	}
	for _, l := range links {
		u, err := url.Parse(l.URL)
		if err != nil || u.Scheme != "https" || strings.Contains(l.URL, "+") {
			t.Fatalf("%s: %v", l.URL, err)
		}
		all := u.Query().Encode()
		for _, want := range []string{"Office+hours+with+Ada", "Room+4", url.QueryEscape("https://meet.example.net/abc")} {
			if !strings.Contains(all, want) {
				t.Errorf("%s lacks %s", l.Label, want)
			}
		}
	}
	google, _ := url.Parse(links[0].URL)
	if got := google.Query().Get("dates"); got != "20261130T080000Z/20261130T083000Z" {
		t.Error(got)
	}
	outlook, _ := url.Parse(links[1].URL)
	if q := outlook.Query(); q.Get("startdt") != "2026-11-30T08:00:00Z" || q.Get("enddt") != "2026-11-30T08:30:00Z" {
		t.Error(q)
	}
	const said = "Add to Google Calendar: https://calendar.google.com/"
	e.jobs.run(t, kindMail)
	if m := e.mail.take()[0]; !strings.Contains(m.Text, said) || !strings.Contains(m.Text, "Add to Outlook.com: ") {
		t.Fatal(m.Text)
	}
	if html := bookingForm(e, "/p/booking/"+token, nil).Body.String(); strings.Count(html, `target="_blank" rel="noopener noreferrer"`) != 4 {
		t.Fatal(html)
	}
	if _, err := e.s.CancelByToken(e.ctx, token); err != nil {
		t.Fatal(err)
	}
	e.jobs.run(t, kindMail)
	if m := e.mail.take()[0]; strings.Contains(m.Text, said) {
		t.Fatal(m.Text)
	}
}
