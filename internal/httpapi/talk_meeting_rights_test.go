package httpapi_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/appointments"
	"hearth/internal/audit"
)

// bookedMeeting is a booking page of the host's whose visitors wait (or
// not), and one booking on it by an account here ("Sam Booker"): the
// meeting's API address and who booked, signed in.
func bookedMeeting(t *testing.T, e *env, wait bool) (host *client, hostID int64, slug, meet string, booker *client) {
	t.Helper()
	host, owner, cal, _ := meetingEditor(t, e)
	// With an address of theirs, the event names who booked as attendee.
	e.setProfile("meetingowner", "Olivia Owner", "olivia@hearth.test")
	e.user("sam", false, "user")
	e.setProfile("sam", "Sam Booker", "sam@hearth.test")
	booker = e.client()
	must(t, booker.signin("sam", pw), 200)
	rules := appointments.Rules{Durations: []int{30}, Zone: "UTC", Horizon: 30, Step: 30, TalkMeeting: true, VisitorsWait: wait}
	for d := range rules.Weekly {
		rules.Weekly[d] = []appointments.Span{{From: "00:00", To: "24:00"}}
	}
	page, err := e.app.Appointments.CreatePage(t.Context(), owner, appointments.PageInput{Title: "Consultation", Active: true, CalendarID: cal.ID, Rules: rules})
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := e.app.Appointments.Book(t.Context(), page.Slug, appointments.BookInput{Start: time.Now().UTC().AddDate(0, 0, 8).Truncate(time.Hour),
		Minutes: 30, Name: "Sam Booker", Email: "sam@hearth.test", Zone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	var token string
	if err := e.app.Pool.QueryRow(t.Context(), `SELECT meeting FROM appt_bookings WHERE id = $1`, b.ID).Scan(&token); err != nil {
		t.Fatal(err)
	}
	return host, owner.ID, page.Slug, "/api/v1/talk/meet/" + token, booker
}

// Whoever booked is a visitor of the meeting, with an account here or
// without: they wait where visitors wait, and let nobody in.
func TestBookingMeetingBookerWaits(t *testing.T) {
	e, _ := callsEnv(t)
	host, _, _, meet, booker := bookedMeeting(t, e, true)
	if v := must(t, booker.do("GET", meet, nil), 200).body; v["admits"] != false || v["lobby"] != "ask" {
		t.Fatalf("who booked: admits %v, lobby %v", v["admits"], v["lobby"])
	}
	must(t, booker.do("POST", meet+"/call", map[string]any{"video": false}), 409)
	must(t, booker.do("POST", meet+"/lobby", map[string]any{"admit": true}), 403)
	must(t, host.do("POST", meet+"/lobby", map[string]any{"admit": true}), 200)
	must(t, booker.do("POST", meet+"/call", map[string]any{"video": false}), 200)
}

// A booking's meeting shows whoever has the link the booking page's title,
// never what the owner writes in their calendar.
func TestBookingMeetingTitle(t *testing.T) {
	e, _ := callsEnv(t)
	host, _, _, meet, _ := bookedMeeting(t, e, false)
	title := func() any { t.Helper(); return must(t, e.client().do("GET", meet, nil), 200).body["title"] }
	if got := title(); got != "Consultation" {
		t.Fatalf("title %v", got)
	}
	var uri string
	var calendar int64
	if err := e.app.Pool.QueryRow(t.Context(), `SELECT event_uri, calendar_id FROM appt_bookings`).Scan(&uri, &calendar); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/v1/pim/calendars/%d/events/%s", calendar, uri)
	ev := must(t, host.do("GET", path, nil), 200).body
	ev["title"] = "Consultation: Sam (private remark)"
	must(t, host.do("PUT", path, map[string]any{"event": ev, "etag": ev["etag"]}), 200)
	if got := title(); got != "Consultation" {
		t.Fatalf("title after the owner's change %v", got)
	}
}

// Once an organiser's account is disabled nobody joins their meetings, not
// even a guest who was in before, and their booking page is closed.
func TestMeetingOfDisabledOrganiser(t *testing.T) {
	e, _ := callsEnv(t)
	_, hostID, slug, meet, _ := bookedMeeting(t, e, false)
	guest := e.client()
	g := must(t, guest.do("POST", meet+"/guest", map[string]any{"name": "Gail"}), 200)
	join := func(status int) {
		t.Helper()
		guest.extra = http.Header{"X-Talk-Guest": {g.body["token"].(string)}}
		must(t, guest.do("POST", meet+"/call", map[string]any{"video": false}), status)
	}
	closed := func() bool {
		t.Helper()
		res, body := guest.raw("GET", "/p/book/"+slug, nil, nil)
		if res.StatusCode != 200 {
			t.Fatalf("booking page %d", res.StatusCode)
		}
		return strings.Contains(string(body), "Not taking bookings")
	}
	disable := func(on bool) {
		t.Helper()
		if err := e.app.Users.SetDisabled(t.Context(), audit.Actor{Name: "test"}, hostID, on); err != nil {
			t.Fatal(err)
		}
	}
	join(200)
	if closed() {
		t.Fatal("closed before")
	}
	disable(true)
	join(410)
	must(t, e.client().do("POST", meet+"/guest", map[string]any{"name": "Late"}), 410)
	if !closed() {
		t.Fatal("the booking page still takes bookings")
	}
	disable(false)
	join(200)
}

// Turning away reaches people who are already in: they leave the call,
// cannot come back, not with the ticket they had either, and an answer of
// 200 means that it happened.
func TestMeetingRemoveGuest(t *testing.T) {
	e, lk := callsEnv(t)
	host, hostID, _, meet, booker := bookedMeeting(t, e, true)
	guest := e.client()
	g := must(t, guest.do("POST", meet+"/guest", map[string]any{"name": "Gail"}), 200)
	ask := func(status int) resp {
		t.Helper()
		guest.extra = http.Header{"X-Talk-Guest": {g.body["token"].(string)}}
		return must(t, guest.do("POST", meet+"/call", map[string]any{"video": false}), status)
	}
	ask(409)
	var who int64
	if err := e.app.Pool.QueryRow(t.Context(), `SELECT -id FROM talk_guests`).Scan(&who); err != nil {
		t.Fatal(err)
	}
	decide := func(c *client, id int64, admit bool, status int) {
		t.Helper()
		must(t, c.do("POST", meet+"/lobby", map[string]any{"who": []int64{id}, "admit": admit}), status)
	}
	removed := func() int {
		lk.mu.Lock()
		defer lk.mu.Unlock()
		return len(slices.DeleteFunc(slices.Clone(lk.removed), func(s string) bool { return !strings.HasSuffix(s, fmt.Sprintf("/%d", who)) }))
	}
	decide(host, who, true, 200)
	call := num(t, ask(200).body, "call.id")
	hookAs(t, guest, lkSecret, "participant_joined", call, who)

	decide(booker, who, false, 403)
	decide(host, who-100, false, 409)
	decide(host, hostID, false, 409)
	decide(host, who, false, 200)
	if removed() != 1 {
		t.Fatalf("taken out of the call %d times", removed())
	}
	if r := ask(403); r.code() != "talk_meeting_turned_away" {
		t.Fatalf("asking again: %s", r.code())
	}
	hookAs(t, guest, lkSecret, "participant_joined", call, who)
	if removed() != 2 {
		t.Fatal("back in with the old ticket")
	}
	// The same visitor with a new token is somebody new, in the lobby.
	again := e.client()
	anew := must(t, again.do("POST", meet+"/guest", map[string]any{"name": "Gail"}), 200)
	again.extra = http.Header{"X-Talk-Guest": {anew.body["token"].(string)}}
	if r := must(t, again.do("POST", meet+"/call", map[string]any{"video": false}), 409); r.code() != "talk_meeting_lobby" {
		t.Fatalf("coming anew: %s", r.code())
	}
	// An open door does not let them back either.
	must(t, host.do("PUT", meet+"/door", map[string]any{"open": true}), 200)
	ask(403)
	// Someone who came straight in through it can be put out as well.
	must(t, booker.do("POST", meet+"/call", map[string]any{"video": false}), 200)
	var sam int64
	if err := e.app.Pool.QueryRow(t.Context(), `SELECT id FROM users WHERE username = 'sam'`).Scan(&sam); err != nil {
		t.Fatal(err)
	}
	hookAs(t, guest, lkSecret, "participant_joined", call, sam)
	decide(host, sam, false, 200)
	must(t, booker.do("POST", meet+"/call", map[string]any{"video": false}), 403)
}
