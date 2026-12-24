package httpapi_test

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/db/store"
)

// TestPlugNmeetJoin exercises the browser routes and the signed provider
// API without a LiveKit installation. The visitor deliberately chooses
// the organiser's display name and must still wait and join as a guest.
func TestPlugNmeetJoin(t *testing.T) {
	const title, name = "Consultation", "Alex Organiser"
	cfg := config.PlugNmeet{Key: "test-provider-key", Secret: strings.Repeat("x", 32), RootCAs: x509.NewCertPool()}
	var mu sync.Mutex
	var room, firstID string
	var active bool
	var creates, joins, ends int
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		raw, err := io.ReadAll(r.Body)
		mac := hmac.New(sha256.New, []byte(cfg.Secret))
		mac.Write(raw)
		if err != nil || r.Method != "POST" || r.TLS == nil || r.URL.RawQuery != "" ||
			r.Header.Get("API-KEY") != cfg.Key || r.Header.Get("HASH-SIGNATURE") != hex.EncodeToString(mac.Sum(nil)) ||
			r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" ||
			r.Header.Get("X-CSRF-Token") != "" || r.Header.Get("X-Talk-Guest") != "" {
			t.Error("unsigned provider request or forwarded Hearth credentials")
			w.WriteHeader(401)
			return
		}
		var req struct {
			Room  string `json:"room_id"`
			Limit int    `json:"max_participants"`
			Meta  struct {
				Title string `json:"room_title"`
			} `json:"metadata"`
			User struct {
				ID    string `json:"user_id"`
				Name  string `json:"name"`
				Admin *bool  `json:"is_admin"`
			} `json:"user_info"`
		}
		if room == "" || json.Unmarshal(raw, &req) != nil || req.Room != room {
			t.Error("provider contacted before admission or with the wrong room")
			w.WriteHeader(400)
			return
		}
		switch r.URL.Path {
		case "/auth/room/isRoomActive":
			fmt.Fprintf(w, `{"status":true,"is_active":%t}`, active)
		case "/auth/room/create":
			if active || req.Limit != 100 || req.Meta.Title != title {
				t.Error("wrong room policy or duplicate room")
			}
			creates++
			active = true
			io.WriteString(w, `{"status":true}`)
		case "/auth/room/getActiveRoomInfo":
			if !active {
				t.Error("requested a session for an inactive room")
			}
			fmt.Fprintf(w, `{"status":true,"room":{"room_info":{"room_id":%q,"sid":"session-one","is_running":1}}}`, room)
		case "/auth/room/getJoinToken":
			user := req.User
			if !active || user.Name != name+map[bool]string{true: " (guest)"}[joins > 0] || user.Admin == nil || *user.Admin != (joins == 0) ||
				len(user.ID) != 32 || user.ID == firstID || user.ID == room {
				t.Error("wrong participant identity or moderator rights")
			}
			if joins == 0 {
				firstID = user.ID
			}
			joins++
			fmt.Fprintf(w, `{"status":true,"token":"one-use+%d"}`, joins)
		case "/auth/room/endRoom":
			ends++
			active = false
			io.WriteString(w, `{"status":true}`)
		default:
			t.Error("unexpected provider endpoint")
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(provider.Close)
	cfg.URL = provider.URL
	cfg.RootCAs.AddCert(provider.Certificate())
	e := newEnv(t, func(c *config.Config) {
		c.Talk.Enabled = true
		c.PlugNmeet = cfg
	})
	if e.app.Talk.CallsOn() {
		t.Fatal("this meeting should work without native calls")
	}
	ctx := t.Context()
	owner := e.user("organiser", false, "user")
	e.setProfile("organiser", name, "organiser@example.org")
	host, guest := e.client(), e.client()
	must(t, host.signin("organiser", pw), 200)
	m, err := e.app.Talk.CreatePlugNmeet(ctx, owner.ID, title)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().Add(-time.Minute)
	end := start.Add(time.Hour)
	if err := e.app.Talk.ScheduleMeeting(ctx, owner.ID, m.Token, title, start, &end, nil); err != nil {
		t.Fatal(err)
	}
	row, err := store.New(e.app.Pool).TalkMeetingByToken(ctx, m.Token)
	if err != nil || row.PlugnmeetRoomID == nil || row.PlugnmeetConnectionID == nil {
		t.Fatal("missing scheduled room", err)
	}
	meet := "/api/v1/talk/meet/" + m.Token
	public := must(t, guest.do("GET", meet, nil), 200)
	if public.body["provider"] != "plugnmeet" || public.body["calls"] != true ||
		public.body["organising"] != false || public.body["title"] != title {
		t.Fatal("public meeting view did not select the configured provider")
	}
	for _, private := range []string{cfg.Key, cfg.Secret, cfg.URL, *row.PlugnmeetRoomID, *row.PlugnmeetConnectionID} {
		if bytes.Contains(public.raw, []byte(private)) {
			t.Fatal("provider details leaked on the invitation")
		}
	}
	g := must(t, guest.do("POST", meet+"/guest", map[string]string{"name": name}), 200)
	identity := http.Header{"X-Talk-Guest": {g.body["token"].(string)}}
	guest.extra = identity
	if r := must(t, guest.do("POST", meet+"/plugnmeet", nil), 409); r.code() != "talk_meeting_lobby" {
		t.Fatal("the guest did not reach the lobby")
	}
	view := must(t, host.do("GET", meet, nil), 200)
	waiting, _ := view.body["waiting"].([]any)
	if view.body["organising"] != true || len(waiting) != 1 {
		t.Fatal("the organiser did not see the guest")
	}
	who := int64(waiting[0].(map[string]any)["who"].(float64))
	if who >= 0 {
		t.Fatal("expected a guest identity")
	}
	admit := map[string]any{"who": []int64{who}, "admit": true}
	must(t, host.do("POST", meet+"/lobby", admit), 200)
	mu.Lock()
	room = *row.PlugnmeetRoomID
	mu.Unlock()

	// A browser still carrying a guest token after signing in joins as
	// its authenticated user. Only that user is the host.
	for i, browser := range []*client{host, guest} {
		browser.extra = identity
		r := browser.do("POST", meet+"/plugnmeet", nil)
		want := fmt.Sprintf("%s/?access_token=one-use%%2B%d", provider.URL, i+1)
		if r.status != 200 || r.body["url"] != want || r.header.Get("Cache-Control") != "private, no-store" {
			t.Fatalf("join %d failed (%d) or returned an unsafe link", i+1, r.status)
		}
	}
	must(t, host.do("POST", meet+"/end", nil), 204)
	must(t, host.do("POST", meet+"/plugnmeet", nil), 410)
	if err := e.app.PlugNmeet.Cleanup(ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if creates != 1 || joins != 2 || ends != 1 || active {
		t.Fatalf("created %d rooms, issued %d links, ended %d rooms, active %v", creates, joins, ends, active)
	}
}
