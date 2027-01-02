package users

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"hearth/internal/audit"
	"hearth/internal/auth/password"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/notifications"
	"hearth/internal/orgpolicy"
)

// Accounts that the organisation's identity provider vouches for
// (internal/sso; docs/plans/organisations.md, O10a). The provider says
// who somebody is; these are the account changes that follow, each with
// its audit entry in its transaction, so internal/sso never writes the
// users or group_members tables itself:
//
//   - an account made at a first sign-in, or by accepting the open
//     invitation of the provider's verified address, with no password of
//     its own (password.None: the provider is its way in);
//   - the groups an admin mapped from the provider's claim, synced at
//     every sign-in (only those groups; others are never touched);
//   - disabled when the provider no longer knows the person, and enabled
//     again when it does, never undoing an admin's own Disable.

// ProviderActor is who an account change made by the provider is
// recorded as in the audit log.
var ProviderActor = audit.Actor{Name: "identity provider"}

// External is an account the provider vouches for, as its claims say.
type External struct {
	// Username is the claim's suggestion, made to fit and unique here.
	Username    string
	Email       string
	DisplayName string
	// GroupIDs: the groups mapped from the claim.
	GroupIDs []int64
	// Link writes the identity link in the same transaction as the
	// account (internal/sso), so there is never an account without one.
	Link func(q *store.Queries, userID int64) error
	// Actor records the account as made by someone else than the
	// provider (the directory's provisioning, internal/scim); nil: the
	// provider.
	Actor *audit.Actor
	// Exact: the account must be named Username as it is, never a
	// variant ("ada2"): the sign-in that makes it finds the account by
	// that name next time (internal/kerbsignin). A name that does not fit
	// the rule, or is taken, is refused (ErrNameUnfit, or the conflict).
	Exact bool
}

// ErrNameUnfit: an Exact username that does not fit the username rule.
var ErrNameUnfit = errors.New("users: the name does not fit the username rule")

// ErrNoInvite: invite-only, and the address has no open invitation.
var ErrNoInvite = errors.New("users: no open invitation for this address")

// CreateExternal makes the account of a first sign-in through the
// provider (accounts made at first sign-in).
func (s *Service) CreateExternal(ctx context.Context, x External) (User, error) {
	return s.external(ctx, x, nil)
}

// AcceptInviteExternal makes the account of the address's open
// invitation, with the invitation's groups as well as the mapped ones,
// claimed in the same transaction as the account (O1's single use).
// ErrNoInvite when there is none.
func (s *Service) AcceptInviteExternal(ctx context.Context, x External) (User, error) {
	inv, err := store.New(s.pool).OpenInviteByEmail(ctx, x.Email)
	if db.NotFound(err) {
		return User{}, ErrNoInvite
	}
	if err != nil {
		return User{}, err
	}
	return s.external(ctx, x, &inv)
}

// external writes the account (claiming inv when given), its groups, its
// link and its audit entries in one transaction.
func (s *Service) external(ctx context.Context, x External, inv *store.Invite) (User, error) {
	email, err := cleanEmail(x.Email)
	if err != nil {
		return User{}, err
	}
	name := x.Username
	if x.Exact {
		if suggestUsername(name) != name {
			return User{}, ErrNameUnfit
		}
	} else if name, err = s.freeUsername(ctx, x.Username, x.Email); err != nil {
		return User{}, err
	}
	var id int64
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		groups := slices.Clone(x.GroupIDs)
		actor := ProviderActor
		if x.Actor != nil {
			actor = *x.Actor
		}
		if inv != nil {
			claimed, err := q.ClaimInviteByID(ctx, inv.ID)
			if db.NotFound(err) {
				return ErrNoInvite
			}
			if err != nil {
				return err
			}
			kept, err := q.ExistingGroups(ctx, claimed.GroupIds)
			if err != nil {
				return err
			}
			for _, g := range kept {
				if !slices.Contains(groups, g) {
					groups = append(groups, g)
				}
			}
			if claimed.InvitedBy != nil {
				if row, err := q.GetUser(ctx, *claimed.InvitedBy); err == nil {
					actor = audit.Actor{ID: row.ID, Name: row.Username}
				}
			}
			inv = &claimed
		}
		display := strings.TrimSpace(x.DisplayName)
		if display == "" && inv != nil {
			display = inv.DisplayName
		}
		id, err = createIn(ctx, q, actor, NewUser{Username: name, Email: deref(email), DisplayName: clipRunes(display, 128), Kind: KindUser, GroupIDs: groups},
			email, password.None)
		if err != nil {
			return err
		}
		if err := x.Link(q, id); err != nil {
			return err
		}
		self := audit.Actor{ID: id, Name: name}
		if inv != nil {
			if err := q.SetInviteUser(ctx, store.SetInviteUserParams{ID: inv.ID, AcceptedUser: &id}); err != nil {
				return err
			}
			if err := audit.Record(ctx, q, self, audit.InviteAccepted, audit.UserTarget(id, name), map[string]any{"invitedBy": actor.Name, "via": "sso"}); err != nil {
				return err
			}
		}
		return audit.Record(ctx, q, self, audit.IdentityAccountCreated, audit.UserTarget(id, name), map[string]any{"groups": groups})
	})
	if err != nil {
		return User{}, err
	}
	s.tellJoinedGroups(ctx, []int64{id})
	s.tellMade(ctx, id)
	// A new member: their Hearth Mail mailbox follows (internal/mailprov).
	s.tellNewMember(ctx, id)
	return s.Get(ctx, id)
}

// clipRunes keeps at most n characters (display names have a limit).
func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

// freeUsername makes the claim's suggestion (or the address's local
// part) fit the username rule and be free: "ada", then "ada2", "ada3".
// Random digits after 50 taken, which never happens in practice.
func (s *Service) freeUsername(ctx context.Context, want, email string) (string, error) {
	base := suggestUsername(strings.ToLower(want))
	if base == "" {
		base = suggestUsername(strings.ToLower(email))
	}
	if base == "" {
		base = "member"
	}
	if len(base) > 56 {
		base = base[:56]
	}
	q := store.New(s.pool)
	for i := 1; i <= 50; i++ {
		name := base
		if i > 1 {
			name = base + strconv.Itoa(i)
		}
		_, err := q.GetUserByUsername(ctx, name)
		if db.NotFound(err) {
			return name, nil
		}
		if err != nil {
			return "", err
		}
	}
	b := make([]byte, 3)
	rand.Read(b)
	return fmt.Sprintf("%s%x", base, b), nil
}

// SyncProviderGroups makes the person's membership of the mapped groups
// (managed) exactly want, at a sign-in through the provider: joined ones
// are told as an admin's are, and the policy version follows (the hooks).
// Groups outside managed are never touched.
func (s *Service) SyncProviderGroups(ctx context.Context, userID int64, managed, want []int64) error {
	if len(managed) == 0 {
		return nil
	}
	var announce []func()
	var joined, left bool
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		watch, err := orgpolicy.WatchE2EE(ctx, q, orgpolicy.Scope{Users: []int64{userID}})
		if err != nil {
			return err
		}
		row, err := load(ctx, q, userID)
		if err != nil {
			return err
		}
		current, err := q.GroupsOfUser(ctx, userID)
		if err != nil {
			return err
		}
		have := map[int64]bool{}
		var added, removed []string
		for _, g := range current {
			have[g.ID] = true
			if slices.Contains(managed, g.ID) && !slices.Contains(want, g.ID) {
				if err := q.RemoveGroupMember(ctx, store.RemoveGroupMemberParams{GroupID: g.ID, UserID: userID}); err != nil {
					return err
				}
				removed = append(removed, g.Name)
			}
		}
		for _, gid := range want {
			if have[gid] || !slices.Contains(managed, gid) {
				continue
			}
			g, err := q.GetGroup(ctx, gid)
			if db.NotFound(err) {
				continue // deleted since the mapping was read
			}
			if err != nil {
				return err
			}
			if err := q.AddGroupMember(ctx, store.AddGroupMemberParams{GroupID: gid, UserID: userID}); err != nil {
				return err
			}
			added = append(added, g.Name)
			a, err := s.notes.Notify(ctx, q, userID, notifications.KindGroup, "Added to the group "+g.Name, "")
			if err != nil {
				return err
			}
			announce = append(announce, a)
		}
		if len(added)+len(removed) == 0 {
			return nil
		}
		joined, left = len(added) > 0, len(removed) > 0
		if err := audit.Record(ctx, q, ProviderActor, audit.UserGroupsChanged, audit.UserTarget(userID, row.Username),
			map[string]any{"added": added, "removed": removed, "via": "sso"}); err != nil {
			return err
		}
		return watch.Tell(ctx, q)
	})
	if err != nil {
		return err
	}
	for _, a := range announce {
		a()
	}
	if left {
		s.tellLeftGroups(ctx, []int64{userID})
	}
	if joined {
		s.tellJoinedGroups(ctx, []int64{userID})
	}
	return nil
}

// DisableByProvider disables an account the provider no longer knows
// (refused its refresh: disabled or deleted there). Its sessions, sync
// devices and the toggles end as an admin's Disable ends them. The last
// active admin is kept, as always. false: nothing changed (already
// disabled, or the last admin). Asked again for an account the provider
// had disabled, it ends what a failure the first time left open.
func (s *Service) DisableByProvider(ctx context.Context, id int64) (bool, error) {
	var changed, before bool
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		row, err := load(ctx, q, id)
		if err != nil {
			return err
		}
		before = row.DisabledBy != nil
		if err := keepAnAdmin(ctx, q, row); err != nil {
			if f, ok := fault.As(err); ok && f.Code == "last_admin" {
				return nil // never the last admin; logged by the caller's count
			}
			return err
		}
		n, err := q.DisableByProvider(ctx, id)
		if err != nil || n == 0 {
			return err
		}
		changed = true
		return audit.Record(ctx, q, ProviderActor, audit.IdentityDisabled, audit.UserTarget(id, row.Username), nil)
	})
	if err != nil || !changed && !before {
		return false, err
	}
	if err := s.sessions.EndSyncDevices(ctx, id); err != nil {
		return changed, err
	}
	if err := s.sessions.EndSessions(ctx, id, ""); err != nil {
		return changed, err
	}
	for _, t := range s.toggles {
		if err := t(ctx, id, true); err != nil {
			return changed, fmt.Errorf("account %d disabled by the provider, but: %w", id, err)
		}
	}
	return changed, nil
}

// EnableByProvider enables an account that only the provider had
// disabled, once it knows the person again (a sign-in through it). An
// admin's Disable stays. false: nothing changed.
func (s *Service) EnableByProvider(ctx context.Context, id int64) (bool, error) {
	var changed bool
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		row, err := load(ctx, q, id)
		if err != nil {
			return err
		}
		n, err := q.EnableByProvider(ctx, id)
		if err != nil || n == 0 {
			return err
		}
		changed = true
		return audit.Record(ctx, q, ProviderActor, audit.IdentityEnabled, audit.UserTarget(id, row.Username), nil)
	})
	if err != nil || !changed {
		return false, err
	}
	for _, t := range s.toggles {
		if err := t(ctx, id, false); err != nil {
			return true, fmt.Errorf("account %d enabled by the provider, but: %w", id, err)
		}
	}
	return true, nil
}
