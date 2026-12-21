package conferenceauth

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/auth/session"
	"hearth/internal/conferenceapi"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/kv"
)

// signIn is short-lived, sealed and single use. With an ID, Generation
// identifies the credential being renewed. Without one it tracks the
// member's first sign-ins with this provider across disconnects.
type signIn struct {
	ID         string
	Generation int64
	Verifier   string
}

const signInTTL = 10 * time.Minute

// The state, session and registration are absent from Valkey's key and
// value. A different browser or provider cannot consume the real grant.
func stateKey(sess *session.Session, reg registration, state string) string {
	return kv.Prefix + "conference:signin:" + digest(strconv.FormatInt(sess.UserID, 10), sess.ID, reg.id, state)
}

// Require the browser's live session, including policy and parent checks.
// Check it again before saving a connection after external network calls.
func (s *Service) browser(ctx context.Context, sess *session.Session) error {
	if sess == nil || sess.State != session.Full || sess.App || sess.UserID <= 0 {
		return ErrState
	}
	current, err := s.sessions.GetByID(ctx, sess.ID)
	if err != nil {
		return err
	}
	if current == nil || current.State != session.Full || current.UserID != sess.UserID || current.App {
		return ErrState
	}
	return nil
}

func (s *Service) target(ctx context.Context, userID int64, reg registration) (store.ConferenceTargetRow, error) {
	t, err := s.q.ConferenceTarget(ctx, store.ConferenceTargetParams{UserID: userID, Provider: string(reg.cfg.Provider)})
	switch {
	case db.NotFound(err):
		return t, ErrDisconnected
	case err != nil:
		return t, err
	case t.Busy:
		return t, ErrBusy
	case t.ID != "" && t.Registration != reg.id:
		return t, ErrHost
	}
	return t, nil
}

// Begin returns the provider redirect for the initiating browser. Begin
// must be called from a CSRF-protected settings action.
func (s *Service) Begin(ctx context.Context, sess *session.Session, p conferenceapi.Provider) (string, error) {
	reg, ok := s.regs[p]
	if !ok {
		return "", ErrUnavailable
	}
	if err := s.browser(ctx, sess); err != nil {
		return "", err
	}
	target, err := s.target(ctx, sess.UserID, reg)
	if err != nil {
		return "", err
	}
	state := randomID()
	auth, err := reg.cfg.Authorize(state)
	if err != nil {
		return "", err
	}
	key := stateKey(sess, reg, state)
	raw, err := json.Marshal(signIn{ID: target.ID, Generation: target.Generation, Verifier: auth.Verifier})
	if err != nil {
		return "", err
	}
	sealed, err := s.pending.Seal(raw, key)
	if err != nil {
		return "", err
	}
	if err := s.kv.Do(ctx, s.kv.B().Set().Key(key).Value(string(sealed)).Nx().Px(signInTTL).Build()).Error(); err != nil {
		return "", err
	}
	return auth.URL, nil
}

// consume spends the state before any exchange, including a denial with
// no code. Only the original browser and provider may spend it.
func (s *Service) consume(ctx context.Context, sess *session.Session, p conferenceapi.Provider, state string) (signIn, error) {
	reg, ok := s.regs[p]
	if !ok || !validID(state) {
		return signIn{}, ErrState
	}
	if err := s.browser(ctx, sess); err != nil {
		return signIn{}, err
	}
	key := stateKey(sess, reg, state)
	sealed, err := s.kv.Do(ctx, s.kv.B().Getdel().Key(key).Build()).AsBytes()
	if valkey.IsValkeyNil(err) {
		return signIn{}, ErrState
	}
	if err != nil {
		return signIn{}, err
	}
	raw, err := s.pending.Open(sealed, key)
	var pending signIn
	if err != nil || json.Unmarshal(raw, &pending) != nil {
		return signIn{}, ErrState
	}
	return pending, nil
}

// Cancel accepts a provider refusal only once, without an exchange.
func (s *Service) Cancel(ctx context.Context, sess *session.Session, p conferenceapi.Provider, state string) error {
	_, err := s.consume(ctx, sess, p, state)
	return err
}

// Finish takes the provider from the callback route. Caller-supplied
// account names never select a host.
func (s *Service) Finish(ctx context.Context, sess *session.Session, p conferenceapi.Provider, state, code string) (Connection, error) {
	pending, err := s.consume(ctx, sess, p, state)
	if err != nil {
		return Connection{}, err
	}
	if code == "" {
		return Connection{}, ErrState
	}
	reg := s.regs[p]
	target, err := s.target(ctx, sess.UserID, reg)
	if err != nil {
		return Connection{}, err
	}
	if pending.ID != target.ID || pending.Generation != target.Generation {
		return Connection{}, ErrState
	}
	t, err := s.client.Exchange(ctx, reg.cfg, code, pending.Verifier)
	if err != nil {
		return Connection{}, err
	}
	h, err := s.client.Identity(ctx, p, t.AccessToken)
	if err != nil {
		return Connection{}, err
	}
	original := conferenceapi.Host{Provider: p, UserID: target.HostID, OrganizationID: target.OrgID}
	if h.Provider != p || !h.SameAccount(h) || (target.ID != "" && !h.SameAccount(original)) {
		return Connection{}, ErrHost
	}
	if err := s.browser(ctx, sess); err != nil {
		return Connection{}, err
	}
	c := store.ConferenceConnection{
		ID: target.ID, UserID: sess.UserID, Provider: string(p), Registration: reg.id,
		HostID: h.UserID, OrgID: h.OrganizationID, Email: h.Email, Generation: target.Generation, Status: target.Status,
	}
	if err := s.save(ctx, &c, t, ready); err != nil {
		return Connection{}, err
	}
	return Connection{ID: c.ID, Provider: p, Email: h.Email, Status: ready}, nil
}

// save publishes a new token generation with one atomic conditional write.
// No transaction or database connection spans any provider request.
func (s *Service) save(ctx context.Context, c *store.ConferenceConnection, t conferenceapi.Tokens, status string) error {
	next := *c
	if c.ID == "" {
		// Each new connection starts its own credential generation.
		// Seal against that generation, keeping the old one for the claim.
		next.ID, next.Generation = randomID(), 1
	} else {
		next.Generation++
	}
	next.Status = status
	if err := s.sealPair(&next, t); err != nil {
		return err
	}
	var n int64
	var err error
	if c.ID == "" {
		n, err = s.q.ConferenceAttach(ctx, store.ConferenceAttachParams{
			UserID: c.UserID, ID: next.ID, Provider: c.Provider, Registration: c.Registration,
			HostID: c.HostID, OrgID: c.OrgID, Email: c.Email, AccessSealed: next.AccessSealed,
			RefreshSealed: next.RefreshSealed, ExpiresAt: next.ExpiresAt, Generation: c.Generation,
		})
	} else {
		n, err = s.q.ConferenceReplace(ctx, store.ConferenceReplaceParams{
			UserID: c.UserID, ID: c.ID, Provider: c.Provider, Registration: c.Registration,
			HostID: c.HostID, OrgID: c.OrgID, Email: c.Email, AccessSealed: next.AccessSealed,
			RefreshSealed: next.RefreshSealed, ExpiresAt: next.ExpiresAt,
			Generation: c.Generation, PriorStatus: c.Status, NextStatus: status,
		})
	}
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrBusy
	}
	*c = next
	return nil
}
