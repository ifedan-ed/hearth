package httpapi

import (
	"context"
	"net/http"
	"net/url"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"hearth/internal/audit"
	"hearth/internal/auth/session"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/mailconsole"
	"hearth/internal/reqctx"
)

// Hearth Mail's admin console through Hearth (internal/mailconsole): the
// gate the reverse proxy asks before serving the console (forward_auth),
// the door that lets an admin's browser through it, and the assertion that
// signs the console in to the mail server without a second password.
//
// Who gets where: the door (open) takes an admin with a fresh password
// confirmation, as every change in Administration does; the gate then
// asks, on every request, that the same session is still signed in and
// still an admin's; the assertion goes only to an admin's session that
// came through the gate.

// MailConsoleGate: the console's gate cookie (forward_auth from the
// proxy), decided by mailConsoleGateAccess. Nothing else opens it.
var MailConsoleGate = Access{name: "mail-console-gate", level: levelMailConsoleGate}

// mailConsoleHome is where in Hearth the console is opened from: a
// sign-in that did not come through the gate is sent there.
const mailConsoleHome = "/admin/mailboxes"

type mailConsoleOpenOutput struct {
	Body struct {
		URL string `json:"url" doc:"Where to send the browser: the console's host, with a one-time ticket good for a minute"`
	}
}

type mailConsoleEnterInput struct {
	Ticket string `query:"ticket" maxLength:"128"`
}

type mailConsoleSignInInput struct {
	// The console's authorization request as the mail server passed it
	// on; read whole and checked by mailconsole.ParseAuthorize.
	ResponseType  string `query:"response_type" maxLength:"16"`
	ClientID      string `query:"client_id" maxLength:"2048"`
	RedirectURI   string `query:"redirect_uri" maxLength:"2048"`
	State         string `query:"state" maxLength:"1024"`
	CodeChallenge string `query:"code_challenge" maxLength:"128"`
	Method        string `query:"code_challenge_method" maxLength:"16"`
	Scope         string `query:"scope" maxLength:"1024"`
	Nonce         string `query:"nonce" maxLength:"512"`
	Theme         string `query:"theme" maxLength:"16"`
}

func (s *Server) registerMailConsole() {
	tags := []string{"Mail console"}

	register(s, huma.Operation{OperationID: "mail-console-forward-auth", Method: http.MethodGet, Path: "/admin/forward-auth", Tags: tags,
		DefaultStatus: http.StatusNoContent, Summary: "The reverse proxy's forward_auth for the mail server's admin console",
		Description: "Reads only the console's gate cookie. 204: the session the cookie names is still signed in and an admin's; " +
			"401: no gate or the session ended; 403: no longer an admin. No body, no parameters."}, MailConsoleGate,
		func(ctx context.Context, _ *struct{}) (*struct{}, error) { return nil, nil })

	register(s, huma.Operation{OperationID: "mail-console-open", Method: http.MethodPost, Path: "/admin/mail-console/open", Tags: tags,
		Summary:     "Open the mail server's admin console: a one-time ticket through its gate",
		Description: "Answers the console's address with a ticket; sending the browser there sets the gate cookie on the console's host."}, AdminFresh,
		func(ctx context.Context, _ *struct{}) (*mailConsoleOpenOutput, error) {
			if s.mailConsole == nil {
				return nil, mailconsole.ErrOff
			}
			p := principal(ctx)
			to, err := s.mailConsole.Ticket(ctx, p.Session.ID, p.User.ID)
			if err != nil {
				return nil, err
			}
			// Written before the ticket leaves: an opening that cannot
			// be recorded does not happen.
			if err := audit.Record(ctx, store.New(s.pool), audit.Actor{ID: p.User.ID, Name: p.User.Username}, audit.MailConsoleOpened,
				audit.UserTarget(p.User.ID, p.User.Username), nil); err != nil {
				return nil, err
			}
			out := &mailConsoleOpenOutput{}
			out.Body.URL = to
			return out, nil
		})

	register(s, huma.Operation{OperationID: "mail-console-enter", Method: http.MethodGet, Path: "/mail-console/enter", Tags: tags,
		DefaultStatus: http.StatusSeeOther, Summary: "The console's host hands back the gate ticket",
		Description: "Reached on the console's host (" + mailconsole.EnterPath + ", which the proxy sends here). Sets the gate cookie for that " +
			"host and answers 303 to the console's start page; an unknown, used or late ticket is 401."}, Public,
		func(ctx context.Context, in *mailConsoleEnterInput) (*ssoRedirect, error) {
			if s.mailConsole == nil {
				return nil, mailconsole.ErrOff
			}
			value, err := s.mailConsole.Enter(ctx, in.Ticket)
			if err != nil {
				return nil, err
			}
			// A fixed place: the ticket's holder chooses nothing.
			return seeOther("/", s.mailConsoleCookie(value)), nil
		})

	register(s, huma.Operation{OperationID: "mail-console-sign-in", Method: http.MethodGet, Path: "/admin/mail-console/sign-in", Tags: tags,
		DefaultStatus: http.StatusSeeOther, Summary: "Sign the console in to the mail server with an assertion",
		Description: "A top-level navigation from the mail server's authorization endpoint, carrying the console's authorization request. " +
			"For an admin's session that came through the console's gate: 303 to the console's host with that request and a signed, " +
			"one-use assertion for the configured mail server account. For one that did not: 303 to Administration, where the console is opened."}, Admin,
		func(ctx context.Context, in *mailConsoleSignInInput) (*ssoRedirect, error) {
			if s.mailConsole == nil {
				return nil, mailconsole.ErrOff
			}
			a, err := s.mailConsole.ParseAuthorize(url.Values{"response_type": {in.ResponseType}, "client_id": {in.ClientID},
				"redirect_uri": {in.RedirectURI}, "state": {in.State}, "code_challenge": {in.CodeChallenge}, "code_challenge_method": {in.Method},
				"scope": {in.Scope}, "nonce": {in.Nonce}, "theme": {in.Theme}})
			if err != nil {
				return nil, err
			}
			p := principal(ctx)
			// Only a session that passed the door (and its password
			// confirmation) is vouched for. Any other request, a link
			// someone planted included, gets nothing signed.
			opened, err := s.mailConsole.Opened(ctx, p.Session.ID)
			if err != nil {
				return nil, err
			}
			if !opened {
				return seeOther(mailConsoleHome), nil
			}
			to, jti, err := s.mailConsole.Assert(p.User.ID, p.User.Username, a)
			if err != nil {
				return nil, err
			}
			// Written before the browser leaves: a sign-in that cannot be
			// recorded does not happen.
			if err := audit.Record(ctx, store.New(s.pool), audit.Actor{ID: p.User.ID, Name: p.User.Username}, audit.MailConsoleSignin,
				audit.UserTarget(p.User.ID, p.User.Username), map[string]any{"account": s.mailConsole.Account(), "assertion": jti}); err != nil {
				return nil, err
			}
			return seeOther(to), nil
		})
}

// mailConsoleCookie is the gate cookie on the console's host: HttpOnly,
// SameSite=Lax (sent when the admin follows a link to the console), and
// __Host- and Secure on https. It lasts the browser's session; the record
// it names lives at most mailconsole.GateTTL.
func (s *Server) mailConsoleCookie(value string) http.Cookie {
	return http.Cookie{Name: s.mailConsole.CookieName(), Value: value, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: s.mailConsole.Secure()}
}

// mailConsoleGateAccess decides the proxy's forward_auth for the console.
// It reads the gate cookie and nothing else the request carries (Hearth's
// own cookie is not on the console's host, and an Authorization header is
// refused), so the endpoint answers one question about one browser and
// cannot be used to ask about anything else. The answer is checked again
// on every request: the session the cookie names must still be a full
// browser sign-in of an admin. Every failure refuses: an error reading
// Valkey or the database is a 5xx, which the proxy does not let through
// either.
func (s *Server) mailConsoleGateAccess(ctx huma.Context, next func(huma.Context)) {
	if ctx.Header("Authorization") != "" {
		s.writeErr(ctx, errSyncToken)
		return
	}
	if s.mailConsole == nil {
		// No gate can exist: whoever asks is not signed in to it.
		s.writeErr(ctx, fault.Unauthorized)
		return
	}
	r, _ := humago.Unwrap(ctx)
	c, err := r.Cookie(s.mailConsole.CookieName())
	if err != nil {
		s.writeErr(ctx, fault.Unauthorized)
		return
	}
	sid, uid, ok, err := s.mailConsole.Gate(ctx.Context(), c.Value)
	if err != nil {
		s.writeErr(ctx, err)
		return
	}
	if !ok {
		s.writeErr(ctx, fault.Unauthorized)
		return
	}
	sess, err := s.auth.Sessions().GetByID(ctx.Context(), sid)
	if err != nil {
		s.writeErr(ctx, err)
		return
	}
	if sess == nil || sess.State != session.Full || sess.App || sess.UserID != uid {
		// Signed out, ended or expired: the gate shuts for good.
		_ = s.mailConsole.Shut(ctx.Context(), c.Value)
		s.writeErr(ctx, fault.Unauthorized)
		return
	}
	// Read fresh, as every admin's operation is (access.go, resolve): the
	// gate decides on admin rights, and an account kept in memory may be
	// a lost notification behind the database (internal/users, cache.go).
	row, err := s.users.FreshRow(ctx.Context(), uid)
	if err != nil {
		s.writeErr(ctx, err)
		return
	}
	if row == nil || row.DisabledAt != nil {
		_ = s.mailConsole.Shut(ctx.Context(), c.Value)
		s.writeErr(ctx, fault.Unauthorized)
		return
	}
	reqctx.SetUser(ctx.Context(), uid)
	if !row.IsAdmin || row.Kind == "guest" {
		s.writeErr(ctx, fault.Forbidden)
		return
	}
	next(ctx)
}
