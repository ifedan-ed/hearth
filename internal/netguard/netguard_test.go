package netguard

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"
)

// TestInternet: ordinary addresses pass; private, loopback, link-local,
// the private network's shared space, NAT64, the reserved blocks and the IPv6
// blocks that reach IPv4 by tunnel (unless the address inside is on the
// internet) do not.
func TestInternet(t *testing.T) {
	for s, want := range map[string]bool{
		"8.8.8.8": true, "2606:4700::1111": true, "93.184.216.34": true,
		"10.0.0.5": false, "127.0.0.1": false, "169.254.1.1": false, "192.168.1.1": false, "172.16.0.1": false,
		"100.100.100.100": false, "100.64.0.1": false, "0.1.2.3": false, "198.18.0.1": false, "240.0.0.1": false,
		"::1": false, "fd00::1": false, "fe80::1": false, "64:ff9b::a00:5": false, "::ffff:10.0.0.1": false,
		// IPv6 blocks that lead back into IPv4 or nowhere: site-local,
		// IPv4-compatible (::127.0.0.1, ::10.0.0.1), Teredo, the
		// documentation and discard blocks; 6to4 judged by the IPv4
		// address it carries.
		"fec0::1": false, "::7f00:1": false, "::a00:1": false, "2001::1": false, "2001:db8::1": false, "100::1": false,
		"2002:7f00:1::1": false, "2002:a00:1::1": false, "2002:a9fe:a9fe::1": false, "2002:808:808::1": true,
	} {
		if got := Internet(netip.MustParseAddr(s)); got != want {
			t.Errorf("%s: %v", s, got)
		}
	}
}

// TestInternetDialerRefusesLocal: a server on this machine is refused
// at the connection, and reached only when private addresses are
// allowed (tests).
func TestInternetDialerRefusesLocal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }))
	defer srv.Close()
	get := func(allow bool) error {
		c := &http.Client{Transport: &http.Transport{DialContext: InternetDialer(2*time.Second, allow).DialContext}}
		req, _ := http.NewRequestWithContext(context.Background(), "GET", srv.URL, nil)
		res, err := c.Do(req)
		if err == nil {
			res.Body.Close()
		}
		return err
	}
	if err := get(false); err == nil || !errors.Is(err, ErrPrivate) {
		var op *net.OpError
		if !errors.As(err, &op) {
			t.Fatalf("a local server was reached: %v", err)
		}
	}
	if err := get(true); err != nil {
		t.Fatalf("allowed: %v", err)
	}
}
