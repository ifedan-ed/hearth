package passwords

import (
	"context"
	"fmt"
	"net/netip"

	"hearth/internal/db/store"
	"hearth/internal/vaultwarden"
)

// Bitwarden's organisation member types and statuses, as Vaultwarden
// answers them.
const (
	orgOwner     = 0
	orgAdmin     = 1
	orgUser      = 2
	orgManager   = 3
	memberActive = 2 // confirmed
)

// Remove deletes the person's vault account (users.Remover, run when a
// Hearth account is deleted). Organisations they alone own pass to their
// next confirmed member (an admin before a manager before a user), as a
// team passes to its next member; one with nobody else in it is deleted.
// Safe to run again: each step looks at what is there now.
func (s *Service) Remove(ctx context.Context, userID int64) error {
	a, err := s.account(ctx, userID)
	if err != nil || a == nil {
		return err
	}
	tok, err := s.token(ctx, a, true, netip.Addr{})
	if err != nil {
		// A disabled account cannot sign in: enabled for the moment it
		// takes to hand its organisations over, then deleted. One the
		// person deleted in a Bitwarden app has left nothing to remove but
		// Hearth's record of it.
		if err := s.d.VW.SetDisabled(ctx, a.VwID, false); vaultwarden.IsNoUser(err) {
			s.forgetToken(ctx, userID)
			return store.New(s.d.Pool).DeletePasswordAccount(ctx, userID)
		} else if err != nil {
			return fmt.Errorf("passwords: remove %d: %w", userID, err)
		}
		if tok, err = s.token(ctx, a, true, netip.Addr{}); err != nil {
			return fmt.Errorf("passwords: remove %d: %w", userID, err)
		}
	}
	var profile struct {
		Organizations []struct {
			ID     string `json:"id"`
			Type   int    `json:"type"`
			Status int    `json:"status"`
		} `json:"organizations"`
	}
	if err := s.d.VW.Get(ctx, tok, "/api/accounts/profile", &profile); err != nil {
		return fmt.Errorf("passwords: remove %d: %w", userID, err)
	}
	for _, o := range profile.Organizations {
		if o.Type != orgOwner || o.Status != memberActive {
			continue
		}
		if err := s.handOver(ctx, tok, a.VwID, o.ID); err != nil {
			return fmt.Errorf("passwords: remove %d: organisation %s: %w", userID, o.ID, err)
		}
	}
	if err := s.d.VW.DeleteUser(ctx, a.VwID); err != nil && !vaultwarden.IsStatus(err, 404) {
		return fmt.Errorf("passwords: remove %d: %w", userID, err)
	}
	s.forgetToken(ctx, userID)
	return store.New(s.d.Pool).DeletePasswordAccount(ctx, userID)
}

// handOver leaves the organisation with an owner other than leaving: if
// another confirmed owner exists nothing changes; otherwise the next
// confirmed member becomes one; with nobody else, it is deleted.
func (s *Service) handOver(ctx context.Context, tok, self, orgID string) error {
	var members struct {
		Data []struct {
			UserID string `json:"userId"`
			Type   int    `json:"type"`
			Status int    `json:"status"`
		} `json:"data"`
	}
	if err := s.d.VW.Get(ctx, tok, "/api/organizations/"+orgID+"/users", &members); err != nil {
		return err
	}
	rank := map[int]int{orgOwner: 0, orgAdmin: 1, orgManager: 2, orgUser: 3}
	next, best := "", 99
	for _, m := range members.Data {
		if m.UserID == self || m.Status != memberActive {
			continue
		}
		if m.Type == orgOwner {
			return nil
		}
		if r, ok := rank[m.Type]; ok && r < best {
			next, best = m.UserID, r
		}
	}
	if next == "" {
		return s.d.VW.DeleteOrganization(ctx, orgID)
	}
	return s.d.VW.MakeOwner(ctx, next, orgID)
}

// SetDisabled disables or enables the person's vault account with their
// Hearth account (users' disable hook), so a disabled person's
// Bitwarden apps stop too. An account deleted in one of those apps has
// nothing left to stop.
func (s *Service) SetDisabled(ctx context.Context, userID int64, disabled bool) error {
	a, err := s.account(ctx, userID)
	if err != nil || a == nil {
		return err
	}
	s.forgetToken(ctx, userID)
	if err := s.d.VW.SetDisabled(ctx, a.VwID, disabled); err != nil && !vaultwarden.IsNoUser(err) {
		return err
	}
	return nil
}
