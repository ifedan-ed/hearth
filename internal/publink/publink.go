// Package publink keeps Hearth's public links (docs/plans/phase-8a.md,
// "Rights: one model"): one table for every kind of thing shown to anyone
// holding a link (a form to fill in, a table's view, a page), each served
// as the server's own page under /p/, never the web app loaded for a
// stranger. Files' shares keep their own links (internal/shares): they
// carry WebDAV, mounts and federation (docs/plans/sharing-and-sites.md).
//
// The token is the whole secret: 22 random characters (131 bits), so a
// link cannot be guessed. A link may also have a password and an end. The
// module that owns the thing decides who may make a link and deletes its
// links with the thing (DeleteAllOf); this package checks a visitor's
// token, password and the link's end, and counts submissions per link
// (limit.go).
package publink

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/netip"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/auth/tries"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/orgpolicy"
)

// The kinds of thing a link shows.
const (
	KindForm      = "form"
	KindTableView = "table_view"
	// KindPage is a space's page and the wiki pages under it; KindSpace
	// a whole space and KindWiki a space's wiki (both target the space).
	// These three are publishing to the web (internal/spaces publish.go),
	// which the sharing policy can stop on its own (NoPublish).
	KindPage  = "page"
	KindSpace = "space"
	KindWiki  = "wiki"
)

// publishes says whether a kind is a space published to the web.
func publishes(kind string) bool { return kind == KindPage || kind == KindSpace || kind == KindWiki }

// Link is a public link as its owners see it (never its password).
type Link struct {
	ID          int64      `json:"id"`
	Token       string     `json:"token"`
	Kind        string     `json:"kind"`
	TargetID    int64      `json:"targetId"`
	HasPassword bool       `json:"hasPassword"`
	ExpiresAt   *time.Time `json:"expiresAt,omitempty"`
	CreatedAt   time.Time  `json:"createdAt"`
	// CreatedBy is the maker (nil: their account was deleted), whose
	// rights the module checks again at every opening.
	CreatedBy *int64 `json:"-"`
	// Shows is what a space's link shows beyond its pages (files,
	// lists; internal/spaces publish.go), empty for every other kind.
	Shows []string `json:"-"`
}

func linkOut(r store.PublicLink) Link {
	return Link{ID: r.ID, Token: r.Token, Kind: r.Kind, TargetID: r.TargetID, HasPassword: r.PasswordHash != nil,
		ExpiresAt: r.ExpiresAt, CreatedAt: r.CreatedAt, CreatedBy: r.CreatedBy, Shows: r.Shows}
}

// Hasher hashes and checks link passwords: the accounts' own hasher
// (internal/auth/password), so a link's password is kept as an account's.
type Hasher interface {
	Hash(pw string) (string, error)
	Verify(pw, stored string) (ok, rehash bool, err error)
}

// Allower counts a submission to a link (limit.go; nil: no limit, tests).
type Allower interface {
	Allow(ctx context.Context, key string) (bool, error)
}

// Service keeps the links.
type Service struct {
	pool  *pgxpool.Pool
	hash  Hasher
	limit Allower
	// policy is the people's policies (the organisation's sharing
	// policy, O5); nil: none.
	policy *orgpolicy.Cache
	// tries counts wrong passwords per link and network (sign-in's
	// ladder, as files' links); key signs the cookie that remembers a
	// right one (SetUnlock; nil: Unlock refuses).
	tries *tries.Counter
	key   []byte
}

// SetUnlock wires in the counter of wrong passwords and the master key
// the password cookie is signed with, for pages that take more than one
// request (a published space). Start-up only.
func (s *Service) SetUnlock(t *tries.Counter, master []byte) {
	m := hmac.New(sha256.New, master)
	m.Write([]byte("public-link-cookie"))
	s.tries, s.key = t, m.Sum(nil)
}

// SetPolicy wires in the organisation's sharing policy: a link is
// judged by its maker's policy when made and at every opening, as
// files' links are (internal/shares policy.go). Start-up only.
func (s *Service) SetPolicy(c *orgpolicy.Cache) { s.policy = c }

// SharingOf is a link maker's sharing policy now (from the cache): the
// module serving a link reads its other switches (watermarks) here.
func (s *Service) SharingOf(ctx context.Context, by int64) (orgpolicy.Sharing, error) {
	return s.sharingOf(ctx, &by)
}

// sharingOf is a person's sharing policy now (none without a policy or
// a maker).
func (s *Service) sharingOf(ctx context.Context, by *int64) (orgpolicy.Sharing, error) {
	if s.policy == nil || by == nil {
		return orgpolicy.Sharing{}, nil
	}
	e, err := s.policy.For(ctx, *by)
	return e.Sharing, err
}

// New makes the Service.
func New(pool *pgxpool.Pool, hash Hasher, limit Allower) *Service {
	return &Service{pool: pool, hash: hash, limit: limit}
}

// tokenChars are the token's alphabet: letters and digits only, so a link
// survives being read aloud, pasted into a chat or put in a QR code.
const tokenChars = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"

// NewToken is 22 characters from crypto/rand (56 letters: 127 bits): a
// link's token, and a thing's own address where its link comes and goes
// with the same token (a form, internal/forms; CreateWithToken).
func NewToken() string {
	b := make([]byte, 22)
	_, _ = rand.Read(b) // never fails (crypto/rand's documentation)
	for i := range b {
		// 256 % 56 != 0 leaves a small bias toward the first 32
		// characters; at 22 characters that costs under 2 bits.
		b[i] = tokenChars[int(b[i])%len(tokenChars)]
	}
	return string(b)
}

// Create makes a link to the thing, made by someone; password "" for none.
func (s *Service) Create(ctx context.Context, q *store.Queries, kind string, target, by int64, password string, expires *time.Time) (Link, error) {
	return s.CreateWithToken(ctx, q, kind, target, by, NewToken(), password, expires)
}

// CreateWithToken is Create with the token given: a thing whose address
// stays when its link is taken away and made again (a form's, while
// anyone may answer it) passes its own, made by NewToken.
func (s *Service) CreateWithToken(ctx context.Context, q *store.Queries, kind string, target, by int64, token, password string, expires *time.Time) (Link, error) {
	if expires != nil && !expires.After(time.Now()) {
		return Link{}, fault.Invalid("link_expires", "The end must be in the future")
	}
	sh, err := s.sharingOf(ctx, &by)
	if err != nil {
		return Link{}, err
	}
	if publishes(kind) && !sh.Publishes() {
		if sh.NoLinks {
			return Link{}, orgpolicy.ErrNoLinks
		}
		return Link{}, orgpolicy.ErrNoPublish
	}
	if expires, err = sh.NewLink(password != "", expires, time.Now()); err != nil {
		return Link{}, err
	}
	var hash *string
	if password != "" {
		h, err := s.hash.Hash(password)
		if err != nil {
			return Link{}, err
		}
		hash = &h
	}
	r, err := q.CreatePublicLink(ctx, store.CreatePublicLinkParams{Token: token, Kind: kind, TargetID: target, PasswordHash: hash,
		ExpiresAt: expires, CreatedBy: &by})
	return linkOut(r), err
}

// Of are a thing's links.
func (s *Service) Of(ctx context.Context, q *store.Queries, kind string, target int64) ([]Link, error) {
	rows, err := q.PublicLinksOf(ctx, store.PublicLinksOfParams{Kind: kind, TargetID: target})
	if err != nil {
		return nil, err
	}
	out := make([]Link, len(rows))
	for i, r := range rows {
		out[i] = linkOut(r)
	}
	return out, nil
}

// Delete removes one of a thing's links.
func (s *Service) Delete(ctx context.Context, q *store.Queries, kind string, target, id int64) error {
	n, err := q.DeletePublicLink(ctx, store.DeletePublicLinkParams{ID: id, Kind: kind, TargetID: target})
	if err == nil && n == 0 {
		return fault.NotFound
	}
	return err
}

// DeleteAllOf removes a thing's links, with the thing.
func (s *Service) DeleteAllOf(ctx context.Context, q *store.Queries, kind string, target int64) error {
	return q.DeletePublicLinksOf(ctx, store.DeletePublicLinksOfParams{Kind: kind, TargetID: target})
}

// ErrPassword answers a link that needs its password, or was given a
// wrong one: the page asks for it.
var ErrPassword = fault.Forbidden

// Open is the link a visitor's token names, if it is of this kind, has
// not ended, and the password (if it has one) is right. An unknown,
// ended or other kind of link is not found, alike.
func (s *Service) Open(ctx context.Context, token, kind, password string) (Link, error) {
	r, err := s.live(ctx, token, kind)
	if err != nil {
		return Link{}, err
	}
	if r.PasswordHash != nil {
		if password == "" {
			return Link{}, ErrPassword
		}
		ok, _, err := s.hash.Verify(password, *r.PasswordHash)
		if err != nil {
			return Link{}, err
		}
		if !ok {
			return Link{}, ErrPassword
		}
	}
	return linkOut(r), nil
}

// live is a link by its token if it is of one of the kinds, has not
// ended and its maker's policy lets it work now; anything else is not
// found.
func (s *Service) live(ctx context.Context, token string, kinds ...string) (store.PublicLink, error) {
	if len(token) < 16 || len(token) > 64 {
		return store.PublicLink{}, fault.NotFound
	}
	r, err := store.New(s.pool).PublicLinkByToken(ctx, token)
	if db.NotFound(err) || err == nil && (!slices.Contains(kinds, r.Kind) || r.ExpiresAt != nil && !r.ExpiresAt.After(time.Now())) {
		return store.PublicLink{}, fault.NotFound
	}
	if err != nil {
		return store.PublicLink{}, err
	}
	sh, err := s.sharingOf(ctx, r.CreatedBy)
	if err != nil {
		return store.PublicLink{}, err
	}
	if !sh.LinkWorks(r.PasswordHash != nil, r.CreatedAt, r.ExpiresAt) || publishes(r.Kind) && !sh.Publishes() {
		return store.PublicLink{}, fault.NotFound
	}
	return r, nil
}

// CookieName is the cookie that remembers a link's password was given
// (OpenCookie), set on the link's own pages only.
func CookieName(token string) string { return "hearth_pl_" + token }

// cookie proves the link's password as it is now: a new password, or a
// new link, makes old cookies worthless.
func (s *Service) cookie(r store.PublicLink) string {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte(r.Token))
	m.Write([]byte{0})
	if r.PasswordHash != nil {
		m.Write([]byte(*r.PasswordHash))
	}
	return hex.EncodeToString(m.Sum(nil))
}

// OpenCookie is Open for a page of many requests, for a link of any of
// the kinds: the password is proven by the cookie Unlock gave (cookie, ""
// for none). A link with a password and no right cookie answers
// ErrPassword.
func (s *Service) OpenCookie(ctx context.Context, token, cookie string, kinds ...string) (Link, error) {
	r, err := s.live(ctx, token, kinds...)
	if err != nil {
		return Link{}, err
	}
	if r.PasswordHash != nil && (s.key == nil || !hmac.Equal([]byte(cookie), []byte(s.cookie(r)))) {
		return Link{}, ErrPassword
	}
	return linkOut(r), nil
}

// ErrWrongPassword answers a wrong password given to Unlock.
var ErrWrongPassword = fault.New(403, "wrong_password", "Wrong password")

// Unlock checks a link's password and returns the cookie value that
// remembers it. Wrong passwords are counted per link and visitor's
// network, by sign-in's ladder (internal/auth/tries, BeginLink), so a
// password cannot be guessed at speed and a stranger's wrong tries never
// lock out the people the link was sent to.
func (s *Service) Unlock(ctx context.Context, ip netip.Addr, token, password string, kinds ...string) (string, error) {
	r, err := s.live(ctx, token, kinds...)
	if err != nil {
		return "", err
	}
	if s.key == nil || s.tries == nil {
		return "", fault.NotFound
	}
	if r.PasswordHash == nil {
		return s.cookie(r), nil
	}
	try, err := s.tries.BeginLink(ctx, "pl:"+r.Token, ip)
	if err != nil {
		return "", err
	}
	ok, _, err := s.hash.Verify(password, *r.PasswordHash)
	if err != nil {
		try.Void(ctx)
		return "", err
	}
	if !ok {
		return "", try.Wrong(ctx, ErrWrongPassword)
	}
	try.Right(ctx)
	return s.cookie(r), nil
}

// Allow counts one submission through a link and says whether the link
// still takes it. A limiter that cannot answer lets it through: a public
// form stays usable when Valkey hiccups.
func (s *Service) Allow(ctx context.Context, l Link) bool {
	if s.limit == nil {
		return true
	}
	ok, err := s.limit.Allow(ctx, l.Token)
	return ok || err != nil
}
