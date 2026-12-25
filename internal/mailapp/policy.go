package mailapp

import (
	"context"
	"sync"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/notifications"
	"hearth/internal/orgpolicy"
)

// The organisation's mail policy (docs/plans/organisations.md, "Order
// after O3", 4; internal/orgpolicy): "Organisation mail only" (nobody
// uses a mailbox beside their own Hearth Mail one) or "Allowed domains
// only", for everyone or per group, the strictest wins. It is enforced
// here, on the server, never by hiding a button: a mailbox is refused
// when it is added (save), and every use of one (reading, syncing,
// following its push, sending: all go through connFor) checks it again.
// A mailbox the policy no longer allows is switched off with a notice
// (its state says so, the person is told once) and nothing is deleted,
// here or on its server; when the policy allows it again it simply works.
//
// The check costs one statement per mailbox and policy version in each
// process: the answer is kept against the policy version (the sessions'
// one, read at most every 5 seconds), which every saved policy and every
// change of a group's members raises.

// ErrMailPolicy refuses a mailbox the person's organisation does not
// allow.
var ErrMailPolicy = fault.New(403, "mail_policy", "Your organisation does not allow this mailbox")

// policyOff is a mailbox's state while the policy keeps it off.
const policyOff = "Switched off by your organisation"

// policyMemo is one mailbox's answer at a policy version.
type policyMemo struct {
	pv int64
	ok bool
}

// policyCache holds the answers (connFor's check).
type policyCache struct {
	mu   sync.Mutex
	memo map[int64]policyMemo
}

// SetPolicyVersion wires in the policy version (the session store's,
// cached for 5 seconds). Called at start-up only; without it every use
// reads the policy.
func (s *Service) SetPolicyVersion(v func(ctx context.Context) (int64, error)) { s.policyV = v }

// addressOf is a mailbox's address as the policy judges it: an IMAP
// account's identity, else its login.
func addressOf(username string, st Settings) string {
	if st.IMAP != nil && st.IMAP.Email != "" {
		return st.IMAP.Email
	}
	return username
}

// allows says whether the person's policy lets them use a mailbox at
// address beside their own.
func (s *Service) allows(ctx context.Context, userID int64, address string) (bool, error) {
	eff, err := orgpolicy.For(ctx, store.New(s.pool), userID)
	if err != nil {
		return false, err
	}
	return eff.MailAllows(address), nil
}

// policed is connFor's check: nil when the mailbox may be used now. The
// mailboxes of the organisation's own mail server that are the person's
// (the native one, and those an admin assigned to them) always may.
func (s *Service) policed(ctx context.Context, a MailAccount) error {
	if a.Native || a.Owned {
		return nil
	}
	var pv int64 = -1
	if s.policyV != nil {
		v, err := s.policyV(ctx)
		if err != nil {
			return err
		}
		pv = v
	}
	s.policy.mu.Lock()
	m, hit := s.policy.memo[a.ID]
	s.policy.mu.Unlock()
	if !hit || m.pv != pv || pv < 0 {
		ok, err := s.allows(ctx, a.userID, addressOf(a.Username, a.settings))
		if err != nil {
			return err
		}
		m = policyMemo{pv: pv, ok: ok}
		s.policy.mu.Lock()
		if s.policy.memo == nil {
			s.policy.memo = map[int64]policyMemo{}
		}
		s.policy.memo[a.ID] = m
		s.policy.mu.Unlock()
	}
	if m.ok {
		if a.Error == policyOff {
			s.setState(ctx, a, "", false)
		}
		return nil
	}
	if a.Error != policyOff {
		// Switched off now: its connection closes, its state says why,
		// and the person is told once.
		s.dropConn(a.ID)
		s.setState(ctx, a, policyOff, false)
		if announce, err := s.notes.Notify(ctx, nil, a.userID, notifications.KindMail, "Your organisation switched off "+a.Username, "/mail"); err == nil {
			announce()
		} else {
			s.log.WarnContext(ctx, "mail: policy notice not sent", "account", a.ID, "err", err)
		}
	}
	return ErrMailPolicy
}
