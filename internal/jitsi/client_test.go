package jitsi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const secret = "a synthetic jitsi app secret of 32+ bytes"

func TestNewChecksTheServer(t *testing.T) {
	for _, bad := range []struct{ origin, app, secret string }{
		{"http://meet.example.org", "", ""},
		{"https://meet.example.org/path", "", ""},
		{"https://user@meet.example.org", "", ""},
		{"https://meet.example.org?x=1", "", ""},
		{"https://meet.example.org:0", "", ""},
		{"https://meet.example.org", "app", ""},
		{"https://meet.example.org", "", secret},
		{"https://meet.example.org", "app", "short"},
		{"https://meet.example.org", "two words", secret},
	} {
		if _, err := New(bad.origin, bad.app, bad.secret); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	a, err := New("https://Meet.Example.org:443/", "", "")
	if err != nil || a.Origin() != "https://meet.example.org" || a.Tokens() || a.Public() {
		t.Fatalf("origin %q tokens %v: %v", a.Origin(), a.Tokens(), err)
	}
	b, _ := New("https://meet.example.org", "app", secret)
	c, _ := New("https://other.example.org", "app", secret)
	if a.ConnectionID() == b.ConnectionID() || b.ConnectionID() == c.ConnectionID() || len(b.ConnectionID()) != 64 {
		t.Fatal("a changed server or app kept its connection")
	}
	if p, _ := New("https://meet.jit.si", "", ""); !p.Public() {
		t.Fatal("meet.jit.si not marked public")
	}
	if strings.Contains(b.GoString()+b.String(), secret) {
		t.Fatal("the secret in a client's formatting")
	}
}

func TestRooms(t *testing.T) {
	seen := map[string]bool{}
	for range 100 {
		r := NewRoomID()
		if !validRoom(r) || seen[r] {
			t.Fatalf("bad or repeated room %q", r)
		}
		seen[r] = true
	}
	for _, bad := range []string{"", "ABCDEF0123456789abcdef0123456789", "../" + strings.Repeat("a", 29), strings.Repeat("a", 31)} {
		if validRoom(bad) {
			t.Fatalf("accepted room %q", bad)
		}
	}
}

func TestJoinURL(t *testing.T) {
	room := NewRoomID()
	now := time.Now()
	open, _ := New("https://meet.example.org", "", "")
	link, err := open.JoinURL(room, "x", "Zoë Ä", false, now)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(link)
	if err != nil || u.Path != "/hearth-"+room || u.RawQuery != "" || !strings.HasPrefix(u.Fragment, "userInfo.displayName=") {
		t.Fatalf("link %q", link)
	}
	var name string
	if json.Unmarshal([]byte(strings.TrimPrefix(u.Fragment, "userInfo.displayName=")), &name) != nil || name != "Zoë Ä" {
		t.Fatalf("display name %q", u.Fragment)
	}
	if _, err := open.JoinURL("bad", "x", "Sam", false, now); err == nil {
		t.Fatal("joined a room of another form")
	}
	if _, err := open.JoinURL(room, "x", "line\nbreak", false, now); err == nil {
		t.Fatal("a name with a control character")
	}

	signed, _ := New("https://meet.example.org", "hearth-app", secret)
	for _, host := range []bool{true, false} {
		link, err := signed.JoinURL(room, "person-1", "Sam", host, now)
		if err != nil {
			t.Fatal(err)
		}
		at, tok, ok := strings.Cut(link, "?jwt=")
		if !ok || at != "https://meet.example.org/hearth-"+room {
			t.Fatalf("link %q", link)
		}
		var c claims
		if _, err := jwt.ParseWithClaims(tok, &c, func(*jwt.Token) (any, error) { return []byte(secret), nil },
			jwt.WithValidMethods([]string{"HS256"}), jwt.WithAudience("jitsi"), jwt.WithIssuer("hearth-app"),
			jwt.WithSubject("meet.example.org"), jwt.WithExpirationRequired()); err != nil {
			t.Fatal(err)
		}
		if c.Room != "hearth-"+room || c.Context.User.Name != "Sam" || c.Context.User.ID != "person-1" ||
			c.Context.User.Moderator != host || c.ExpiresAt.Sub(now) > tokenLife || c.ExpiresAt.Sub(now) < tokenLife-time.Second {
			t.Fatalf("claims %+v", c)
		}
	}
	// A token past its time no longer opens the room.
	old, _ := signed.JoinURL(room, "p", "Sam", false, now.Add(-10*time.Minute))
	_, tok, _ := strings.Cut(old, "?jwt=")
	if _, err := jwt.Parse(tok, func(*jwt.Token) (any, error) { return []byte(secret), nil }); err == nil {
		t.Fatal("an expired token was accepted")
	}
}

func TestPing(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(status)
	}))
	defer srv.Close()
	c, err := New(srv.URL, "", "")
	if err != nil {
		t.Fatal(err)
	}
	// Without trusting the stand-in's certificate the test fails.
	if c.Ping(t.Context()) == nil {
		t.Fatal("an untrusted certificate passed")
	}
	c.WithHTTP(srv.Client())
	if err := c.Ping(t.Context()); err != nil {
		t.Fatal(err)
	}
	status = http.StatusFound
	if c.Ping(t.Context()) == nil {
		t.Fatal("a redirect passed")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if c.Ping(ctx) == nil {
		t.Fatal("a cancelled test passed")
	}
}
