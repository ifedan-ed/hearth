package appointments

// The control on the public forms: each link takes at most publink.Limit
// submissions in publink.Window (publink/limit.go says why that is
// enough). A booking also sends mail to an address nobody has proved is
// theirs, so what visitors make Hearth send one address is counted over
// every page (addressAllowed).

// The limiter itself is shared with every public page
// (internal/publink); Appointments counts under its own name.

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"time"
)

// What visitors can have mailed to one address: more than somebody
// booking, moving and cancelling a few appointments a day needs.
const (
	AddressMails  = 10
	AddressWindow = 24 * time.Hour
)

// allowed asks the limiter; a limiter that cannot answer lets the
// submission through (the forms stay usable when Valkey hiccups).
func (s *Service) allowed(ctx context.Context, key string) bool {
	return s.within(ctx, s.limit, key)
}

// addressAllowed counts a mail a visitor causes to an address, whichever
// page it comes from. The part after a "+" names the same mailbox. Only a
// hash of the address goes to the counter.
func (s *Service) addressAllowed(ctx context.Context, address string) bool {
	name, host, _ := strings.Cut(strings.ToLower(strings.TrimSpace(address)), "@")
	if host == "" {
		return true // no address: the form says so
	}
	name, _, _ = strings.Cut(name, "+")
	sum := sha256.Sum256([]byte(name + "@" + host))
	return s.within(ctx, s.addressLimit, base64.RawURLEncoding.EncodeToString(sum[:16]))
}

func (s *Service) within(ctx context.Context, l Limiter, key string) bool {
	if l == nil {
		return true
	}
	ok, err := l.Allow(ctx, key)
	if err != nil {
		s.log.WarnContext(ctx, "appointments limit not checked", "err", err)
		return true
	}
	return ok
}
