package users

import (
	"context"
	"log/slog"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db"
	"hearth/internal/db/store"
)

// The accounts requests are made as, kept in memory.
//
// Every request with a session reads its account (Row): whether it is
// still enabled, whether it is an admin, a guest, its name. That was one
// statement per request, the one most often waiting for a database
// connection with many people at once (docs/performance.md, "Many people
// at once"). Row now answers from memory, and the memory is never behind
// the database by more than the time a notification takes to arrive:
//
//   - A trigger on users (migration 00217) sends pg_notify('hearth_users',
//     id) for every changed or removed account, when its transaction
//     commits. Every instance listens on a connection of its own
//     (RunCache) and forgets that account at once. A trigger, not the code
//     that writes, so no way of writing the row is missed: disable,
//     delete, a password, admin rights, kind, two-factor, the profile, the
//     command line, an admin's own SQL.
//   - Only while that connection is up is anything kept. When it drops,
//     everything kept is forgotten and Row reads the database every time
//     until it is back (a change made in between was not heard); nothing
//     is served from memory that might have missed a change.
//   - A read that started before a change was heard is not kept (the
//     generation counter): it may hold the old row.
//   - cacheTTL bounds an entry's age even so (60 s), the safety net
//     should a notification be lost without the connection dropping.
//   - cacheMax bounds the memory: at most 20,000 accounts (a few MB);
//     past it the oldest are dropped first.
//
// Signing out, signing out everywhere, a disabled or deleted account and
// a new password also end sessions, which live in Valkey and are read on
// every request; those are refused on the very next request whatever is
// kept here.

const (
	// cacheTTL is the longest an account is answered from memory.
	cacheTTL = 60 * time.Second
	// cacheMax is the most accounts kept.
	cacheMax = 20000
	// usersChannel is the trigger's channel (migration 00217).
	usersChannel = "hearth_users"
)

type cachedRow struct {
	row store.User
	at  time.Time
}

// rowCache holds the accounts; the zero value keeps nothing until
// RunCache marks it live.
type rowCache struct {
	mu   sync.Mutex
	rows map[int64]cachedRow
	// gen changes with every change heard and every connect or
	// disconnect: a read that saw another gen at its start is not kept.
	gen uint64
	// live: the listening connection is up, so changes are heard.
	live bool
	// now is the clock (tests).
	now func() time.Time
}

func (c *rowCache) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// get answers from memory, if the account is kept and young enough.
func (c *rowCache) get(id int64) (store.User, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.rows[id]
	if !ok || !c.live {
		return store.User{}, false
	}
	if c.clock().Sub(e.at) >= cacheTTL {
		delete(c.rows, id)
		return store.User{}, false
	}
	return e.row, true
}

// begin is a read's start: the generation it must still see to be kept.
func (c *rowCache) begin() (uint64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gen, c.live
}

// put keeps a row read since begin, unless anything was heard since.
func (c *rowCache) put(row store.User, gen uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.live || c.gen != gen {
		return
	}
	if c.rows == nil {
		c.rows = map[int64]cachedRow{}
	}
	if _, kept := c.rows[row.ID]; !kept && len(c.rows) >= cacheMax {
		c.evictLocked()
	}
	c.rows[row.ID] = cachedRow{row: row, at: c.clock()}
}

// evictLocked makes room: the expired go, and if that is not enough,
// the oldest, down to nine tenths of cacheMax (so it runs once per
// cacheMax/10 new accounts at most).
func (c *rowCache) evictLocked() {
	now := c.clock()
	for id, e := range c.rows {
		if now.Sub(e.at) >= cacheTTL {
			delete(c.rows, id)
		}
	}
	keep := cacheMax * 9 / 10
	if len(c.rows) <= keep {
		return
	}
	type aged struct {
		id int64
		at time.Time
	}
	all := make([]aged, 0, len(c.rows))
	for id, e := range c.rows {
		all = append(all, aged{id, e.at})
	}
	slices.SortFunc(all, func(a, b aged) int { return a.at.Compare(b.at) })
	for _, a := range all[:len(all)-keep] {
		delete(c.rows, a.id)
	}
}

// forget drops one account (its row changed or went).
func (c *rowCache) forget(id int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gen++
	delete(c.rows, id)
}

// setLive marks the listening connection up or down; either way all that
// is kept goes (changes may have been missed while it was down).
func (c *rowCache) setLive(live bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gen++
	c.live = live
	c.rows = map[int64]cachedRow{}
}

// size is how many accounts are kept (metrics, tests).
func (c *rowCache) size() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.rows)
}

// Row is one account by id (nil when there is none), as requests check
// it: from memory when kept (cache.go), else read and kept. For a read
// that will be written back, use the store in a transaction instead.
func (s *Service) Row(ctx context.Context, id int64) (*store.User, error) {
	if row, ok := s.cache.get(id); ok {
		return &row, nil
	}
	gen, _ := s.cache.begin()
	row, err := store.New(s.pool).GetUser(ctx, id)
	if db.NotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s.cache.put(row, gen)
	return &row, nil
}

// Listening says whether this instance hears changed accounts now (and
// so keeps them in memory).
func (s *Service) Listening() bool {
	_, live := s.cache.begin()
	return live
}

// FreshRow is Row read from the database whatever is kept (and kept
// anew): for what must never act on a row even a notification old, an
// admin's request (internal/httpapi, resolve).
func (s *Service) FreshRow(ctx context.Context, id int64) (*store.User, error) {
	gen, _ := s.cache.begin()
	row, err := store.New(s.pool).GetUser(ctx, id)
	if db.NotFound(err) {
		s.cache.forget(id)
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s.cache.put(row, gen)
	return &row, nil
}

// CachedRows is how many accounts this instance keeps in memory.
func (s *Service) CachedRows() int { return s.cache.size() }

// RunCache listens for changed accounts and keeps the cache live while
// it does; it returns when ctx ends. Without it running nothing is kept
// and Row reads the database every time. The connection is its own, not
// one of the pool's.
func (s *Service) RunCache(ctx context.Context) {
	defer s.cache.setLive(false)
	for ctx.Err() == nil {
		err := s.listen(ctx)
		s.cache.setLive(false)
		if ctx.Err() != nil {
			return
		}
		slog.Default().Warn("users: listening for changed accounts failed; reading every request from the database until it is back", "err", err)
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
}

func (s *Service) listen(ctx context.Context) error {
	conn, err := pgx.ConnectConfig(ctx, s.pool.Config().ConnConfig.Copy())
	if err != nil {
		return err
	}
	defer conn.Close(context.Background())
	if _, err := conn.Exec(ctx, "LISTEN "+usersChannel); err != nil {
		return err
	}
	// Listening now: from here every change is heard.
	s.cache.setLive(true)
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		id, perr := strconv.ParseInt(n.Payload, 10, 64)
		if perr != nil {
			// Not an id: forget everything rather than guess.
			s.cache.setLive(true)
			continue
		}
		s.cache.forget(id)
	}
}
