package httpapi_test

import (
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/appointments"
	"hearth/internal/config"
	"hearth/internal/pim"
)

// The organiser opens and starts a booked meeting at any time before it
// is due, here three weeks early, leaves it and starts it again. A guest
// who is early too waits in the lobby, with the organiser there or not,
// until let in. For Talk and for plugNmeet. (An event's meeting with
// Google Meet, Zoom or Teams nine days early: TestConferenceCalendarAndAdmission.)
func TestBookedMeetingStartedEarly(t *testing.T) {
	t.Run("talk", func(t *testing.T) {
		e, _ := callsEnv(t)
		startedEarly(t, e, "call", func(p *appointments.Rules) { p.TalkMeeting = true }, func(host *client, meet string, r resp) {
			call := r.body["call"].(map[string]any)
			must(t, host.do("POST", fmt.Sprintf("%s/calls/%d/leave", meet, int64(call["id"].(float64))), nil), 200)
		})
	})
	t.Run("plugnmeet", func(t *testing.T) {
		var mu sync.Mutex
		session, active := 0, false
		notices := make(chan string, 4)
		provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			var req struct {
				Room   string `json:"room_id"`
				Admins bool   `json:"only_to_admins"`
				Notice struct {
					Text  string `json:"text"`
					Sound bool   `json:"with_sound"`
				} `json:"notification_msg"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			switch r.URL.Path {
			case "/auth/room/isRoomActive":
				fmt.Fprintf(w, `{"status":true,"is_active":%t}`, active)
			case "/auth/room/create":
				session++
				active = true
				fmt.Fprint(w, `{"status":true}`)
			case "/auth/room/getActiveRoomInfo":
				fmt.Fprintf(w, `{"status":true,"room":{"room_info":{"room_id":%q,"sid":"session-%d","is_running":1}}}`, req.Room, session)
			case "/auth/room/getJoinToken":
				fmt.Fprint(w, `{"status":true,"token":"ticket"}`)
			case "/auth/room/broadcastToRoom":
				if !active || !req.Admins || !req.Notice.Sound {
					t.Errorf("a notice to everyone, or to a closed room: %+v", req)
				}
				notices <- req.Notice.Text
				fmt.Fprint(w, `{"status":true,"msg":"success"}`)
			default:
				t.Errorf("unexpected provider request %s", r.URL.Path)
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(provider.Close)
		cfg := config.PlugNmeet{URL: provider.URL, Key: "meeting-account", Secret: strings.Repeat("x", 32), RootCAs: x509.NewCertPool()}
		cfg.RootCAs.AddCert(provider.Certificate())
		e := newEnv(t, func(c *config.Config) {
			c.Talk.Enabled = true
			c.PlugNmeet = cfg
		})
		startedEarly(t, e, "plugnmeet", func(p *appointments.Rules) { p.PlugNmeet = true }, func(host *client, meet string, _ resp) {
			// Someone who knocks while the organiser is inside is announced
			// there too, to moderators alone; before that, nothing was sent.
			mu.Lock()
			first := session == 1
			mu.Unlock()
			if first {
				late := e.client()
				g := must(t, late.do("POST", meet+"/guest", map[string]any{"name": "Dr: Kim"}), 200)
				late.extra = http.Header{"X-Talk-Guest": {g.body["token"].(string)}}
				must(t, late.do("POST", meet+"/plugnmeet", nil), 409)
				select {
				case text := <-notices:
					if text != "Dr  Kim (guest) is waiting. Let them in on the Hearth page" {
						t.Errorf("the notice: %q", text)
					}
				case <-time.After(10 * time.Second):
					t.Error("the organiser inside plugNmeet was not told")
				}
				must(t, host.do("POST", meet+"/lobby", map[string]any{"who": []int64{lastWaiting(t, host, meet)}, "admit": false}), 200)
			}
			// Everyone left: the provider closed the empty room.
			mu.Lock()
			defer mu.Unlock()
			active = false
		})
		if session != 2 {
			t.Fatalf("%d sessions, want the early one and a second", session)
		}
	})
}

// lastWaiting is who knocked last, as the organiser's page lists them.
func lastWaiting(t *testing.T, host *client, meet string) int64 {
	t.Helper()
	w := must(t, host.do("GET", meet, nil), 200).body["waiting"].([]any)
	return int64(w[len(w)-1].(map[string]any)["who"].(float64))
}

// startedEarly books a meeting three weeks ahead and joins it now by
// action; leave empties it again.
func startedEarly(t *testing.T, e *env, action string, kind func(*appointments.Rules), leave func(*client, string, resp)) {
	t.Helper()
	ctx := t.Context()
	host, owner, cal, _ := meetingEditor(t, e)
	guest := e.client()
	rules := appointments.Rules{Durations: []int{30}, Zone: "UTC", Horizon: 30, Step: 30}
	for d := range rules.Weekly {
		rules.Weekly[d] = []appointments.Span{{From: "00:00", To: "24:00"}}
	}
	kind(&rules)
	page, err := e.app.Appointments.CreatePage(ctx, owner, appointments.PageInput{Title: "Consultation", Active: true, CalendarID: cal.ID, Rules: rules})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().AddDate(0, 0, 21).Truncate(time.Hour)
	if _, _, err := e.app.Appointments.Book(ctx, page.Slug, appointments.BookInput{Start: start, Minutes: 30, Name: "Sam", Email: "sam@hearth.test", Zone: "UTC"}); err != nil {
		t.Fatal(err)
	}
	// The way in is the one in Bookings, also once the page is gone.
	must(t, host.do("DELETE", fmt.Sprintf("/api/v1/appointments/pages/%d", page.ID), nil), 204)
	b := must(t, host.do("GET", "/api/v1/appointments/bookings", nil), 200).body["bookings"].([]any)[0].(map[string]any)
	token, _ := b["meeting"].(string)
	// Only Talk's own meeting has the address its phone apps open.
	address := pim.MeetingPath("", action != "call")
	if b["joinState"] != "open" || b["joinUrl"] != e.base+address+token {
		t.Fatalf("booking: %v", b)
	}
	meet := "/api/v1/talk/meet/" + token
	body := map[string]any{"video": false}

	// Who booked comes straight in, unless the organiser shuts the door.
	if v := must(t, host.do("GET", meet, nil), 200).body; v["door"] != true {
		t.Fatalf("a booking's door: %v", v)
	}
	must(t, host.do("PUT", meet+"/door", map[string]any{"open": false}), 200)

	// The guest first, before the organiser: waits, and the organiser
	// hears of it once.
	g := must(t, guest.do("POST", meet+"/guest", map[string]any{"name": "Sam"}), 200)
	knock := func(status int) resp {
		t.Helper()
		guest.extra = http.Header{"X-Talk-Guest": {g.body["token"].(string)}}
		return must(t, guest.do("POST", meet+"/"+action, body), status)
	}
	if r := knock(409); r.code() != "talk_meeting_lobby" {
		t.Fatalf("an early guest: %s", r.code())
	}
	knock(409)
	told := func() map[string]any {
		t.Helper()
		var found []map[string]any
		for _, x := range must(t, host.do("GET", "/api/v1/notifications", nil), 200).body["items"].([]any) {
			if n := x.(map[string]any); n["link"] == address+token {
				found = append(found, n)
			}
		}
		if len(found) != 1 || found[0]["subject"] != "Sam (guest) is waiting to join "+fmt.Sprint(must(t, host.do("GET", meet, nil), 200).body["title"]) {
			t.Fatalf("the organiser heard: %v", found)
		}
		return found[0]
	}
	if n := told(); n["readAt"] != nil {
		t.Fatalf("read already: %v", n)
	}
	v := must(t, host.do("GET", meet, nil), 200).body
	if v["organising"] != true || v["calls"] != true || v["ended"] != false || (v["lobby"] != nil && v["lobby"] != "") || len(v["waiting"].([]any)) != 1 {
		t.Fatalf("the organiser's page: %v", v)
	}
	leave(host, meet, must(t, host.do("POST", meet+"/"+action, body), 200))
	// Started again, and still the guest waits until let in.
	must(t, host.do("POST", meet+"/"+action, body), 200)
	if r := knock(409); r.code() != "talk_meeting_lobby" {
		t.Fatalf("the guest beside the organiser: %s", r.code())
	}
	must(t, host.do("POST", meet+"/lobby", map[string]any{"admit": true}), 200)
	if n := told(); n["readAt"] == nil {
		t.Fatalf("still unread once let in: %v", n)
	}
	knock(200)

	// Past bookings are the owner's own, by the API too.
	must(t, host.do("POST", fmt.Sprintf("/api/v1/appointments/bookings/%d/cancel", int64(b["id"].(float64))), nil), 200)
	past := must(t, host.do("GET", "/api/v1/appointments/bookings/past", nil), 200).body
	gone := past["bookings"].([]any)[0].(map[string]any)
	if past["next"] != "" || gone["status"] != "cancelled" || gone["joinState"] != "ended" || gone["meeting"] != token {
		t.Fatalf("cancelled: %v", past)
	}
	must(t, host.do("GET", "/api/v1/appointments/bookings/past?after=nonsense", nil), 422)
	e.user("other", false, "user")
	other := e.client()
	must(t, other.signin("other", pw), 200)
	if n := len(must(t, other.do("GET", "/api/v1/appointments/bookings/past", nil), 200).body["bookings"].([]any)); n != 0 {
		t.Fatalf("%d of someone else's bookings", n)
	}
	must(t, e.client().do("GET", "/api/v1/appointments/bookings/past", nil), 401)
}
