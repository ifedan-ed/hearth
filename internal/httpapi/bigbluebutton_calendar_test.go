package httpapi_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/appointments"
	"hearth/internal/bigbluebutton"
	"hearth/internal/config"
	"hearth/internal/db/store"
	"hearth/internal/pim"
	"hearth/internal/talk"
)

const (
	bbbSecret = "synthetic-bigbluebutton-secret"
	bbbTitle  = "Project review"
	bbbName   = "Alex Organiser"
)

// The provider accepts only the room authorised by this test. Any calls
// on save, in the lobby or for a superseded invitation fail the test.
type calendarBBB struct {
	t                      *testing.T
	mu                     sync.Mutex
	room, hostID, leave    string
	duration               string
	active                 bool
	created, joined, ended int64
}

func (p *calendarBBB) expectRoom(room string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.active || room == p.room || len(room) != 32 {
		p.t.Fatal("old room still active or reused on a different occurrence")
	}
	p.room = room
}

func (p *calendarBBB) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	action, valid := strings.CutPrefix(r.URL.Path, "/bigbluebutton/api/")
	query, signature, ok := strings.Cut(r.URL.RawQuery, "&checksum=")
	sum := sha256.Sum256([]byte(action + query + bbbSecret))
	q := r.URL.Query()
	if !valid || r.Method != http.MethodGet || r.TLS == nil || !ok || signature != hex.EncodeToString(sum[:]) ||
		p.room == "" || q.Get("meetingID") != p.room || q.Has("password") || q.Has("moderatorPW") || q.Has("attendeePW") ||
		r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("X-CSRF-Token") != "" || r.Header.Get("X-Talk-Guest") != "" {
		p.t.Error("unexpected room, signature, password or forwarded browser credentials")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/xml")
	switch action {
	case "create":
		if p.active || q.Get("name") != bbbTitle || q.Get("maxParticipants") != "100" || q.Get("record") != "false" || q.Get("logoutURL") != p.leave {
			p.t.Error("duplicate create, incorrect room policy or way out", q.Get("logoutURL"))
		}
		p.created++
		p.active, p.duration = true, q.Get("duration")
	case "getMeetingInfo":
		if !p.active {
			fmt.Fprint(w, "<response><returncode>FAILED</returncode><messageKey>notFound</messageKey></response>")
			return
		}
	case "join":
		guest := p.joined == 1
		if !p.active || q.Get("redirect") != "false" || q.Get("createTime") != fmt.Sprint(1700000000000+p.created) ||
			q.Get("fullName") != bbbName+map[bool]string{true: " (guest)"}[guest] || len(q.Get("userID")) != 32 || q.Get("userID") == p.room || q.Get("userID") == p.hostID ||
			q.Get("role") != map[bool]string{true: "VIEWER", false: "MODERATOR"}[guest] || q.Has("guest") {
			p.t.Error("incorrect provider identity, role or session")
		}
		if !guest {
			p.hostID = q.Get("userID")
		}
		p.joined++
		fmt.Fprintf(w, "<response><returncode>SUCCESS</returncode><meeting_id>session-%d</meeting_id><session_token>browser-%d</session_token><url>https://%s/html5client/join?sessionToken=browser-%d</url></response>", p.created, p.joined, r.Host, p.joined)
		return
	case "end":
		if !p.active {
			p.t.Error("attempted to retire an inactive room")
		}
		p.ended++
		p.active = false
		fmt.Fprint(w, "<response><returncode>SUCCESS</returncode></response>")
		return
	default:
		p.t.Error("unexpected BigBlueButton request")
		w.WriteHeader(http.StatusNotFound)
		return
	}
	fmt.Fprintf(w, "<response><returncode>SUCCESS</returncode><meetingID>%s</meetingID><internalMeetingID>session-%d</internalMeetingID><createTime>%d</createTime><running>true</running></response>", p.room, p.created, 1700000000000+p.created)
}

func TestBigBlueButtonCalendarAndJoin(t *testing.T) {
	ctx := t.Context()
	api := &calendarBBB{t: t}
	provider := httptest.NewTLSServer(api)
	t.Cleanup(provider.Close)
	roots := x509.NewCertPool()
	roots.AddCert(provider.Certificate())
	bbb, err := bigbluebutton.NewWithRoots(provider.URL, bbbSecret, roots)
	if err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, func(c *config.Config) {
		c.Talk.Enabled = true
		c.BigBlueButton = bbb
	})
	if e.app.Talk.CallsOn() {
		t.Fatal("the test must run without native calls")
	}
	owner := e.user("organiser", false, "user")
	e.setProfile("organiser", bbbName, "organiser@example.org")
	host, guest := e.client(), e.client()
	must(t, host.signin("organiser", pw), 200)
	choices := must(t, host.do("GET", "/api/v1/meeting-connections", nil), 200)
	pin := bbb.ConnectionID()
	if choices.body["bigbluebutton"] != true || choices.body["bigbluebuttonConnectionId"] != pin {
		t.Fatal("configured provider not offered")
	}
	cal := int64(must(t, host.do("GET", "/api/v1/pim/collections?kind=calendar", nil), 200).body["collections"].([]any)[0].(map[string]any)["id"].(float64))
	events := fmt.Sprintf("/api/v1/pim/calendars/%d/events", cal)
	day := time.Now().UTC().AddDate(0, 0, 2).Format(time.DateOnly)
	in := map[string]any{"title": bbbTitle, "start": day + "T09:00:00", "end": day + "T10:00:00", "timeZone": "UTC", "description": "Draft.",
		"talkMeeting": pim.MeetingConferenceNew + "bigbluebutton:" + pin, "rrule": "FREQ=DAILY"}
	must(t, host.do("POST", events, in), 422)
	delete(in, "rrule")
	ev := must(t, host.do("POST", events, in), 201)
	tok := ev.body["talkMeeting"].(string)
	link := e.base + "/join/" + tok
	api.leave = link + "?left=1"
	if len(tok) != 22 || ev.body["url"] != link || ev.body["location"] != link || ev.body["description"] != "Draft.\n\n"+pim.ConferenceLine("bigbluebutton", link) {
		t.Fatal("calendar invitation missing the provider or Hearth link")
	}
	q := store.New(e.app.Pool)
	room := func() string {
		t.Helper()
		m, err := q.TalkMeetingByToken(ctx, tok)
		if err != nil || m.BigbluebuttonConnectionID == nil || *m.BigbluebuttonConnectionID != pin || m.BigbluebuttonRoomID == nil ||
			m.EndsAt == nil || m.ExpiresAt == nil || m.EndedAt != nil || m.OwnerID != owner.ID {
			t.Fatal("missing scheduled BigBlueButton occurrence", err)
		}
		return *m.BigbluebuttonRoomID
	}
	first := room()
	meet := "/api/v1/talk/meet/" + tok
	view := must(t, guest.do("GET", meet, nil), 200)
	if view.body["provider"] != "bigbluebutton" || view.body["providerState"] != "ready" || view.body["calls"] != true ||
		view.body["call"] != nil || view.body["dialIn"] != nil || view.body["organising"] != false {
		t.Fatal("wrong invitation view")
	}
	for _, private := range []string{bbbSecret, provider.URL, pin, first} {
		if bytes.Contains(view.raw, []byte(private)) || bytes.Contains(ev.raw, []byte(private)) {
			t.Fatal("provider details leaked into the invitation")
		}
	}
	must(t, host.do("POST", meet+"/call", map[string]any{"video": true}), 404)
	must(t, guest.do("POST", meet+"/conference", nil), 401)
	g := must(t, guest.do("POST", meet+"/guest", map[string]string{"name": bbbName}), 200)
	identity := http.Header{"X-Talk-Guest": {g.body["token"].(string)}}
	guest.extra = identity
	if r := must(t, guest.do("POST", meet+"/conference", nil), 409); r.code() != "talk_meeting_lobby" {
		t.Fatal("guest did not wait for admission")
	}
	lobby := must(t, host.do("GET", meet, nil), 200)
	waiting, _ := lobby.body["waiting"].([]any)
	if len(waiting) != 1 || lobby.body["organising"] != true {
		t.Fatal("organiser did not see the guest")
	}
	who := int64(waiting[0].(map[string]any)["who"].(float64))
	if who >= 0 {
		t.Fatal("expected a guest identity")
	}
	must(t, host.do("POST", meet+"/lobby", map[string]any{"admit": true, "who": []int64{who}}), 200)
	join := func(browser *client, n int) {
		t.Helper()
		// A stale guest header must never override the account of the
		// signed-in organiser. The guest chose the very same name.
		browser.extra = identity
		r := browser.do("POST", meet+"/conference", nil)
		want := fmt.Sprintf("%s/html5client/join?sessionToken=browser-%d", provider.URL, n)
		if r.status != 200 || r.body["url"] != want || r.header.Get("Cache-Control") != "private, no-store" || r.header.Get("Referrer-Policy") != "no-referrer" {
			t.Fatalf("join %d refused (%d) or unsafe browser link", n, r.status)
		}
	}
	api.expectRoom(first)
	join(host, 1)
	join(guest, 2)
	uri := events + "/" + ev.body["uri"].(string)
	ev.body["start"], ev.body["end"] = day+"T11:00:00", day+"T12:00:00"
	moved := must(t, host.do("PUT", uri, map[string]any{"event": ev.body, "etag": ev.body["etag"]}), 200)
	if moved.body["talkMeeting"] != tok || room() == first {
		t.Fatal("move failed to preserve the invitation and retire the old room")
	}
	if err := e.app.BigBlueButton.Cleanup(ctx); err != nil {
		t.Fatal(err)
	}
	// The organiser's limit is shorter than the time until the link stops.
	if _, err := e.app.Pool.Exec(ctx, `UPDATE users SET meeting_minutes = 75 WHERE id = $1`, owner.ID); err != nil {
		t.Fatal(err)
	}
	api.expectRoom(room())
	join(host, 3)
	if api.duration != "75" {
		t.Fatalf("BigBlueButton told %s minutes, want 75", api.duration)
	}
	must(t, host.do("DELETE", uri, nil), 204)
	must(t, host.do("POST", meet+"/conference", nil), 410)
	if err := e.app.BigBlueButton.Cleanup(ctx); err != nil {
		t.Fatal(err)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if api.created != 2 || api.joined != 3 || api.ended != 2 || api.active {
		t.Fatalf("created %d joined %d ended %d active %v", api.created, api.joined, api.ended, api.active)
	}
}

func TestBigBlueButtonAppointmentSettings(t *testing.T) {
	ctx := t.Context()
	bbb, err := bigbluebutton.New("https://original.private.invalid", bbbSecret)
	if err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, func(c *config.Config) { c.Talk.Enabled = true; c.BigBlueButton = bbb })
	user := e.user("organiser", false, "user")
	c := e.client()
	must(t, c.signin("organiser", pw), 200)
	cal := int64(must(t, c.do("GET", "/api/v1/pim/collections?kind=calendar", nil), 200).body["collections"].([]any)[0].(map[string]any)["id"].(float64))
	in := appointments.PageInput{Title: "Consultation", Active: true, CalendarID: cal, Rules: appointments.Rules{
		Zone: "UTC", Durations: []int{30}, Step: 30, Horizon: 30, ConferenceProvider: "bigbluebutton",
	}}
	for i := range in.Rules.Weekly {
		in.Rules.Weekly[i] = []appointments.Span{{From: "00:00", To: "24:00"}}
	}
	if err := in.Rules.Check(); err != nil {
		t.Fatal(err)
	}
	const pages = "/api/v1/appointments/pages"
	page := must(t, c.do("POST", pages, in), 201)
	if page.body["rules"].(map[string]any)["conferenceConnectionId"] != bbb.ConnectionID() {
		t.Fatal("page did not pin the configured server")
	}
	start := time.Now().UTC().Truncate(time.Hour).Add(72 * time.Hour)
	a := e.app.Appointments
	b, token, err := a.Book(ctx, page.body["slug"].(string), appointments.BookInput{Start: start, Name: "Sam", Email: "sam@hearth.test", Minutes: 30, Zone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	row, err := store.New(e.app.Pool).ApptBookingByID(ctx, b.ID)
	if err != nil || row.Meeting == nil || row.BigbluebuttonConnectionID == nil || *row.BigbluebuttonConnectionID != bbb.ConnectionID() {
		t.Fatal("missing original booking binding", err)
	}
	other, err := bigbluebutton.New("https://replacement.private.invalid", bbbSecret)
	if err != nil {
		t.Fatal(err)
	}
	for _, replacement := range []*bigbluebutton.Service{nil, bigbluebutton.Connect(other, e.app.Pool)} {
		changed := talk.New(talk.Deps{Pool: e.app.Pool, Origin: e.base, BigBlueButton: replacement, LiveKit: &talk.LiveKit{}})
		a.SetMeetings(changed)
		view, err := changed.MeetingFor(ctx, *row.Meeting, talk.Visitor{User: user.ID})
		if err != nil || view.Calls || view.Provider != "bigbluebutton" || view.ProviderState != "unavailable" {
			t.Fatal("inactive server fell back to another call service", err)
		}
		if link, err := changed.JoinConference(ctx, *row.Meeting, func(context.Context) (talk.Visitor, error) {
			t.Fatal("attempted admission on a replacement server")
			return talk.Visitor{}, nil
		}); err == nil || link != "" {
			t.Fatal("replacement inherited an old invitation")
		}
		if _, ok, err := a.BookingByToken(ctx, token); err != nil || ok {
			t.Fatal("booking offered to move to a new server", err)
		}
		if _, err := a.Reschedule(ctx, token, start.Add(time.Hour)); !errors.Is(err, appointments.ErrMeetingUnavailable) {
			t.Fatal("rescheduled onto a replacement server", err)
		}
	}
	if _, err := a.CancelByToken(ctx, token); err != nil || readMeeting(t, e, *row.Meeting).ended == nil {
		t.Fatal("unavailable server prevented cancellation", err)
	}
}
