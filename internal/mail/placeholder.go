package mail

import (
	"net/mail"
	"strings"
)

// reservedDomains never receive mail (RFC 2606 and RFC 6761): addresses
// in them are placeholders, written where a real one was not known.
var reservedDomains = []string{"example.com", "example.net", "example.org"}

// reservedTLDs are the same for whole top-level names. ".test" is left
// out on purpose: the throwaway mail servers of the tests receive there.
var reservedTLDs = []string{"invalid", "example", "localhost", "local"}

// Placeholder says whether an address cannot be a real mailbox: not an
// address at all, or one in a domain reserved for examples. Mail written
// to people who typed their own address (a booking, a poll) is never sent
// to one: it would bounce, or reach someone who never asked for it.
func Placeholder(address string) bool {
	a, err := mail.ParseAddress(address)
	if err != nil || a.Name != "" || a.Address != strings.TrimSpace(address) {
		return true
	}
	_, domain, ok := strings.Cut(strings.ToLower(a.Address), "@")
	if !ok || !strings.Contains(domain, ".") || strings.HasSuffix(domain, ".") {
		return true
	}
	for _, d := range reservedDomains {
		if domain == d || strings.HasSuffix(domain, "."+d) {
			return true
		}
	}
	tld := domain[strings.LastIndex(domain, ".")+1:]
	for _, t := range reservedTLDs {
		if tld == t {
			return true
		}
	}
	return false
}
