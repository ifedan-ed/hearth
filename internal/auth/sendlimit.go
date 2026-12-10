package auth

import (
	"context"
	"log/slog"
	"strconv"
	"time"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/auth/tries"
	"hearth/internal/fault"
	"hearth/internal/publink"
)

// The one control on mail a signed-out stranger can cause (a sign-in
// code, a reset link, a sign-up's confirmation), beside the count of
// wrong tries that guards the secrets themselves: Hearth's limiter for
// signed-out forms (internal/publink), counted in Valkey so every
// instance shares it, once per account or address mailed and once per
// network asking (an IPv4 address or an IPv6 /64, as the wrong tries
// count networks). No CAPTCHA and no further limits.
const (
	// MailsPerAccount: this many such mails to one account or address in
	// MailsWindow. Past it nothing is sent and the answer stays the same.
	MailsPerAccount = 5
	// MailsPerNetwork: this many requests for such mail from one network
	// in MailsWindow, whoever they name: high enough for an office behind
	// one address, low enough to stop a script. Past it the answer is the
	// same refusal for every name.
	MailsPerNetwork = 60
	MailsWindow     = time.Hour
)

// errTooManyMails refuses a network past MailsPerNetwork.
var errTooManyMails = fault.New(429, "too_many_requests", "Too many requests. Try again later.")

// mailGate holds the two counts.
type mailGate struct {
	perAccount, perNetwork *publink.Limiter
}

func newMailGate(kv valkey.Client) *mailGate {
	return &mailGate{
		perAccount: publink.NewLimiterOf(kv, "signin-mail", MailsPerAccount, MailsWindow),
		perNetwork: publink.NewLimiterOf(kv, "signin-mail-net", MailsPerNetwork, MailsWindow),
	}
}

// network counts one request from c's network and refuses past the
// limit. Without Valkey the request is refused, as a try is: never let
// through uncounted.
func (g *mailGate) network(ctx context.Context, c Client) error {
	ok, err := g.perNetwork.Allow(ctx, tries.Network(c.IP))
	if err != nil {
		return tries.ErrUnavailable
	}
	if !ok {
		return errTooManyMails
	}
	return nil
}

// account counts one mail to an account and says whether it may go.
func (g *mailGate) account(ctx context.Context, log *slog.Logger, userID int64) bool {
	return g.target(ctx, log, "u"+strconv.FormatInt(userID, 10))
}

// target is account for a mail to something that is no account yet (an
// address asking for one, by its hash).
func (g *mailGate) target(ctx context.Context, log *slog.Logger, key string) bool {
	ok, err := g.perAccount.Allow(ctx, key)
	if err != nil {
		log.WarnContext(ctx, "sign-in mail not counted, not sent", "err", err)
		return false
	}
	return ok
}

// MailGate counts a signed-out request that may cause mail against its
// network (a sign-up, internal/users signup.go, whose mails Hearth's
// users package sends); MailAllowed counts one mail to an address that
// has no account yet and says whether it may go.
func (s *Service) MailGate(ctx context.Context, c Client) error { return s.mails.network(ctx, c) }

// MailAllowed: see MailGate.
func (s *Service) MailAllowed(ctx context.Context, address string) bool {
	return s.mails.target(ctx, s.log, "a"+tries.Unknown(address))
}
