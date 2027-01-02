// Package shares is sharing: with people, groups and teams on this server,
// by public link (with a password, an expiry, a download limit, or as an
// upload-only drop folder), by mail, and with people on other servers
// through Open Cloud Mesh (federation.go).
//
// A share points at a file or folder by its id. Recipients here see it in
// their own tree; internal/files mounts it (mounts.go), so every operation
// on a shared file goes through the same permission, quota, lock and
// version checks as one's own. Link visitors and federated servers see the
// shared item alone, through a scoped user (files.ScopedUser).
//
// The rules live here, once: one may share only what one may share
// (the Share permission), never with more permissions than one has; guests
// do not share; the person who made a share, or the owner of the storage it
// is in, may change or remove it.
package shares

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"math/big"
	"net/mail"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/audit"
	"hearth/internal/auth/password"
	"hearth/internal/auth/tries"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	hmail "hearth/internal/mail"
	"hearth/internal/notifications"
	"hearth/internal/ocm"
	"hearth/internal/orgpolicy"
	"hearth/internal/publink"
	"hearth/internal/secretbox"
	"hearth/internal/users"
)

// Share types.
const (
	TypeUser   = "user"
	TypeGroup  = "group"
	TypeTeam   = "team"
	TypeLink   = "link"
	TypeEmail  = "email"
	TypeRemote = "remote"
	// TypeGuest is asked for, never stored: a share with an address that
	// is no account makes a guest for it (users.InviteGuest), and the
	// share is with that guest, a TypeUser share like any other.
	TypeGuest = "guest"
)

// Refusals.
var (
	ErrGuest       = fault.New(403, "guest_cannot_share", "Guests cannot share")
	ErrNoShare     = fault.New(403, "no_share_permission", "You may not share this")
	ErrSelf        = fault.Invalid("share_self", "You cannot share with yourself")
	ErrOwner       = fault.Invalid("share_owner", "This is theirs already: you cannot share it with its owner")
	ErrDuplicate   = fault.Conflict("share_exists", "Already shared with them")
	ErrFileChanged = fault.Conflict("share_file_changed", "This is no longer the selected item. Choose it again.")
	ErrRecipient   = fault.Invalid("recipient_unknown", "Unknown recipient")
	ErrMailOff     = fault.New(503, "mail_off", "Sending mail is not set up on this server")
	errMailFailed  = fault.New(502, "mail_failed", "The mail could not be sent")
	ErrExpiry      = fault.Invalid("expiry_past", "The expiry date must be in the future")
	ErrPerm        = fault.Invalid("share_permissions", "These permissions do not fit this share")
	ErrNotFound    = fault.New(404, "share_not_found", "Share not found")
	ErrNoManage    = fault.New(403, "share_not_yours", "Only who shared it, or its owner, may change this share")
	ErrPassword    = fault.Invalid("share_password", "Use 1 to 200 characters for the password")
)

// errMakerLess: an item's owner raising what somebody else shared on.
var errMakerLess = fault.New(403, "share_maker_rights", "Whoever shared this may not do that themselves")

// Mailer sends the share-by-mail invitation (internal/mail; a nil one is
// mail switched off).
type Mailer interface {
	Enabled() bool
	Send(ctx context.Context, msg hmail.Message) error
}

// Guests finds or makes the account behind an address (users.Service).
type Guests interface {
	InviteGuest(ctx context.Context, actor audit.Actor, address string) (users.Invited, error)
}

// Service creates, changes and serves shares.
type Service struct {
	guests Guests
	// onShared, when set, hears of every share made (OnShared).
	onShared func(Made)
	// onEnded, when set, hears of access taken away (OnEnded).
	onEnded func(maker int64)
	expiry  ExpiryScheduler
	// again books a word to another server that did not arrive (tell.go).
	again   func(ctx context.Context, w Word, at time.Time) error
	pool    *pgxpool.Pool
	files   *files.Service
	notes   *notifications.Service
	hasher  *password.Hasher
	tries   *tries.Counter
	box     *secretbox.Box
	mailer  Mailer
	log     *slog.Logger
	origin  string // https://hearth.example.com
	linkKey []byte // signs link cookies (derived from the master key)
	// ocm is this server among the others (Federation.OCM).
	ocm    *ocm.Service
	offers *publink.Limiter
	// storages answers the access list for libraries' storages (Spaces).
	storages StorageAccess
	// policy is the people's policies (policy.go; O5); nil: none.
	policy *orgpolicy.Cache
	// linkFor, when set, gives a share's notification an app's own
	// address for what was shared (SetNotifyLink); "" keeps Files' Shared.
	linkFor func(item files.Node, shareID int64) string
	// davOK caches correct link passwords of WebDAV clients (OpenDAV).
	davMu sync.Mutex
	davOK map[string]davEntry
}

// Federation is how this server talks to others (federation.go).
type Federation struct {
	// OCM knows the other servers and proves requests between them; nil:
	// sharing with them is off.
	OCM *ocm.Service
	// Offers is the one control on shares other servers offer (POST
	// /ocm/shares, which nobody signs in to): the public pages' limiter,
	// counted per recipient name. Nil: not limited (tests).
	Offers *publink.Limiter
}

// Deps is what the Service is built from.
type Deps struct {
	Pool       *pgxpool.Pool
	Files      *files.Service
	Notes      *notifications.Service
	Hasher     *password.Hasher
	Tries      *tries.Counter
	Box        *secretbox.Box
	Mailer     Mailer
	Log        *slog.Logger
	Origin     string
	MasterKey  []byte
	Federation Federation
	// Guests makes guests for shares with an address (nil: refused).
	Guests Guests
}

// New makes the Service.
func New(d Deps) *Service {
	s := &Service{guests: d.Guests, pool: d.Pool, files: d.Files, notes: d.Notes, hasher: d.Hasher, tries: d.Tries, box: d.Box,
		mailer: d.Mailer, log: d.Log, origin: strings.TrimRight(d.Origin, "/"), linkKey: deriveKey(d.MasterKey, "share-link-cookie"),
		ocm: d.Federation.OCM, offers: d.Federation.Offers, davOK: map[string]davEntry{}}
	if s.ocm == nil {
		s.ocm = ocm.New(ocm.Config{Log: d.Log, Origin: d.Origin, MasterKey: d.MasterKey})
	}
	return s
}

// Share is a share as the API shows it.
type Share struct {
	ID          int64      `json:"id"`
	Type        string     `json:"type" enum:"user,group,team,link,email,remote"`
	FileID      int64      `json:"fileId"`
	Name        string     `json:"name"` // the shared item's name
	IsDir       bool       `json:"isDir"`
	Path        string     `json:"path,omitempty"` // where it is in the viewer's own tree, when they see it
	Permissions files.Perm `json:"permissions"`
	// With: the username, group or team name, email address or cloud id;
	// WithName how to show it.
	With        string     `json:"with"`
	WithID      int64      `json:"withId,omitempty"`
	WithName    string     `json:"withName"`
	WithGuest   bool       `json:"withGuest,omitempty"`
	URL         string     `json:"url,omitempty"` // a link's address
	Token       string     `json:"token,omitempty"`
	HasPassword bool       `json:"hasPassword"`
	ExpiresAt   *time.Time `json:"expiresAt,omitempty"`
	// DownloadLimit: full downloads allowed (nil: no limit), and done.
	DownloadLimit *int32    `json:"downloadLimit,omitempty"`
	DownloadCount int32     `json:"downloadCount"`
	HideDownload  bool      `json:"hideDownload"`
	Label         string    `json:"label"`
	Note          string    `json:"note"`
	Owner         string    `json:"owner"`
	OwnerName     string    `json:"ownerName"`
	CreatedAt     time.Time `json:"createdAt"`
	// Mine: made by the person asking (they may change it).
	Mine bool `json:"mine"`
}

// Request is what one fills in to share or to change a share. On a change,
// nil fields stay as they are.
type Request struct {
	Path        string
	Type        string
	WithID      int64  // user, group, team
	WithText    string // email address, or cloud id user@server
	Permissions *files.Perm
	// Password: nil keeps it, "" removes it.
	Password *string
	// Expires: nil keeps it; a zero time removes it.
	Expires       *time.Time
	DownloadLimit *int32 // 0 removes the limit
	HideDownload  *bool
	Label         *string
	Note          *string
	// ExpectedFileID binds a grant to the selected item even if another
	// file takes its place between opening a picker and confirming.
	ExpectedFileID *int64
}

// tokenAlphabet makes 15-character tokens with no look-alike characters
// (no 0, O, 1, l or I), so a link read aloud or typed is not mistaken.
const tokenAlphabet = "abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"

func newToken() string {
	b := make([]byte, 15)
	max := big.NewInt(int64(len(tokenAlphabet)))
	for i := range b {
		n, _ := rand.Int(rand.Reader, max)
		b[i] = tokenAlphabet[n.Int64()]
	}
	return string(b)
}

// LinkURL is a link's public address.
func (s *Service) LinkURL(token string) string { return s.origin + "/s/" + token }

// capPerm checks the requested permissions against the kind of share, the
// item and what the sharer has. A share always includes reading, except an
// upload-only drop folder (Create alone, links and mail only).
func capPerm(typ string, req files.Perm, item files.Node) (files.Perm, error) {
	if req == 0 {
		req = files.PermRead
	}
	if req&^files.PermAll != 0 {
		return 0, ErrPerm
	}
	drop := req == files.PermCreate
	switch {
	case drop && (typ != TypeLink && typ != TypeEmail || !item.IsDir):
		return 0, ErrPerm
	case !drop && !req.Has(files.PermRead):
		return 0, ErrPerm
	}
	if !item.IsDir {
		req &^= files.PermCreate | files.PermDelete
	}
	if typ == TypeLink || typ == TypeEmail {
		// Visitors cannot share on.
		req &^= files.PermShare
	}
	if req&^item.Perm != 0 {
		// Never more than one has oneself.
		return 0, ErrNoShare
	}
	return req, nil
}

// Create shares an item.
func (s *Service) Create(ctx context.Context, actor files.User, r Request) (Share, error) {
	if actor.Guest {
		return Share{}, ErrGuest
	}
	item, err := s.files.Stat(ctx, actor, r.Path)
	if err != nil {
		return Share{}, err
	}
	if item.Path == "/" || !item.Perm.Has(files.PermShare) {
		return Share{}, ErrNoShare
	}
	if r.ExpectedFileID != nil && *r.ExpectedFileID != item.ID {
		return Share{}, ErrFileChanged
	}
	if err := s.files.CheckShare(ctx, actor, r.Path, r.Type == TypeUser); err != nil {
		return Share{}, err
	}
	want := files.Perm(0)
	if r.Permissions != nil {
		want = *r.Permissions
	}
	perm, err := capPerm(r.Type, want, item)
	if err != nil {
		return Share{}, err
	}
	if err := s.viewOnly(ctx, r.Type, item.ID, perm); err != nil {
		return Share{}, err
	}
	if err := s.policedNew(ctx, actor.ID, &r); err != nil {
		return Share{}, err
	}
	q := store.New(s.pool)
	if r.Type == TypeGuest {
		// An address: the account with it, or a guest made for it. From
		// here on it is a share with that person.
		if s.guests == nil {
			return Share{}, ErrRecipient
		}
		if s.mailer == nil || !s.mailer.Enabled() {
			return Share{}, ErrMailOff
		}
		inv, err := s.guests.InviteGuest(ctx, audit.Actor{ID: actor.ID, Name: actor.Username}, r.WithText)
		if err != nil {
			return Share{}, err
		}
		r.Type, r.WithID = TypeUser, inv.User.ID
	}
	// AutoPlace false: each recipient's own choice decides (share_prefs):
	// placed in their files at once by default, or waiting under Shared
	// until they add it; a guest's is placed at once (mounts.go).
	p := store.CreateShareRowParams{OwnerID: actor.ID, FileID: item.ID, ShareType: r.Type, Permissions: int32(perm), AutoPlace: false}
	var recipients []int64
	var guest *store.User
	// made is what OnShared hears once the share exists.
	var made Made
	switch r.Type {
	case TypeUser:
		u, err := q.GetUser(ctx, r.WithID)
		if err != nil || u.DisabledAt != nil {
			return Share{}, ErrRecipient
		}
		if u.ID == actor.ID {
			return Share{}, ErrSelf
		}
		// Sharing on back to whose it is would give them a second copy.
		if e, err := q.GetEntryByID(ctx, item.ID); err != nil {
			return Share{}, err
		} else if !files.RestsOn(e.StorageKey, u.ID) {
			return Share{}, ErrOwner
		}
		p.WithUserID = &u.ID
		if u.Kind == users.KindGuest {
			if err := s.policedGuest(ctx, actor.ID); err != nil {
				return Share{}, err
			}
			guest = &u
		}
		made.WithUser, made.WithUserID = u.Username, u.ID
	case TypeGroup:
		if _, err := q.GetGroup(ctx, r.WithID); err != nil {
			return Share{}, ErrRecipient
		}
		p.WithGroupID = &r.WithID
	case TypeTeam:
		// Only a team one belongs to.
		member, err := q.IsTeamMember(ctx, store.IsTeamMemberParams{TeamID: r.WithID, UserID: actor.ID})
		if err != nil || !member {
			return Share{}, ErrRecipient
		}
		p.WithTeamID = &r.WithID
	case TypeEmail:
		addr, err := s.mailable(r.WithText)
		if err != nil {
			return Share{}, err
		}
		p.WithText = addr
		tok := newToken()
		p.Token = &tok
	case TypeLink:
		tok := newToken()
		p.Token = &tok
	case TypeRemote:
		if !s.ocm.Enabled() {
			return Share{}, ocm.ErrOff
		}
		id, err := ocm.ParseCloudID(r.WithText)
		if err != nil {
			return Share{}, err
		}
		if id.Server == s.ocm.Host() {
			return Share{}, fault.Invalid("remote_is_local", "That is someone on this server: share with them directly")
		}
		p.WithText = id.String()
		tok := newToken()
		p.Token = &tok
	default:
		return Share{}, fault.Invalid("share_type", "Unknown kind of share")
	}
	if r.Type != TypeLink {
		dup, err := q.ShareExists(ctx, store.ShareExistsParams{FileID: item.ID, ShareType: r.Type, WithUserID: p.WithUserID,
			WithGroupID: p.WithGroupID, WithTeamID: p.WithTeamID, WithText: p.WithText})
		if err != nil {
			return Share{}, err
		}
		if dup {
			return Share{}, ErrDuplicate
		}
	}
	if err := s.applyOptions(&p.PasswordHash, &p.ExpiresAt, &p.DownloadLimit, &p.HideDownload, &p.Label, &p.Note, r); err != nil {
		return Share{}, err
	}
	row, err := q.CreateShareRow(ctx, p)
	if err != nil {
		return Share{}, err
	}
	s.scheduleExpiry(ctx, row.ID, row.ExpiresAt)
	switch r.Type {
	case TypeUser, TypeGroup, TypeTeam:
		recipients, err = q.ShareRecipients(ctx, row.ID)
		if err != nil {
			return Share{}, err
		}
		s.files.Invalidate(recipients...)
		s.notify(ctx, actor, item, row.ID, recipients)
		if guest != nil {
			// A guest hears by mail: they have no Hearth open to see the
			// bell. The share stands if the mail fails; it says so.
			if err := s.mailGuest(ctx, actor, item, row, *guest); err != nil {
				s.log.ErrorContext(ctx, "guest mail not sent", "share", row.ID, "err", err)
			}
		}
	case TypeEmail:
		if err := s.sendMail(ctx, actor, item, row, row.WithText); err != nil {
			_ = q.DeleteShare(ctx, row.ID)
			s.log.ErrorContext(ctx, "share mail not sent", "err", err)
			return Share{}, errMailFailed
		}
	case TypeRemote:
		if err := s.sendRemote(ctx, actor, item, row); err != nil {
			_ = q.DeleteShare(ctx, row.ID)
			return Share{}, err
		}
	}
	s.files.Record(ctx, actor, item.Path, "shared", map[string]any{"type": r.Type, "with": shareWithText(r, row)})
	if s.onShared != nil {
		made.Actor, made.FileID, made.Type = actor, item.ID, r.Type
		if r.Type == TypeEmail {
			made.WithEmail = row.WithText
		}
		s.onShared(made)
	}
	return s.get(ctx, actor, row.ID)
}

// shareWithText names the recipient for the activity feed (never a
// password or token).
func shareWithText(r Request, row store.Share) string {
	switch r.Type {
	case TypeLink:
		return "link"
	case TypeEmail, TypeRemote:
		return row.WithText
	}
	return ""
}

// Made is a share just created, as OnShared hears it.
type Made struct {
	Actor  files.User
	FileID int64
	Type   string
	// WithUser and WithUserID: the recipient of a share with one person;
	// WithEmail: the address of a share by mail.
	WithUser   string
	WithUserID int64
	WithEmail  string
}

// OnShared sets a function called after every share is created (the
// personal ranking counts it: internal/signals). It runs on the
// request's path, so it must only touch memory.
func (s *Service) OnShared(f func(Made)) { s.onShared = f }

// OnEnded sets a function called after a share was removed, expired or
// used up, or gives less than it did, with who had made it (an open document's editor
// lets go of whoever lost it: internal/office). It must not wait.
func (s *Service) OnEnded(f func(maker int64)) { s.onEnded = f }

// ended says that row, and what was shared on from it, gives less now.
func (s *Service) ended(row store.Share) {
	if s.onEnded != nil {
		s.onEnded(row.OwnerID)
	}
}

// applyOptions sets the link options of r onto a row's fields (create or
// update), keeping what r leaves nil.
func (s *Service) applyOptions(pw **string, exp **time.Time, limit **int32, hide *bool, label, note *string, r Request) error {
	if r.Password != nil {
		switch p := *r.Password; {
		case p == "":
			*pw = nil
		case utf8.RuneCountInString(p) > 200:
			return ErrPassword
		default:
			h, err := s.hasher.Hash(p)
			if err != nil {
				return err
			}
			*pw = &h
		}
	}
	if r.Expires != nil {
		if r.Expires.IsZero() {
			*exp = nil
		} else {
			if !r.Expires.After(time.Now()) {
				return ErrExpiry
			}
			t := r.Expires.UTC()
			*exp = &t
		}
	}
	if r.DownloadLimit != nil {
		if *r.DownloadLimit <= 0 {
			*limit = nil
		} else {
			v := *r.DownloadLimit
			*limit = &v
		}
	}
	if r.HideDownload != nil {
		*hide = *r.HideDownload
	}
	if r.Label != nil {
		v := strings.TrimSpace(*r.Label)
		if utf8.RuneCountInString(v) > 100 {
			return fault.Invalid("share_label", "Use at most 100 characters")
		}
		*label = v
	}
	if r.Note != nil {
		v := strings.TrimSpace(*r.Note)
		if utf8.RuneCountInString(v) > 2000 {
			return fault.Invalid("share_note", "Use at most 2000 characters")
		}
		*note = v
	}
	return nil
}

// SetNotifyLink lets an app open what was shared from the bell (Notes:
// a shared notebook opens in Notes, not in Files' Shared view). Set once
// at start, before any share is made.
func (s *Service) SetNotifyLink(f func(item files.Node, shareID int64) string) { s.linkFor = f }

// notify tells the recipients under the bell. The link is the app's own
// for the item when one claims it (SetNotifyLink), else Files' Shared.
func (s *Service) notify(ctx context.Context, actor files.User, item files.Node, shareID int64, who []int64) {
	if s.notes == nil {
		return
	}
	link := "/files/shared"
	if s.linkFor != nil {
		if l := s.linkFor(item, shareID); l != "" {
			link = l
		}
	}
	name := actor.Username
	if u, err := store.New(s.pool).GetUser(ctx, actor.ID); err == nil && u.DisplayName != "" {
		name = u.DisplayName
	}
	for _, uid := range who {
		if uid == actor.ID {
			continue
		}
		announce, err := s.notes.Notify(ctx, nil, uid, notifications.KindShare, name+" shared "+item.Name+" with you", link)
		if err != nil {
			s.log.ErrorContext(ctx, "share notification failed", "err", err)
			continue
		}
		announce()
	}
}

// mailable is an address typed for a mail, as it is kept, or why nothing
// can be mailed to it.
func (s *Service) mailable(typed string) (string, error) {
	addr, err := mail.ParseAddress(strings.TrimSpace(typed))
	if err != nil || len(addr.Address) > 254 {
		return "", fault.Invalid("email_invalid", "Not an email address")
	}
	if hmail.Placeholder(addr.Address) {
		return "", users.ErrPlaceholder
	}
	if s.mailer == nil || !s.mailer.Enabled() {
		return "", ErrMailOff
	}
	return strings.ToLower(addr.Address), nil
}

// MailLink mails a link's own address to someone: no second link is made,
// so what is set on the link holds for them and deleting it ends it. Only
// who made the link may, as only they see its address (view), and only
// while it opens.
func (s *Service) MailLink(ctx context.Context, actor files.User, id int64, to string) error {
	if actor.Guest {
		return ErrGuest
	}
	row, item, err := s.manageable(ctx, actor, id)
	if err != nil {
		return err
	}
	if row.ShareType != TypeLink {
		return ErrNotFound
	}
	if row.OwnerID != actor.ID {
		return ErrNoManage
	}
	addr, err := s.mailable(to)
	if err != nil {
		return err
	}
	if _, err := s.OpenByID(ctx, id, ""); err != nil {
		return err
	}
	if err := s.sendMail(ctx, actor, item, row, addr); err != nil {
		s.log.ErrorContext(ctx, "link mail not sent", "share", id, "err", err)
		return errMailFailed
	}
	s.files.Record(ctx, actor, item.Path, "shared", map[string]any{"type": TypeEmail, "with": addr})
	return nil
}

// sendMail mails a link's or a mail share's address to to. The mail says
// whether a password is needed, never which.
func (s *Service) sendMail(ctx context.Context, actor files.User, item files.Node, row store.Share, to string) error {
	u, err := store.New(s.pool).GetUser(ctx, actor.ID)
	if err != nil {
		return err
	}
	sharer := u.DisplayName
	if sharer == "" {
		sharer = u.Username
	}
	invite := hmail.Share{Sharer: sharer, Item: item.Name, Folder: item.IsDir, Link: s.LinkURL(*row.Token),
		Expires: row.ExpiresAt, Password: row.PasswordHash != nil, Note: row.Note, Site: s.origin}
	if u.Email != nil {
		invite.SharerEmail = *u.Email
	}
	msg, err := hmail.ShareMessage(to, invite)
	if err != nil {
		return err
	}
	return s.mailer.Send(ctx, msg)
}

// mailGuest tells a guest what was shared with them and how to sign in
// (a code mailed to the same address; no password).
func (s *Service) mailGuest(ctx context.Context, actor files.User, item files.Node, row store.Share, g store.User) error {
	if g.Email == nil || hmail.Placeholder(*g.Email) || s.mailer == nil || !s.mailer.Enabled() {
		return nil
	}
	u, err := store.New(s.pool).GetUser(ctx, actor.ID)
	if err != nil {
		return err
	}
	invite := hmail.Share{Sharer: displayOr(u.DisplayName, u.Username), Item: item.Name, Folder: item.IsDir,
		Link: s.origin + "/files/shared?guest=" + url.QueryEscape(*g.Email), Expires: row.ExpiresAt, Note: row.Note, Guest: true, Site: s.origin}
	if u.Email != nil {
		invite.SharerEmail = *u.Email
	}
	msg, err := hmail.ShareMessage(*g.Email, invite)
	if err != nil {
		return err
	}
	return s.mailer.Send(ctx, msg)
}

// manageable loads a share the actor may change: they made it, or it is in
// their own files.
func (s *Service) manageable(ctx context.Context, actor files.User, id int64) (store.Share, files.Node, error) {
	row, err := store.New(s.pool).GetShare(ctx, id)
	if db.NotFound(err) {
		return store.Share{}, files.Node{}, ErrNotFound
	}
	if err != nil {
		return store.Share{}, files.Node{}, err
	}
	nodes, err := s.files.ByIDs(ctx, actor, []int64{row.FileID})
	if err != nil {
		return store.Share{}, files.Node{}, err
	}
	if len(nodes) == 0 {
		return store.Share{}, files.Node{}, ErrNotFound
	}
	n := nodes[0]
	if row.OwnerID != actor.ID && n.Foreign {
		return store.Share{}, files.Node{}, ErrNoManage
	}
	return row, n, nil
}

// Update changes a share's permissions and options.
func (s *Service) Update(ctx context.Context, actor files.User, id int64, r Request) (Share, error) {
	row, item, err := s.manageable(ctx, actor, id)
	if err != nil {
		return Share{}, err
	}
	if r.ExpectedFileID != nil && *r.ExpectedFileID != row.FileID {
		return Share{}, ErrFileChanged
	}
	perm := files.Perm(row.Permissions)
	if r.Permissions != nil {
		if perm, err = capPerm(row.ShareType, *r.Permissions, item); err != nil {
			return Share{}, err
		}
		if err := s.viewOnly(ctx, row.ShareType, row.FileID, perm); err != nil {
			return Share{}, err
		}
		// The item's owner may change what somebody shared on, but it gives
		// no more than that person has (files.Standing): said, not taken.
		if more := perm &^ files.Perm(row.Permissions); more != 0 && row.OwnerID != actor.ID {
			held, err := s.files.RightsOf(ctx, files.User{ID: row.OwnerID}, row.FileID)
			if err != nil && !errors.Is(err, files.ErrNotFound) {
				return Share{}, err
			}
			if more&^held != 0 {
				return Share{}, errMakerLess
			}
		}
	}
	p := store.UpdateShareParams{ID: row.ID, Permissions: int32(perm), PasswordHash: row.PasswordHash, ExpiresAt: row.ExpiresAt,
		DownloadLimit: row.DownloadLimit, HideDownload: row.HideDownload, Label: row.Label, Note: row.Note}
	if err := s.applyOptions(&p.PasswordHash, &p.ExpiresAt, &p.DownloadLimit, &p.HideDownload, &p.Label, &p.Note, r); err != nil {
		return Share{}, err
	}
	if err := s.policedChange(ctx, row, p.PasswordHash, &p.ExpiresAt); err != nil {
		return Share{}, err
	}
	sameEnd := p.ExpiresAt == row.ExpiresAt || p.ExpiresAt != nil && row.ExpiresAt != nil && p.ExpiresAt.Equal(*row.ExpiresAt)
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		// What this request does not name stays as it is now: another
		// change may have been written since the row was read.
		now, err := q.LockShare(ctx, row.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if r.Permissions == nil {
			p.Permissions = now.Permissions
		}
		if r.Password == nil {
			p.PasswordHash = now.PasswordHash
		}
		if r.Expires == nil && sameEnd {
			p.ExpiresAt = now.ExpiresAt
		}
		if r.DownloadLimit == nil {
			p.DownloadLimit = now.DownloadLimit
		}
		if r.HideDownload == nil {
			p.HideDownload = now.HideDownload
		}
		if r.Label == nil {
			p.Label = now.Label
		}
		if r.Note == nil {
			p.Note = now.Note
		}
		row, perm = now, files.Perm(p.Permissions)
		_, err = q.UpdateShare(ctx, p)
		return err
	})
	if err != nil {
		return Share{}, err
	}
	s.scheduleExpiry(ctx, row.ID, p.ExpiresAt)
	who, err := store.New(s.pool).ShareRecipients(ctx, row.ID)
	if err == nil {
		s.files.ShareChanged(ctx, "shared", row.FileID, who)
	}
	if files.Perm(row.Permissions)&^perm != 0 {
		// Fewer rights: what its recipients shared on is held to them
		// (derived.go).
		s.settle(ctx, row, who)
		s.ended(row)
	} else if p.PasswordHash != nil && (row.PasswordHash == nil || *p.PasswordHash != *row.PasswordHash) {
		// A password set or changed: whoever has not given it is out.
		s.ended(row)
	}
	return s.get(ctx, actor, row.ID)
}

// Delete removes a share; recipients stop seeing it at once.
func (s *Service) Delete(ctx context.Context, actor files.User, id int64) error {
	row, item, err := s.manageable(ctx, actor, id)
	if err != nil {
		return err
	}
	q := store.New(s.pool)
	who, _ := q.ShareRecipients(ctx, row.ID)
	if err := q.DeleteShare(ctx, row.ID); err != nil {
		return err
	}
	s.files.ShareChanged(ctx, "unshared", row.FileID, who)
	// What its recipients shared on goes with it (derived.go).
	s.settle(ctx, row, who)
	s.ended(row)
	if row.ShareType == TypeRemote {
		s.notifyRemoteUnshare(ctx, row)
	}
	s.files.Record(ctx, actor, item.Path, "unshared", map[string]any{"type": row.ShareType})
	return nil
}

// get reads one share for the viewer.
func (s *Service) get(ctx context.Context, actor files.User, id int64) (Share, error) {
	row, err := store.New(s.pool).GetShare(ctx, id)
	if err != nil {
		return Share{}, err
	}
	list, err := s.ForFile(ctx, actor, row.FileID)
	if err != nil {
		return Share{}, err
	}
	for _, sh := range list {
		if sh.ID == id {
			return sh, nil
		}
	}
	return Share{}, ErrNotFound
}

// ForPath lists the shares of an item one may see: all of them when it is
// in one's own files, else the ones one made.
func (s *Service) ForPath(ctx context.Context, actor files.User, p string) ([]Share, error) {
	n, err := s.files.Stat(ctx, actor, p)
	if err != nil {
		return nil, err
	}
	return s.ForFile(ctx, actor, n.ID)
}

// ForFile is ForPath by file id.
func (s *Service) ForFile(ctx context.Context, actor files.User, fileID int64) ([]Share, error) {
	nodes, err := s.files.ByIDs(ctx, actor, []int64{fileID})
	if err != nil {
		return nil, err
	}
	if len(nodes) == 0 {
		return nil, files.ErrNotFound
	}
	rows, err := store.New(s.pool).SharesOfFile(ctx, fileID)
	if err != nil {
		return nil, err
	}
	out := make([]Share, 0, len(rows))
	for _, r := range rows {
		if r.OwnerID != actor.ID && nodes[0].Foreign {
			continue
		}
		sh := s.view(actor, store.SharesByOwnerRow(r))
		sh.Path = nodes[0].Path
		out = append(out, sh)
	}
	return out, nil
}

// SharedByMe lists the shares one made.
func (s *Service) SharedByMe(ctx context.Context, actor files.User) ([]Share, error) {
	rows, err := store.New(s.pool).SharesByOwner(ctx, actor.ID)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(rows))
	for i, r := range rows {
		ids[i] = r.FileID
	}
	nodes, err := s.files.ByIDs(ctx, actor, ids)
	if err != nil {
		return nil, err
	}
	paths := map[int64]string{}
	for _, n := range nodes {
		paths[n.ID] = n.Path
	}
	out := make([]Share, 0, len(rows))
	for _, r := range rows {
		sh := s.view(actor, r)
		sh.Path = paths[r.FileID]
		out = append(out, sh)
	}
	return out, nil
}

// view is a row as the API shows it.
func (s *Service) view(actor files.User, r store.SharesByOwnerRow) Share {
	sh := Share{ID: r.ID, Type: r.ShareType, FileID: r.FileID, Name: r.ItemName, IsDir: r.IsDir, Permissions: files.Perm(r.Permissions),
		HasPassword: r.PasswordHash != nil, ExpiresAt: r.ExpiresAt, DownloadLimit: r.DownloadLimit, DownloadCount: r.DownloadCount,
		HideDownload: r.HideDownload, Label: r.Label, Note: r.Note, Owner: r.OwnerUsername, OwnerName: r.OwnerDisplay,
		CreatedAt: r.CreatedAt, Mine: r.OwnerID == actor.ID}
	if sh.OwnerName == "" {
		sh.OwnerName = sh.Owner
	}
	switch r.ShareType {
	case TypeUser:
		sh.With, sh.WithName, sh.WithGuest = r.WithUsername, r.WithUserDisplay, r.WithUserKind == "guest"
		if r.WithUserID != nil {
			sh.WithID = *r.WithUserID
		}
	case TypeGroup:
		sh.With, sh.WithName = r.WithGroupName, r.WithGroupName
		if r.WithGroupID != nil {
			sh.WithID = *r.WithGroupID
		}
	case TypeTeam:
		sh.With, sh.WithName = r.WithTeamName, r.WithTeamName
		if r.WithTeamID != nil {
			sh.WithID = *r.WithTeamID
		}
	case TypeEmail:
		sh.With, sh.WithName = r.WithText, r.WithText
	case TypeRemote:
		sh.With, sh.WithName = r.WithText, r.WithUserDisplay
	}
	if sh.WithName == "" {
		sh.WithName = sh.With
	}
	if r.Token != nil && (r.ShareType == TypeLink || r.ShareType == TypeEmail) && sh.Mine {
		sh.Token = *r.Token
		sh.URL = s.LinkURL(*r.Token)
	}
	return sh
}

// ExpiryScheduler books the clean-up of a share at its expiry (the job
// runner, set by internal/app); nil leaves it to a periodic sweep.
type ExpiryScheduler func(ctx context.Context, shareID int64, at time.Time) error

// SetExpiryScheduler wires the job runner in.
func (s *Service) SetExpiryScheduler(f ExpiryScheduler) { s.expiry = f }

// scheduleExpiry books (or moves) a share's clean-up for its expiry time.
func (s *Service) scheduleExpiry(ctx context.Context, id int64, at *time.Time) {
	if s.expiry == nil || at == nil {
		return
	}
	if err := s.expiry(ctx, id, *at); err != nil {
		s.log.WarnContext(ctx, "share expiry not scheduled; the hourly sweep will catch it", "share", id, "err", err)
	}
}

// ExpireDue removes the shares whose expiry has passed, a batch at a time,
// and says how many. Expiry is already enforced whenever a share is read;
// this tidies up afterwards (recipients' trees refreshed, other servers
// told), for the scheduled jobs to run.
func (s *Service) ExpireDue(ctx context.Context) (int, error) {
	q := store.New(s.pool)
	rows, err := q.ExpiredShares(ctx)
	if err != nil {
		return 0, err
	}
	for _, row := range rows {
		who, _ := q.ShareRecipients(ctx, row.ID)
		if err := q.DeleteShare(ctx, row.ID); err != nil {
			return 0, err
		}
		s.files.ShareChanged(ctx, "unshared", row.FileID, who)
		s.settle(ctx, row, who)
		s.ended(row)
		if row.ShareType == TypeRemote {
			s.notifyRemoteUnshare(ctx, row)
		}
	}
	return len(rows), nil
}
