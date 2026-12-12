// Package mailconsole lets Hearth's admins into Hearth Mail's admin
// console with their Hearth sign-in, and signs the console in to the mail
// server without a second password (docs/decisions.md, "One sign-in for
// the mail console"; docs/features.md, "Hearth Mail's admin console").
//
// Hearth is never an identity provider (internal/oidc is a client only),
// so this is two narrow pieces, each for this one console:
//
//   - The gate. The console is a separate site; the reverse proxy asks
//     Hearth before serving any of it (forward_auth). The console's host
//     never sees Hearth's own session cookie (it is __Host-, kept to
//     Hearth's host), so an admin is let through once by a one-time
//     ticket: Administration's button asks for it with the admin's
//     session and a fresh password confirmation, the console's host hands
//     it back (a path the proxy sends to Hearth), and the answer is a gate
//     cookie on the console's host. The cookie names the Hearth session,
//     never holds it: every check asks the session again, so the gate
//     shuts the moment the session ends or the admin stops being one.
//
//   - The assertion. The console signs in to the mail server with an
//     authorization code and PKCE. The mail server sends the console's
//     authorization request to Hearth; Hearth answers with an
//     Ed25519-signed assertion, good once and for 60 seconds, naming the
//     Hearth admin and the mail server's admin account, and sends the
//     browser back to the console's host, which passes it to the mail
//     server. The mail server checks it and issues its ordinary code.
//     Only a session that came through the gate gets one.
//
// The service is nil when MAIL_CONSOLE_* is not set.
package mailconsole

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"time"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/config"
	"hearth/internal/fault"
	"hearth/internal/kv"
)

// Paths on the console's host that the proxy sends elsewhere (the snippet
// in docs/features.md, "Hearth Mail's admin console"): EnterPath to Hearth's enter
// endpoint, AuthorizePath to the mail server's authorization endpoint
// (/login). CallbackPath is where the console takes its code, and
// ClientID the client the mail server registers for the console's
// address. All four are the contract with the mail server, the console
// and the proxy, so they are constants, not settings.
const (
	EnterPath     = "/.hearth/enter"
	AuthorizePath = "/.hearth/authorize"
	CallbackPath  = "/oauth/callback"
	ClientID      = "hearth-mail-admin"
)

// Lifetimes. TicketTTL is the gate ticket's wait for the console's host
// (one redirect). GateTTL bounds a gate cookie's record; the session it
// names usually ends it sooner, and every check asks the session anyway.
const (
	TicketTTL = 60 * time.Second
	GateTTL   = 12 * time.Hour
)

// secretBytes is the randomness of tickets, gate cookies and assertion
// ids: 256 bits.
const secretBytes = 32

var (
	// ErrTicket is every refused ticket: unknown, used or late. The
	// holder learns nothing more.
	ErrTicket = fault.New(401, "ticket_refused", "Open the console from Hearth again")
	// ErrOff: MAIL_CONSOLE_* is not set.
	ErrOff = fault.New(404, "not_found", "Not found")
)

// Service is the gate and the assertion signer.
type Service struct {
	cfg config.MailConsole
	// issuer is Hearth's origin, the assertion's iss.
	issuer string
	kv     valkey.Client
	now    func() time.Time
}

// New is the service for cfg, or nil when the console is not set up.
func New(cfg *config.Config, c valkey.Client) *Service {
	if !cfg.MailConsole.On() {
		return nil
	}
	return &Service{cfg: cfg.MailConsole, issuer: cfg.Origin(), kv: c, now: time.Now}
}

// CookieName is the gate cookie's name: __Host- on https, which keeps it
// to the console's exact host, path / and Secure.
func (s *Service) CookieName() string {
	if s.cfg.URL.Scheme == "https" {
		return "__Host-hearth-console"
	}
	return "hearth-console"
}

// Secure says whether the gate cookie is Secure (the console on https).
func (s *Service) Secure() bool { return s.cfg.URL.Scheme == "https" }

// gate is what Valkey keeps for a ticket and for a gate cookie: the
// Hearth session it stands for (by ID, never the session's token) and
// its account.
type gate struct {
	Session string `json:"sid"`
	UserID  int64  `json:"uid"`
}

// keyOf is a secret's place in Valkey: its SHA-256, so a copy of
// Valkey's data opens no gate.
func keyOf(kind, secret string) string {
	h := sha256.Sum256([]byte(secret))
	return kv.Prefix + "mconsole:" + kind + ":" + hex.EncodeToString(h[:])
}

// random is a fresh secret, URL-safe.
func random() string {
	b := make([]byte, secretBytes)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// openedKey marks a Hearth session that came through the gate: only such
// a session is given an assertion.
func openedKey(sessionID string) string { return kv.Prefix + "mconsole:opened:" + sessionID }

// Ticket makes a one-time ticket for an admin's session and answers the
// console's address that exchanges it.
func (s *Service) Ticket(ctx context.Context, sessionID string, userID int64) (string, error) {
	ticket := random()
	raw, err := json.Marshal(gate{Session: sessionID, UserID: userID})
	if err != nil {
		return "", err
	}
	// NX: a ticket never overwrites another.
	if err := s.kv.Do(ctx, s.kv.B().Set().Key(keyOf("ticket", ticket)).Value(string(raw)).Nx().Px(TicketTTL).Build()).Error(); err != nil {
		return "", err
	}
	return s.cfg.Origin() + EnterPath + "?" + url.Values{"ticket": {ticket}}.Encode(), nil
}

// Enter exchanges a ticket, once, for a gate cookie's value, and marks
// the ticket's session as through the gate. GETDEL makes the one use
// atomic: two exchanges of one ticket cannot both win.
func (s *Service) Enter(ctx context.Context, ticket string) (cookie string, err error) {
	if ticket == "" || len(ticket) > 128 {
		return "", ErrTicket
	}
	raw, err := s.kv.Do(ctx, s.kv.B().Getdel().Key(keyOf("ticket", ticket)).Build()).AsBytes()
	if valkey.IsValkeyNil(err) {
		return "", ErrTicket
	}
	if err != nil {
		return "", err
	}
	var g gate
	if err := json.Unmarshal(raw, &g); err != nil {
		return "", err
	}
	cookie = random()
	// One round trip for both records.
	for _, r := range s.kv.DoMulti(ctx,
		s.kv.B().Set().Key(keyOf("gate", cookie)).Value(string(raw)).Nx().Px(GateTTL).Build(),
		s.kv.B().Set().Key(openedKey(g.Session)).Value("1").Px(GateTTL).Build()) {
		if err := r.Error(); err != nil {
			return "", err
		}
	}
	return cookie, nil
}

// Opened says whether a Hearth session came through the gate (within
// GateTTL).
func (s *Service) Opened(ctx context.Context, sessionID string) (bool, error) {
	n, err := s.kv.Do(ctx, s.kv.B().Exists().Key(openedKey(sessionID)).Build()).AsInt64()
	return n == 1, err
}

// Gate is the session and account a gate cookie stands for; ok is false
// for an unknown or expired one.
func (s *Service) Gate(ctx context.Context, cookie string) (sessionID string, userID int64, ok bool, err error) {
	if cookie == "" || len(cookie) > 128 {
		return "", 0, false, nil
	}
	raw, err := s.kv.Do(ctx, s.kv.B().Get().Key(keyOf("gate", cookie)).Build()).AsBytes()
	if valkey.IsValkeyNil(err) {
		return "", 0, false, nil
	}
	if err != nil {
		return "", 0, false, err
	}
	var g gate
	if err := json.Unmarshal(raw, &g); err != nil {
		return "", 0, false, err
	}
	return g.Session, g.UserID, true, nil
}

// Shut forgets a gate cookie whose session has ended, so its next use
// costs one read, not two.
func (s *Service) Shut(ctx context.Context, cookie string) error {
	return s.kv.Do(ctx, s.kv.B().Del().Key(keyOf("gate", cookie)).Build()).Error()
}
