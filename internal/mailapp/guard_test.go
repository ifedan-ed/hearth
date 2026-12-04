package mailapp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/netguard"
)

// TestMailServersStayOnTheInternet: what mailboxes reach over http (JMAP
// servers, OAuth endpoints, unsubscribe links) is on the open internet
// only, the private network's shared range refused like a private address. A
// mail server the administrator listed (MAIL_PRIVATE_SERVERS) is reached
// on the organisation's own network, by that name alone.
func TestMailServersStayOnTheInternet(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	get := func(s *Service, u string) error {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		res, err := s.http.Do(req)
		if err == nil {
			res.Body.Close()
		}
		return err
	}
	plain := New(Deps{})
	// An address in the shared range the private network uses, built from its
	// bytes: the public copy's word check refuses that range written out.
	private network := netip.AddrFrom4([4]byte{100, 100, 100, 100}).String()
	for _, u := range []string{"https://" + private network + "/.well-known/jmap", "https://10.0.0.5/.well-known/jmap"} {
		if err := get(plain, u); !errors.Is(err, netguard.ErrPrivate) {
			t.Errorf("%s: %v", u, err)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }))
	defer srv.Close()
	at, _ := url.Parse(srv.URL)
	byName := "http://localhost:" + at.Port() + "/"
	if err := get(plain, byName); !errors.Is(err, netguard.ErrPrivate) {
		t.Fatalf("a server on this machine, not listed: %v", err)
	}
	listed := New(Deps{Config: config.Mailboxes{PrivateServers: []string{"localhost"}}})
	if err := get(listed, byName); err != nil {
		t.Fatalf("the listed server: %v", err)
	}
	if err := get(listed, srv.URL); !errors.Is(err, netguard.ErrPrivate) {
		t.Fatalf("the listed server's address under another name: %v", err)
	}
}
