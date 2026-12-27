package users

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"time"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	hmail "hearth/internal/mail"
	"hearth/internal/plaintext"
)

// Invitations (docs/plans/organisations.md, O1). An admin, or a group's
// admin for their own groups, invites a person by address. The mail
// carries a link (/invite#<token>: 256 random bits after the #, so the
// token is in no server or proxy log; only its SHA-256 is kept) that
// works once, until it ends, and not after a revoke; sending it again
// makes a new link and the old one stops working. The person opens it,
// chooses a username and a password, and is signed in.
//
// The link is judged here; counting wrong links (internal/auth/tries,
// kind invite) and starting the session are internal/auth's
// (invite.go there), so every secret Hearth checks goes through the one
// count of wrong tries.

// InvitePath is where an invitation's link opens: the signed-out pages'
// invitation step (web/src/screens/signin).
const InvitePath = "/invite"

// InviteDays are the lifetimes an invitation's link may be given.
var InviteDays = []int{1, 3, 7, 14, 30}

// resendWait keeps a slip of the button from mailing someone twice.
const resendWait = time.Minute

// Mailer sends the invitation (internal/mail; Enabled false: mail is not
// set up and nobody can be invited).
type Mailer interface {
	Enabled() bool
	Send(ctx context.Context, msg hmail.Message) error
}

// SetMailer wires mail in, with the public origin the links start with
// (internal/app). Called at start-up only.
func (s *Service) SetMailer(m Mailer, origin string) {
	s.mailer, s.origin = m, origin
}

var (
	// ErrInviteGone answers every link that cannot be used: unknown,
	// used, revoked or ended alike, so a link tells nothing about which.
	ErrInviteGone = fault.New(404, "invite_gone", "This invitation can no longer be used")
	errMailOff    = fault.New(503, "mail_off", "Sending mail is not set up on this server")
	errMailFailed = fault.New(502, "mail_failed", "The mail could not be sent")
	errResendWait = fault.Conflict("resend_wait", "Sent a moment ago. Try again in a minute.")
)

// Invite is an open invitation as its list shows it (never its link).
type Invite struct {
	ID          int64     `json:"id"`
	Email       string    `json:"email"`
	DisplayName string    `json:"displayName"`
	Groups      []Group   `json:"groups"`
	InvitedBy   string    `json:"invitedBy"`
	Days        int       `json:"days"`
	CreatedAt   time.Time `json:"createdAt"`
	SentAt      time.Time `json:"sentAt"`
	ExpiresAt   time.Time `json:"expiresAt"`
	// Expired: the link has ended; Resend gives a new one.
	Expired bool `json:"expired"`
}

// NewInvite is what the invitation form sends.
type NewInvite struct {
	Email       string
	DisplayName string
	GroupIDs    []int64
	Days        int
}

// Inviter is who invites: an admin, or a group admin limited to their
// own groups (Managed).
type Inviter struct {
	Actor   audit.Actor
	Name    string
	IsAdmin bool
	Managed []int64
}

// Inviter looks up what u may invite into: everything for an admin, the
// groups they are an admin of otherwise. Nothing for anyone else
// (fault.Forbidden), and never for a guest.
func (s *Service) Inviter(ctx context.Context, u User) (Inviter, error) {
	in := Inviter{Actor: audit.Actor{ID: u.ID, Name: u.Username}, Name: u.Name(), IsAdmin: u.IsAdmin}
	if u.IsAdmin {
		return in, nil
	}
	if u.Kind == KindGuest {
		return in, fault.Forbidden
	}
	managed, err := store.New(s.pool).ManagedGroups(ctx, u.ID)
	if err != nil {
		return in, err
	}
	if len(managed) == 0 {
		return in, fault.Forbidden
	}
	in.Managed = managed
	return in, nil
}

// mayInvite says whether in may invite into groups: an admin into any,
// a group admin into one or more of theirs and nothing else (an
// invitation of theirs always names a group, so the person lands where
// they may be invited).
func (in Inviter) mayInvite(groups []int64) bool {
	if in.IsAdmin {
		return true
	}
	if len(groups) == 0 {
		return false
	}
	for _, g := range groups {
		if !slices.Contains(in.Managed, g) {
			return false
		}
	}
	return true
}

// mayManage says whether in may see, send again or revoke an invitation:
// an admin any, a group admin one into their groups only, or one they
// made.
func (in Inviter) mayManage(row store.Invite) bool {
	return in.IsAdmin || (row.InvitedBy != nil && *row.InvitedBy == in.Actor.ID) || in.mayInvite(row.GroupIds)
}

// newInviteToken is a link's secret and the hash kept of it.
func newInviteToken() (string, []byte, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", nil, err
	}
	token := base64.RawURLEncoding.EncodeToString(b)
	return token, inviteHash(token), nil
}

// inviteHash is how a link's token is looked up.
func inviteHash(token string) []byte {
	h := sha256.Sum256([]byte(strings.TrimSpace(token)))
	return h[:]
}

func inviteTarget(row store.Invite) audit.Target {
	return audit.Target{Type: "invite", ID: row.ID, Name: row.Email}
}

// CreateInvite invites a person: it checks the address and the groups,
// replaces an open invitation to the same address (when in may manage
// it), records it and mails the link. The invitation is kept when only
// the mail fails, so Resend can try again.
func (s *Service) CreateInvite(ctx context.Context, in Inviter, n NewInvite) (Invite, error) {
	if s.mailer == nil || !s.mailer.Enabled() {
		return Invite{}, errMailOff
	}
	email, err := cleanEmail(strings.ToLower(n.Email))
	if err != nil || email == nil {
		return Invite{}, fault.Invalid("email_invalid", "Not an email address")
	}
	if hmail.Placeholder(*email) {
		return Invite{}, ErrPlaceholder
	}
	name := strings.TrimSpace(n.DisplayName)
	if len([]rune(name)) > 128 {
		return Invite{}, fault.Invalid("display_name", "Use at most 128 characters")
	}
	if !slices.Contains(InviteDays, n.Days) {
		return Invite{}, fault.Invalid("days", "Choose 1, 3, 7, 14 or 30 days")
	}
	groups := append([]int64{}, slices.Compact(slices.Sorted(slices.Values(n.GroupIDs)))...)
	if !in.mayInvite(groups) {
		return Invite{}, fault.Forbidden
	}
	token, hash, err := newInviteToken()
	if err != nil {
		return Invite{}, err
	}
	var row store.Invite
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		existing, err := q.ExistingGroups(ctx, groups)
		if err != nil {
			return err
		}
		if len(existing) != len(groups) {
			return fault.Invalid("group_unknown", "Unknown group")
		}
		// An address with an account is told to the inviter, who could
		// find it among the accounts anyway; nothing is mailed to it.
		// A guest's own address may be invited: accepting makes that
		// account a member's (member.go).
		if have, err := q.FindUserByLogin(ctx, *email); err == nil {
			if have.Kind != KindGuest || have.Email == nil || !strings.EqualFold(*have.Email, *email) {
				return fault.Conflict("email_taken", "An account has this address")
			}
			if have.DisabledAt != nil {
				return errGuestDisabled
			}
		} else if !db.NotFound(err) {
			return err
		}
		if old, err := q.OpenInviteFor(ctx, *email); err == nil {
			if !in.mayManage(old) {
				return fault.Conflict("invited", "Already invited")
			}
			if _, err := q.RevokeInvite(ctx, old.ID); err != nil {
				return err
			}
		} else if !db.NotFound(err) {
			return err
		}
		var by *int64
		if in.Actor.ID != 0 {
			by = &in.Actor.ID
		}
		row, err = q.CreateInvite(ctx, store.CreateInviteParams{Email: *email, DisplayName: name, GroupIds: groups,
			InvitedBy: by, TokenHash: hash, Days: int32(n.Days)})
		if err != nil {
			return err
		}
		return audit.Record(ctx, q, in.Actor, audit.InviteCreated, inviteTarget(row), map[string]any{"groups": groups, "days": n.Days})
	})
	if err != nil {
		return Invite{}, err
	}
	if err := s.mailInvite(ctx, in.Name, row, token); err != nil {
		return Invite{}, err
	}
	return s.inviteView(ctx, row, in.Actor.Name)
}

// mailInvite sends the invitation's mail: the same words for every
// address (who invited, the link, how long it works), never anything
// about the address itself.
func (s *Service) mailInvite(ctx context.Context, inviter string, row store.Invite, token string) error {
	msg := hmail.Invite(row.Email, inviter, s.origin+InvitePath+"#"+token, row.ExpiresAt, s.origin)
	if err := s.mailer.Send(ctx, msg); err != nil {
		return errMailFailed
	}
	return nil
}

// inviteView is an invitation as listed, with its groups' names.
func (s *Service) inviteView(ctx context.Context, row store.Invite, inviter string) (Invite, error) {
	names, err := s.groupNames(ctx)
	if err != nil {
		return Invite{}, err
	}
	return viewOf(row, inviter, names), nil
}

func (s *Service) groupNames(ctx context.Context) (map[int64]string, error) {
	gs, err := store.New(s.pool).ListGroups(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]string, len(gs))
	for _, g := range gs {
		out[g.ID] = g.Name
	}
	return out, nil
}

func viewOf(row store.Invite, inviter string, names map[int64]string) Invite {
	v := Invite{ID: row.ID, Email: row.Email, DisplayName: row.DisplayName, Groups: []Group{}, InvitedBy: inviter,
		Days: int(row.Days), CreatedAt: row.CreatedAt, SentAt: row.SentAt, ExpiresAt: row.ExpiresAt, Expired: !row.ExpiresAt.After(time.Now())}
	for _, id := range row.GroupIds {
		if n, ok := names[id]; ok {
			v.Groups = append(v.Groups, Group{ID: id, Name: n})
		}
	}
	return v
}

// Invites lists the open invitations in may manage, newest first.
func (s *Service) Invites(ctx context.Context, in Inviter) ([]Invite, error) {
	rows, err := store.New(s.pool).ListOpenInvites(ctx)
	if err != nil {
		return nil, err
	}
	names, err := s.groupNames(ctx)
	if err != nil {
		return nil, err
	}
	out := []Invite{}
	for _, r := range rows {
		row := store.Invite{ID: r.ID, Email: r.Email, DisplayName: r.DisplayName, GroupIds: r.GroupIds, InvitedBy: r.InvitedBy,
			Days: r.Days, CreatedAt: r.CreatedAt, SentAt: r.SentAt, ExpiresAt: r.ExpiresAt}
		if in.mayManage(row) {
			out = append(out, viewOf(row, r.InviterName, names))
		}
	}
	return out, nil
}

// openFor is an open invitation in may manage; any other is not found.
func (s *Service) openFor(ctx context.Context, q *store.Queries, in Inviter, id int64) (store.Invite, error) {
	row, err := q.GetOpenInvite(ctx, id)
	if db.NotFound(err) || err == nil && !in.mayManage(row) {
		return row, fault.NotFound
	}
	return row, err
}

// ResendInvite mails a new link for an open invitation, valid for its
// days from now; the link sent before stops working.
func (s *Service) ResendInvite(ctx context.Context, in Inviter, id int64) (Invite, error) {
	if s.mailer == nil || !s.mailer.Enabled() {
		return Invite{}, errMailOff
	}
	token, hash, err := newInviteToken()
	if err != nil {
		return Invite{}, err
	}
	var row store.Invite
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		old, err := s.openFor(ctx, q, in, id)
		if err != nil {
			return err
		}
		if time.Since(old.SentAt) < resendWait {
			return errResendWait
		}
		if row, err = q.RenewInvite(ctx, store.RenewInviteParams{ID: id, TokenHash: hash}); err != nil {
			return err
		}
		return audit.Record(ctx, q, in.Actor, audit.InviteResent, inviteTarget(row), nil)
	})
	if err != nil {
		return Invite{}, err
	}
	if err := s.mailInvite(ctx, in.Name, row, token); err != nil {
		return Invite{}, err
	}
	return s.inviteView(ctx, row, in.Actor.Name)
}

// RevokeInvite ends an open invitation: its link stops working.
func (s *Service) RevokeInvite(ctx context.Context, in Inviter, id int64) error {
	return db.InTx(ctx, s.pool, func(q *store.Queries) error {
		if _, err := s.openFor(ctx, q, in, id); err != nil {
			return err
		}
		row, err := q.RevokeInvite(ctx, id)
		if err != nil {
			return err
		}
		return audit.Record(ctx, q, in.Actor, audit.InviteRevoked, inviteTarget(row), nil)
	})
}

// InviteOpened is what an open invitation's page shows: the address (fixed),
// the name the inviter typed, and a username to start from.
type InviteOpened struct {
	Email       string `json:"email"`
	DisplayName string `json:"displayName"`
	Username    string `json:"username"`
}

// OpenInvite reads the invitation a link names. ok false for every link
// that cannot be used (the caller counts it as a wrong try).
func (s *Service) OpenInvite(ctx context.Context, token string) (InviteOpened, bool, error) {
	row, err := store.New(s.pool).InviteByToken(ctx, inviteHash(token))
	if db.NotFound(err) {
		return InviteOpened{}, false, nil
	}
	if err != nil {
		return InviteOpened{}, false, err
	}
	return InviteOpened{Email: row.Email, DisplayName: row.DisplayName, Username: suggestUsername(row.Email)}, true, nil
}

// suggestUsername is an address's part before the @, kept to the
// username rule (^[A-Za-z0-9][A-Za-z0-9._@-]{0,63}$): the person may
// change it.
func suggestUsername(email string) string {
	local, _, _ := strings.Cut(email, "@")
	b := []byte{}
	for _, c := range []byte(local) {
		ok := c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-'
		if ok && (len(b) > 0 || c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			b = append(b, c)
		}
	}
	if len(b) > 64 {
		b = b[:64]
	}
	return string(b)
}

// Accept is what the person sends from the invitation's page.
type Accept struct {
	Token       string
	Username    string
	DisplayName string
	Password    string
}

// AcceptInvite makes the account an invitation is for, or makes the guest
// whose address it is a member (member.go). Claiming the
// invitation and making the account are one transaction: two tabs
// cannot both use a link, and a refused username (taken, not allowed)
// leaves the invitation open to try again. ok false: the link cannot be
// used (counted as a wrong try by the caller).
func (s *Service) AcceptInvite(ctx context.Context, a Accept) (User, bool, error) {
	if err := CheckPassword(a.Password); err != nil {
		return User{}, true, err
	}
	hash, err := s.hasher.Hash(a.Password)
	if err != nil {
		return User{}, true, err
	}
	found := true
	var id, guest int64
	joined := false
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		inv, err := q.ClaimInvite(ctx, inviteHash(a.Token))
		if db.NotFound(err) {
			found = false
			return ErrInviteGone
		}
		if err != nil {
			return err
		}
		// Groups deleted since the invitation was made are skipped.
		groups, err := q.ExistingGroups(ctx, inv.GroupIds)
		if err != nil {
			return err
		}
		var inviter audit.Actor
		if inv.InvitedBy != nil {
			if row, err := q.GetUser(ctx, *inv.InvitedBy); err == nil {
				inviter = audit.Actor{ID: row.ID, Name: row.Username}
			}
		}
		name := strings.TrimSpace(plaintext.Typed(a.DisplayName))
		if name == "" {
			name = inv.DisplayName
		}
		email := inv.Email
		if guest, err = guestAt(ctx, q, email); err != nil {
			return err
		}
		joined = len(groups) > 0
		id, err = s.memberIn(ctx, q, inviter, NewUser{Guest: guest, Username: a.Username, Email: email, DisplayName: name, Kind: KindUser, GroupIDs: groups}, hash)
		if errors.Is(err, errGuestDisabled) {
			found = false
			return ErrInviteGone
		}
		if err != nil {
			return err
		}
		if err := q.SetInviteUser(ctx, store.SetInviteUserParams{ID: inv.ID, AcceptedUser: &id}); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Actor{ID: id, Name: strings.TrimSpace(a.Username)}, audit.InviteAccepted,
			audit.UserTarget(id, strings.TrimSpace(a.Username)), map[string]any{"invitedBy": inviter.Name})
	})
	if err != nil {
		return User{}, found, err
	}
	if guest != 0 {
		if err := s.promoted(ctx, id, ""); err != nil {
			return User{}, true, err
		}
		if joined {
			s.tellJoinedGroups(ctx, []int64{id})
		}
	}
	s.tellMade(ctx, id)
	s.tellNewMember(ctx, id)
	u, err := s.Get(ctx, id)
	return u, true, err
}
