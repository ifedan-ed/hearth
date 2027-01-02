package mailapp

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"

	"hearth/internal/jmap"
)

// connEntry is an open account: its connection and the secret it signs
// in with, kept in memory so a request needs no database read and no
// unsealing. It is dropped when the account is renewed or removed.
type connEntry struct {
	conn    jmap.Conn
	account MailAccount

	mu     sync.Mutex
	secret Secret
}

// conn returns the open connection of a person's account.
func (s *Service) conn(ctx context.Context, u User, id int64) (jmap.Conn, MailAccount, error) {
	a, err := s.Account(ctx, u, id)
	if err != nil {
		return nil, MailAccount{}, err
	}
	c, err := s.connFor(ctx, a)
	return c, a, err
}

// connFor opens (or reuses) the connection of an account. An account that
// needs signing in again is not tried: its sign-in is known to be gone.
func (s *Service) connFor(ctx context.Context, a MailAccount) (jmap.Conn, error) {
	if a.NeedsSignIn {
		return nil, ErrNeedsSignIn
	}
	// The organisation's mail policy, at every use (policy.go).
	if err := s.policed(ctx, a); err != nil {
		return nil, err
	}
	s.mu.Lock()
	e, ok := s.conns[a.ID]
	s.mu.Unlock()
	if ok && !staleConn(e.account, a) {
		return e.conn, nil
	}
	if ok {
		s.dropConn(a.ID)
	}
	sec, err := s.secretOf(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	e = &connEntry{account: a, secret: sec}
	switch a.Kind {
	case KindJMAP:
		e.conn = jmap.NewHTTPConn(a.settings.SessionURL, s.jmapAuth(a, e), s.transport)
	case KindIMAP:
		if s.imap == nil || a.settings.IMAP == nil {
			return nil, ErrNoIMAP
		}
		if e.conn, err = s.imap(ctx, a, *a.settings.IMAP, sec, s.xoauth2(a, e)); err != nil {
			return nil, err
		}
	default:
		return nil, errors.New("mail: unknown account kind " + a.Kind)
	}
	s.mu.Lock()
	if other, ok := s.conns[a.ID]; ok {
		// Opened twice at once: keep the first.
		s.mu.Unlock()
		_ = e.conn.Close()
		return other.conn, nil
	}
	s.conns[a.ID] = e
	s.mu.Unlock()
	return e.conn, nil
}

// staleConn says whether a connection opened for the account as it was
// then signs in with what the account no longer has: the person signed in
// again, or an admin renamed the mailbox, on another instance (the web and
// the jobs are two; dropConn reaches only its own). Used on, it was
// refused, and that marked the mailbox just renewed as signed out again.
// An OAuth grant is read anew at each renewal, so its changes are no
// reason to connect again.
func staleConn(then, now MailAccount) bool {
	return then.Username != now.Username || then.Auth != now.Auth || (now.Auth != AuthOAuth && !bytes.Equal(then.sealed, now.sealed))
}

// dropConn closes an account's connection (renewed, removed, signed out).
func (s *Service) dropConn(id int64) {
	s.mu.Lock()
	e, ok := s.conns[id]
	delete(s.conns, id)
	s.mu.Unlock()
	if ok {
		_ = e.conn.Close()
	}
}

// checked runs fn on an account's connection and records the outcome on
// the account: a refused sign-in marks it "Signed out", an unreachable
// server "Not reachable", and success clears either.
func (s *Service) checked(ctx context.Context, a MailAccount, fn func(jmap.Conn) error) error {
	c, err := s.connFor(ctx, a)
	if err == nil {
		err = fn(c)
	}
	if ctx.Err() != nil {
		return err
	}
	msg, signin := stateOf(err)
	if err != nil && !signin && !looksUnreachable(err) {
		// A refused request (a bad id, a full mailbox) says nothing about
		// the account itself.
		return err
	}
	s.setState(ctx, a, msg, signin)
	if signin {
		// The web app tells "sign in again" by this refusal (409
		// not_connected), not by a server error.
		s.dropConn(a.ID)
		return ErrNeedsSignIn
	}
	return err
}

// SignedIn signs in to a person's mailbox once more with what Hearth keeps
// of it, and says ErrNeedsSignIn when that is refused now.
func (s *Service) SignedIn(ctx context.Context, u User, id int64) error {
	a, err := s.Account(ctx, u, id)
	if err != nil {
		return err
	}
	return s.checked(ctx, a, func(c jmap.Conn) error {
		if r, ok := c.(refresher); ok {
			r.Refresh()
		}
		_, err := c.Session(ctx)
		return err
	})
}

// looksUnreachable tells a server that cannot be reached from one that
// answered with a refusal.
func looksUnreachable(err error) bool {
	m := err.Error()
	return strings.Contains(m, "not reachable") || strings.Contains(m, "answered HTTP 5") || errors.Is(err, context.DeadlineExceeded)
}

// Close closes every open connection (shutdown).
func (s *Service) Close() {
	s.mu.Lock()
	conns := s.conns
	s.conns = map[int64]*connEntry{}
	s.mu.Unlock()
	for _, e := range conns {
		_ = e.conn.Close()
	}
}
