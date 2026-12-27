package users

import (
	"context"
	"strings"

	"hearth/internal/audit"
	"hearth/internal/auth/password"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	hmail "hearth/internal/mail"
	"hearth/internal/orgpolicy"
	"hearth/internal/plaintext"
	"hearth/internal/signup"
)

// A guest becomes a member (docs/decisions.md, 2026-12-27, "A guest
// becomes a member"). It is the same account: the row stays and turns
// from a guest's into a member's, so every share, comment, chat and
// signature request stays theirs. There are four ways to it, and all of
// them write the row in createIn, as every account is made:
//
//   - by themselves, from their Settings (Join), when the admins allow
//     it (signinways.Ways.GuestsJoin) and their address is in the
//     sign-up domains, if any are named;
//   - the sign-up page with their address (signup.go), whose mailed link
//     makes the guest a member where it would make an account;
//   - an invitation to their address, accepted (invites.go);
//   - an admin (MakeMember), who has a link to set a password mailed.
//
// What a new member gets follows from the same listeners a new account's
// does (arrived). A guest never becomes an admin here, and their address
// stays the one the mailed codes proved.

var (
	errGuestsStay    = fault.New(403, "guests_stay", "Guests cannot get a full account here")
	errAlreadyMember = fault.Conflict("already_member", "This account is a member already")
	errGuestDisabled = fault.Conflict("guest_disabled", "This guest's account is disabled")
	errNoAddress     = fault.Conflict("no_address", "This account has no address that can receive mail")
	// errProviderOnly: the organisation's provider would be the account's
	// only way in, and it makes its own accounts (internal/sso).
	errProviderOnly = fault.Conflict("sso_only", "Members sign in through the organisation here")
)

// SetSSO wires in whether the organisation's provider is on
// (internal/sso). Called at start-up only.
func (s *Service) SetSSO(on func(ctx context.Context) bool) { s.ssoOn = on }

// OnRenamed adds a listener of accounts whose username may have changed:
// a guest who became a member and chose one. It runs after the write is
// saved and must not fail. Called at start-up only.
func (s *Service) OnRenamed(f func(ctx context.Context, userID int64)) {
	s.renamed = append(s.renamed, f)
}

// guestAt is the guest whose address this is, enabled or not; 0 for none.
func guestAt(ctx context.Context, q *store.Queries, email string) (int64, error) {
	row, err := q.AccountByEmail(ctx, email)
	if db.NotFound(err) || err == nil && row.Kind != KindGuest {
		return 0, nil
	}
	return row.ID, err
}

// usernameFree refuses a username that is somebody's username or address.
// self is the account that may have it already; 0 for a new one.
func usernameFree(ctx context.Context, q *store.Queries, username string, self int64) error {
	row, err := q.FindUserByLogin(ctx, username)
	if db.NotFound(err) || err == nil && row.ID == self {
		return nil
	}
	if err != nil {
		return err
	}
	return fault.Conflict("username_taken", "Username taken")
}

// promoteIn is createIn's write for a guest (n.Guest): the row, locked so
// that two requests end in one member, turned into a member's.
func promoteIn(ctx context.Context, q *store.Queries, n NewUser, hash string) (was, row store.User, err error) {
	if was, err = load(ctx, q, n.Guest); err != nil {
		return was, row, err
	}
	switch {
	case was.Kind != KindGuest:
		return was, row, errAlreadyMember
	case was.DisabledAt != nil:
		return was, row, errGuestDisabled
	case was.Email == nil || !strings.EqualFold(*was.Email, n.Email):
		return was, row, errNoAddress
	}
	username := strings.TrimSpace(n.Username)
	if err := usernameFree(ctx, q, username, n.Guest); err != nil {
		return was, row, err
	}
	row, err = q.PromoteGuest(ctx, store.PromoteGuestParams{ID: n.Guest, Username: username, DisplayName: strings.TrimSpace(n.DisplayName),
		PasswordHash: hash, Handle: n.WebauthnHandle, Plan: n.Plan})
	return was, row, conflictOrInvalid(err)
}

// memberIn is createIn for an account that may be a guest's until now:
// such a one is refused, once its groups and so its policies are known,
// where the provider would be its only way in.
func (s *Service) memberIn(ctx context.Context, q *store.Queries, actor audit.Actor, n NewUser, hash string) (int64, error) {
	id, err := createIn(ctx, q, actor, n, &n.Email, hash)
	if err != nil || n.Guest == 0 {
		return id, err
	}
	only, _, err := s.guestPolicy(ctx, q, id)
	if err == nil && only {
		err = errProviderOnly
	}
	return id, err
}

// guestPolicy is what the security policies covering an account say of
// it: providerOnly, the organisation's provider is its only way in;
// noGuests, sharing with guests is off.
func (s *Service) guestPolicy(ctx context.Context, q *store.Queries, id int64) (providerOnly, noGuests bool, err error) {
	eff, err := orgpolicy.For(ctx, q, id)
	return eff.SSOOnly && s.ssoOn != nil && s.ssoOn(ctx), eff.Sharing.NoGuests, err
}

// promoted follows a guest's change once it is saved: the account's
// sessions end but keep ("" for none), as after a new password, and the
// other servers learn the new name.
func (s *Service) promoted(ctx context.Context, id int64, keep string) error {
	for _, f := range s.renamed {
		f(context.WithoutCancel(ctx), id)
	}
	return s.sessions.EndSessions(ctx, id, keep)
}

// MayJoin says whether a guest is offered a member's account in their
// Settings: the admins allow it, the address may create an account, and
// no policy keeps guests out or leaves the provider as the only way in.
func (s *Service) MayJoin(ctx context.Context, u User) (bool, error) {
	if u.Kind != KindGuest || u.Disabled || u.Email == "" || hmail.Placeholder(u.Email) {
		return false, nil
	}
	ways, err := s.signupSettings(ctx)
	if err != nil || !ways.GuestsJoin || !ways.DomainAllowed(u.Email) {
		return false, err
	}
	only, noGuests, err := s.guestPolicy(ctx, store.New(s.pool), u.ID)
	return err == nil && !only && !noGuests, err
}

// Join is what a guest chose: a username, a name ("" keeps theirs), and a
// password or the passkey just made (as the passkeys table keeps it).
type Join struct {
	Username    string
	DisplayName string
	Password    string
	Passkey     []byte
}

// CheckJoin refuses what Join would refuse before anything is made: asked
// before the passkey's prompt too. It answers the sign-up the account is
// made from, with the guest's own address.
func (s *Service) CheckJoin(ctx context.Context, id int64, j Join) (store.Signup, error) {
	u, err := s.Get(ctx, id)
	if err != nil {
		return store.Signup{}, err
	}
	if u.Kind != KindGuest {
		return store.Signup{}, errAlreadyMember
	}
	if may, err := s.MayJoin(ctx, u); err != nil || !may {
		if err == nil {
			err = errGuestsStay
		}
		return store.Signup{}, err
	}
	row := store.Signup{Username: strings.TrimSpace(j.Username), Email: u.Email, DisplayName: strings.TrimSpace(plaintext.Typed(j.DisplayName)),
		PasswordHash: password.None, Passkey: j.Passkey}
	if err := checkSignupNames(row.Username, row.DisplayName); err != nil {
		return store.Signup{}, err
	}
	return row, usernameFree(ctx, store.New(s.pool), row.Username, id)
}

// Join makes the signed-in guest a member, as a sign-up whose address is
// confirmed: no mail and no approval, since the admins allowed exactly
// this. The account's sessions end but keep, the one that asked, which
// the caller replaces with a member's sign-in.
func (s *Service) Join(ctx context.Context, id int64, j Join, keep string) (User, error) {
	row, err := s.CheckJoin(ctx, id, j)
	if err != nil {
		return User{}, err
	}
	if j.Passkey == nil {
		if err := CheckPassword(j.Password); err != nil {
			return User{}, err
		}
		if row.PasswordHash, err = s.hasher.Hash(j.Password); err != nil {
			return User{}, err
		}
	}
	if row.Plan, err = s.askHook(ctx, signup.Request{Username: row.Username, Email: row.Email, DisplayName: row.DisplayName, Passkey: j.Passkey != nil}); err != nil {
		return User{}, err
	}
	ways, err := s.signupSettings(ctx)
	if err != nil {
		return User{}, err
	}
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		_, err := s.accountFrom(ctx, q, audit.Actor{ID: id, Name: row.Username}, row, id, ways.SignupGroupIDs)
		return err
	})
	if err != nil {
		return User{}, err
	}
	if err := s.promoted(ctx, id, keep); err != nil {
		return User{}, err
	}
	return s.arrived(ctx, id)
}

// MakeMember is an admin making a guest a member: like an account added
// by address (byemail.go), it has no password until its person sets one
// with the link the caller mails. A username that is an address, as a
// guest's is, becomes the address's part before the @.
func (s *Service) MakeMember(ctx context.Context, actor audit.Actor, id int64) (User, error) {
	if s.mailer == nil || !s.mailer.Enabled() {
		return User{}, errMailOff
	}
	u, err := s.Get(ctx, id)
	if err != nil {
		return User{}, err
	}
	if u.Kind != KindGuest {
		return User{}, errAlreadyMember
	}
	if u.Email == "" || hmail.Placeholder(u.Email) {
		return User{}, errNoAddress
	}
	username := u.Username
	if strings.Contains(username, "@") {
		if username, err = s.freeUsername(ctx, "", u.Email); err != nil {
			return User{}, err
		}
	}
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		if err := endInviteTo(ctx, q, u.Email); err != nil {
			return err
		}
		_, err := s.memberIn(ctx, q, actor, NewUser{Guest: id, Username: username, Email: u.Email, Kind: KindUser}, password.None)
		return err
	})
	if err != nil {
		return User{}, err
	}
	if err := s.promoted(ctx, id, ""); err != nil {
		return User{}, err
	}
	s.tellProfile(ctx, id)
	s.tellMade(ctx, id)
	return s.Get(ctx, id)
}
