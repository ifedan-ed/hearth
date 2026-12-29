package bigbluebutton

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testSecret = "synthetic-provider-secret"
	roomID     = "8765432100abcdef8765432100abcdef"
	sessionID  = "f277421a537477ba3332b15f04f4e3a9d854933f-1715261728123"
	created    = "1715261728123"
	success    = "<returncode>SUCCESS</returncode>"
	missing    = "<returncode>FAILED</returncode><messageKey>notFound</messageKey>"
	identity   = "<meetingID>" + roomID + "</meetingID><internalMeetingID>" + sessionID +
		"</internalMeetingID><createTime>" + created + "</createTime>"
	running = identity + "<running>true</running><endTime>0</endTime><hasBeenForciblyEnded>false</hasBeenForciblyEnded>"
)

// provider exercises the real signed HTTP exchange over a private test CA.
// Check the wire query including its escaping, independently of url.Values.
func provider(t *testing.T, serve func(http.ResponseWriter, *http.Request, string, url.Values)) *Client {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		action, ok := strings.CutPrefix(r.URL.Path, "/bigbluebutton/api/")
		raw, checksum, signed := strings.Cut(r.URL.RawQuery, "&checksum=")
		want := fmt.Sprintf("%x", sha256.Sum256([]byte(action+raw+testSecret)))
		if !ok || !signed || want != checksum || strings.Contains(r.URL.RawQuery, testSecret) ||
			r.Method != "GET" || r.TLS == nil || r.Header.Get("Cookie") != "" || r.Header.Get("Cache-Control") != "no-store" {
			t.Error("unexpected or unsigned API request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		q, err := url.ParseQuery(raw)
		if err != nil || q.Get("meetingID") != roomID || q.Has("checksum") || q.Has("password") {
			t.Error("unexpected meeting or credential in API request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/xml")
		serve(w, r, action, q)
	}))
	t.Cleanup(server.Close)
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	client, err := NewWithRoots(server.URL+"/", testSecret, roots)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.http.CloseIdleConnections)
	return client
}

func respond(w http.ResponseWriter, body string) {
	_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><response>`+body+"</response>\n")
}

func joinReply(id, token, target string) string {
	return success + "<messageKey>successfullyJoined</messageKey><meeting_id>" + id +
		"</meeting_id><user_id>w_29447</user_id><auth_token>unused-private-token</auth_token><session_token>" +
		token + "</session_token><url><![CDATA[" + target + "]]></url>"
}

func TestBigBlueButtonLifecycle(t *testing.T) {
	const leave = "https://hearth.example.org/join/abc-DEF_1?left=1"
	var creates, joins, endings atomic.Int32
	c := provider(t, func(w http.ResponseWriter, r *http.Request, action string, q url.Values) {
		switch action {
		case "isMeetingRunning":
			respond(w, success+"<running>false</running>")
		case "getMeetingInfo":
			if creates.Load() == 0 || endings.Load() >= 2 {
				respond(w, missing)
			} else {
				respond(w, success+running+"<attendees><attendee><role>MODERATOR</role></attendee></attendees>")
			}
		case "create":
			creates.Add(1)
			if q.Get("name") != "R&D + planning" || q.Get("maxParticipants") != "25" || q.Get("duration") != "91" ||
				q.Get("guestPolicy") != "ALWAYS_ACCEPT" || q.Get("allowRequestsWithoutSession") != "true" ||
				q.Get("record") != "false" || q.Get("autoStartRecording") != "false" || q.Get("allowStartStopRecording") != "false" ||
				q.Get("logoutURL") != leave {
				t.Error("incorrect room policy, expiration, title or way out")
			}
			respond(w, success+identity+"<moderatorPW>unused</moderatorPW><attendeePW>unused</attendeePW>")
		case "join":
			n := joins.Add(1)
			if q.Get("redirect") != "false" || q.Get("createTime") != created || q.Get("fullName") != "Éléonore + 李 & Co." {
				t.Error("missing session binding or incorrectly encoded name")
			}
			if n == 1 {
				if q.Get("userID") != "host-1" || q.Get("role") != "MODERATOR" || q.Has("guest") {
					t.Error("host was not admitted as moderator")
				}
			} else if q.Get("userID") != "visitor-2" || q.Get("role") != "VIEWER" || q.Has("guest") {
				t.Error("visitor moderates, or waits a second time")
			}
			token := fmt.Sprintf("browserSession%d", n)
			http.SetCookie(w, &http.Cookie{Name: "provider", Value: "never-forward"})
			respond(w, joinReply(sessionID, token, "https://"+r.Host+"/html5client/join?sessionToken="+token))
		case "end":
			if endings.Add(1) > 2 {
				respond(w, missing)
				return
			}
			respond(w, success+"<messageKey>sentEndMeetingRequest</messageKey>")
		default:
			t.Error("unknown provider operation")
		}
	})
	ctx := t.Context()
	if active, err := c.Active(ctx, roomID); err != nil || active {
		t.Fatal("expected an inactive meeting", err)
	}
	expiry := time.Now().Add(90*time.Minute + 45*time.Second)
	start := func() Session {
		t.Helper()
		s, err := c.EnsureRoom(ctx, roomID, "R&D + planning", leave, 25, false, expiry, 0)
		if err != nil || s.ID != sessionID || s.RoomID != roomID || s.CreateTime != 1715261728123 {
			t.Fatal("missing or incorrect session", err)
		}
		return s
	}
	s := start()
	if existing := start(); !existing.Running || creates.Load() != 1 {
		t.Fatal("an existing meeting was recreated")
	}
	for i, user := range []string{"host-1", "visitor-2", "visitor-2"} {
		target, err := c.JoinURL(ctx, s, user, "Éléonore + 李 & Co.", i == 0)
		if err != nil || target != fmt.Sprintf("%s/html5client/join?sessionToken=browserSession%d", c.origin, i+1) {
			t.Fatal("missing or reused browser session", err)
		}
	}
	if err := c.End(ctx, roomID); !errors.Is(err, errClosing) {
		t.Fatalf("treated an acknowledgement as final: %v", err)
	}
	for range 2 {
		if err := c.End(ctx, roomID); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBigBlueButtonConcurrentStart(t *testing.T) {
	var createdRoom atomic.Bool
	var creates atomic.Int32
	c := provider(t, func(w http.ResponseWriter, r *http.Request, action string, q url.Values) {
		switch action {
		case "getMeetingInfo":
			if createdRoom.Load() {
				// An empty meeting already exists even before its first join.
				respond(w, success+identity+"<running>false</running>")
			} else {
				respond(w, missing)
			}
		case "create":
			creates.Add(1)
			createdRoom.Store(true)
			// The provider accepted the create but lost the response.
			w.WriteHeader(http.StatusBadGateway)
		case "end":
			createdRoom.Store(false)
			w.WriteHeader(http.StatusBadGateway)
		default:
			t.Error("unexpected operation")
		}
	})
	expiry := time.Now().Add(time.Hour)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 24 {
		wg.Go(func() {
			<-start
			s, err := c.EnsureRoom(t.Context(), roomID, "Meeting", "", 10, false, expiry, 0)
			if err != nil || s.ID != sessionID {
				t.Error("missed the accepted create", err)
			}
		})
	}
	close(start)
	wg.Wait()
	if creates.Load() != 1 {
		t.Fatal("a concurrent caller repeated creation")
	}
	if err := c.End(t.Context(), roomID); err != nil {
		t.Fatal("did not reconcile an interrupted end", err)
	}
}

func TestBigBlueButtonCancellation(t *testing.T) {
	started := make(chan struct{})
	var attempts atomic.Int32
	c := provider(t, func(w http.ResponseWriter, r *http.Request, action string, q url.Values) {
		if action != "getMeetingInfo" {
			t.Error("created room without a successful lookup")
		}
		if attempts.Add(1) == 1 {
			close(started)
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
				t.Error("cancelled request still running")
			}
			return
		}
		respond(w, success+running)
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	expiry := time.Now().Add(time.Hour)
	done := make(chan error, 1)
	go func() {
		_, err := c.EnsureRoom(ctx, roomID, "Meeting", "", 10, false, expiry, 0)
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("lookup did not start")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal("lost caller cancellation", err)
	}
	if s, err := c.EnsureRoom(t.Context(), roomID, "Meeting", "", 10, false, expiry, 0); err != nil || s.ID != sessionID {
		t.Fatal("leader cancellation affected a fresh caller", err)
	}
}

func TestBigBlueButtonPreflight(t *testing.T) {
	for _, origin := range []string{"", "http://bbb.invalid", "https://", "https://user@bbb.invalid",
		"https://bbb.invalid:0", "https://bbb.invalid:", "https://bbb.invalid:65536",
		"https://bbb.invalid/bigbluebutton/api", "https://bbb.invalid/?next=other", "https://bbb.invalid/#"} {
		if _, err := New(origin, testSecret); err == nil {
			t.Errorf("accepted origin %q", origin)
		}
	}
	for _, key := range []string{"", "  ", "secret\r\nheader"} {
		if _, err := New("https://bbb.invalid", key); err == nil {
			t.Error("accepted invalid configuration")
		}
	}
	first, err := New("https://BBB.invalid:443/", testSecret)
	if err != nil {
		t.Fatal(err)
	}
	rotated, err := New("https://bbb.invalid", "another-shared-key")
	if err != nil || len(first.ConnectionID()) != 64 || first.ConnectionID() != rotated.ConnectionID() {
		t.Fatal("secret rotation moved a meeting")
	}
	if strings.Contains(fmt.Sprintf("%+v %#v", first, first), testSecret) {
		t.Fatal("client formatting exposed a secret")
	}
	for in, want := range map[string]string{
		"": "Meeting", "  ": "Meeting", "李": "Meeting", "会議": "会議",
		strings.Repeat("会", 65): strings.Repeat("会", 64),
	} {
		if meetingTitle(in) != want {
			t.Error("wrong display title")
		}
	}
	c := provider(t, func(http.ResponseWriter, *http.Request, string, url.Values) {
		t.Error("invalid input reached the provider")
	})
	ctx := t.Context()
	later := time.Now().Add(time.Hour)
	for _, bad := range []struct {
		room, title string
		limit       int
		end         time.Time
	}{
		{"", "Meeting", 10, later}, {"x&other", "Meeting", 10, later}, {roomID, "Bad\nname", 10, later},
		{roomID, "\xff", 10, later}, {roomID, "Meeting", 0, later}, {roomID, "Meeting", 10, time.Now()},
	} {
		if _, err := c.EnsureRoom(ctx, bad.room, bad.title, "", bad.limit, false, bad.end, 0); err == nil {
			t.Error("accepted invalid meeting")
		}
	}
	s := Session{RoomID: roomID, ID: sessionID, CreateTime: 1715261728123, connection: c.connection}
	for _, name := range []string{" ", "name\nline", strings.Repeat("名", 256)} {
		if _, err := c.JoinURL(ctx, s, "user", name, false); err == nil {
			t.Error("accepted invalid name")
		}
	}
	if _, err := c.JoinURL(ctx, s, "u&role=MODERATOR", "Visitor", false); err == nil {
		t.Error("accepted invalid user")
	}
	s.connection = first.connection
	if _, err := c.JoinURL(ctx, s, "user", "Visitor", false); err == nil {
		t.Error("accepted a session belonging to another connection")
	}
}

func TestBigBlueButtonRejectsAmbiguousLookup(t *testing.T) {
	for _, body := range []string{
		"<response>" + success + identity + "</response>",
		"<response>" + success + running + "<running>false</running></response>",
		"<response>" + success + running + "</response><response>" + missing + "</response>",
		"<response>" + success + strings.Replace(running, roomID, "wrong", 1) + "</response>",
		"<response>" + success + strings.Replace(running, created, "invalid", 2) + "</response>",
		"<response>" + success + strings.Replace(running, "<endTime>0", "<endTime>invalid", 1) + "</response>",
		"<response>" + missing + "<running>true</running></response>",
		"<response><returncode>FAILED</returncode><messageKey>checksumError</messageKey><message>" + testSecret + "</message></response>",
		"<response>" + success + running + "<unused>" + strings.Repeat("x", 1<<20) + "</unused></response>",
		"<response>" + success + running,
	} {
		c := provider(t, func(w http.ResponseWriter, r *http.Request, action string, q url.Values) {
			if action != "getMeetingInfo" {
				t.Error("unknown state triggered a create")
			}
			_, _ = io.WriteString(w, body)
		})
		_, err := c.EnsureRoom(t.Context(), roomID, "Planning", "", 10, false, time.Now().Add(time.Hour), 0)
		if err == nil || strings.Contains(err.Error(), testSecret) {
			t.Fatal("malformed status accepted or leaked the response")
		}
	}
}

func TestBigBlueButtonRejectsUntrustedJoin(t *testing.T) {
	const token = "browserSession123"
	for _, bad := range []string{"session changed", "other origin", "wrong token", "role injection", "API URL", "HTTP redirect", "invalid redirect"} {
		t.Run(bad, func(t *testing.T) {
			c := provider(t, func(w http.ResponseWriter, r *http.Request, action string, q url.Values) {
				if action != "join" || q.Get("role") != "VIEWER" || q.Has("guest") || len(q["role"]) != 1 {
					t.Error("unsafe join or followed a redirect")
				}
				id := sessionID
				target := "https://" + r.Host + "/html5client/join?sessionToken=" + token
				switch bad {
				case "session changed":
					id = "another-session"
				case "other origin":
					target = "https://elsewhere.invalid/html5client/join?sessionToken=" + token
				case "wrong token":
					target += "different"
				case "role injection":
					target += "&role=MODERATOR"
				case "API URL":
					target = "https://" + r.Host + "/bigbluebutton/api/join?" + r.URL.RawQuery
				case "HTTP redirect":
					http.Redirect(w, r, "/elsewhere", http.StatusFound)
					return
				case "invalid redirect":
					w.Header().Set("Location", "https://%zz")
					w.WriteHeader(http.StatusFound)
					return
				}
				respond(w, joinReply(id, token, target))
			})
			s := Session{RoomID: roomID, ID: sessionID, CreateTime: 1715261728123, connection: c.connection}
			link, err := c.JoinURL(t.Context(), s, "visitor", "Visitor&role=MODERATOR", false)
			if link != "" || err == nil {
				t.Fatal("unsafe browser URL")
			}
			for _, sensitive := range []string{token, "checksum", testSecret, roomID, "Visitor", c.origin} {
				if strings.Contains(err.Error(), sensitive) {
					t.Fatal("error contained the signed URL or a credential")
				}
			}
		})
	}
}

func TestBigBlueButtonCertificateIsolation(t *testing.T) {
	c := provider(t, func(w http.ResponseWriter, _ *http.Request, _ string, _ url.Values) {
		respond(w, success+"<running>true</running>")
	})
	untrusted, err := New(c.origin, testSecret)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := untrusted.Active(t.Context(), roomID); err == nil || strings.Contains(err.Error(), "checksum") {
		t.Fatal("unexpected trust or signed URL in error")
	}
	if active, err := c.Active(t.Context(), roomID); err != nil || !active {
		t.Fatal("configured private CA failed", err)
	}
}

// The server is told the shorter of the link's end and how long the
// organiser's meetings may last.
func TestBigBlueButtonDuration(t *testing.T) {
	for _, tt := range []struct {
		longest time.Duration
		want    string
	}{{0, "60"}, {45 * time.Minute, "45"}, {3 * time.Hour, "60"}} {
		c := provider(t, func(w http.ResponseWriter, r *http.Request, action string, q url.Values) {
			if action != "create" {
				respond(w, missing)
				return
			}
			if q.Get("duration") != tt.want {
				t.Errorf("limit %v: duration %s, want %s", tt.longest, q.Get("duration"), tt.want)
			}
			respond(w, success+identity)
		})
		if _, err := c.EnsureRoom(t.Context(), roomID, "Meeting", "", 10, false, time.Now().Add(time.Hour), tt.longest); err != nil {
			t.Fatal(err)
		}
	}
}
