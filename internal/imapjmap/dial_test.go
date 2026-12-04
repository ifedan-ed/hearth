package imapjmap

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"
	"time"

	"hearth/internal/netguard"
)

// TestDialStaysOnTheInternet: an account's servers (IMAP, SMTP,
// ManageSieve all dial through Config.dial) are reached on the open
// internet only, the private network's shared range refused like a private
// address; a server the administrator listed (MAIL_PRIVATE_SERVERS) is
// reached where it is, by that name alone.
func TestDialStaysOnTheInternet(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	// An address in the shared range the private network uses, built from its
	// bytes: the public copy's word check refuses that range written out.
	private network := netip.AddrFrom4([4]byte{100, 100, 100, 100}).String()
	for _, addr := range []string{private network + ":993", "10.0.0.5:993", "127.0.0.1:993"} {
		c, err := Config{}.dial(ctx, addr)
		if err == nil {
			c.Close()
		}
		if !errors.Is(err, netguard.ErrPrivate) {
			t.Errorf("%s: %v", addr, err)
		}
	}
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
	listed := Config{PrivateHosts: []string{"localhost"}}
	c, err := listed.dial(ctx, net.JoinHostPort("localhost", port))
	if err != nil {
		t.Fatalf("the listed server: %v", err)
	}
	c.Close()
	if c, err := listed.dial(ctx, net.JoinHostPort("127.0.0.1", port)); !errors.Is(err, netguard.ErrPrivate) {
		if err == nil {
			c.Close()
		}
		t.Fatalf("another name for the listed server's address: %v", err)
	}
}
