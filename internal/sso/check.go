package sso

import (
	"context"
	"encoding/json"
	"time"

	"golang.org/x/sync/errgroup"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/jobs"
)

// Following the provider: access must end when the organisation's
// provider removes someone, not when they next try to sign in. Plain
// OpenID Connect has no "is this person still active" question, so
// Hearth asks the one the provider always answers: every CheckEvery it
// uses each linked person's refresh token (kept from their last sign-in,
// sealed). A refused refresh (invalid_grant: the person was disabled or
// deleted there, or the grant revoked) disables the account, marked as
// the provider's doing (users.DisableByProvider: sessions, the apps and
// sync devices end). A sign-in through the provider later enables it
// again. A provider that does not answer changes nothing: silence is
// never read as "gone" (docs/identity.md, "Disabling and deleting").
//
// Refresh tokens are kept only with the offline_access scope: a plain
// one ends with the provider's own session (hours), and its refusal would
// then say nothing about the person. Asking every few minutes also keeps
// an offline token alive (providers end unused ones after weeks).

// CheckEvery is how often each link is asked again.
const CheckEvery = 10 * time.Minute

// checkBatch and checkAtOnce bound one run: a large organisation is
// asked in turns, a few at a time, never in a burst at its provider.
const (
	checkBatch  = 500
	checkAtOnce = 4
)

// kindCheck is the recurring job.
const kindCheck = "sso.check"

// RegisterJobs gives the scheduler the check.
func (s *Service) RegisterJobs(r *jobs.Runner) {
	r.Register(jobs.Kind{Name: kindCheck, Every: time.Minute, Timeout: 5 * time.Minute, MaxAttempts: 1,
		Handler: func(ctx context.Context, _ json.RawMessage) error {
			_, err := s.Check(ctx)
			return err
		}})
}

// Checked is one run's count, for tests and the log.
type Checked struct {
	Asked, Disabled, Silent int
}

// Check asks the provider about the links due (checked longer than
// CheckEvery ago). It runs every minute and takes a batch, so every link
// comes round within CheckEvery for up to 5,000 linked people; beyond
// that, a little later.
func (s *Service) Check(ctx context.Context) (Checked, error) {
	var out Checked
	a := s.on(ctx)
	if a != nil && a.sp != nil {
		// SAML has no question to ask about a person (SCIM, or the
		// provider's own logout, ends access there); its metadata is
		// read again instead.
		return out, s.refreshMetadata(ctx, a)
	}
	if a == nil || !a.keepsRefresh() {
		return out, nil
	}
	q := store.New(s.d.Pool)
	due, err := q.DueLinks(ctx, store.DueLinksParams{Issuer: a.row.Issuer, CheckedAt: time.Now().Add(-CheckEvery), Limit: checkBatch})
	if err != nil || len(due) == 0 {
		return out, err
	}
	type result struct{ disabled, silent bool }
	results := make([]result, len(due))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(checkAtOnce)
	for i, l := range due {
		g.Go(func() error {
			d, sil, err := s.checkOne(gctx, a, l)
			results[i] = result{d, sil}
			return err
		})
	}
	err = g.Wait()
	for _, r := range results {
		out.Asked++
		if r.disabled {
			out.Disabled++
		}
		if r.silent {
			out.Silent++
		}
	}
	if out.Disabled > 0 || out.Silent > 0 {
		s.d.Log.InfoContext(ctx, "sso: checked links", "asked", out.Asked, "disabled", out.Disabled, "silent", out.Silent)
	}
	return out, err
}

// checkOne asks about one link: kept (with the provider's new refresh
// token when it rotates them), disabled (refused), or silent.
func (s *Service) checkOne(ctx context.Context, a *active, l store.DueLinksRow) (disabled, silent bool, err error) {
	q := store.New(s.d.Pool)
	plain, err := s.d.Box.Open(l.RefreshEnc, refreshContext)
	if err != nil {
		return false, false, err
	}
	t, err := a.client.Refresh(ctx, string(plain))
	switch {
	case a.isRefusal(err):
		// Asked no more until a sign-in brings a new token.
		if err := q.SetLinkRefresh(ctx, store.SetLinkRefreshParams{ID: l.ID}); err != nil {
			return false, false, err
		}
		changed, err := s.d.Users.DisableByProvider(ctx, l.UserID)
		return changed, false, err
	case err != nil:
		s.d.Log.WarnContext(ctx, "sso: the provider did not answer a check", "user", l.UserID, "err", err)
		return false, true, nil
	}
	keep := l.RefreshEnc
	if t.RefreshToken != "" {
		if keep, err = s.d.Box.Seal([]byte(t.RefreshToken), refreshContext); err != nil {
			return false, false, err
		}
	}
	if err := q.SetLinkRefresh(ctx, store.SetLinkRefreshParams{ID: l.ID, RefreshEnc: keep}); err != nil {
		return false, false, err
	}
	if l.ProviderDisabled {
		// The provider knows the person again: an account only it had
		// disabled comes back.
		_, err = s.d.Users.EnableByProvider(ctx, l.UserID)
	}
	return false, false, err
}

var errLogout = fault.Invalid("logout_token", "Not a logout token Hearth accepts")

// BackchannelLogout takes the provider's notice that someone signed out
// there (Back-Channel Logout 1.0): their browser sessions that signed in
// through it end (those of that provider session when it names one).
// The apps stay signed in, as Maintainer's rule for every app says; access
// itself ends by the check above.
func (s *Service) BackchannelLogout(ctx context.Context, raw string) error {
	a := s.on(ctx)
	if a == nil || a.client == nil {
		return errOff
	}
	l, err := a.client.VerifyLogoutToken(ctx, raw)
	if err != nil || l.Subject == "" {
		s.d.Log.WarnContext(ctx, "sso: logout token refused", "err", err)
		return errLogout
	}
	q := store.New(s.d.Pool)
	link, err := q.LinkBySubject(ctx, store.LinkBySubjectParams{Issuer: a.row.Issuer, Subject: l.Subject})
	if db.NotFound(err) {
		return nil // nobody here: nothing to end
	}
	if err != nil {
		return err
	}
	n, err := s.d.Auth.EndSSOSessions(ctx, link.UserID, l.SID)
	if err != nil {
		return err
	}
	row, err := q.GetUser(ctx, link.UserID)
	if err != nil {
		return err
	}
	return audit.Record(ctx, q, audit.Actor{Name: "identity provider"}, audit.SSOLogout, audit.UserTarget(row.ID, row.Username), map[string]any{"sessions": n})
}
