// Package netguard keeps Hearth's outgoing connections to addresses a
// person names (a calendar feed, a clipped picture, a federated server, a
// mail server, their own storage, a link to fetch) away from Hearth's own
// network: only addresses on the open internet are dialled, judged after
// the name is resolved, so a name that points at 10.0.0.5, 127.0.0.1 or
// a private network address gets nowhere.
//
// The check is made on the address actually dialled (net.Dialer.Control),
// not on the name, so DNS rebinding between a check and the connection
// cannot slip past it, and every redirect's connection is judged too.
// There is one rule, Internet, for every caller. Tests on one machine
// switch it off explicitly.
package netguard

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"syscall"
	"time"
)

// ErrPrivate is the refusal; callers wrap it with what was being reached.
var ErrPrivate = errors.New("refusing a private address")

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

// Internet says whether ip is on the open internet: a global unicast
// address that is not private, loopback or link-local, and in none of
// the special blocks; a 6to4 address only when the IPv4 address it
// carries is.
func Internet(ip netip.Addr) bool {
	// Without its zone (%eth0): no prefix contains an address that has one.
	ip = ip.Unmap().WithZone("")
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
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
	return Guarded(d)
}

// DialFunc is a dial function as http.Transport.DialContext takes it.
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// DialerWithHosts is InternetDialer's dialling, plus the hosts an
// administrator listed by name (mail servers on the organisation's own
// network, MAIL_PRIVATE_SERVERS): a connection to exactly such a host,
// as the caller names it, is made wherever its name resolves, and every
// other one is held to Internet. The list is the administrator's alone:
// a person naming another host that resolves to the same private
// address is refused, because that name is not on it. With allowPrivate
// (tests on one machine) nothing is refused.
func DialerWithHosts(timeout time.Duration, allowPrivate bool, hosts []string) DialFunc {
	guarded := InternetDialer(timeout, allowPrivate)
	if len(hosts) == 0 || allowPrivate {
		return guarded.DialContext
	}
	open := Dialer(timeout)
	listed := make(map[string]bool, len(hosts))
	for _, h := range hosts {
		listed[hostKey(h)] = true
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if listed[hostKey(host)] {
			return open.DialContext(ctx, network, addr)
		}
		return guarded.DialContext(ctx, network, addr)
	}
}

// hostKey is a host name as it is compared: lower case, no final dot.
func hostKey(h string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".")
}
