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
	"crypto/rand"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/orgpolicy"
)

// The kinds of thing a link shows.
const (
	KindForm      = "form"
	KindTableView = "table_view"
	KindPage      = "page"
)

// Link is a public link as its owners see it (never its password).
type Link struct {
	ID          int64      `json:"id"`
	Token       string     `json:"token"`
	Kind        string     `json:"kind"`
	TargetID    int64      `json:"targetId"`
	HasPassword bool       `json:"hasPassword"`
	ExpiresAt   *time.Time `json:"expiresAt,omitempty"`
	CreatedAt   time.Time  `json:"createdAt"`
}

func linkOut(r store.PublicLink) Link {
	return Link{ID: r.ID, Token: r.Token, Kind: r.Kind, TargetID: r.TargetID, HasPassword: r.PasswordHash != nil,
		ExpiresAt: r.ExpiresAt, CreatedAt: r.CreatedAt}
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
}

// SetPolicy wires in the organisation's sharing policy: a link is
// judged by its maker's policy when made and at every opening, as
// files' links are (internal/shares policy.go). Start-up only.
func (s *Service) SetPolicy(c *orgpolicy.Cache) { s.policy = c }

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

// newToken is 22 characters from crypto/rand (56 letters: 127 bits).
func newToken() string {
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
	if expires != nil && !expires.After(time.Now()) {
		return Link{}, fault.Invalid("link_expires", "The end must be in the future")
	}
	sh, err := s.sharingOf(ctx, &by)
	if err != nil {
		return Link{}, err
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
	r, err := q.CreatePublicLink(ctx, store.CreatePublicLinkParams{Token: newToken(), Kind: kind, TargetID: target, PasswordHash: hash,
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
	if len(token) < 16 || len(token) > 64 {
		return Link{}, fault.NotFound
	}
	r, err := store.New(s.pool).PublicLinkByToken(ctx, token)
	if db.NotFound(err) || err == nil && (r.Kind != kind || r.ExpiresAt != nil && !r.ExpiresAt.After(time.Now())) {
		return Link{}, fault.NotFound
	}
	if err != nil {
		return Link{}, err
	}
	if sh, err := s.sharingOf(ctx, r.CreatedBy); err != nil || !sh.LinkWorks(r.PasswordHash != nil, r.CreatedAt, r.ExpiresAt) {
		if err != nil {
			return Link{}, err
		}
		return Link{}, fault.NotFound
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
