// Package users is accounts and groups: what admins manage, and what
// people change about themselves (profile, password).
//
// Sign-in itself, two-factor and app passwords are internal/auth's. Every
// change here is written with its audit entry in one transaction, and the
// rules that keep the instance usable hold here, in one place: there is
// always at least one active admin, and guests are never admins.
package users

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/audit"
	"hearth/internal/auth/password"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	hmail "hearth/internal/mail"
	"hearth/internal/notifications"
	"hearth/internal/orgpolicy"
	"hearth/internal/quota"
	"hearth/internal/searchpage"
	"hearth/internal/signinways"
	"hearth/internal/signup"
)

// Kinds of account.
const (
	KindUser  = "user"
	KindGuest = "guest"
)

// Password length limits: at least 8 (Maintainer, 2026-12-06: "make it 8";
// it was 10); at most 1024 so nobody can make the server hash a megabyte.
const (
	MinPasswordLen = 8
	MaxPasswordLen = 1024
)

// User is an account as the API shows it (never its hashes or secrets).
type User struct {
	ID          int64   `json:"id"`
	Username    string  `json:"username"`
	Email       string  `json:"email"`
	DisplayName string  `json:"displayName"`
	Kind        string  `json:"kind" enum:"user,guest"`
	IsAdmin     bool    `json:"isAdmin"`
	Disabled    bool    `json:"disabled"`
	TwoFactor   bool    `json:"twoFactor"`
	Groups      []Group `json:"groups"`
	// GroupAdmin: an admin of at least one of their groups, who may
	// invite people into it (invites.go).
	GroupAdmin  bool       `json:"groupAdmin"`
	LastLoginAt *time.Time `json:"lastLoginAt,omitempty"`
	CreatedAt   time.Time  `json:"createdAt"`
	// Quota is their own storage quota in bytes; -1 (quota.OwnNone):
	// none of their own, so a group's or the default applies; -2
	// (quota.OwnNoLimit): their own No limit.
	Quota int64 `json:"quota"`
	// EffectiveQuota is the quota that applies and where it comes from;
	// InheritedQuota what would apply without their own (internal/quota).
	// Filled for admins' views only (List, WithQuotas).
	EffectiveQuota *quota.EffectiveQuota `json:"effectiveQuota,omitempty"`
	InheritedQuota *quota.EffectiveQuota `json:"inheritedQuota,omitempty"`
	// MeetingLimit, EffectiveMeetingLimit and InheritedMeetingLimit are the
	// same for how long their meetings may last, in minutes.
	MeetingLimit          int64                 `json:"meetingLimit"`
	EffectiveMeetingLimit *quota.EffectiveQuota `json:"effectiveMeetingLimit,omitempty"`
	InheritedMeetingLimit *quota.EffectiveQuota `json:"inheritedMeetingLimit,omitempty"`
	// NoPassword: made through the organisation's identity provider,
	// with no password of its own (internal/sso).
	NoPassword bool `json:"noPassword,omitempty"`
	// DeletedAt: deleted under a retention policy and waiting, disabled,
	// for the kept days to pass (Delete); enabling it undoes the deletion.
	DeletedAt *time.Time `json:"deletedAt,omitempty"`
	// Plan: what the server's sign-up hook (internal/signup) put on the
	// account, or SetPlan since; Hearth gives it no meaning.
	Plan string `json:"plan,omitempty"`
}

// Group is a group's name and id, and whether the person it is listed
// for is one of its admins.
type Group struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Admin bool   `json:"admin,omitempty"`
}

// Name is how a person is shown: their display name, else their username.
func (u User) Name() string {
	if u.DisplayName != "" {
		return u.DisplayName
	}
	return u.Username
}

// FromRow is the API view of a row; twoFactor says whether any second
// factor is set up (the caller knows about passkeys).
func FromRow(r store.User, twoFactor bool) User {
	u := User{ID: r.ID, Username: r.Username, DisplayName: r.DisplayName, Kind: r.Kind, IsAdmin: r.IsAdmin,
		Disabled: r.DisabledAt != nil, TwoFactor: twoFactor || r.TotpEnabledAt != nil, LastLoginAt: r.LastLoginAt,
		CreatedAt: r.CreatedAt, Groups: []Group{}, Quota: quota.APIOwn(r.QuotaBytes), MeetingLimit: quota.APIOwn(r.MeetingMinutes), NoPassword: r.PasswordHash == password.None, DeletedAt: r.DeletedAt, Plan: r.Plan}
	if r.Email != nil {
		u.Email = *r.Email
	}
	return u
}

// SessionEnder ends a person's browser sessions and tells their tabs
// (internal/auth implements it). except is a session ID to keep, or "".
// EndSyncDevices ends the person's sync devices (docs/sync-api.md 3.3:
// a disabled account and an administrator's password reset end them; a
// password change does not).
type SessionEnder interface {
	EndSessions(ctx context.Context, userID int64, except string) error
	EndSyncDevices(ctx context.Context, userID int64) error
}

// Remover deletes what another part of Hearth keeps for a person outside
// the rows that go with the account (files on storage, search vectors).
// It must be safe to run again after a failure.
type Remover func(ctx context.Context, userID int64) error

// Service manages accounts and groups.
type Service struct {
	pool *pgxpool.Pool
	// cache keeps the accounts requests are made as (cache.go).
	cache    rowCache
	hasher   *password.Hasher
	sessions SessionEnder
	notes    *notifications.Service
	removers []Remover
	toggles  []Toggle
	// leftGroups hear of people in fewer groups than before (groups.go).
	leftGroups []func(ctx context.Context, users []int64)
	// joinedGroups hear of people added to a group (groups.go).
	joinedGroups []func(ctx context.Context, users []int64)
	// mailer and origin send invitations (invites.go, SetMailer).
	mailer Mailer
	origin string
	// ways reads the admins' sign-in settings (signup.go,
	// SetSigninSettings); later sends a sign-up's mail after its answer.
	ways  func(ctx context.Context) (signinways.Ways, error)
	later hmail.Later
	// hook is the server's sign-up hook (SetSignupHook; nil: Nop).
	hook signup.Hook
	// newMember hear of a member who arrived by themselves (OnNewMember).
	newMember []func(ctx context.Context, userID int64)
	// made hear of every account just made, whatever the path (OnMade).
	made []func(ctx context.Context, userID int64)
	// profile hear of people whose name or address was written
	// (OnProfile).
	profile []func(ctx context.Context, users []int64)
	// renamed hear of guests who became members, with a username of their
	// own (OnRenamed); ssoOn says whether the provider is on (SetSSO).
	renamed []func(ctx context.Context, userID int64)
	ssoOn   func(ctx context.Context) bool
}

// OnProfile adds a listener of people whose display name or address was
// just written (by themselves, an admin or the directory): what carries
// the name elsewhere follows (their Hearth Mail mailbox's name,
// internal/mailprov). It runs after the write is saved and must not
// fail. Called at start-up only.
func (s *Service) OnProfile(f func(ctx context.Context, users []int64)) {
	s.profile = append(s.profile, f)
}

// tellProfile calls the listeners for a person whose profile was written.
func (s *Service) tellProfile(ctx context.Context, userID int64) {
	ctx = context.WithoutCancel(ctx)
	for _, f := range s.profile {
		f(ctx, []int64{userID})
	}
}

// OnNewMember adds a listener of members who arrived by themselves: an
// invitation accepted, a first sign-in through the organisation's
// provider (their Hearth Mail mailbox is made then, internal/mailprov).
// It runs after the account is saved and must not fail. Called at
// start-up only.
func (s *Service) OnNewMember(f func(ctx context.Context, userID int64)) {
	s.newMember = append(s.newMember, f)
}

// tellNewMember calls the listeners for a member just made.
func (s *Service) tellNewMember(ctx context.Context, userID int64) {
	ctx = context.WithoutCancel(ctx)
	for _, f := range s.newMember {
		f(ctx, userID)
	}
}

// OnMade adds a listener of every account just made, by any path: an
// admin (by hand, by email, the command line), an invitation accepted, a
// sign-up, a first sign-in through the organisation's provider or
// Kerberos, the directory (SCIM). The folders for new accounts are made
// then (internal/starterfolders). It runs after the account is saved and
// must not fail. Called at start-up only.
func (s *Service) OnMade(f func(ctx context.Context, userID int64)) {
	s.made = append(s.made, f)
}

// tellMade calls the listeners for an account just made.
func (s *Service) tellMade(ctx context.Context, userID int64) {
	for _, f := range s.made {
		f(context.WithoutCancel(ctx), userID)
	}
}

// Toggle follows an account being disabled or enabled in another part of
// Hearth (the person's vault account on Vaultwarden, whose own apps would
// otherwise keep working). It must be safe to run again.
type Toggle func(ctx context.Context, userID int64, disabled bool) error

// OnDisable adds a Toggle that SetDisabled runs after the change is
// saved. Called at start-up only.
func (s *Service) OnDisable(t Toggle) { s.toggles = append(s.toggles, t) }

// OnDelete adds a Remover that Delete runs before the account row goes
// (internal/app registers the files' and the mail index's). Called at
// start-up only.
func (s *Service) OnDelete(r Remover) { s.removers = append(s.removers, r) }

// New makes the Service.
func New(pool *pgxpool.Pool, hasher *password.Hasher, sessions SessionEnder, notes *notifications.Service) *Service {
	return &Service{pool: pool, hasher: hasher, sessions: sessions, notes: notes}
}

// CheckPassword refuses a password too short or too long to accept.
func CheckPassword(pw string) error {
	if n := utf8.RuneCountInString(pw); n < MinPasswordLen {
		return fault.Invalid("password_too_short", "Use at least 8 characters")
	}
	if len(pw) > MaxPasswordLen {
		return fault.Invalid("password_too_long", "Use at most 1024 characters")
	}
	return nil
}

func cleanEmail(email string) (*string, error) {
	email = strings.TrimSpace(email)
	if email == "" {
		return nil, nil
	}
	at := strings.IndexByte(email, '@')
	if at < 1 || at == len(email)-1 || strings.ContainsAny(email, " \t\r\n") || len(email) > 254 {
		return nil, fault.Invalid("email_invalid", "Not an email address")
	}
	return &email, nil
}

// conflictOrInvalid turns a refused insert or update into a refusal the
// person can act on.
func conflictOrInvalid(err error) error {
	switch {
	case db.IsUniqueViolation(err):
		if strings.Contains(err.Error(), "email") {
			return fault.Conflict("email_taken", "Email already in use")
		}
		return fault.Conflict("username_taken", "Username taken")
	case db.IsCheckViolation(err):
		return fault.Invalid("invalid", "Not accepted: check the username and fields")
	}
	return err
}

// NewUser is what an admin fills in to create an account.
type NewUser struct {
	Username    string
	Email       string
	DisplayName string
	Password    string
	Kind        string
	IsAdmin     bool
	GroupIDs    []int64
	// Plan and WebauthnHandle are set for an account made from a sign-up
	// (signup.go): the hook's plan, and the handle its passkey was made
	// with. Empty: no plan, a new handle.
	Plan           string
	WebauthnHandle []byte
	// Guest is the guest whose account this becomes, instead of a new one
	// (member.go); 0 for a new account.
	Guest int64
}

// Create makes an account. actor is the admin, or zero for the command line.
func (s *Service) Create(ctx context.Context, actor audit.Actor, n NewUser) (User, error) {
	if err := CheckPassword(n.Password); err != nil {
		return User{}, err
	}
	email, err := cleanEmail(n.Email)
	if err != nil {
		return User{}, err
	}
	if n.Kind == "" {
		n.Kind = KindUser
	}
	if n.Kind == KindGuest && n.IsAdmin {
		return User{}, fault.Invalid("guest_admin", "Guests cannot be admins")
	}
	hash, err := s.hasher.Hash(n.Password)
	if err != nil {
		return User{}, err
	}
	var id int64
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		id, err = createIn(ctx, q, actor, n, email, hash)
		return err
	})
	if err != nil {
		return User{}, err
	}
	// An account an admin made has its name and address written too
	// (its Hearth Mail mailbox is made by the reconcile that follows).
	s.tellProfile(ctx, id)
	s.tellMade(ctx, id)
	return s.Get(ctx, id)
}

// createIn writes a checked account (n, its cleaned address and its
// password's hash), its groups and its audit entry through q, the
// caller's transaction: Create's own, or an invitation's acceptance,
// which claims the invitation in the same one (invites.go).
//
// For a guest who becomes a member (n.Guest) the guest's own row is
// written instead of a new one (promoteIn), and the rest is the same.
func createIn(ctx context.Context, q *store.Queries, actor audit.Actor, n NewUser, email *string, hash string) (int64, error) {
	if n.Guest != 0 {
		was, row, err := promoteIn(ctx, q, n, hash)
		if err != nil {
			return 0, err
		}
		if err := joinIn(ctx, q, row.ID, n.GroupIDs); err != nil {
			return 0, err
		}
		if actor == (audit.Actor{}) {
			actor = audit.Actor{ID: row.ID, Name: row.Username}
		}
		return row.ID, audit.Record(ctx, q, actor, audit.GuestMadeMember, audit.UserTarget(row.ID, row.Username),
			map[string]any{"was": was.Username, "groups": n.GroupIDs})
	}
	handle := n.WebauthnHandle
	if handle == nil {
		handle = make([]byte, 32)
		if _, err := rand.Read(handle); err != nil {
			return 0, err
		}
	}
	var createdBy *int64
	if actor.ID != 0 {
		createdBy = &actor.ID
	}
	// Sign-in looks a name up among the usernames first, so a username
	// that is someone else's address would take their sign-ins by address.
	if email == nil || !strings.EqualFold(strings.TrimSpace(n.Username), *email) {
		if err := usernameFree(ctx, q, strings.TrimSpace(n.Username), 0); err != nil {
			return 0, err
		}
	}
	row, err := q.CreateUser(ctx, store.CreateUserParams{
		Username: strings.TrimSpace(n.Username), Email: email, DisplayName: strings.TrimSpace(n.DisplayName),
		PasswordHash: hash, Kind: n.Kind, IsAdmin: n.IsAdmin, WebauthnHandle: handle, CreatedBy: createdBy, Plan: n.Plan,
	})
	if err != nil {
		return 0, conflictOrInvalid(err)
	}
	if err := joinIn(ctx, q, row.ID, n.GroupIDs); err != nil {
		return 0, err
	}
	return row.ID, audit.Record(ctx, q, actor, audit.UserCreated, audit.UserTarget(row.ID, row.Username),
		map[string]any{"kind": row.Kind, "admin": row.IsAdmin, "groups": n.GroupIDs})
}

// joinIn adds an account to the groups it starts in.
func joinIn(ctx context.Context, q *store.Queries, id int64, groups []int64) error {
	for _, gid := range groups {
		if err := q.AddGroupMember(ctx, store.AddGroupMemberParams{GroupID: gid, UserID: id}); err != nil {
			return fault.Invalid("group_unknown", "Unknown group")
		}
	}
	return nil
}

// Get returns one account with its groups.
func (s *Service) Get(ctx context.Context, id int64) (User, error) {
	q := store.New(s.pool)
	row, err := q.GetUser(ctx, id)
	if db.NotFound(err) {
		return User{}, fault.NotFound
	}
	if err != nil {
		return User{}, err
	}
	list, err := s.withGroups(ctx, q, []store.User{row})
	if err != nil {
		return User{}, err
	}
	return list[0], nil
}

// ByUsername returns the account with this username (any case; an email
// is not taken), for the command line.
func (s *Service) ByUsername(ctx context.Context, username string) (User, error) {
	row, err := store.New(s.pool).GetUserByUsername(ctx, username)
	if db.NotFound(err) {
		return User{}, fault.NotFound
	}
	if err != nil {
		return User{}, err
	}
	return s.Get(ctx, row.ID)
}

// withGroups is the API view of rows with each one's groups and whether a
// second factor is on, in two queries whatever the number of rows.
func (s *Service) withGroups(ctx context.Context, q *store.Queries, rows []store.User) ([]User, error) {
	ids := make([]int64, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	groups, err := q.GroupsOfUsers(ctx, ids)
	if err != nil {
		return nil, err
	}
	passkeys, err := q.UsersWithPasskeys(ctx, ids)
	if err != nil {
		return nil, err
	}
	hasKey := map[int64]bool{}
	for _, id := range passkeys {
		hasKey[id] = true
	}
	byUser := map[int64][]Group{}
	for _, g := range groups {
		byUser[g.UserID] = append(byUser[g.UserID], Group{ID: g.ID, Name: g.Name, Admin: g.Manager})
	}
	out := make([]User, len(rows))
	for i, r := range rows {
		out[i] = FromRow(r, hasKey[r.ID])
		if g := byUser[r.ID]; g != nil {
			out[i].Groups = g
			for _, x := range g {
				out[i].GroupAdmin = out[i].GroupAdmin || x.Admin
			}
		}
	}
	return out, nil
}

// List returns a page of accounts matching query (username, email or
// name), and how many match in all.
func (s *Service) List(ctx context.Context, query string, offset, limit int32) ([]User, int64, error) {
	q := store.New(s.pool)
	query = strings.TrimSpace(query)
	rows, err := q.ListUsers(ctx, store.ListUsersParams{Words: query, Off: offset, Lim: limit})
	if err != nil {
		return nil, 0, err
	}
	total, err := q.CountUsers(ctx, query)
	if err != nil {
		return nil, 0, err
	}
	list, err := s.withGroups(ctx, q, rows)
	if err != nil {
		return nil, 0, err
	}
	return list, total, s.WithQuotas(ctx, list)
}

// WithQuotas fills each account's effective and inherited storage quota
// and meeting limit (internal/quota), each in one statement whatever
// their number. Admins' views
// only: nobody else needs to know where a quota comes from.
func (s *Service) WithQuotas(ctx context.Context, list []User) error {
	ids := make([]int64, len(list))
	for i, u := range list {
		ids[i] = u.ID
	}
	q := store.New(s.pool)
	inputs, err := quota.Read(ctx, q, ids...)
	if err != nil {
		return err
	}
	meetings, err := quota.ReadMeetings(ctx, q, ids...)
	if err != nil {
		return err
	}
	for i := range list {
		in := inputs[list[i].ID]
		eff, inh := quota.Resolve(in), quota.Inherited(in)
		list[i].EffectiveQuota, list[i].InheritedQuota = &eff, &inh
		in = meetings[list[i].ID]
		longest, without := quota.Resolve(in), quota.Inherited(in)
		list[i].EffectiveMeetingLimit, list[i].InheritedMeetingLimit = &longest, &without
	}
	return nil
}

// Person is someone a member can pick, shown without private details.
type Person struct {
	ID          int64  `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Guest       bool   `json:"guest,omitempty"`
}

// SearchPeople finds accounts by name to share with or add to a team. An
// exact email finds its owner; otherwise emails are not searched, so the
// directory does not hand out addresses. Guests show up only for their
// exact username or email. The first page of SearchPeoplePage.
func (s *Service) SearchPeople(ctx context.Context, query string, limit int32) ([]Person, error) {
	out, _, _, err := s.SearchPeoplePage(ctx, query, int(limit), 0)
	return out, err
}

// SearchPeoplePage is one page of SearchPeople from place at in its order
// (by username, then id), where the next page starts and whether there is
// one: the header's Teams and people group pages through the directory.
func (s *Service) SearchPeoplePage(ctx context.Context, query string, limit, at int) ([]Person, int, bool, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return []Person{}, 0, false, nil
	}
	rows, next, more, err := searchpage.Page(at, limit, func(off, n int) ([]store.SearchPeopleRow, error) {
		return store.New(s.pool).SearchPeople(ctx, store.SearchPeopleParams{Q: query, Off: int32(off), Lim: int32(n)})
	}, nil)
	if err != nil {
		return nil, 0, false, err
	}
	out := make([]Person, len(rows))
	for i, r := range rows {
		out[i] = Person{ID: r.ID, Username: r.Username, DisplayName: r.DisplayName, Guest: r.Kind == KindGuest}
	}
	return out, next, more, nil
}

// AddressEdit is what a person's own edit of their address comes to:
// nothing (both zero: the address they have), taking it away (Clear), or
// a new one that must be confirmed before it is theirs (Confirm).
type AddressEdit struct {
	Clear   bool
	Confirm string
}

// errGuestAddress refuses a guest's change of address: a guest is their
// address (it is how they sign in and what was shared with).
var errGuestAddress = fault.New(403, "guest_address", "A guest's address cannot be changed")

// OwnAddressEdit judges the address a person typed into their own
// profile. An account's address is an identity elsewhere (a share "with
// an address" lands in the account that holds it, as do calendar
// invitations, the directory's users and the signing certificate), so a
// person never sets one by typing it: a new address is only named here,
// for the code mailed to it (auth.BeginEmailChange). Guests change
// nothing; an address another account holds is refused now, and again
// when it is written.
func (s *Service) OwnAddressEdit(ctx context.Context, id int64, email string) (AddressEdit, error) {
	next, err := cleanEmail(email)
	if err != nil {
		return AddressEdit{}, err
	}
	q := store.New(s.pool)
	row, err := q.GetUser(ctx, id)
	if err != nil {
		if db.NotFound(err) {
			return AddressEdit{}, fault.NotFound
		}
		return AddressEdit{}, err
	}
	have := ""
	if row.Email != nil {
		have = *row.Email
	}
	switch {
	case next == nil && have == "", next != nil && strings.EqualFold(*next, have):
		return AddressEdit{}, nil
	case row.Kind == KindGuest:
		return AddressEdit{}, errGuestAddress
	case next == nil:
		return AddressEdit{Clear: true}, nil
	}
	taken, err := q.EmailTaken(ctx, store.EmailTakenParams{Email: *next, ID: id})
	if err != nil {
		return AddressEdit{}, err
	}
	if taken {
		return AddressEdit{}, fault.Conflict("email_taken", "Email already in use")
	}
	return AddressEdit{Confirm: *next}, nil
}

// UpdateOwnProfile is a person's own edit: the display name, and the
// address only to take it away (OwnAddressEdit's Clear).
func (s *Service) UpdateOwnProfile(ctx context.Context, id int64, displayName string, clearEmail bool) (User, error) {
	displayName = strings.TrimSpace(displayName)
	if utf8.RuneCountInString(displayName) > 128 {
		return User{}, fault.Invalid("name_too_long", "Use at most 128 characters")
	}
	if _, err := store.New(s.pool).UpdateOwnProfile(ctx, store.UpdateOwnProfileParams{ID: id, DisplayName: displayName, Clear: clearEmail}); err != nil {
		if db.NotFound(err) {
			return User{}, fault.NotFound
		}
		return User{}, conflictOrInvalid(err)
	}
	s.tellProfile(ctx, id)
	return s.Get(ctx, id)
}

// UpdateProfile writes a display name and an address on trust: for the
// directory (SCIM) and an admin's tools, which speak for the
// organisation. Never for a person's own request, which goes through
// OwnAddressEdit and UpdateOwnProfile.
func (s *Service) UpdateProfile(ctx context.Context, id int64, displayName, email string) (User, error) {
	e, err := cleanEmail(email)
	if err != nil {
		return User{}, err
	}
	displayName = strings.TrimSpace(displayName)
	if utf8.RuneCountInString(displayName) > 128 {
		return User{}, fault.Invalid("name_too_long", "Use at most 128 characters")
	}
	if _, err := store.New(s.pool).UpdateProfile(ctx, store.UpdateProfileParams{ID: id, DisplayName: displayName, Email: e}); err != nil {
		if db.NotFound(err) {
			return User{}, fault.NotFound
		}
		return User{}, conflictOrInvalid(err)
	}
	s.tellProfile(ctx, id)
	return s.Get(ctx, id)
}

// ChangePassword is a person changing their own password. The caller has
// checked the current one first (auth.Service.CheckCurrentPassword, a
// counted try like signing in), so it is not checked again here. Every
// other session of theirs ends (keep is this one).
func (s *Service) ChangePassword(ctx context.Context, actor audit.Actor, next, keep string) error {
	if err := CheckPassword(next); err != nil {
		return err
	}
	row, err := store.New(s.pool).GetUser(ctx, actor.ID)
	if err != nil {
		return err
	}
	hash, err := s.hasher.Hash(next)
	if err != nil {
		return err
	}
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		if err := q.SetPassword(ctx, store.SetPasswordParams{ID: actor.ID, PasswordHash: hash}); err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.PasswordChanged, audit.UserTarget(row.ID, row.Username), nil)
	})
	if err != nil {
		return err
	}
	return s.sessions.EndSessions(ctx, actor.ID, keep)
}

// load returns the row for an admin action, with a 404 for a missing one.
func load(ctx context.Context, q *store.Queries, id int64) (store.User, error) {
	row, err := q.GetUserForUpdate(ctx, id)
	if db.NotFound(err) {
		return row, fault.NotFound
	}
	return row, err
}

// ResetPassword is an admin setting someone's password. Their sessions end
// and every app password stops working, as after a compromise.
func (s *Service) ResetPassword(ctx context.Context, actor audit.Actor, id int64, next string) error {
	if err := CheckPassword(next); err != nil {
		return err
	}
	hash, err := s.hasher.Hash(next)
	if err != nil {
		return err
	}
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		row, err := load(ctx, q, id)
		if err != nil {
			return err
		}
		if err := q.SetPassword(ctx, store.SetPasswordParams{ID: id, PasswordHash: hash}); err != nil {
			return err
		}
		if err := q.DeleteAllAppPasswords(ctx, id); err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.UserPasswordReset, audit.UserTarget(id, row.Username), nil)
	})
	if err != nil {
		return err
	}
	if err := s.sessions.EndSyncDevices(ctx, id); err != nil {
		return err
	}
	return s.sessions.EndSessions(ctx, id, "")
}

// ResetTwoFactor removes all of someone's second factors (TOTP, backup
// codes, passkeys), for a person who lost their phone.
func (s *Service) ResetTwoFactor(ctx context.Context, actor audit.Actor, id int64) error {
	return db.InTx(ctx, s.pool, func(q *store.Queries) error {
		row, err := load(ctx, q, id)
		if err != nil {
			return err
		}
		// Emailed codes go too, and under a two-factor policy the grace
		// period is spent: the next sign-in sets up a way at once
		// (docs/plans/organisations.md, O2, recovery).
		for _, f := range []func(context.Context, int64) error{q.DisableTOTP, q.DeleteBackupCodes, q.DeleteAllPasskeys, q.ClearEmailCode, q.SpendGrace} {
			if err := f(ctx, id); err != nil {
				return err
			}
		}
		return audit.Record(ctx, q, actor, audit.UserTwoFactorOff, audit.UserTarget(id, row.Username), nil)
	})
}

// keepAnAdmin refuses a change that would leave no active admin. It must
// run after LockAdmins in the change's transaction, which it takes.
func keepAnAdmin(ctx context.Context, q *store.Queries, row store.User) error {
	if !row.IsAdmin || row.DisabledAt != nil {
		return nil
	}
	if err := q.LockAdmins(ctx); err != nil {
		return err
	}
	n, err := q.CountActiveAdmins(ctx)
	if err != nil {
		return err
	}
	if n <= 1 {
		return fault.Conflict("last_admin", "This is the only admin")
	}
	return nil
}

// SetDisabled disables or enables an account. A disabled account cannot
// sign in by any means, and its sessions end at once.
func (s *Service) SetDisabled(ctx context.Context, actor audit.Actor, id int64, disabled bool) error {
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		row, err := load(ctx, q, id)
		if err != nil {
			return err
		}
		if disabled {
			if err := keepAnAdmin(ctx, q, row); err != nil {
				return err
			}
		}
		if err := q.SetUserDisabled(ctx, store.SetUserDisabledParams{ID: id, Disabled: disabled}); err != nil {
			return err
		}
		action := audit.UserEnabled
		if disabled {
			action = audit.UserDisabled
		}
		return audit.Record(ctx, q, actor, action, audit.UserTarget(id, row.Username), nil)
	})
	if err != nil {
		return err
	}
	if disabled {
		if err := s.sessions.EndSyncDevices(ctx, id); err != nil {
			return err
		}
		if err := s.sessions.EndSessions(ctx, id, ""); err != nil {
			return err
		}
	}
	// After the change is saved: a toggle that fails is reported, and
	// setting the same state again runs it again.
	for _, t := range s.toggles {
		if err := t(ctx, id, disabled); err != nil {
			return fmt.Errorf("account %d saved as disabled=%v, but: %w", id, disabled, err)
		}
	}
	return nil
}

// SetAdmin grants or removes admin rights.
func (s *Service) SetAdmin(ctx context.Context, actor audit.Actor, id int64, admin bool) error {
	return db.InTx(ctx, s.pool, func(q *store.Queries) error {
		row, err := load(ctx, q, id)
		if err != nil {
			return err
		}
		if admin && row.Kind == KindGuest {
			return fault.Invalid("guest_admin", "Guests cannot be admins")
		}
		if !admin {
			if err := keepAnAdmin(ctx, q, row); err != nil {
				return err
			}
		}
		if err := q.SetUserAdmin(ctx, store.SetUserAdminParams{ID: id, IsAdmin: admin}); err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.UserAdminChanged, audit.UserTarget(id, row.Username), map[string]any{"admin": admin})
	})
}

// ErrHeld refuses to delete an account under a legal hold.
var ErrHeld = fault.Conflict("legal_hold", "A legal hold is on this person: release it first")

// ErrTeamHeld refuses to delete the only member of a team whose space is
// under a legal hold: the team goes with its last member.
var ErrTeamHeld = fault.Conflict("legal_hold", "Something in the space of a team only this person is in is on hold or kept by retention: release it, or add another member, first")

// Deletion is what Delete did: the account is gone, or, under a retention
// policy, it waits disabled until KeptUntil and goes then.
type Deletion struct {
	KeptUntil *time.Time `json:"keptUntil,omitempty"`
}

// Delete removes an account and everything it holds. Teams it alone owned
// pass to their next admin or member, and are removed if nobody is left.
//
// When a retention policy keeps the person's deleted files
// (security_policies.keep_days, O7), deleting the account at once would
// delete their trash and versions within the kept days; the account is
// disabled and marked instead (MarkUserDeleted), and FinishDeletions
// removes it when the days have passed. Enabling it again undoes the
// deletion. A legal hold refuses the deletion outright.
func (s *Service) Delete(ctx context.Context, actor audit.Actor, id int64) (Deletion, error) {
	return s.delete(ctx, actor, id, false)
}

// DeleteNow removes an account at once, whatever the kept days: the
// operator's `hearth user delete --now`, for accounts whose files need no
// keeping (a temporary test account). A legal hold still refuses it.
func (s *Service) DeleteNow(ctx context.Context, actor audit.Actor, id int64) error {
	_, err := s.delete(ctx, actor, id, true)
	return err
}

func (s *Service) delete(ctx context.Context, actor audit.Actor, id int64, now bool) (Deletion, error) {
	if actor.ID == id {
		return Deletion{}, fault.Conflict("delete_self", "You cannot delete your own account here")
	}
	q := store.New(s.pool)
	row, err := load(ctx, q, id)
	if err != nil {
		return Deletion{}, err
	}
	if err := keepAnAdmin(ctx, q, row); err != nil {
		return Deletion{}, err
	}
	// A legal hold keeps everything of the person, the account with it
	// (docs/plans/organisations.md, O7).
	r, err := q.RetentionOf(ctx, id)
	if err != nil {
		return Deletion{}, err
	}
	if r.Held {
		return Deletion{}, ErrHeld
	}
	if !now && r.KeepDays > 0 {
		since := time.Now()
		if row.DeletedAt != nil {
			since = *row.DeletedAt
		}
		if until := since.AddDate(0, 0, int(r.KeepDays)); time.Now().Before(until) {
			return Deletion{KeptUntil: &until}, s.keep(ctx, actor, row, until)
		}
	}
	return Deletion{}, s.purge(ctx, actor, id)
}

// keep disables an account and marks it deleted, to be removed by
// FinishDeletions once until has passed. Marking it again changes
// nothing: the first deletion's time stands.
func (s *Service) keep(ctx context.Context, actor audit.Actor, row store.User, until time.Time) error {
	if row.DeletedAt != nil {
		return nil
	}
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		row, err := load(ctx, q, row.ID)
		if err != nil {
			return err
		}
		if err := keepAnAdmin(ctx, q, row); err != nil {
			return err
		}
		if _, err := q.MarkUserDeleted(ctx, row.ID); err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.UserDeletionKept, audit.UserTarget(row.ID, row.Username),
			map[string]any{"keptUntil": until.UTC().Format(time.RFC3339)})
	})
	if err != nil {
		return err
	}
	if err := s.sessions.EndSyncDevices(ctx, row.ID); err != nil {
		return err
	}
	if err := s.sessions.EndSessions(ctx, row.ID, ""); err != nil {
		return err
	}
	for _, t := range s.toggles {
		if err := t(ctx, row.ID, true); err != nil {
			return fmt.Errorf("account %d disabled for deletion, but: %w", row.ID, err)
		}
	}
	return nil
}

// FinishDeletions removes the accounts deleted under a retention policy
// whose kept days have passed since their deletion (the daily
// users.finish_deletions). The days are read again each time, so a
// shorter or longer policy, or a legal hold put on meanwhile, counts. One
// that fails does not keep the others waiting: the error names it at the
// end. Held back by a team's hold, it waits for the next day.
func (s *Service) FinishDeletions(ctx context.Context) (int, error) {
	q := store.New(s.pool)
	waiting, err := q.UsersWaitingDeletion(ctx)
	if err != nil {
		return 0, err
	}
	done := 0
	var failed error
	for _, w := range waiting {
		r, err := q.RetentionOf(ctx, w.ID)
		if err != nil {
			return done, err
		}
		if r.Held || time.Now().Before(w.DeletedAt.AddDate(0, 0, int(r.KeepDays))) {
			continue
		}
		// The ones before may have taken long: an admin may have undone
		// this deletion meanwhile.
		if row, err := q.GetUser(ctx, w.ID); db.NotFound(err) || err == nil && row.DeletedAt == nil {
			continue
		} else if err != nil {
			return done, err
		}
		switch err := s.purge(ctx, audit.Actor{Name: "retention"}, w.ID); {
		case errors.Is(err, ErrTeamHeld):
		case err != nil:
			failed = errors.Join(failed, fmt.Errorf("finishing the deletion of %s: %w", w.Username, err))
		default:
			done++
		}
	}
	return done, failed
}

// purge removes an account and everything it holds, now.
//
// The order makes a failure safe to retry: the person's sessions end
// (nothing new arrives meanwhile), then the removers delete their files
// and the like, and only then the account row goes (its other rows go
// with it through the foreign keys). A remover that fails leaves the
// account in place, to be deleted again.
func (s *Service) purge(ctx context.Context, actor audit.Actor, id int64) error {
	// Before anything goes: the account row's deletion would be refused at
	// the end, with the person's things already deleted.
	if held, err := store.New(s.pool).AloneInHeldTeam(ctx, id); err != nil {
		return err
	} else if held {
		return ErrTeamHeld
	}
	// The app passwords go first, and with them the sync devices and the
	// mail programs signed in with them (EndSyncDevices tells the mail
	// server), so nothing signs in while the removers run. They would go
	// with the account row anyway.
	if err := store.New(s.pool).DeleteAllAppPasswords(ctx, id); err != nil {
		return err
	}
	if err := s.sessions.EndSyncDevices(ctx, id); err != nil {
		return err
	}
	if err := s.sessions.EndSessions(ctx, id, ""); err != nil {
		return err
	}
	for _, r := range s.removers {
		if err := r(ctx, id); err != nil {
			return fmt.Errorf("delete account %d: %w", id, err)
		}
	}
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		row, err := load(ctx, q, id)
		if err != nil {
			return err
		}
		if err := keepAnAdmin(ctx, q, row); err != nil {
			return err
		}
		owned, err := q.TeamsSolelyOwnedBy(ctx, id)
		if err != nil {
			return err
		}
		for _, t := range owned {
			if err := q.PromoteSuccessorOwner(ctx, store.PromoteSuccessorOwnerParams{TeamID: t, UserID: id}); err != nil {
				return err
			}
		}
		if err := q.DeleteUser(ctx, id); err != nil {
			return err
		}
		if err := q.DeleteTeamsWithoutMembers(ctx, owned); err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.UserDeleted, audit.UserTarget(id, row.Username),
			map[string]any{"kind": row.Kind, "email": deref(row.Email)})
	})
	if err != nil {
		return err
	}
	return s.sessions.EndSessions(ctx, id, "")
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// SetGroups makes an account's groups exactly gids, and tells the person
// about the groups they joined.
func (s *Service) SetGroups(ctx context.Context, actor audit.Actor, id int64, gids []int64) error {
	return s.changeGroups(ctx, actor, id, func([]store.GroupsOfUserRow) []int64 { return gids })
}

// SetGroupMember puts an account in or out of one group and leaves its
// others as they are, whatever else changes them at the same time.
func (s *Service) SetGroupMember(ctx context.Context, actor audit.Actor, id, gid int64, in bool) error {
	return s.changeGroups(ctx, actor, id, func(current []store.GroupsOfUserRow) []int64 {
		var gids []int64
		if in {
			gids = append(gids, gid)
		}
		for _, g := range current {
			if g.ID != gid {
				gids = append(gids, g.ID)
			}
		}
		return gids
	})
}

// changeGroups makes an account's groups what next says of its groups now,
// read under the account's lock.
func (s *Service) changeGroups(ctx context.Context, actor audit.Actor, id int64, next func(current []store.GroupsOfUserRow) []int64) error {
	var announce []func()
	left := false
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		// A group's encryption policy may now cover them or no longer:
		// their sync devices hear it (orgpolicy e2eefeed.go).
		watch, err := orgpolicy.WatchE2EE(ctx, q, orgpolicy.Scope{Users: []int64{id}})
		if err != nil {
			return err
		}
		row, err := load(ctx, q, id)
		if err != nil {
			return err
		}
		current, err := q.GroupsOfUser(ctx, id)
		if err != nil {
			return err
		}
		want := map[int64]bool{}
		for _, g := range next(current) {
			want[g] = true
		}
		var added, removed []string
		for _, g := range current {
			if !want[g.ID] {
				if err := q.RemoveGroupMember(ctx, store.RemoveGroupMemberParams{GroupID: g.ID, UserID: id}); err != nil {
					return err
				}
				removed = append(removed, g.Name)
			}
			delete(want, g.ID)
		}
		for gid := range want {
			g, err := q.GetGroup(ctx, gid)
			if db.NotFound(err) {
				return fault.Invalid("group_unknown", "Unknown group")
			}
			if err != nil {
				return err
			}
			if err := q.AddGroupMember(ctx, store.AddGroupMemberParams{GroupID: gid, UserID: id}); err != nil {
				return err
			}
			added = append(added, g.Name)
			a, err := s.notes.Notify(ctx, q, id, notifications.KindGroup, "Added to the group "+g.Name, "")
			if err != nil {
				return err
			}
			announce = append(announce, a)
		}
		if len(added)+len(removed) == 0 {
			return nil
		}
		if len(removed) > 0 {
			left = true
		}
		if err := audit.Record(ctx, q, actor, audit.UserGroupsChanged, audit.UserTarget(id, row.Username),
			map[string]any{"added": added, "removed": removed}); err != nil {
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
		s.tellLeftGroups(ctx, []int64{id})
	}
	if len(announce) > 0 {
		s.tellJoinedGroups(ctx, []int64{id})
	}
	return nil
}
