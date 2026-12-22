package httpapi_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/appointments"
	"hearth/internal/auth/session"
	api "hearth/internal/conferenceapi"
	"hearth/internal/conferenceauth"
	"hearth/internal/conferences"
	"hearth/internal/config"
	"hearth/internal/db/store"
	"hearth/internal/pim"
	"hearth/internal/talk"
)

// Only OAuth and the external vendor are replaced. The app uses its own
// calendar, account, permission, signing, dispatch and private join paths.
type calendarVendor struct {
	conferenceauth.Client
	provider                 api.Provider
	resource                 api.Meeting
	creates, updates, closes atomic.Int32
	// refuse makes the provider turn down new meetings for good.
	refuse atomic.Bool
}

func (v *calendarVendor) Exchange(_ context.Context, cfg api.OAuthConfig, code, verifier string) (api.Tokens, error) {
	if v.provider != cfg.Provider || code != "fixture" || (cfg.Provider == api.Zoom) != (verifier == "") {
		return api.Tokens{}, api.ErrInvalid
	}
	return api.Tokens{AccessToken: "access-fixture", RefreshToken: "refresh-fixture", Expiry: time.Now().Add(time.Hour)}, nil
}

func (v *calendarVendor) Identity(_ context.Context, p api.Provider, token string) (api.Host, error) {
	if p != v.provider || token != "access-fixture" {
		return api.Host{}, api.ErrAuth
	}
	h := api.Host{Provider: p, UserID: "organiser", Email: "host@example.invalid"}
	if p != api.GoogleMeet {
		h.OrganizationID = "tenant"
	}
	return h, nil
}

func (v *calendarVendor) Create(_ context.Context, p api.Provider, token string, when api.Schedule) (api.Meeting, error) {
	if v.refuse.Load() || p != v.provider || token != "access-fixture" || when.Title != "Clinic" || !when.EndsAt.After(when.StartsAt) {
		return api.Meeting{}, api.ErrInvalid
	}
	v.creates.Add(1)
	return v.resource, nil
}

func (v *calendarVendor) Update(_ context.Context, p api.Provider, token, id string, when api.Schedule) (api.Meeting, error) {
	if p != v.provider || token != "access-fixture" || id != v.resource.ID || when.Title != "Moved" {
		return api.Meeting{}, api.ErrInvalid
	}
	v.updates.Add(1)
	m := v.resource
	if p == api.Zoom {
		m.JoinURL = ""
	}
	return m, nil
}

func (v *calendarVendor) Delete(_ context.Context, p api.Provider, token, id string) error {
	if p != v.provider || token != "access-fixture" || id != v.resource.ID {
		return api.ErrInvalid
	}
	v.closes.Add(1)
	return nil
}

func (v *calendarVendor) EndActiveConference(ctx context.Context, token, id string) error {
	return v.Delete(ctx, api.GoogleMeet, token, id)
}

func calendarGrant(t *testing.T, e *env, owner pim.User, vendor *calendarVendor) (*conferenceauth.Service, func() string) {
	t.Helper()
	ctx, p := t.Context(), vendor.provider
	sessions := e.app.Auth.Sessions()
	_, sess, err := sessions.Create(ctx, owner.ID, session.Full, session.SigninPassword, "127.0.0.1", "fixture", false)
	if err != nil {
		t.Fatal(err)
	}
	grants, err := conferenceauth.New(conferenceauth.Deps{Pool: e.app.Pool, KV: e.app.KV, Sessions: sessions, MasterKey: e.cfg.MasterKey, Registrations: e.cfg.Conferences, Client: vendor})
	if err != nil {
		t.Fatal(err)
	}
	connect := func() string {
		t.Helper()
		address, err := grants.Begin(ctx, sess, p)
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(address)
		if err != nil {
			t.Fatal("invalid provider sign-in URL")
		}
		conn, err := grants.Finish(ctx, sess, p, u.Query().Get("state"), "fixture")
		if err != nil {
			t.Fatal(err)
		}
		return conn.ID
	}
	return grants, connect
}

func TestConferenceCalendarAndAdmission(t *testing.T) {
	for p, resource := range map[api.Provider]api.Meeting{
		api.GoogleMeet: {ID: "spaces/Qwerty123", JoinURL: "https://meet.google.com/abc-defg-hij"},
		api.Zoom:       {ID: "98765432101", JoinURL: "https://us02web.zoom.us/j/98765432101?pwd=visitorPass"},
		api.Teams:      {ID: "Team_Meeting+1=", JoinURL: "https://teams.microsoft.com/meet/1234567890?p=visitorPass"},
		api.Webex:      {ID: "0123456789abcdef0123456789abcdef", JoinURL: "https://example.webex.com/example/j.php?MTID=m0123456789abcdef0123456789abcdef"},
	} {
		t.Run(string(p), func(t *testing.T) {
			ctx := t.Context()
			e := newEnv(t, func(c *config.Config) {
				c.Talk.Enabled = true
				c.Conferences = meetingRegistrations()
			})
			host, owner, _, events := meetingEditor(t, e)
			if e.app.ConferenceRooms == nil || e.app.Talk.CallsOn() {
				t.Fatal("incorrect app setup")
			}
			vendor := &calendarVendor{provider: p, resource: resource}
			grants, connect := calendarGrant(t, e, owner, vendor)
			worker, err := conferences.New(e.app.Pool, grants, e.cfg.MasterKey)
			if err != nil {
				t.Fatal(err)
			}
			id := connect()
			list := must(t, host.do("GET", meetingRoot, nil), 200)
			if list.body["scheduling"] != true || !bytes.Contains(list.raw, []byte(id)) {
				t.Fatal("grant missing")
			}
			day := time.Now().UTC().AddDate(0, 0, 9).Format("2006-01-02")
			which := pim.MeetingConferenceNew + string(p) + ":" + id
			in := map[string]any{"title": "Clinic", "start": day + "T09:00:00", "end": day + "T10:00:00", "timeZone": "UTC", "description": "Details", "talkMeeting": which}
			in["rrule"] = "FREQ=DAILY"
			must(t, host.do("POST", events, in), 422)
			delete(in, "rrule")
			in["end"] = in["start"]
			must(t, host.do("POST", events, in), 422)
			if p == api.Zoom || p == api.Webex {
				in["end"] = time.Now().UTC().AddDate(0, 0, 10).Format("2006-01-02") + "T09:01:00"
				must(t, host.do("POST", events, in), 422)
				in["start"], in["end"] = "2000-01-01T10:00:00", "2000-01-01T11:00:00"
				must(t, host.do("POST", events, in), 422)
			}
			in["start"], in["end"] = day+"T09:00:00", day+"T10:00:00"
			in["talkMeeting"] = pim.MeetingConferenceNew + string(p) + ":" + strings.Repeat("x", 43)
			must(t, host.do("POST", events, in), 409)
			in["talkMeeting"] = which
			checkCalendarRooms(t, e, owner.ID, 0, 0)
			// A second signed-in member cannot schedule with another member's id.
			e.user("another", false, "user")
			other := e.client()
			must(t, other.signin("another", pw), 200)
			cal := int64(must(t, other.do("GET", "/api/v1/pim/collections?kind=calendar", nil), 200).body["collections"].([]any)[0].(map[string]any)["id"].(float64))
			must(t, other.do("POST", fmt.Sprintf("/api/v1/pim/calendars/%d/events", cal), in), 409)
			event := must(t, host.do("POST", events, in), 201)
			token := event.body["talkMeeting"].(string)
			link := e.base + "/meet/" + token
			if len(token) != 22 || event.body["url"] != link || event.body["description"] != "Details\n\n"+pim.ConferenceLine(string(p), link) || vendor.creates.Load() != 0 {
				t.Fatal("bad invitation or synchronous create")
			}
			meet := "/api/v1/talk/meet/" + token
			guest := e.client()
			private := func(r resp) {
				t.Helper()
				for _, needle := range []string{id, resource.ID, resource.JoinURL, "access-fixture", "host@example.invalid", "visitorPass"} {
					if bytes.Contains(r.raw, []byte(needle)) {
						t.Fatal("private provider details disclosed")
					}
				}
			}
			private(event)
			view := func(state string) {
				t.Helper()
				r := must(t, guest.do("GET", meet, nil), 200)
				private(r)
				if r.body["provider"] != string(p) || r.body["providerState"] != state || r.body["calls"] != (state == "ready") || r.body["dialIn"] != nil || r.body["call"] != nil {
					t.Fatalf("unexpected %s state %v, wanted %s", p, r.body["providerState"], state)
				}
			}
			view("pending")
			if r := must(t, host.do("POST", meet+"/conference", nil), 409); r.code() != "conference_pending" {
				t.Fatal("pending resource released")
			}
			drain := func() {
				t.Helper()
				n, err := worker.Work(ctx, 8)
				if err != nil || n != 1 {
					t.Fatalf("worker handled %d requests: %v", n, err)
				}
			}
			drain()
			view("ready")
			must(t, guest.do("POST", meet+"/conference", nil), 401)
			name := must(t, guest.do("POST", meet+"/guest", map[string]string{"name": "Organiser"}), 200)
			identity := http.Header{"X-Talk-Guest": {name.body["token"].(string)}}
			guest.extra = identity
			if r := must(t, guest.do("POST", meet+"/conference", nil), 409); r.code() != "talk_meeting_lobby" {
				t.Fatal("no lobby")
			}
			lobby := must(t, host.do("GET", meet, nil), 200).body["waiting"].([]any)
			who := int64(lobby[0].(map[string]any)["who"].(float64))
			must(t, host.do("POST", meet+"/lobby", map[string]any{"who": []int64{who}, "admit": true}), 200)
			join := func(b *client) {
				t.Helper()
				if b == guest {
					b.extra = identity
				}
				r := b.do("POST", meet+"/conference", nil)
				if r.status != 200 || r.body["url"] != resource.JoinURL || r.header.Get("Cache-Control") != "private, no-store" || r.header.Get("Referrer-Policy") != "no-referrer" {
					t.Fatalf("unexpected join response %d or missing privacy headers", r.status)
				}
			}
			join(host)
			join(guest)
			update := func(ev map[string]any, status int) resp {
				t.Helper()
				return must(t, host.do("PUT", events+"/"+ev["uri"].(string), map[string]any{"event": ev, "etag": ev["etag"]}), status)
			}
			event.body["rrule"] = "FREQ=DAILY;COUNT=3"
			update(event.body, 422)
			delete(event.body, "rrule")
			event.body["title"], event.body["start"], event.body["end"] = "Moved", day+"T10:00:00", day+"T11:00:00"
			moved := update(event.body, 200)
			if moved.body["talkMeeting"] != token {
				t.Fatal("invitation changed on move")
			}
			view("pending")
			drain()
			join(guest)
			if vendor.creates.Load() != 1 || p != api.GoogleMeet && vendor.updates.Load() != 1 {
				t.Fatal("duplicate create or lost update")
			}
			moved.body["talkMeeting"] = ""
			removed := update(moved.body, 200)
			if bytes.Contains(removed.raw, []byte(link)) || removed.body["description"] != "Details" {
				t.Fatal("stale invitation remained")
			}
			must(t, guest.do("POST", meet+"/conference", nil), 410)
			drain()
			if vendor.closes.Load() != 1 {
				t.Fatal("cancellation did not reach provider")
			}
			// A disconnect inside the final admission check must take effect
			// before access is handed out, even with no vendor request in flight.
			next := must(t, host.do("POST", events, in), 201)
			token = next.body["talkMeeting"].(string)
			meet = "/api/v1/talk/meet/" + token
			drain()
			checks := 0
			got, err := e.app.Talk.JoinConference(ctx, token, func(ctx context.Context) (talk.Visitor, error) {
				checks++
				if checks == 2 {
					if err := grants.Disconnect(ctx, owner.ID, p, id); err != nil {
						return talk.Visitor{}, err
					}
				}
				return talk.Visitor{User: owner.ID}, nil
			})
			if got != "" || err == nil || checks != 2 {
				t.Fatal("admission outlived its grant")
			}
			if id == connect() {
				t.Fatal("replaced grant reused id")
			}
			view("unavailable")
			must(t, host.do("POST", meet+"/conference", nil), 409)
			row, err := store.New(e.app.Pool).TalkMeetingByToken(ctx, token)
			if err != nil || row.ConferenceConnectionID == nil || *row.ConferenceConnectionID != id {
				t.Fatal("implicit rebind")
			}
		})
	}
}

// An appointment can be in progress when the owner edits a private
// detail. The booking page title, time and room are unchanged.
func TestZoomBookingCalendarEdit(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t, func(c *config.Config) {
		c.Talk.Enabled = true
		c.Conferences = meetingRegistrations()
	})
	host, owner, cal, events := meetingEditor(t, e)
	_, connect := calendarGrant(t, e, owner, &calendarVendor{provider: api.Zoom})
	var week [7][]appointments.Span
	for i := range week {
		week[i] = []appointments.Span{{From: "08:00", To: "18:00"}}
	}
	a := e.app.Appointments
	page, err := a.CreatePage(ctx, owner, appointments.PageInput{Title: "Clinic", Active: true, CalendarID: cal.ID,
		Rules: appointments.Rules{Durations: []int{60}, Zone: "UTC", Weekly: week, Horizon: 30, Step: 30,
			ConferenceProvider: "zoom", ConferenceConnectionID: connect()}})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().AddDate(0, 0, 3).Truncate(24 * time.Hour).Add(9 * time.Hour)
	b, _, err := a.Book(ctx, page.Slug, appointments.BookInput{
		Start: start, Minutes: 60, Name: "Sam", Email: "sam@hearth.test", Zone: "UTC",
	})
	if err != nil {
		t.Fatal(err)
	}
	p := e.app.PIM
	original, err := p.GetEvent(ctx, owner, cal, b.EventURI, "")
	if err != nil || original.Title != "Clinic: Sam" || original.TalkMeeting == "" {
		t.Fatal("expected a private calendar title and a link", err)
	}
	// Age the scheduled item in the isolated calendar without waiting
	// three days. Its hook updates both the reservation and meeting.
	now := time.Now().UTC().Truncate(time.Minute)
	const wall = "2006-01-02T15:04:05"
	original.Start = now.Add(-15 * time.Minute).Format(wall)
	original.End = now.Add(45 * time.Minute).Format(wall)
	if _, err := p.UpdateEvent(ctx, owner, cal, b.EventURI, original.ETag, "", "", original); err != nil {
		t.Fatal(err)
	}
	path := events + "/" + b.EventURI
	m := must(t, host.do("GET", path, nil), 200).body
	m["color"] = "#224466"
	must(t, host.do("PUT", path, map[string]any{"event": m, "etag": m["etag"]}), 200)
	saved, err := store.New(e.app.Pool).TalkMeetingByToken(ctx, original.TalkMeeting)
	if err != nil || saved.Title != "Clinic" || !saved.StartsAt.Equal(now.Add(-15*time.Minute)) || saved.EndedAt != nil {
		t.Fatal("private edit changed the booked meeting", err)
	}
}
