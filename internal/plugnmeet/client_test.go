package plugnmeet

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Trust granted to one connection must not leak to another, even when
// the caller reuses the same pool while configuring two clients.
func TestPlugNmeetPrivateCA(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"status":true,"is_active":true}`)
	}))
	defer s.Close()
	ca := x509.NewCertPool()
	client := func(roots *x509.CertPool) *Client {
		c, err := NewWithRoots(s.URL, "key", "secret", roots)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	untrusted := client(ca)
	ca.AddCert(s.Certificate())
	if active, err := client(ca).Active(t.Context(), "room"); err != nil || !active {
		t.Fatal("provider's private CA was not used", err)
	}
	for _, c := range []*Client{untrusted, client(nil)} {
		if _, err := c.Active(t.Context(), "room"); err == nil {
			t.Fatal("provider trust leaked to another client")
		}
	}
}

func TestPlugNmeetAdmissionByPreset(t *testing.T) {
	// Only the Meeting preset uses Hearth's own lobby. Explicitly send
	// false there, keeping the provider lobby for the other presets.
	wait := map[Preset]bool{Meeting: false, Classroom: true, Webinar: true, Private: true}
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var data object
		if r.Method != http.MethodPost || r.URL.Path != "/auth/room/create" || json.NewDecoder(r.Body).Decode(&data) != nil {
			t.Error("expected a room creation request")
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		id, _ := data["room_id"].(string)
		metadata, _ := data["metadata"].(object)
		features, _ := metadata["room_features"].(object)
		lobby, _ := features["waiting_room_features"].(object)
		if want, ok := wait[Preset(id)]; !ok || lobby["is_active"] != want {
			t.Errorf("%s: waiting_room_features.is_active = %v, want %v", id, lobby["is_active"], want)
		}
		for _, name := range []string{"external_broadcasting_features", "ingress_features", "sip_dial_in_features", "insights_features"} {
			feature, _ := features[name].(object)
			if feature["is_allow"] != false {
				t.Errorf("%s: %s must be explicitly disabled", id, name)
			}
		}
		io.WriteString(w, `{"status":true}`)
	}))
	defer s.Close()
	c, err := New(s.URL, "key", "secret")
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = s.Client().Transport
	for preset := range wait {
		if err := c.Create(t.Context(), string(preset), "Example", preset, 10, false); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRoomLifecycle(t *testing.T) {
	var mu sync.Mutex
	active, creates, ends := false, 0, 0
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/auth/room/isRoomActive":
			if active {
				io.WriteString(w, `{"status":true,"is_active":true}`)
			} else {
				io.WriteString(w, `{"status":true,"status_code":"ROOM_NOT_FOUND"}`)
			}
		case "/auth/room/create":
			creates++
			active = true
			// The provider created the room but its response was lost.
			w.WriteHeader(http.StatusBadGateway)
		case "/auth/room/endRoom":
			ends++
			active = false
			io.WriteString(w, `{"status":true}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer s.Close()
	c, err := New(s.URL, "key", "secret")
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = s.Client().Transport
	var joins sync.WaitGroup
	for range 12 {
		joins.Add(1)
		go func() {
			defer joins.Done()
			if err := c.EnsureRoom(t.Context(), "room", "Meeting", Meeting, 25, false); err != nil {
				t.Error(err)
			}
		}()
	}
	joins.Wait()
	for range 2 {
		if err := c.End(t.Context(), "room"); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if creates != 1 || ends != 1 || active {
		t.Fatalf("created %d, ended %d, active %v", creates, ends, active)
	}
}

// Cancel the first visitor only when the second one is waiting for the
// shared result. Evaluating Done in the select follows DoChan, so the
// test never needs a sleep to guess whether the two requests overlap.
type cancelFirstVisitor struct {
	context.Context
	cancel context.CancelFunc
}

func (c cancelFirstVisitor) Done() <-chan struct{} {
	c.cancel()
	return c.Context.Done()
}

func TestPlugNmeetJoiningAfterLeaderCancellation(t *testing.T) {
	for _, stage := range []string{"isRoomActive", "create"} {
		t.Run(stage, func(t *testing.T) {
			held, release := make(chan struct{}), make(chan struct{})
			var lookups, creates atomic.Int32
			s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/auth/room/isRoomActive":
					if lookups.Add(1) == 1 && stage == "isRoomActive" {
						close(held)
						<-release
					}
					if creates.Load() == 0 {
						io.WriteString(w, `{"status":true,"is_active":false}`)
					} else {
						io.WriteString(w, `{"status":true,"is_active":true}`)
					}
				case "/auth/room/create":
					if creates.Add(1) == 1 && stage == "create" {
						// Committed, but its acknowledgement never reaches the visitor.
						close(held)
						<-release
					}
					io.WriteString(w, `{"status":true}`)
				default:
					http.NotFound(w, r)
				}
			}))
			defer s.Close()
			defer close(release)
			c, err := New(s.URL, "key", "secret")
			if err != nil {
				t.Fatal(err)
			}
			c.http.Transport = s.Client().Transport
			ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
			defer stop()
			first, cancel := context.WithCancel(ctx)
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- c.EnsureRoom(first, "room", "Meeting", Meeting, 25, false) }()
			select {
			case <-held:
			case err := <-done:
				t.Fatal("first visitor returned before the held request", err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			second := cancelFirstVisitor{Context: ctx, cancel: cancel}
			if err := c.EnsureRoom(second, "room", "Meeting", Meeting, 25, false); err != nil {
				t.Fatalf("remaining visitor could not join: %v", err)
			}
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatalf("first visitor: %v", err)
			}
			if lookups.Load() != 2 || creates.Load() != 1 {
				t.Fatalf("lookups %d, creates %d", lookups.Load(), creates.Load())
			}
		})
	}
}

func TestUnknownStatusStopsCreation(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auth/room/isRoomActive" {
			t.Error("acted on an incomplete lookup")
		}
		io.WriteString(w, `{"status":true}`)
	}))
	defer s.Close()
	c, err := New(s.URL, "key", "secret")
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = s.Client().Transport
	if c.EnsureRoom(t.Context(), "room", "Meeting", Meeting, 25, false) == nil {
		t.Fatal("accepted incomplete status")
	}
}

// signature signs exactly what the provider sends, including whitespace.
func signature(t *testing.T, body []byte, issuer, secret string, lifetime time.Duration) string {
	t.Helper()
	sum := sha256.Sum256(body)
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"iss": issuer, "exp": time.Now().Add(lifetime).Unix(), "sha256": base64.StdEncoding.EncodeToString(sum[:]),
	})
	raw, err := tok.SignedString([]byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestWebhook(t *testing.T) {
	c, err := New("https://meet.example.org", "key", "secret")
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"id":"one","event":"session_ended","room":{"room_id":"room","sid":"session"}}`)
	sign := func(issuer string, lifetime time.Duration) string {
		return signature(t, body, issuer, "secret", lifetime)
	}
	token := sign("key", time.Minute)
	h := http.Header{"Hash-Token": {token}}
	if e, err := c.VerifyEvent(h, body); err != nil || e.Room.ID != "room" || e.Room.SID != "session" || e.Kind != "session_ended" {
		t.Fatal("valid event refused", err)
	}
	if _, err := c.VerifyEvent(h, append(body, ' ')); err == nil {
		t.Fatal("accepted modified body")
	}
	for _, invalid := range []http.Header{
		{"Hash-Token": {token, token}},
		{"Authorization": {token, "other"}},
		{"Authorization": {token}, "Hash-Token": {"other"}},
		{"Authorization": {token}, "Hash-Token": {""}},
		{"Hash-Token": {signature(t, body, "key", "other", time.Minute)}},
	} {
		if _, err := c.VerifyEvent(invalid, body); err == nil {
			t.Fatal("accepted ambiguous or wrongly signed headers")
		}
	}
	for _, bad := range []string{" ", "bad id", "a\u0000b", strings.Repeat("x", 257)} {
		b := []byte(strings.Replace(string(body), "one", bad, 1))
		if _, err := c.VerifyEvent(http.Header{"Hash-Token": {signature(t, b, "key", "secret", time.Minute)}}, b); err == nil {
			t.Fatal("accepted invalid identity")
		}
	}
	for _, invalid := range []string{"", sign("other", time.Minute), sign("key", -time.Minute)} {
		if _, err := c.VerifyEvent(http.Header{"Authorization": {invalid}}, body); err == nil {
			t.Fatal("accepted invalid notification")
		}
	}
}

func TestRoomAndGuest(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mac := hmac.New(sha256.New, []byte("test-secret"))
		mac.Write(b)
		if r.Method != "POST" || r.Header.Get("API-KEY") != "test-key" || r.Header.Get("HASH-SIGNATURE") != hex.EncodeToString(mac.Sum(nil)) {
			t.Error("unsigned request")
		}
		var data object
		if json.Unmarshal(b, &data) != nil || data["room_id"] != "example" {
			t.Error("bad room")
			return
		}
		switch r.URL.Path {
		case "/auth/room/create":
			f := data["metadata"].(object)["room_features"].(object)
			if f["end_to_end_encryption_features"].(object)["enabled_self_insert_encryption_key"] != true ||
				f["recording_features"].(object)["is_allow_cloud"] != false || f["enable_analytics"] != false {
				t.Error("private preset must require the participant key and disable recording and analytics")
			}
			io.WriteString(w, `{"status":true}`)
		case "/auth/room/getJoinToken":
			if data["user_info"].(object)["is_admin"] != false {
				t.Error("guest became a moderator")
			}
			io.WriteString(w, `{"status":true,"token":"one+use"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer s.Close()
	c, err := New(s.URL, "test-key", "test-secret")
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = s.Client().Transport
	if c.Create(t.Context(), "example", "Private", Private, 10, true) == nil {
		t.Fatal("allowed private recording")
	}
	if err := c.Create(t.Context(), "example", "Private", Private, 10, false); err != nil {
		t.Fatal(err)
	}
	link, err := c.joinURL(t.Context(), "example", "guest-1", "Guest", false)
	if err != nil || link != s.URL+"/?access_token=one%2Buse" {
		t.Fatal("incorrect join URL", err)
	}
}

func TestPlugNmeetReplies(t *testing.T) {
	// Serve one response per test to avoid order or timing assumptions.
	reply := func(t *testing.T, text string) *Client {
		t.Helper()
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			io.WriteString(w, text)
		}))
		t.Cleanup(srv.Close)
		c, err := New(srv.URL, "key", "secret")
		if err != nil {
			t.Fatal(err)
		}
		c.http.Transport = srv.Client().Transport
		return c
	}
	for _, code := range []string{`"ROOM_NOT_FOUND"`, `"ROOM_NOT_ACTIVE"`, "10", "14"} {
		c := reply(t, `{"status":true,"status_code":`+code+`}`)
		if active, err := c.Active(t.Context(), "room"); err != nil || active {
			t.Errorf("wrong status for %s", code)
		}
	}
	for _, text := range []string{
		`{"status":false,"status_code":"ROOM_NOT_FOUND"}`,
		`{"status":true,"is_active":true,"status_code":"ROOM_NOT_ACTIVE"}`,
		`{"status":true,"status_code":999}`,
		`{"status":true,"is_active":"true"}`,
	} {
		if _, err := reply(t, text).Active(t.Context(), "room"); err == nil {
			t.Fatal("accepted contradictory or unknown status", text)
		}
	}
	for _, running := range []string{"true", "1", "false", "0", "null"} {
		c := reply(t, `{"status":true,"room":{"room_info":{"room_id":"room","sid":"s1","is_running":`+running+`}}}`)
		sid, err := c.sessionID(t.Context(), "room")
		if ok := running == "true" || running == "1"; ok != (err == nil && sid == "s1") {
			t.Error("incorrect running state", running)
		}
		if _, err := c.sessionID(t.Context(), "different"); err == nil {
			t.Fatal("accepted another room")
		}
	}
}

func TestPlugNmeetOrigin(t *testing.T) {
	for _, raw := range []string{"http://meet.example.org", "https://user@meet.example.org",
		"https://meet.example.org:0", "https://meet.example.org:77777", "https://meet.example.org:",
		"https://meet.example.org/%2f", "https://meet.example.org?", "https://meet.example.org#"} {
		if _, err := New(raw, "key", "secret"); err == nil {
			t.Error("accepted invalid origin", raw)
		}
	}
	c, err := New("https://MEET.example.org:443/", "key", "secret")
	if err != nil || c.origin != "https://meet.example.org" {
		t.Error("did not canonicalise the origin")
	}
}
