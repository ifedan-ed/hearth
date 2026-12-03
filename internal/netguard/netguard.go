// Package netguard keeps Hearth's outgoing connections to addresses a
// person names (a calendar feed, a federated server, a mail server, an
// unsubscribe link) away from Hearth's own network: private, loopback and
// link-local addresses are refused after the name is resolved, so a name
// that points at 10.0.0.5 or 127.0.0.1 gets nowhere.
//
// The check is made on the address actually dialled (net.Dialer.Control),
// not on the name, so DNS rebinding between a check and the connection
// cannot slip past it. Tests on one machine switch it off explicitly.
package netguard

import (
	"errors"
	"net"
	"net/netip"
	"syscall"
	"time"
)

// ErrPrivate is the refusal; callers wrap it with what was being reached.
var ErrPrivate = errors.New("refusing a private address")

// Public says whether ip is an ordinary address on the internet.
func Public(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast()
}

// Dialer is a dialer with the given connect timeout that refuses
// non-public addresses unless allowPrivate.
func Dialer(timeout time.Duration, allowPrivate bool) *net.Dialer {
	d := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
	if !allowPrivate {
		d.Control = control
	}
	return d
}

func control(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !Public(ip) {
		return ErrPrivate
	}
	return nil
}

// special are address blocks that are not "private" to Go's netip but
// are no more the open internet: the shared space carrier-grade NAT and
// a private network use (100.64.0.0/10, which reaches this server's private network),
// "this network", the IETF protocol block, the benchmarking block, the
// reserved block, and NAT64's prefixes (which carry an IPv4 address the
// check would otherwise not see). On the IPv6 side also: the old
// site-local block (fec0::/10, private in all but name), IPv4-compatible
// addresses (::/96, "::127.0.0.1", which an old tunnel driver delivers
// to the IPv4 address inside), Teredo (2001::/32, whose IPv4 address is
// hidden in its bits and reached through a tunnel), the documentation
// block and the discard block.
var special = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("fec0::/10"),
	netip.MustParsePrefix("::/96"),
	netip.MustParsePrefix("2001::/32"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("100::/64"),
}

// sixToFour is 6to4's block: an IPv6 address that carries an IPv4 one in
// its bits 16 to 48 and is delivered there by a relay, so it is judged by
// that IPv4 address.
var sixToFour = netip.MustParsePrefix("2002::/16")

// Internet says whether ip is on the open internet: Public, and in none
// of the special blocks; a 6to4 address only when the IPv4 address it
// carries is. Fetches of pages anyone can name (the Copilot's web
// reading, a link's download) are held to it; the older callers keep
// Public, whose meaning their deployments rely on.
func Internet(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !Public(ip) {
		return false
	}
	for _, p := range special {
		if p.Contains(ip) {
			return false
		}
	}
	if sixToFour.Contains(ip) {
		b := ip.As16()
		return Internet(netip.AddrFrom4([4]byte{b[2], b[3], b[4], b[5]}))
	}
	return true
}

// InternetDialer is a dialer held to Internet on every connection it
// makes (each redirect's too), unless allowPrivate (tests on one
// machine).
func InternetDialer(timeout time.Duration, allowPrivate bool) *net.Dialer {
	d := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
	if !allowPrivate {
		d.Control = func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			ip, err := netip.ParseAddr(host)
			if err != nil || !Internet(ip) {
				return ErrPrivate
			}
			return nil
		}
	}
	return d
}
