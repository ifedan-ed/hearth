package httpapi_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"hearth/internal/appointments"
	"hearth/internal/config"
	"hearth/internal/db/store"
	"hearth/internal/jitsi"
	"hearth/internal/pim"
	"hearth/internal/talk"
)

const (
	jitsiOrigin = "https://meet.example.test"
	jitsiApp    = "hearth-app"
	jitsiSecret = "a synthetic jitsi app secret of 32+ bytes"
)

func jitsiEnv(t *testing.T) *env {
	t.Helper()
	return newEnv(t, func(c *config.Config) {
		c.Talk.Enabled = true
		c.Jitsi = config.Jitsi{URL: jitsiOrigin, AppID: jitsiApp, Secret: jitsiSecret}
	})
}

// jitsiClaims reads a join link: the room's address and its token.
func jitsiClaims(t *testing.T, link string) (string, jwt.MapClaims) {
	t.Helper()
	room, tok, ok := strings.Cut(link, "?jwt=")
	if !ok {
		t.Fatalf("no token in the join link")
	}
	var c jwt.MapClaims
	if _, err := jwt.ParseWithClaims(tok, &c, func(*jwt.Token) (any, error) { return []byte(jitsiSecret), nil },
		jwt.WithValidMethods([]string{"HS256"}), jwt.WithAudience("jitsi"), jwt.WithIssuer(jitsiApp), jwt.WithExpirationRequired()); err != nil {
		t.Fatal("token not signed for the server:", err)
	}
	return room, c
}

// TestJitsiCalendarAndJoin: an event with a Jitsi meeting keeps Hearth's
// link, each admitted person gets their own short-lived token for the
// one room, the organiser alone as moderator, and a move rotates the room.
func TestJitsiCalendarAndJoin(t *testing.T) {
	ctx := t.Context()
	e := jitsiEnv(t)
	if e.app.Jitsi == nil || e.app.Talk.CallsOn() {
		t.Fatal("want Jitsi without native calls")
	}
	owner := e.user("organiser", false, "user")
	e.setProfile("organiser", "Alex Organiser", "organiser@example.org")
	host, guest := e.client(), e.client()
	must(t, host.signin("organiser", pw), 200)
	choices := must(t, host.do("GET", "/api/v1/meeting-connections", nil), 200)
	pin := e.app.Jitsi.ConnectionID()
	if choices.body["jitsi"] != true || choices.body["jitsiConnectionId"] != pin || len(pin) != 64 {
		t.Fatal("configured server not offered")
	}
	cal := int64(must(t, host.do("GET", "/api/v1/pim/collections?kind=calendar", nil), 200).body["collections"].([]any)[0].(map[string]any)["id"].(float64))
	events := fmt.Sprintf("/api/v1/pim/calendars/%d/events", cal)
	day := time.Now().UTC().AddDate(0, 0, 2).Format(time.DateOnly)
	in := map[string]any{"title": "Seminar", "start": day + "T09:00:00", "end": day + "T10:00:00", "timeZone": "UTC", "description": "Draft.",
		"talkMeeting": pim.MeetingConferenceNew + "jitsi:" + pin}
	ev := must(t, host.do("POST", events, in), 201)
	tok := ev.body["talkMeeting"].(string)
	link := e.base + "/join/" + tok
	if ev.body["url"] != link || ev.body["description"] != "Draft.\n\n"+pim.ConferenceLine("jitsi", link) {
		t.Fatal("calendar invitation missing the provider or Hearth link")
	}
	q := store.New(e.app.Pool)
	room := func() string {
		t.Helper()
		m, err := q.TalkMeetingByToken(ctx, tok)
		if err != nil || m.JitsiConnectionID == nil || *m.JitsiConnectionID != pin || m.JitsiRoomID == nil || len(*m.JitsiRoomID) != 32 ||
			m.BigbluebuttonConnectionID != nil || m.ConferenceProvider != nil || m.EndsAt == nil || m.OwnerID != owner.ID {
			t.Fatal("missing scheduled Jitsi occurrence", err)
		}
		return *m.JitsiRoomID
	}
	first := room()
	meet := "/api/v1/talk/meet/" + tok
	view := must(t, guest.do("GET", meet, nil), 200)
	if view.body["provider"] != "jitsi" || view.body["providerState"] != "ready" || view.body["calls"] != true {
		t.Fatalf("wrong invitation view: %s", view.raw)
	}
	for _, private := range []string{jitsiSecret, pin, first} {
		if bytes.Contains(view.raw, []byte(private)) || bytes.Contains(ev.raw, []byte(private)) {
			t.Fatal("server details leaked into the invitation")
		}
	}
	must(t, guest.do("POST", meet+"/conference", nil), 401)
	g := must(t, guest.do("POST", meet+"/guest", map[string]string{"name": "Sam Guest"}), 200)
	identity := http.Header{"X-Talk-Guest": {g.body["token"].(string)}}
	guest.extra = identity
	if r := must(t, guest.do("POST", meet+"/conference", nil), 409); r.code() != "talk_meeting_lobby" {
		t.Fatal("guest did not wait for admission")
	}
	waiting, _ := must(t, host.do("GET", meet, nil), 200).body["waiting"].([]any)
	if len(waiting) != 1 {
		t.Fatal("organiser did not see the guest")
	}
	who := int64(waiting[0].(map[string]any)["who"].(float64))
	must(t, host.do("POST", meet+"/lobby", map[string]any{"admit": true, "who": []int64{who}}), 200)

	join := func(browser *client, room, name string, moderator bool) string {
		t.Helper()
		// extra lasts one request. A stale guest header never overrides
		// the signed-in organiser's account.
		browser.extra = identity
		r := browser.do("POST", meet+"/conference", nil)
		if r.status != 200 || r.header.Get("Cache-Control") != "private, no-store" || r.header.Get("Referrer-Policy") != "no-referrer" {
			t.Fatalf("join refused (%d) or unsafe browser link", r.status)
		}
		at, c := jitsiClaims(t, r.body["url"].(string))
		user := c["context"].(map[string]any)["user"].(map[string]any)
		exp, _ := c.GetExpirationTime()
		if at != jitsiOrigin+"/hearth-"+room || c["room"] != "hearth-"+room || c["sub"] != "meet.example.test" ||
			user["name"] != name || user["moderator"] != moderator || exp == nil || time.Until(exp.Time) > 6*time.Minute {
			t.Fatalf("wrong room, person or lifetime: %s %v", at, c)
		}
		return user["id"].(string)
	}
	hostID := join(host, first, "Alex Organiser", true)
	if guestID := join(guest, first, "Sam Guest (guest)", false); guestID == hostID || guestID == "" {
		t.Fatal("participants share an identity")
	}
	uri := events + "/" + ev.body["uri"].(string)
	ev.body["start"], ev.body["end"] = day+"T11:00:00", day+"T12:00:00"
	moved := must(t, host.do("PUT", uri, map[string]any{"event": ev.body, "etag": ev.body["etag"]}), 200)
	next := room()
	if moved.body["talkMeeting"] != tok || next == first {
		t.Fatal("move failed to keep the invitation and rotate the room")
	}
	join(host, next, "Alex Organiser", true)
	must(t, host.do("DELETE", uri, nil), 204)
	must(t, host.do("POST", meet+"/conference", nil), 410)
}

// TestJitsiAppointments: a booking page pins the server; a booking keeps
// it, and a replaced server never inherits the booking's meeting.
func TestJitsiAppointments(t *testing.T) {
	ctx := t.Context()
	e := jitsiEnv(t)
	user := e.user("organiser", false, "user")
	c := e.client()
	must(t, c.signin("organiser", pw), 200)
	cal := int64(must(t, c.do("GET", "/api/v1/pim/collections?kind=calendar", nil), 200).body["collections"].([]any)[0].(map[string]any)["id"].(float64))
	in := appointments.PageInput{Title: "Consultation", Active: true, CalendarID: cal, Rules: appointments.Rules{
		Zone: "UTC", Durations: []int{30}, Step: 30, Horizon: 30, ConferenceProvider: "jitsi",
	}}
	for i := range in.Rules.Weekly {
		in.Rules.Weekly[i] = []appointments.Span{{From: "00:00", To: "24:00"}}
	}
	if err := in.Rules.Check(); err != nil {
		t.Fatal(err)
	}
	page := must(t, c.do("POST", "/api/v1/appointments/pages", in), 201)
	pin := e.app.Jitsi.ConnectionID()
	if page.body["rules"].(map[string]any)["conferenceConnectionId"] != pin {
		t.Fatal("page did not pin the configured server")
	}
	start := time.Now().UTC().Truncate(time.Hour).Add(72 * time.Hour)
	a := e.app.Appointments
	b, token, err := a.Book(ctx, page.body["slug"].(string), appointments.BookInput{Start: start, Name: "Sam", Email: "sam@hearth.test", Minutes: 30, Zone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	row, err := store.New(e.app.Pool).ApptBookingByID(ctx, b.ID)
	if err != nil || row.Meeting == nil || row.JitsiConnectionID == nil || *row.JitsiConnectionID != pin || row.BigbluebuttonConnectionID != nil {
		t.Fatal("missing original booking binding", err)
	}
	// The booker can move it on the same server: the room rotates.
	m, err := store.New(e.app.Pool).TalkMeetingByToken(ctx, *row.Meeting)
	if err != nil || m.JitsiRoomID == nil {
		t.Fatal("booking without a Jitsi room", err)
	}
	if _, err := a.Reschedule(ctx, token, start.Add(time.Hour)); err != nil {
		t.Fatal("reschedule on the same server refused", err)
	}
	if moved, err := store.New(e.app.Pool).TalkMeetingByToken(ctx, *row.Meeting); err != nil || *moved.JitsiRoomID == *m.JitsiRoomID {
		t.Fatal("a move kept the old room", err)
	}
	other, err := jitsi.New("https://replacement.example.test", jitsiApp, jitsiSecret)
	if err != nil {
		t.Fatal(err)
	}
	for _, replacement := range []*jitsi.Service{nil, jitsi.Connect(other, e.app.Pool)} {
		changed := talk.New(talk.Deps{Pool: e.app.Pool, Origin: e.base, Jitsi: replacement, LiveKit: &talk.LiveKit{}})
		a.SetMeetings(changed)
		view, err := changed.MeetingFor(ctx, *row.Meeting, talk.Visitor{User: user.ID})
		if err != nil || view.Calls || view.Provider != "jitsi" || view.ProviderState != "unavailable" {
			t.Fatal("inactive server fell back to another call service", err)
		}
		if link, err := changed.JoinConference(ctx, *row.Meeting, func(context.Context) (talk.Visitor, error) {
			t.Fatal("attempted admission on a replacement server")
			return talk.Visitor{}, nil
		}); err == nil || link != "" {
			t.Fatal("replacement inherited an old invitation")
		}
		if _, err := a.Reschedule(ctx, token, start.Add(2*time.Hour)); !errors.Is(err, appointments.ErrMeetingUnavailable) {
			t.Fatal("rescheduled onto a replacement server", err)
		}
	}
	if _, err := a.CancelByToken(ctx, token); err != nil || readMeeting(t, e, *row.Meeting).ended == nil {
		t.Fatal("unavailable server prevented cancellation", err)
	}
}
