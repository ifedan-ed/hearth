package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/audit"
	"hearth/internal/auth/session"
	"hearth/internal/auth/tries"
	"hearth/internal/fault"
	"hearth/internal/kv"
)

// A web view's sign-in from the native app. Some of the app's screens are
// Hearth's web pages in a web view (Office, the screens not yet native);
// they must open signed in without a second sign-in, and without the
// app's Bearer token ever being in a page, where a script could read it.
// So the app, with its Bearer session, asks for a ticket: a random secret
// that lives WebTicketTTL and works once. The web view posts it to the
// exchange, which answers with an ordinary browser cookie for a session
// that is a child of the app's (session.CreateChild): it ends at the
// latest when the app session ends (docs/decisions.md, "The web view's
// session from the app").

// WebTicketTTL is how long a ticket waits to be exchanged.
const WebTicketTTL = 60 * time.Second

// webTicketBytes is the ticket's randomness: 256 bits.
const webTicketBytes = 32

var (
	// ErrAppOnly refuses what only the native app's session may ask for
	// (the access rule AppSession in internal/httpapi answers it too).
	ErrAppOnly = fault.New(403, "app_only", "Only the Hearth app may do this")
	// errTicket is every refused exchange; the caller learns nothing more
	// (the HTTP door answers it with the sign-in page).
	errTicket = fault.New(401, "ticket_refused", "Sign in again")
)

// webTicket is what Valkey keeps under the ticket's hash: which app
// session asked, for whom, and where the web view should land.
type webTicket struct {
	Session string `json:"sid"`
	UserID  int64  `json:"uid"`
	Next    string `json:"next,omitempty"`
}

// webTicketKey is the ticket's place in Valkey: its SHA-256, never the
// ticket itself, so a copy of Valkey's data exchanges nothing.
func webTicketKey(ticket string) string {
	h := sha256.Sum256([]byte(ticket))
	return kv.Prefix + "wticket:" + hex.EncodeToString(h[:])
}

// WebTicket makes a ticket for an app session. next is where the web view
// lands after the exchange when the exchange names none; the caller has
// checked it is a path of this space (or left it empty).
func (s *Service) WebTicket(ctx context.Context, app *session.Session, next string) (string, error) {
	if app == nil || !app.App || app.State != session.Full {
		return "", ErrAppOnly
	}
	b := make([]byte, webTicketBytes)
	rand.Read(b)
	ticket := base64.RawURLEncoding.EncodeToString(b)
	raw, err := json.Marshal(webTicket{Session: app.ID, UserID: app.UserID, Next: next})
	if err != nil {
		return "", err
	}
	// NX: a ticket never overwrites another (256 random bits make that
	// theory, but the store says so rather than assumes it).
	if err := s.kv.Do(ctx, s.kv.B().Set().Key(webTicketKey(ticket)).Value(string(raw)).Nx().Px(WebTicketTTL).Build()).Error(); err != nil {
		return "", err
	}
	return ticket, nil
}

// ExchangeWebTicket turns a ticket into a web view's browser session.
// Taking the ticket deletes it (GETDEL), so it works once even when two
// requests race. A ticket that is unknown, used, expired, or whose app
// session or account has ended since is refused alike (errTicket), and
// counted against the network by the one guard on guessing
// (internal/auth/tries), as a failed passkey is: a ticket cannot be
// guessed, so there is no account count to climb. next is the ticket's
// own landing place ("" for none).
func (s *Service) ExchangeWebTicket(ctx context.Context, c Client, ticket string) (res Result, next string, err error) {
	try, err := s.begin(ctx, c, tries.WebTicket, "", "", "")
	if err != nil {
		return Result{}, "", err
	}
	rec, ok, err := s.takeWebTicket(ctx, ticket)
	if err != nil {
		try.Void(ctx)
		return Result{}, "", err
	}
	var parent *session.Session
	if ok {
		parent, err = s.sessions.Find(ctx, rec.UserID, rec.Session)
		if err != nil {
			return Result{}, "", err
		}
	}
	if parent != nil {
		if alive, err := s.sessions.Alive(ctx, parent.ID); err != nil {
			return Result{}, "", err
		} else if !alive || !parent.App || parent.State != session.Full {
			parent = nil
		}
	}
	if parent == nil {
		_ = s.record(ctx, audit.Actor{}, audit.SigninFailed, audit.Target{Type: "user"}, map[string]any{"step": "web_ticket"})
		return Result{}, "", try.Wrong(ctx, errTicket)
	}
	row, err := s.user(ctx, parent.UserID)
	if err != nil {
		return Result{}, "", errTicket
	}
	if row.DisabledAt != nil {
		return Result{}, "", errTicket
	}
	token, child, err := s.sessions.CreateChild(ctx, parent, c.ip(), c.UserAgent)
	if err != nil {
		return Result{}, "", err
	}
	err = s.record(ctx, actorOf(row), audit.WebViewFromApp, target(row), map[string]any{"method": parent.Method})
	return Result{Token: token, Session: child, UserID: row.ID}, rec.Next, err
}

// takeWebTicket reads and deletes a ticket; ok is false when there is
// none (or the text cannot be one, which costs no Valkey round trip).
func (s *Service) takeWebTicket(ctx context.Context, ticket string) (webTicket, bool, error) {
	var rec webTicket
	if b, err := base64.RawURLEncoding.DecodeString(ticket); err != nil || len(b) != webTicketBytes {
		return rec, false, nil
	}
	raw, err := s.kv.Do(ctx, s.kv.B().Getdel().Key(webTicketKey(ticket)).Build()).AsBytes()
	if valkey.IsValkeyNil(err) {
		return rec, false, nil
	}
	if err != nil {
		return rec, false, err
	}
	if err := json.Unmarshal(raw, &rec); err != nil {
		return rec, false, err
	}
	return rec, true, nil
}
