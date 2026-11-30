package auth

import (
	"net/netip"
	"testing"
)

// TestSameNetwork: what the Connect a device page calls the browser's own
// address (docs/sync-api.md 3.6): the same address, or two IPv6 addresses
// in one /64; never an IPv4 address against an IPv6 one, and never an
// address that is not known.
func TestSameNetwork(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"203.0.113.9", "203.0.113.9", true},
		{"203.0.113.9", "203.0.113.10", false},
		{"::ffff:203.0.113.9", "203.0.113.9", true},
		{"2001:db8:1:2:aaaa::1", "2001:db8:1:2:bbbb::2", true},
		{"2001:db8:1:3::1", "2001:db8:1:2::1", false},
		{"2001:db8::1", "203.0.113.9", false},
	} {
		if got := sameNetwork(netip.MustParseAddr(c.a), netip.MustParseAddr(c.b)); got != c.want {
			t.Errorf("%s and %s: %v", c.a, c.b, got)
		}
	}
	if sameNetwork(netip.Addr{}, netip.Addr{}) || sameNetwork(netip.MustParseAddr("203.0.113.9"), netip.Addr{}) {
		t.Error("an unknown address is the same as nothing")
	}
}

// TestDecideForm: connect comes in the form of the grant's kind (3.6).
func TestDecideForm(t *testing.T) {
	code := "KXTR-4492"
	for _, c := range []struct {
		approval string
		code     *string
		ok       bool
	}{
		{ApprovalBrowser, nil, true},
		{ApprovalBrowser, &code, false},
		{ApprovalCode, &code, true},
		{ApprovalCode, nil, false},
	} {
		if err := decideForm(grantState{Approval: c.approval}, c.code); (err == nil) != c.ok {
			t.Errorf("%s, code %v: %v", c.approval, c.code != nil, err)
		}
	}
}
