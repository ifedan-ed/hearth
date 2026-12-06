package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"time"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/kv"

	"hearth/internal/audit"
	"hearth/internal/auth/session"
	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/fault"
	"hearth/internal/orgpolicy"
)

// Sign-in through the organisation's own identity provider (internal/sso;
// docs/plans/organisations.md, O10a). The provider proves who somebody is;
// internal/sso finds or makes their account; the session is made here, by
// the same signIn as every other way in, so the two-factor policies, the
// session limits and the audit hold alike (AGENTS.md, Organisations).

// errSSORequired refuses Hearth's own sign-in to someone whose policy
// makes the provider their only way in. The sign-in page shows the
// provider's button with it.
var errSSORequired = fault.New(403, "sso_required", "Sign in through your organisation")

// SetSSO wires in whether the provider is switched on now (internal/sso's
// cached settings), which SSO-only policies need: while it is off they do
// not apply, so nobody is locked out by a provider that is not there.
// Called at start-up only.
func (s *Service) SetSSO(on func(ctx context.Context) bool) { s.ssoOn = on }

// refuseUnderSSO is an SSO-only policy's word on a sign-in by another
// way. Hearth's admins are never refused: their own sign-in is the way
// in when the provider is down or misconfigured.
func (s *Service) refuseUnderSSO(ctx context.Context, row store.User, method string, eff orgpolicy.Effective) error {
	if !eff.SSOOnly || row.IsAdmin || method == session.SigninSSO || method == session.SigninSSOMFA || s.ssoOn == nil || !s.ssoOn(ctx) {
		return nil
	}
	_ = s.record(ctx, actorOf(row), audit.SigninFailed, target(row), map[string]any{"step": "sso_required"})
	return errSSORequired
}

// ssoRequired is refuseUnderSSO with the person's policy read here (the
// password step asks before any second step).
func (s *Service) ssoRequired(ctx context.Context, q *store.Queries, row store.User, method string) error {
	if row.Kind == "guest" || row.IsAdmin || s.ssoOn == nil || !s.ssoOn(ctx) {
		return nil
	}
	eff, err := orgpolicy.For(ctx, q, row.ID)
	if err != nil {
		return err
	}
	return s.refuseUnderSSO(ctx, row, method, eff)
}

// ssoOnly says whether the provider is this person's only way in now,
// without refusing or recording anything: asked before a code or a reset
// link is mailed, which such an account gets none of.
func (s *Service) ssoOnly(ctx context.Context, q *store.Queries, row store.User) (bool, error) {
	if row.Kind == "guest" || row.IsAdmin || s.ssoOn == nil || !s.ssoOn(ctx) {
		return false, nil
	}
	eff, err := orgpolicy.For(ctx, q, row.ID)
	return eff.SSOOnly, err
}

// SignInSSO signs in an account the provider vouched for: mfa when the
// provider says it asked a second step and the admins trust that; sid is
// the provider's session id. The account must be enabled; internal/sso
// has already re-enabled one only the provider had disabled.
func (s *Service) SignInSSO(ctx context.Context, c Client, userID int64, mfa bool, sid string) (Result, error) {
	row, err := s.user(ctx, userID)
	if err != nil {
		return Result{}, err
	}
	if row.DisabledAt != nil {
		return Result{}, errDisabled
	}
	method := session.SigninSSO
	if mfa {
		method = session.SigninSSOMFA
	}
	res, err := s.signInWith(ctx, c, row, method, nil, sid)
	if err == nil && sid != "" {
		// Front-channel logout names only the provider's session: kept
		// here to find whose it is (EndSSOSessionsBySID).
		key := sidKey(sid)
		if err := s.kv.Do(ctx, s.kv.B().Set().Key(key).Value(strconv.FormatInt(row.ID, 10)).Ex(sidKeep).Build()).Error(); err != nil {
			s.log.WarnContext(ctx, "sso: provider session not kept for front-channel logout", "err", err)
		}
	}
	return res, err
}

// sidKeep is how long a provider session's account is kept for
// front-channel logout: longer than any browser session lives.
const sidKeep = 400 * 24 * time.Hour

// sidKey is where a provider session's account is kept (its id hashed:
// the key names no session).
func sidKey(sid string) string {
	h := sha256.Sum256([]byte(sid))
	return kv.Prefix + "sso:sid:" + hex.EncodeToString(h[:])
}

// EndSSOSessionsBySID ends the browser sessions of a provider session,
// whoever's they are (front-channel logout names no account).
func (s *Service) EndSSOSessionsBySID(ctx context.Context, sid string) (int, error) {
	v, err := s.kv.Do(ctx, s.kv.B().Get().Key(sidKey(sid)).Build()).ToString()
	if valkey.IsValkeyNil(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	uid, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, nil
	}
	return s.EndSSOSessions(ctx, uid, sid)
}

// ConfirmSSO records that a signed-in person signed in at the provider
// again just now (a fresh round trip): security changes open as after a
// password confirmation. internal/sso checked the subject is this
// session's account.
func (s *Service) ConfirmSSO(ctx context.Context, sess *session.Session) error {
	row, err := s.user(ctx, sess.UserID)
	if err != nil {
		return err
	}
	if err := s.sessions.Confirm(ctx, sess); err != nil {
		return err
	}
	return s.record(ctx, actorOf(row), audit.PasswordConfirmed, target(row), map[string]any{"method": session.SigninSSO})
}

// EndSSOSessions ends a person's browser sessions that signed in through
// the provider (its back-channel logout): those of the provider session
// sid when it names one, else all of them. App sessions stay (Maintainer's
// rule: the apps are never signed out while used; disabling the account
// ends them). It returns how many ended.
func (s *Service) EndSSOSessions(ctx context.Context, userID int64, sid string) (int, error) {
	all, err := s.sessions.List(ctx, userID)
	if err != nil {
		return 0, err
	}
	var ended []string
	for _, sess := range all {
		if sess.App || !sess.ViaSSO() || (sid != "" && sess.SID != sid) {
			continue
		}
		if err := s.sessions.Delete(ctx, sess); err != nil {
			return len(ended), err
		}
		ended = append(ended, sess.ID)
	}
	if len(ended) > 0 {
		if err := s.hub.Publish(ctx, []int64{userID}, ended, events.SessionEnded, nil); err != nil {
			s.log.ErrorContext(ctx, "announcing ended sessions failed", "err", err)
		}
	}
	return len(ended), nil
}
