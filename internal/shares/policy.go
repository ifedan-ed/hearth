package shares

import (
	"context"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/orgpolicy"
)

// The organisation's sharing policy (docs/plans/organisations.md, O5;
// orgpolicy.Sharing), enforced here for files' shares: a link or a link
// by mail is judged when it is made or changed (no links, a password, an
// end within so many days) and again every time it is opened, against its
// maker's policy now, so a link that no longer meets it stops working and
// works again when the policy allows it; sharing with an address outside
// (a guest, made or existing) and with other servers (out, in, and
// accepting) is refused under its switch. A policy is read once per
// person and policy change per process (orgpolicy.Cache), so opening a
// link costs no statement more.

// SetPolicy wires in the people's policies. Called at start-up only;
// without it nothing is judged (tests of other parts).
func (s *Service) SetPolicy(c *orgpolicy.Cache) { s.policy = c }

// sharingOf is a person's sharing policy now (none without SetPolicy).
func (s *Service) sharingOf(ctx context.Context, userID int64) (orgpolicy.Sharing, error) {
	if s.policy == nil {
		return orgpolicy.Sharing{}, nil
	}
	e, err := s.policy.For(ctx, userID)
	return e.Sharing, err
}

// isLink says whether a share is reached by its token from outside: a
// link, or a link sent by mail.
func isLink(typ string) bool { return typ == TypeLink || typ == TypeEmail }

// policedNew judges a share about to be made by actorID: the request's
// end may be set to the policy's limit.
func (s *Service) policedNew(ctx context.Context, actorID int64, r *Request) error {
	sh, err := s.sharingOf(ctx, actorID)
	if err != nil {
		return err
	}
	switch {
	case r.Type == TypeGuest && sh.NoGuests:
		return orgpolicy.ErrNoGuests
	case r.Type == TypeRemote && sh.NoFederation:
		return orgpolicy.ErrNoFederation
	case !isLink(r.Type):
		return nil
	}
	var asked *time.Time
	if r.Expires != nil && !r.Expires.IsZero() {
		asked = r.Expires
	}
	end, err := sh.NewLink(r.Password != nil && *r.Password != "", asked, time.Now())
	if err != nil {
		return err
	}
	r.Expires = end
	return nil
}

// policedGuest refuses a share with an existing guest's account under a
// policy of no guests.
func (s *Service) policedGuest(ctx context.Context, actorID int64) error {
	sh, err := s.sharingOf(ctx, actorID)
	if err == nil && sh.NoGuests {
		return orgpolicy.ErrNoGuests
	}
	return err
}

// policedChange judges a link after a change (its password and end as
// they would be): the end counts from when the link was made, as at
// every opening.
func (s *Service) policedChange(ctx context.Context, row store.Share, pw *string, exp **time.Time) error {
	if !isLink(row.ShareType) {
		return nil
	}
	sh, err := s.sharingOf(ctx, row.OwnerID)
	if err != nil {
		return err
	}
	end, err := sh.NewLink(pw != nil, *exp, row.CreatedAt)
	if err != nil {
		return err
	}
	*exp = end
	return nil
}

// linkWorks says whether a link or a remote server's share may be used
// now under its maker's policy.
func (s *Service) linkWorks(ctx context.Context, sh store.Share) (bool, error) {
	if !isLink(sh.ShareType) && sh.ShareType != TypeRemote {
		return true, nil
	}
	p, err := s.sharingOf(ctx, sh.OwnerID)
	if err != nil {
		return false, err
	}
	if sh.ShareType == TypeRemote {
		return !p.NoFederation, nil
	}
	return p.LinkWorks(sh.PasswordHash != nil, sh.CreatedAt, sh.ExpiresAt), nil
}

// MayFederate is policedFederation for what else goes between servers
// (Talk's chats).
func (s *Service) MayFederate(ctx context.Context, userID int64) error {
	return s.policedFederation(ctx, userID)
}

// policedFederation refuses a share from or to another server for
// someone whose policy does not allow it.
func (s *Service) policedFederation(ctx context.Context, userID int64) error {
	sh, err := s.sharingOf(ctx, userID)
	if err == nil && sh.NoFederation {
		return orgpolicy.ErrNoFederation
	}
	return err
}
