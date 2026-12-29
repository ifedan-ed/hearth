package bigbluebutton

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	balancerHost = "class.example.org"
	recordID     = sessionID
	video        = "one video of two servers' meetings"
)

// scalelite stands in for Scalelite 1.9 with two BigBlueButton servers,
// each with a secret of its own (app/controllers/bigbluebutton_api_controller.rb,
// playback_controller.rb and nginx/playback at v1.9.0.1): it signs calls on
// anew, answers create, getMeetingInfo and end itself with the server's
// words, redirects join, knows no meeting it did not create, and keeps the
// recordings, at another address and, protected, for a one-time token.
type scalelite struct {
	t  *testing.T
	mu sync.Mutex
	// on is the server each meeting is on; next takes the next one.
	on   map[string]string
	next string
	// none: no server is free. protected: recordings want a token.
	none, protected bool
	// to rewrites where a join is sent.
	to func(string) string
	// tokens not used yet, cookies given, recordings still there.
	tokens, cookies map[string]bool
	kept            bool
	// leave is the last created meeting's logoutURL.
	leave string
	calls []string
}

func (s *scalelite) sign(host, action, raw string) string {
	sum := sha256.Sum256([]byte(action + raw + "secret of " + host))
	return raw + "&checksum=" + hex.EncodeToString(sum[:])
}

func (s *scalelite) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	action, api := strings.CutPrefix(r.URL.Path, "/bigbluebutton/api/")
	s.calls = append(s.calls, r.Host+" "+r.URL.Path)
	fail := func(key string) {
		respond(w, "<returncode>FAILED</returncode><messageKey>"+key+"</messageKey><message>private words</message>")
	}
	if !api {
		s.serveFiles(w, r)
		return
	}
	raw, checksum, _ := strings.Cut(r.URL.RawQuery, "&checksum=")
	if s.sign(r.Host, action, raw) != raw+"&checksum="+checksum {
		fail("checksumError")
		return
	}
	q, _ := url.ParseQuery(raw)
	room := q.Get("meetingID")
	info := func(more string) string {
		return success + "<meetingID>" + room + "</meetingID><internalMeetingID>" + sessionID + "</internalMeetingID><createTime>" + created + "</createTime>" + more
	}
	if r.Host != balancerHost { // one of the servers: only joins get here
		if action != "join" || s.on[room] != r.Host || q.Get("createTime") != created || q.Get("redirect") != "false" {
			s.t.Error("unexpected request to a server", r.Host, action)
		}
		respond(w, joinReply(sessionID, "browser", "https://"+r.Host+"/html5client/?sessionToken=browser"))
		return
	}
	switch action {
	case "isMeetingRunning":
		respond(w, success+"<running>"+fmt.Sprint(s.on[room] != "")+"</running>")
	case "getMeetingInfo":
		if s.on[room] == "" {
			fail("notFound")
			return
		}
		respond(w, info("<running>true</running>"))
	case "create":
		if s.none {
			fail("internalError")
			return
		}
		if s.on[room] == "" {
			s.on[room] = s.next
		}
		s.leave = q.Get("logoutURL")
		respond(w, info(""))
	case "join":
		if s.on[room] == "" {
			fail("notFound")
			return
		}
		to := "https://" + s.on[room] + "/bigbluebutton/api/join?" + s.sign(s.on[room], "join", raw)
		if s.to != nil {
			to = s.to(to)
		}
		http.Redirect(w, r, to, http.StatusFound)
	case "end":
		if s.on[room] == "" {
			fail("notFound")
			return
		}
		delete(s.on, room)
		respond(w, success)
	case "getRecordings":
		if !s.kept || q.Get("state") != "published" {
			respond(w, success+"<recordings></recordings>")
			return
		}
		address := "https://" + balancerHost + "/playback/video/" + recordID + "/"
		if s.protected {
			token := hex.EncodeToString([]byte(rand.Text())[:16]) + strings.Repeat("0", 32)
			s.tokens[token] = true
			address = "https://" + balancerHost + "/recording/" + recordID + "/video?token=" + token
		}
		respond(w, success+"<recordings><recording><recordID>"+recordID+"</recordID><meetingID>"+roomID+"</meetingID><state>published</state><startTime>"+created+
			"</startTime><playback><format><type>presentation</type><url>https://elsewhere.invalid/</url></format><format><type>video</type><url>"+address+"</url></format></playback></recording></recordings>")
	case "deleteRecordings":
		if !s.kept || q.Get("recordID") != recordID {
			fail("notFound")
			return
		}
		s.kept = false
		respond(w, success+"<deleted>true</deleted>")
	default:
		s.t.Error("unexpected request", action)
	}
}

func (s *scalelite) serveFiles(w http.ResponseWriter, r *http.Request) {
	const file = "/video/" + recordID + "/video-0.m4v"
	cookie := "recording_video_" + recordID
	switch r.URL.Path {
	case "/bigbluebutton/api":
		respond(w, success+"<version>2.0</version><build>v1.9.0.1</build>")
	case "/playback" + file:
		// nginx behind a proxy names itself as it sees itself.
		w.Header().Set("Location", "http://"+balancerHost+file)
		w.WriteHeader(http.StatusTemporaryRedirect)
	case "/recording/" + recordID + "/video":
		token := r.URL.Query().Get("token")
		if !s.tokens[token] {
			http.NotFound(w, r)
			return
		}
		delete(s.tokens, token)
		s.cookies["for-"+token] = true
		http.SetCookie(w, &http.Cookie{Name: cookie, Value: "for-" + token, Path: "/video/" + recordID, Secure: true, HttpOnly: true})
		http.Redirect(w, r, "/playback/video/"+recordID+"/", http.StatusTemporaryRedirect)
	case file:
		if c, err := r.Cookie(cookie); s.protected && (err != nil || !s.cookies[c.Value]) || !s.kept {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, video)
	default:
		s.t.Error("unexpected address", r.URL.Path)
		http.NotFound(w, r)
	}
}

// balanced starts the stand-in under its names and a client of it.
func balanced(t *testing.T, hosts string) (*scalelite, *Client) {
	t.Helper()
	s := &scalelite{t: t, on: map[string]string{}, next: "bbb1.example.net", tokens: map[string]bool{}, cookies: map[string]bool{}, kept: true}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, DNSNames: []string{balancerHost, "*.example.net"}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(s)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	server.StartTLS()
	t.Cleanup(server.Close)
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	c, err := NewWithRoots("https://"+balancerHost, "secret of "+balancerHost, roots)
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport.(*http.Transport).DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, network, server.Listener.Addr().String())
	}
	t.Cleanup(c.http.CloseIdleConnections)
	list, err := JoinHosts(hosts)
	if err != nil {
		t.Fatal(err)
	}
	c.SetJoinHosts(list, "hearth.example.net")
	return s, c
}

// TestBalancedMeeting: a meeting behind a balancer opens, is joined on the
// server it is on, at that server's name, and ends.
func TestBalancedMeeting(t *testing.T) {
	ctx := t.Context()
	const wayOut = "https://hearth.example.net/join/abc-DEF_1?left=1"
	s, c := balanced(t, "*.example.net")
	for i, host := range []string{"bbb1.example.net", "bbb2.example.net"} {
		room := strings.Repeat(fmt.Sprint(i), 32)
		s.next = host
		session, err := c.EnsureRoom(ctx, room, "Planning", wayOut, 10, false, time.Now().Add(time.Hour), 0)
		if err != nil || s.leave != wayOut {
			t.Fatal(s.leave, err)
		}
		link, err := c.JoinURL(ctx, session, "visitor", "Ada Obi & Co", false)
		if err != nil || link != "https://"+host+"/html5client/?sessionToken=browser" {
			t.Fatal(link, err)
		}
		if err := c.End(ctx, room); err != nil {
			t.Fatal(err)
		}
		if _, found, err := c.Lookup(ctx, room); found || err != nil {
			t.Fatal("still there", err)
		}
	}
	s.none = true
	if _, err := c.EnsureRoom(ctx, roomID, "Planning", "", 10, false, time.Now().Add(time.Hour), 0); !Busy(err) {
		t.Fatal("no free server is not told apart", err)
	}
}

// TestBalancedJoinRefused follows a redirect only to a join on a listed
// server, over https, for the same meeting, and once.
func TestBalancedJoinRefused(t *testing.T) {
	ctx := t.Context()
	swap := func(a, b string) func(string) string {
		return func(s string) string { return strings.Replace(s, a, b, 1) }
	}
	for name, tt := range map[string]struct {
		hosts string
		to    func(string) string
		// host is the name the refusal gives, "" when it is not about one.
		host string
	}{
		"nothing listed":      {"", nil, "bbb1.example.net"},
		"another listed":      {"bbb2.example.net", nil, "bbb1.example.net"},
		"name listed bare":    {"example.net", nil, "bbb1.example.net"},
		"a name that ends so": {"*.example.net", swap("bbb1.example.net", "bbb1-example.net"), "bbb1-example.net"},
		"another port":        {"*.example.net", swap("bbb1.example.net", "bbb1.example.net:8443"), "bbb1.example.net:8443"},
		"Hearth itself":       {"*.example.net", swap("bbb1.example.net", "Hearth.example.net"), "hearth.example.net"},
		"plain http":          {"*.example.net", swap("https:", "http:"), ""},
		"an address":          {"*.example.net", swap("bbb1.example.net", "127.0.0.1"), "127.0.0.1"},
		"a user":              {"*.example.net", swap("https://", "https://bbb1.example.net@"), ""},
		"another call":        {"*.example.net", swap("/api/join", "/api/end"), ""},
		"a page":              {"*.example.net", swap("/bigbluebutton/api/join", "/html5client/"), ""},
		"another meeting":     {"*.example.net", swap("meetingID="+roomID, "meetingID=other"), ""},
		"back again":          {"*.example.net class.example.org", swap("bbb1.example.net", balancerHost), ""},
	} {
		t.Run(name, func(t *testing.T) {
			s, c := balanced(t, tt.hosts)
			s.to = tt.to
			session, err := c.EnsureRoom(ctx, roomID, "Planning", "", 10, false, time.Now().Add(time.Hour), 0)
			if err != nil {
				t.Fatal(err)
			}
			link, err := c.JoinURL(ctx, session, "visitor", "Ada", false)
			var unlisted *JoinHostError
			if err == nil || link != "" || errors.As(err, &unlisted) != (tt.host != "") || unlisted != nil && unlisted.Host != tt.host {
				t.Fatalf("link %q, error %v", link, err)
			}
			if strings.Contains(err.Error(), "checksum") || strings.Contains(err.Error(), "Ada") {
				t.Fatal("the refusal carries the signed address", err)
			}
			for _, call := range s.calls {
				if !strings.HasPrefix(call, balancerHost+" ") {
					t.Fatal("a refused address was asked", call)
				}
			}
		})
	}
}

// TestBalancedRecording fetches a recording Scalelite keeps, protected or
// not, from Scalelite alone, and has it deleted.
func TestBalancedRecording(t *testing.T) {
	for _, protected := range []bool{false, true} {
		s, c := balanced(t, "*.example.net")
		s.protected = protected
		list, err := c.recordings(t.Context(), []string{roomID})
		if err != nil || len(list) != 1 || list[0].ID != recordID {
			t.Fatal(list, err)
		}
		// A second try needs a token of its own.
		for range 2 {
			body, _, err := c.download(t.Context(), recordID)
			if err != nil {
				t.Fatalf("protected %v: %v", protected, err)
			}
			raw, _ := io.ReadAll(body)
			body.Close()
			if string(raw) != video {
				t.Fatalf("protected %v: %q", protected, raw)
			}
		}
		for range 2 { // the second finds nothing, and is done too
			if err := c.deleteRecording(t.Context(), recordID); err != nil {
				t.Fatal(err)
			}
		}
		if body, _, err := c.download(t.Context(), recordID); err == nil {
			body.Close()
			t.Fatal("a deleted recording was opened")
		}
	}
}

// TestCheck: the connection test names the server a meeting opened on, and
// the one that is not listed; it leaves no room behind, and opens none on
// a server without a balancer.
func TestCheck(t *testing.T) {
	s, c := balanced(t, "bbb1.example.net")
	found, err := c.Check(t.Context())
	if err != nil || found.Host != "bbb1.example.net" || len(s.on) != 0 {
		t.Fatal(found, err, s.on)
	}
	s.next = "bbb2.example.net"
	var unlisted *JoinHostError
	if _, err := c.Check(t.Context()); !errors.As(err, &unlisted) || unlisted.Host != "bbb2.example.net" || len(s.on) != 0 {
		t.Fatal(err, s.on)
	}
	s.none = true
	if _, err := c.Check(t.Context()); !Busy(err) {
		t.Fatal(err)
	}

	var asked []string
	var page string
	one := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Path)
		if r.URL.Path == "/bigbluebutton/api" {
			if page == "" {
				http.Redirect(w, r, "/", http.StatusFound)
				return
			}
			respond(w, page)
			return
		}
		respond(w, success+"<running>false</running>")
	}))
	t.Cleanup(one.Close)
	roots := x509.NewCertPool()
	roots.AddCert(one.Certificate())
	single, err := NewWithRoots(one.URL, testSecret, roots)
	if err != nil {
		t.Fatal(err)
	}
	for _, page = range []string{success + "<version>2.0</version><apiVersion>2.0</apiVersion><bbbVersion></bbbVersion>", "", "something else"} {
		asked = nil
		if found, err := single.Check(t.Context()); err != nil || found.Host != "" || strings.Join(asked, " ") != "/bigbluebutton/api/isMeetingRunning /bigbluebutton/api" {
			t.Fatal(found, err, asked)
		}
	}
}

func TestJoinHosts(t *testing.T) {
	got, err := JoinHosts(" BBB1.example.org:443, *.Class.example.org\n bbb9.example.org:8443 ")
	if err != nil || strings.Join(got, "|") != "bbb1.example.org|*.class.example.org|bbb9.example.org:8443" {
		t.Fatal(got, err)
	}
	if got, err := JoinHosts(" , "); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	for _, bad := range []string{"*", "*.org", "*.*.example.org", "bbb*.example.org", "https://bbb1.example.org", "bbb1.example.org/x", "localhost",
		"10.0.0.7", "a@bbb1.example.org", "*.example.org:8443", "bbb1.example.org:0", "-a.example.org", "a..example.org"} {
		if got, err := JoinHosts(bad); err == nil {
			t.Errorf("%q accepted as %v", bad, got)
		}
	}
}
