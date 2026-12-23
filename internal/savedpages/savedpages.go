// Package savedpages shows a person's own page archive (ArchiveBox) inside
// Hearth: its web pages listed and searched, read as clean text, seen as
// they were saved, their video played, and a new address sent to be saved.
//
// It is connected as Immich is (internal/immichlive): in Settings, with the
// person's own API key. The administrators only offer an address, which
// alone may be on a private network. Nothing of the archive is kept,
// copied or indexed on Hearth's side and no job runs: every list and page
// is the archive's answer to a request someone is waiting for, within a
// short limit, so an archive that is down shows in Saved pages alone.
// Nobody without a connection sees anything of it.
//
//   - source.go: what Hearth needs of an archive (Source), so another
//     one can be read the same way.
//   - archivebox: ArchiveBox, held to a list of the requests Hearth may
//     make: reads, opening a session for the files, and adding an address.
//   - connect.go: the connections (each key sealed with the master key and
//     bound to its person), the address offered, the connection test.
//   - list.go: the list, the searches, the tags, a new address.
//   - read.go, clean.go: a page's text, its saved copies, its media.
package savedpages

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/secretbox"
)

// What people are told.
var (
	ErrNotConnected = fault.New(404, "saved_pages_not_connected", "No page archive is connected")
	// ErrMoved: the administrators changed where the offered archive is
	// reached. The key was given for the old place and stays there.
	ErrMoved = fault.New(409, "saved_pages_moved", "The archive's address has changed: connect it again in Settings")
	// ErrPlain: a plain HTTP address a person typed (secure).
	ErrPlain = fault.Invalid("saved_pages_https", "Give an address that starts with https://")
	ErrGone  = fault.New(404, "not_found", "This page is no longer in the archive")
	ErrDown  = fault.New(502, "saved_pages_down", "The page archive does not answer")
	ErrKey   = fault.New(502, "saved_pages_key", "The page archive refused your key: it is wrong or has expired")
	ErrEnded = fault.New(502, "saved_pages_key_expired", "Your key for the page archive has expired")
	// ErrAnswer: an answer that is not the archive's own.
	ErrAnswer = fault.New(502, "saved_pages_answer", "The page archive's answer could not be read")
)

// Service is everyone's connections.
type Service struct {
	pool *pgxpool.Pool
	box  *secretbox.Box
	log  *slog.Logger
	open Opener

	mu    sync.Mutex
	conns map[int64]*conn
}

// conn is one person's archive in use: its session for the files, and what
// was read a moment ago.
type conn struct {
	Source
	user int64
	url  string
	// saved names the row it was made from (its updated_at).
	saved time.Time

	mu sync.Mutex
	// ends is the key's end as last kept in the row.
	ends *time.Time
	// down: the archive did not answer a moment ago, so until then nobody
	// waits for it again.
	down time.Time
	// pages are pages read a moment ago: a video asks for many ranges of
	// one file, and each would otherwise ask for the page again.
	pages map[uuid.UUID]keptPage
}

type keptPage struct {
	p  Page
	c  Copies
	at time.Time
}

const (
	pageFor  = time.Minute
	maxPages = 100
	maxConns = 1000
	// downFor is how long after no answer the archive is not asked again.
	downFor = 10 * time.Second
)

// Deps is what the service is built on.
type Deps struct {
	Pool *pgxpool.Pool
	Box  *secretbox.Box
	Log  *slog.Logger
	// Open connects to an archive (archivebox.Open).
	Open Opener
}

// New makes the service.
func New(d Deps) *Service {
	return &Service{pool: d.Pool, box: d.Box, log: d.Log, open: d.Open, conns: map[int64]*conn{}}
}

// Connected says whether the first screen offers Saved pages: one indexed
// lookup, never the key or the archive.
func (s *Service) Connected(ctx context.Context, user int64) bool {
	ok, err := store.New(s.pool).HasSavedPages(ctx, user)
	if err != nil {
		s.log.WarnContext(ctx, "saved pages: connection not read", "user", user, "err", err)
	}
	return err == nil && ok
}

// of is a person's connection. The row is read each time, so a key
// replaced or a disconnect counts at once, on every instance.
func (s *Service) of(ctx context.Context, user int64) (*conn, error) {
	q := store.New(s.pool)
	row, err := q.SavedPagesConnection(ctx, user)
	if db.NotFound(err) {
		s.forget(user)
		return nil, ErrNotConnected
	}
	if err != nil {
		return nil, err
	}
	// The offered archive's own server address may be private; it must
	// still be the one the person's key was given for.
	offer, err := s.Offer(ctx)
	if err != nil {
		return nil, err
	}
	offered := offer.URL == row.Url
	if row.ServerUrl != "" && (!offered || offer.ServerURL != row.ServerUrl) || offered && row.ServerUrl == "" && offer.ServerURL != "" {
		s.forget(user)
		return nil, ErrMoved
	}
	// Connected at the offered address over plain HTTP, which is offered no
	// more: it is a typed one now.
	if !offered && !secure(row.Url) {
		s.forget(user)
		return nil, ErrMoved
	}
	s.mu.Lock()
	c := s.conns[user]
	s.mu.Unlock()
	if c != nil && c.saved.Equal(row.UpdatedAt) {
		return c, nil
	}
	key, err := s.box.Open(row.Key, keyContext(user))
	if err != nil {
		return nil, err
	}
	src, err := s.open(row.Url, row.ServerUrl, string(key), offered)
	if err != nil {
		return nil, err
	}
	c = &conn{Source: src, user: user, url: row.Url, saved: row.UpdatedAt, ends: row.KeyExpires, pages: map[uuid.UUID]keptPage{}}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.conns) >= maxConns {
		clear(s.conns)
	}
	s.conns[user] = c
	return c, nil
}

func (s *Service) forget(user int64) {
	s.mu.Lock()
	delete(s.conns, user)
	s.mu.Unlock()
}

// ask runs f against a person's archive: within limit, and not at all
// while it is known to be down.
func (s *Service) ask(ctx context.Context, user int64, limit time.Duration, f func(context.Context, *conn) error) error {
	c, err := s.of(ctx, user)
	if err != nil {
		return err
	}
	c.mu.Lock()
	down := time.Now().Before(c.down)
	c.mu.Unlock()
	if down {
		return ErrDown
	}
	actx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	return s.heard(ctx, c, f(actx, c))
}

// heard keeps what an answer told of the key, notes an archive that did
// not answer, and gives err in the words people are told.
func (s *Service) heard(ctx context.Context, c *conn, err error) error {
	// The person left or cancelled: that says nothing about the archive.
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.keepEnd(ctx, c)
	if err == nil {
		return nil
	}
	err = Public(err)
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case errors.Is(err, ErrDown):
		c.down = time.Now().Add(downFor)
	case errors.Is(err, ErrKey) && c.ends != nil && !c.ends.After(time.Now()):
		return ErrEnded
	}
	return err
}

// keepEnd keeps the key's end when the archive says another than before,
// so its last days are told even once it answers no more.
func (s *Service) keepEnd(ctx context.Context, c *conn) {
	k := c.KeyExpires()
	c.mu.Lock()
	same := !k.Known || (k.At == nil && c.ends == nil) || (k.At != nil && c.ends != nil && k.At.Equal(*c.ends))
	if !same {
		c.ends = k.At
	}
	c.mu.Unlock()
	if same {
		return
	}
	if err := store.New(s.pool).SavedPagesKeyExpires(ctx, store.SavedPagesKeyExpiresParams{UserID: c.user, UpdatedAt: c.saved, KeyExpires: k.At}); err != nil {
		s.log.WarnContext(ctx, "saved pages: the key's end not kept", "user", c.user, "err", err)
	}
}

// Public turns an archive's error into the API's words. Its own text
// never goes further: it can name addresses and pages.
func Public(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := fault.As(err); ok {
		return err
	}
	var st *StatusError
	switch {
	case errors.As(err, &st) && (st.Code == http.StatusUnauthorized || st.Code == http.StatusForbidden):
		return ErrKey
	case errors.As(err, &st) && st.Code == http.StatusNotFound:
		return ErrGone
	case errors.As(err, &st) && st.Code == http.StatusRequestedRangeNotSatisfiable:
		// The browser's to hear, not the archive's fault.
		return err
	case errors.As(err, &st) && st.Code < 500, errors.Is(err, ErrUnread):
		return ErrAnswer
	}
	return ErrDown
}
