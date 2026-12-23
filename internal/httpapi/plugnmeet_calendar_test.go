package httpapi_test

import (
	"bytes"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"hearth/internal/appointments"
	"hearth/internal/config"
	"hearth/internal/db/store"
	"hearth/internal/pim"
	"hearth/internal/plugnmeet"
	"hearth/internal/talk"
)

// Calendar and booking operations exercise their real hooks. No provider
// call or host credential belongs on either reservation's save path.
func meetingCalendarEnv(t *testing.T, mods ...func(*config.PlugNmeet)) *env {
	t.Helper()
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("provider contacted without an authorised join")
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(provider.Close)
	cfg := config.PlugNmeet{URL: provider.URL, Key: "meeting-account", Secret: strings.Repeat("x", 32), RootCAs: x509.NewCertPool()}
	cfg.RootCAs.AddCert(provider.Certificate())
	for _, mod := range mods {
		mod(&cfg)
	}
	return newEnv(t, func(c *config.Config) {
		c.Talk = config.Talk{Enabled: true, SealedCopyDefault: true, Calls: config.Calls{URL: "wss://calls.example.test", APIURL: provider.URL, Key: lkKey, Secret: lkSecret}}
		c.PlugNmeet = cfg
	})
}

func TestPlugNmeetCalendarAndBooking(t *testing.T) {
	ctx := t.Context()
	e := meetingCalendarEnv(t)
	cfg := e.cfg.PlugNmeet
	q := store.New(e.app.Pool)
	acct := e.user("calendarowner", false, "user")
	owner, err := e.app.PIM.UserByID(ctx, acct.ID)
	if err != nil {
		t.Fatal(err)
	}
	c := e.client()
	must(t, c.signin("calendarowner", pw), 200)
	boot := must(t, c.do("GET", "/api/v1/auth/me", nil), 200).body
	pages := must(t, c.do("GET", "/api/v1/appointments/pages", nil), 200).body
	for _, options := range []map[string]any{boot, pages} {
		if options["talkMeetings"] != true || options["plugNmeet"] != true {
			t.Fatal("missing configured meeting choices")
		}
	}
	cal := int64(must(t, c.do("GET", "/api/v1/pim/collections?kind=calendar", nil), 200).body["collections"].([]any)[0].(map[string]any)["id"].(float64))
	events := fmt.Sprintf("/api/v1/pim/calendars/%d/events", cal)
	day := time.Now().UTC().AddDate(0, 0, 9).Format("2006-01-02")
	in := map[string]any{"title": "Project planning", "start": day + "T09:00:00", "end": day + "T10:00:00", "timeZone": "UTC", "description": "Draft notes.", "talkMeeting": pim.MeetingPlugNmeetNew, "rrule": "FREQ=WEEKLY"}
	must(t, c.do("POST", events, in), 422)
	delete(in, "rrule")
	in["end"] = in["start"]
	must(t, c.do("POST", events, in), 422)
	in["end"] = day + "T10:00:00"

	// Write permission on a shared calendar does not authorise using a
	// provider account to create a room there. A plain event still works.
	editor := e.user("calendareditor", false, "user")
	d := e.client()
	must(t, d.signin("calendareditor", pw), 200)
	must(t, c.do("POST", fmt.Sprintf("/api/v1/pim/collections/%d/shares", cal),
		map[string]any{"type": "user", "withId": editor.ID, "writable": true}), 200)
	must(t, d.do("POST", events, in), 422)
	plain := must(t, d.do("POST", events, map[string]any{"title": "Notes", "start": in["start"], "end": in["end"], "timeZone": "UTC"}), 201).body
	plain["talkMeeting"] = pim.MeetingPlugNmeetNew
	must(t, d.do("PUT", events+"/"+plain["uri"].(string), map[string]any{"event": plain, "etag": plain["etag"]}), 422)
	var count int
	if err := e.app.Pool.QueryRow(ctx, "SELECT count(*) FROM talk_meetings WHERE owner_id IN ($1, $2)", owner.ID, editor.ID).Scan(&count); err != nil || count != 0 {
		t.Fatal("refused meeting created a reservation", count, err)
	}

	ev := must(t, c.do("POST", events, in), 201)
	tok := ev.body["talkMeeting"].(string)
	link := e.base + "/join/" + tok
	if len(tok) != 22 || ev.body["url"] != link || ev.body["location"] != link || ev.body["description"] != "Draft notes.\n\n"+pim.PlugNmeetLine(link) ||
		bytes.Contains(ev.raw, []byte(cfg.URL)) || bytes.Contains(ev.raw, []byte(cfg.Key)) {
		t.Fatal("unsafe or missing calendar invitation")
	}
	room := func(token string) string {
		t.Helper()
		m, err := q.TalkMeetingByToken(ctx, token)
		if err != nil || m.PlugnmeetRoomID == nil || m.PlugnmeetConnectionID == nil ||
			*m.PlugnmeetConnectionID != e.app.PlugNmeet.ConnectionID() || len(*m.PlugnmeetRoomID) != 32 || m.EndsAt == nil || m.ExpiresAt == nil || m.EndedAt != nil {
			t.Fatal("missing external occurrence", err)
		}
		return *m.PlugnmeetRoomID
	}
	original := room(tok)
	meet := "/api/v1/talk/meet/" + tok
	view := must(t, c.do("GET", meet, nil), 200).body
	if view["provider"] != "plugnmeet" || view["call"] != nil || view["dialIn"] != nil || view["calls"] != true {
		t.Fatal("wrong meeting service")
	}
	must(t, c.do("POST", meet+"/call", map[string]any{"video": true}), 404)
	must(t, e.client().do("POST", meet+"/plugnmeet", nil), 401)
	update := func(event map[string]any, status int) map[string]any {
		t.Helper()
		return must(t, c.do("PUT", events+"/"+event["uri"].(string), map[string]any{"event": event, "etag": event["etag"]}), status).body
	}
	ev.body["rrule"] = "FREQ=DAILY;COUNT=3"
	update(ev.body, 422)
	delete(ev.body, "rrule")
	ev.body["end"] = ev.body["start"]
	update(ev.body, 422)
	if room(tok) != original {
		t.Fatal("refused edit rotated a live room")
	}
	ev.body["start"], ev.body["end"] = day+"T10:00:00", day+"T11:00:00"
	moved := update(ev.body, 200)
	if moved["talkMeeting"] != tok || room(tok) == original {
		t.Fatal("reschedule did not preserve the link and change the room")
	}
	moved["talkMeeting"] = ""
	removed := update(moved, 200)
	if removed["url"] != nil || removed["location"] != nil || removed["description"] != "Draft notes." || readMeeting(t, e, tok).ended == nil {
		t.Fatal("removing the invitation did not retire the external session")
	}
	must(t, c.do("POST", meet+"/plugnmeet", nil), 410)

	var week [7][]appointments.Span
	for d := range week {
		week[d] = []appointments.Span{{From: "00:00", To: "24:00"}}
	}
	pageIn := appointments.PageInput{Title: "Consultation", Active: true, CalendarID: cal,
		Rules: appointments.Rules{Durations: []int{30}, Zone: "UTC", Weekly: week, Horizon: 30, Step: 30, PlugNmeet: true}}
	a := e.app.Appointments
	page, err := a.CreatePage(ctx, owner, pageIn)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Truncate(time.Hour).Add(72 * time.Hour)
	b, secret, err := a.Book(ctx, page.Slug, appointments.BookInput{Start: at, Minutes: 30, Name: "Sam", Email: "sam@hearth.test", Zone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	saved, err := q.ApptBookingByID(ctx, b.ID)
	if err != nil || saved.Meeting == nil || saved.PlugnmeetConnectionID == nil || *saved.PlugnmeetConnectionID != e.app.PlugNmeet.ConnectionID() {
		t.Fatal("booking missing its own provider", err)
	}
	bt := *saved.Meeting
	checkTitle := func() {
		t.Helper()
		m, err := q.TalkMeetingByToken(ctx, bt)
		if err != nil || m.Title != page.Title {
			t.Fatal("external meeting must use only the public page title", err)
		}
	}
	checkTitle()
	before := room(bt)
	pageIn.Slug = page.Slug
	pageIn.Rules.PlugNmeet, pageIn.Rules.TalkMeeting = false, true
	if _, err := a.UpdatePage(ctx, owner, page.ID, pageIn); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Reschedule(ctx, secret, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if bt == tok || room(bt) == before || !readMeeting(t, e, bt).starts.Equal(at.Add(time.Hour)) {
		t.Fatal("moved booking lost its selected provider")
	}
	checkTitle()
	// Switching accounts on the same origin cannot adopt this booking.
	client, err := plugnmeet.New(cfg.URL, "new-account", cfg.Secret)
	if err != nil {
		t.Fatal(err)
	}
	changed := talk.New(talk.Deps{Pool: e.app.Pool, Origin: e.base, PlugNmeet: plugnmeet.Connect(client, e.app.Pool), LiveKit: &talk.LiveKit{}})
	a.SetMeetings(changed)
	if _, ok, err := a.BookingByToken(ctx, secret); err != nil || ok {
		t.Fatal("booker was offered a different account", err)
	}
	if _, err := a.Reschedule(ctx, secret, at.Add(2*time.Hour)); !errors.Is(err, appointments.ErrMeetingUnavailable) {
		t.Fatalf("reschedule after account change: %v", err)
	}
	v, err := changed.MeetingFor(ctx, bt, talk.Visitor{User: owner.ID})
	if err != nil || v.Calls || v.Provider != "plugnmeet" {
		t.Fatal("account change caused a silent fallback", err)
	}
	if _, err := a.CancelByToken(ctx, secret); err != nil || readMeeting(t, e, bt).ended == nil {
		t.Fatal("booker could not cancel after account change", err)
	}
}
