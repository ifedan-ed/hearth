// Package scim is SCIM 2.0 provisioning (RFC 7643, 7644; docs/plans/
// organisations.md, O10): the organisation's directory (Microsoft Entra,
// Okta, Keycloak with a SCIM plug-in, ...) pushes accounts and groups to
// Hearth with a token of its own, and Hearth keeps them in step: an
// account made, renamed, its address changed, switched off (active
// false) and given back; groups made, renamed, their members added and
// removed, deleted.
//
// The rules:
//
//   - Off until an admin switches it on and makes a token (Administration,
//     Sign-in); only the token's SHA-256 is kept, and a wrong one is
//     counted by internal/auth's one count of wrong tries (kind scim).
//   - Accounts and groups change only through internal/users, with its
//     audit entries; this package keeps the directory's names for them
//     (its userName and externalId, which it filters on).
//   - The directory never makes or touches an admin: an admin's account is
//     never adopted, and a group's members are members, never admins.
//   - DELETE of a User switches the account off and forgets the link: its
//     files stay until an admin deletes it (Hearth deletes nothing of a
//     person's on a directory's word).
//   - An account made here has no password: the organisation's provider
//     is its way in (O10a), or an admin's reset.
package scim

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/users"
)

// Actor is who the directory's changes are recorded as.
var Actor = audit.Actor{Name: "directory (SCIM)"}

// Service is the provisioning.
type Service struct {
	pool  *pgxpool.Pool
	users *users.Service
}

// New makes the Service.
func New(pool *pgxpool.Pool, u *users.Service) *Service { return &Service{pool: pool, users: u} }

// Settings is what Administration, Sign-in shows of provisioning.
type Settings struct {
	Enabled bool `json:"enabled"`
	// HasToken: a token was made (it is never shown again); TokenAt when.
	HasToken bool       `json:"hasToken"`
	TokenAt  *time.Time `json:"tokenAt,omitempty"`
}

// Get is the settings.
func (s *Service) Get(ctx context.Context) (Settings, error) {
	rows, err := store.New(s.pool).SCIMSettings(ctx)
	if err != nil || len(rows) == 0 {
		return Settings{}, err
	}
	return Settings{Enabled: rows[0].Enabled, HasToken: len(rows[0].TokenHash) > 0, TokenAt: rows[0].TokenAt}, nil
}

// SetEnabled switches provisioning on or off, audited.
func (s *Service) SetEnabled(ctx context.Context, actor audit.Actor, on bool) error {
	return db.InTx(ctx, s.pool, func(q *store.Queries) error {
		if err := q.SaveSCIMEnabled(ctx, on); err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.SCIMChanged, audit.Target{Type: "scim", Name: "Provisioning"}, map[string]any{"enabled": on})
	})
}

// NewToken makes the directory's token (the old one stops working) and
// returns it, to be shown once.
func (s *Service) NewToken(ctx context.Context, actor audit.Actor) (string, error) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	tok := "hscim_" + base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(tok))
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		if err := q.SaveSCIMToken(ctx, sum[:]); err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.SCIMChanged, audit.Target{Type: "scim", Name: "Provisioning"}, map[string]any{"token": "new"})
	})
	return tok, err
}

// Check says whether a bearer token is the directory's, while
// provisioning is on.
func (s *Service) Check(ctx context.Context, token string) (bool, error) {
	rows, err := store.New(s.pool).SCIMSettings(ctx)
	if err != nil || len(rows) == 0 || !rows[0].Enabled || len(rows[0].TokenHash) == 0 || token == "" {
		return false, err
	}
	sum := sha256.Sum256([]byte(token))
	return subtle.ConstantTimeCompare(sum[:], rows[0].TokenHash) == 1, nil
}

// Refusals in SCIM's terms (the protocol side writes their scimType).
var (
	ErrNotFound  = fault.New(404, "scim_not_found", "Resource not found")
	ErrUniquenes = fault.New(409, "uniqueness", "A resource with this name exists")
	ErrInvalid   = fault.Invalid("invalidValue", "A value is not valid")
	ErrAdmin     = fault.New(409, "mutability", "An admin's account is not managed by the directory")
)

// User is an account as the directory sees it.
type User struct {
	ID          int64
	UserName    string
	ExternalID  string
	DisplayName string
	Email       string
	Active      bool
	Groups      []users.Group
}

// UserChange is what the directory sends of an account (nil: leave).
type UserChange struct {
	UserName    *string
	ExternalID  *string
	DisplayName *string
	Email       *string
	Active      *bool
}

func (s *Service) userOf(ctx context.Context, q *store.Queries, row store.ScimUser) (User, error) {
	u, err := s.users.Get(ctx, row.UserID)
	if err != nil {
		return User{}, err
	}
	return User{ID: u.ID, UserName: row.UserName, ExternalID: row.ExternalID, DisplayName: u.DisplayName, Email: u.Email,
		Active: !u.Disabled, Groups: u.Groups}, nil
}

// GetUser is one of the directory's accounts.
func (s *Service) GetUser(ctx context.Context, id int64) (User, error) {
	q := store.New(s.pool)
	row, err := q.SCIMUser(ctx, id)
	if db.NotFound(err) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, err
	}
	return s.userOf(ctx, q, row)
}

// ListUsers is a page of the directory's accounts (start 1-based), only
// a userName or externalId when given, and how many match.
func (s *Service) ListUsers(ctx context.Context, userName, externalID string, start, count int) ([]User, int64, error) {
	q := store.New(s.pool)
	total, err := q.CountSCIMUsers(ctx, store.CountSCIMUsersParams{UserName: userName, ExternalID: externalID})
	if err != nil {
		return nil, 0, err
	}
	rows, err := q.SCIMUsers(ctx, store.SCIMUsersParams{UserName: userName, ExternalID: externalID, Skip: int32(start - 1), Lim: int32(count)})
	if err != nil {
		return nil, 0, err
	}
	out := []User{}
	for _, r := range rows {
		u, err := s.userOf(ctx, q, r)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, u)
	}
	return out, total, nil
}

// CreateUser makes an account for the directory: a new one without a
// password, or an existing member's with that address (adopted: never an
// admin's or a guest's).
func (s *Service) CreateUser(ctx context.Context, c UserChange) (User, error) {
	if c.UserName == nil || strings.TrimSpace(*c.UserName) == "" || len(*c.UserName) > 256 {
		return User{}, ErrInvalid
	}
	q := store.New(s.pool)
	if _, err := q.SCIMUserByName(ctx, *c.UserName); err == nil {
		return User{}, ErrUniquenes
	} else if !db.NotFound(err) {
		return User{}, err
	}
	ext := deref(c.ExternalID)
	email := strings.TrimSpace(deref(c.Email))
	link := func(q *store.Queries, userID int64) error {
		return q.PutSCIMUser(ctx, store.PutSCIMUserParams{UserID: userID, UserName: strings.TrimSpace(*c.UserName), ExternalID: ext})
	}
	var id int64
	if email != "" {
		row, err := q.AccountByEmail(ctx, email)
		switch {
		case err == nil:
			if row.IsAdmin || row.Kind == users.KindGuest {
				return User{}, ErrAdmin
			}
			if _, err := q.SCIMUser(ctx, row.ID); err == nil {
				return User{}, ErrUniquenes
			}
			if err := link(q, row.ID); err != nil {
				return User{}, err
			}
			id = row.ID
		case !db.NotFound(err):
			return User{}, err
		}
	}
	if id == 0 {
		u, err := s.users.CreateExternal(ctx, users.External{Username: *c.UserName, Email: email, DisplayName: deref(c.DisplayName), Link: link,
			Actor: &Actor})
		if err != nil {
			return User{}, err
		}
		id = u.ID
	}
	// The rest of the change (a name, inactive from the start).
	c.UserName, c.ExternalID, c.Email = nil, nil, nil
	return s.UpdateUser(ctx, id, c)
}

// UpdateUser applies the directory's change to one of its accounts. One
// that is an admin's by now keeps its address and stays on (ErrAdmin), as
// an admin's account is never adopted: the directory cannot take over or
// switch off the people who run Hearth.
func (s *Service) UpdateUser(ctx context.Context, id int64, c UserChange) (User, error) {
	q := store.New(s.pool)
	row, err := q.SCIMUser(ctx, id)
	if db.NotFound(err) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, err
	}
	if c.Email != nil || c.Active != nil {
		u, err := s.users.Get(ctx, id)
		if err != nil {
			return User{}, err
		}
		if u.IsAdmin && (c.Email != nil && !strings.EqualFold(strings.TrimSpace(*c.Email), u.Email) || c.Active != nil && *c.Active == u.Disabled) {
			return User{}, ErrAdmin
		}
	}
	if c.UserName != nil || c.ExternalID != nil {
		name, ext := row.UserName, row.ExternalID
		if c.UserName != nil {
			if name = strings.TrimSpace(*c.UserName); name == "" || len(name) > 256 {
				return User{}, ErrInvalid
			}
		}
		if c.ExternalID != nil {
			ext = *c.ExternalID
		}
		if err := q.PutSCIMUser(ctx, store.PutSCIMUserParams{UserID: id, UserName: name, ExternalID: ext}); err != nil {
			if db.IsUniqueViolation(err) {
				return User{}, ErrUniquenes
			}
			return User{}, err
		}
	}
	if c.DisplayName != nil || c.Email != nil {
		u, err := s.users.Get(ctx, id)
		if err != nil {
			return User{}, err
		}
		name, email := u.DisplayName, u.Email
		if c.DisplayName != nil {
			name = *c.DisplayName
		}
		if c.Email != nil {
			email = *c.Email
		}
		if _, err := s.users.UpdateProfile(ctx, id, name, email); err != nil {
			return User{}, err
		}
	}
	if c.Active != nil {
		u, err := s.users.Get(ctx, id)
		if err != nil {
			return User{}, err
		}
		if u.Disabled == *c.Active {
			if err := s.users.SetDisabled(ctx, Actor, id, !*c.Active); err != nil {
				return User{}, err
			}
		}
	}
	return s.GetUser(ctx, id)
}

// DeleteUser switches the account off and forgets that the directory
// manages it; its files stay until an admin deletes it. An admin's is
// left as it is (ErrAdmin).
func (s *Service) DeleteUser(ctx context.Context, id int64) error {
	if _, err := s.GetUser(ctx, id); err != nil {
		return err
	}
	u, err := s.users.Get(ctx, id)
	if err != nil {
		return err
	}
	if u.IsAdmin {
		return ErrAdmin
	}
	if err := s.users.SetDisabled(ctx, Actor, id, true); err != nil {
		return err
	}
	_, err = store.New(s.pool).DeleteSCIMUser(ctx, id)
	return err
}

// Group is a group as the directory sees it.
type Group struct {
	ID          int64
	DisplayName string
	ExternalID  string
	Members     []users.GroupMember
}

func (s *Service) groupOf(ctx context.Context, r store.SCIMGroupRow) (Group, error) {
	m, err := s.users.GroupMembers(ctx, r.GroupID)
	return Group{ID: r.GroupID, DisplayName: r.Name, ExternalID: r.ExternalID, Members: m}, err
}

// GetGroup is one of the directory's groups.
func (s *Service) GetGroup(ctx context.Context, id int64) (Group, error) {
	r, err := store.New(s.pool).SCIMGroup(ctx, id)
	if db.NotFound(err) {
		return Group{}, ErrNotFound
	}
	if err != nil {
		return Group{}, err
	}
	return s.groupOf(ctx, r)
}

// ListGroups is a page of the directory's groups.
func (s *Service) ListGroups(ctx context.Context, name, externalID string, start, count int) ([]Group, int64, error) {
	q := store.New(s.pool)
	total, err := q.CountSCIMGroups(ctx, store.CountSCIMGroupsParams{DisplayName: name, ExternalID: externalID})
	if err != nil {
		return nil, 0, err
	}
	rows, err := q.SCIMGroups(ctx, store.SCIMGroupsParams{DisplayName: name, ExternalID: externalID, Skip: int32(start - 1), Lim: int32(count)})
	if err != nil {
		return nil, 0, err
	}
	out := []Group{}
	for _, r := range rows {
		g, err := s.groupOf(ctx, store.SCIMGroupRow(r))
		if err != nil {
			return nil, 0, err
		}
		out = append(out, g)
	}
	return out, total, nil
}

// CreateGroup makes a group for the directory, or adopts the group of
// that name an admin made, with its first members.
func (s *Service) CreateGroup(ctx context.Context, name, externalID string, members []int64) (Group, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Group{}, ErrInvalid
	}
	q := store.New(s.pool)
	var id int64
	g, err := q.GroupByName(ctx, name)
	switch {
	case err == nil:
		if _, err := q.SCIMGroup(ctx, g.ID); err == nil {
			return Group{}, ErrUniquenes
		}
		id = g.ID
	case db.NotFound(err):
		made, err := s.users.CreateGroup(ctx, Actor, name)
		if err != nil {
			return Group{}, err
		}
		id = made.ID
	default:
		return Group{}, err
	}
	if err := q.PutSCIMGroup(ctx, store.PutSCIMGroupParams{GroupID: id, ExternalID: externalID}); err != nil {
		return Group{}, err
	}
	if err := s.Members(ctx, id, members, nil); err != nil {
		return Group{}, err
	}
	return s.GetGroup(ctx, id)
}

// RenameGroup renames one of the directory's groups, and keeps its
// externalId when given.
func (s *Service) RenameGroup(ctx context.Context, id int64, name string, externalID *string) error {
	g, err := s.GetGroup(ctx, id)
	if err != nil {
		return err
	}
	if name = strings.TrimSpace(name); name != "" && name != g.DisplayName {
		if err := s.users.RenameGroup(ctx, Actor, id, name); err != nil {
			return err
		}
	}
	if externalID != nil {
		return store.New(s.pool).PutSCIMGroup(ctx, store.PutSCIMGroupParams{GroupID: id, ExternalID: *externalID})
	}
	return nil
}

// Members adds and removes people (Hearth account ids) of one of the
// directory's groups; each person's other groups are left as they are.
func (s *Service) Members(ctx context.Context, id int64, add, remove []int64) error {
	for _, uid := range add {
		if err := s.memberOf(ctx, uid, id, true); err != nil {
			return err
		}
	}
	for _, uid := range remove {
		if err := s.memberOf(ctx, uid, id, false); err != nil {
			return err
		}
	}
	return nil
}

// SetMembers makes the group's members exactly these.
func (s *Service) SetMembers(ctx context.Context, id int64, want []int64) error {
	g, err := s.GetGroup(ctx, id)
	if err != nil {
		return err
	}
	var add, remove []int64
	have := []int64{}
	for _, m := range g.Members {
		have = append(have, m.ID)
		if !slices.Contains(want, m.ID) {
			remove = append(remove, m.ID)
		}
	}
	for _, uid := range want {
		if !slices.Contains(have, uid) {
			add = append(add, uid)
		}
	}
	return s.Members(ctx, id, add, remove)
}

// memberOf puts a person in or out of a group through users.SetGroups.
func (s *Service) memberOf(ctx context.Context, uid, gid int64, in bool) error {
	u, err := s.users.Get(ctx, uid)
	if errors.Is(err, fault.NotFound) || db.NotFound(err) {
		return ErrInvalid
	}
	if err != nil {
		return err
	}
	var gids []int64
	has := false
	for _, g := range u.Groups {
		if g.ID == gid {
			has = true
			if !in {
				continue
			}
		}
		gids = append(gids, g.ID)
	}
	if has == in {
		return nil
	}
	if in {
		gids = append(gids, gid)
	}
	return s.users.SetGroups(ctx, Actor, uid, gids)
}

// DeleteGroup deletes one of the directory's groups.
func (s *Service) DeleteGroup(ctx context.Context, id int64) error {
	if _, err := s.GetGroup(ctx, id); err != nil {
		return err
	}
	return s.users.DeleteGroup(ctx, Actor, id)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// ParseID reads a resource's id ("" or not a number: not found).
func ParseID(s string) (int64, error) {
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id <= 0 {
		return 0, ErrNotFound
	}
	return id, nil
}
