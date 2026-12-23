package httpapi_test

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"hearth/internal/appointments"
)

// A booking type says whether who books waits to be let in
// (Rules.VisitorsWait): the meeting's door follows it, the booking page and
// the booking say so, and the booking goes on saying what the meeting says
// now, not what the page says later.
func TestBookingVisitorsWait(t *testing.T) {
	e, _ := callsEnv(t)
	host, owner, cal, _ := meetingEditor(t, e)
	rules := appointments.Rules{Durations: []int{30}, Zone: "UTC", Horizon: 30, Step: 30, TalkMeeting: true, VisitorsWait: true}
	for d := range rules.Weekly {
		rules.Weekly[d] = []appointments.Span{{From: "00:00", To: "24:00"}}
	}
	input := func() appointments.PageInput {
		return appointments.PageInput{Title: "Consultation", Active: true, CalendarID: cal.ID, Rules: rules}
	}
	page, err := e.app.Appointments.CreatePage(t.Context(), owner, input())
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string) string {
		t.Helper()
		r, err := http.Get(e.base + path)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		if r.StatusCode != 200 {
			t.Fatalf("%s: %d", path, r.StatusCode)
		}
		return string(b)
	}
	days := 7
	book := func() (string, string) {
		t.Helper()
		days++
		b, token, err := e.app.Appointments.Book(t.Context(), page.Slug, appointments.BookInput{Start: time.Now().UTC().AddDate(0, 0, days).Truncate(time.Hour), Minutes: 30, Name: "Sam", Email: "sam@hearth.test", Zone: "UTC"})
		if err != nil {
			t.Fatal(err)
		}
		// The meeting is in the owner's list; who books gets only the page.
		for _, x := range must(t, host.do("GET", "/api/v1/appointments/bookings", nil), 200).body["bookings"].([]any) {
			if mine := x.(map[string]any); int64(mine["id"].(float64)) == b.ID {
				return "/api/v1/talk/meet/" + mine["meeting"].(string), "/p/booking/" + token
			}
		}
		t.Fatal("the booking is not in the owner's list")
		return "", ""
	}
	door := func(meet string) bool { return must(t, host.do("GET", meet, nil), 200).body["door"] == true }
	const told = "You wait at the link until"
	if !strings.Contains(get("/p/book/"+page.Slug), told) {
		t.Fatal("the booking page does not say it")
	}
	meet, booking := book()
	if door(meet) || !strings.Contains(get(booking), told) {
		t.Fatal("the meeting's door is open, or the booking does not say it")
	}
	guest := e.client()
	g := must(t, guest.do("POST", meet+"/guest", map[string]any{"name": "Sam"}), 200)
	ask := func(status int) resp {
		t.Helper()
		guest.extra = http.Header{"X-Talk-Guest": {g.body["token"].(string)}}
		return must(t, guest.do("POST", meet+"/call", map[string]any{"video": false}), status)
	}
	if r := ask(409); r.code() != "talk_meeting_lobby" {
		t.Fatalf("who booked: %s", r.code())
	}
	// The page changes: the next booking follows it, this one stays.
	rules.VisitorsWait = false
	in := input()
	in.Slug = page.Slug
	if _, err := e.app.Appointments.UpdatePage(t.Context(), owner, page.ID, in); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(get("/p/book/"+page.Slug), told) || !strings.Contains(get(booking), told) || door(meet) {
		t.Fatal("a change to the page changed what was booked, or did not reach the next visitor")
	}
	if next, theirs := book(); !door(next) || strings.Contains(get(theirs), told) {
		t.Fatal("a later booking still waits")
	}
	// The organiser opens the door on the meeting's page.
	must(t, host.do("PUT", meet+"/door", map[string]any{"open": true}), 200)
	if strings.Contains(get(booking), told) {
		t.Fatal("the booking says to wait at an open door")
	}
	ask(200)
}
