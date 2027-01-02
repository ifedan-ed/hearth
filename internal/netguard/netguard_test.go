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
		"64:ff9b::a00:5%eth0": false, "fec0::1%eth0": false, "2001::1%eth0": false,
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

// TestInternetDialerRefusesTheTailnet: the shared range a private network and
// carrier-grade NAT use is refused before anything is sent. (The older
// guard, which every caller once used, let it through.)
func TestInternetDialerRefusesTheTailnet(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for _, addr := range []string{"100.100.100.100:80", "100.64.0.1:443", "[64:ff9b::a00:5]:80", "[2002:a00:1::1]:80"} {
		c, err := InternetDialer(time.Second, false).DialContext(ctx, "tcp", addr)
		if err == nil {
			c.Close()
		}
		if !errors.Is(err, ErrPrivate) {
			t.Errorf("%s: %v", addr, err)
		}
	}
}

// TestDialerWithHosts: a host the administrator listed is reached where
// it is, by exactly the name listed (case and a final dot aside); every
// other name is held to the open internet, also one that resolves to
// the same private address.
func TestDialerWithHosts(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	ctx := context.Background()
	reach := func(dial DialFunc, host string) error {
		c, err := dial(ctx, "tcp", net.JoinHostPort(host, port))
		if err == nil {
			c.Close()
		}
		return err
	}
	listed := DialerWithHosts(2*time.Second, false, []string{" LocalHost. "})
	if err := reach(listed, "localhost"); err != nil {
		t.Fatalf("the listed host: %v", err)
	}
	if err := reach(listed, "127.0.0.1"); !errors.Is(err, ErrPrivate) {
		t.Fatalf("another name for the same address: %v", err)
	}
	if err := reach(DialerWithHosts(2*time.Second, false, nil), "localhost"); !errors.Is(err, ErrPrivate) {
		t.Fatalf("nothing listed: %v", err)
	}
	if err := reach(DialerWithHosts(2*time.Second, true, nil), "127.0.0.1"); err != nil {
		t.Fatalf("tests on one machine: %v", err)
	}
}
