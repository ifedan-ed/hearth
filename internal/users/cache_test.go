package users

import (
	"context"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/testenv"
)

// The cache's own rules, without a database: nothing kept unless
// listening, an entry older than cacheTTL never answered, a read that
// started before a change was heard never kept, and never more than
// cacheMax accounts in memory.
func TestRowCacheRules(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	c := &rowCache{now: func() time.Time { return now }}
	row := store.User{ID: 7, Username: "ada"}

	// Not listening: nothing kept.
	gen, _ := c.begin()
	c.put(row, gen)
	if _, ok := c.get(7); ok || c.size() != 0 {
		t.Fatal("kept while not listening")
	}

	c.setLive(true)
	gen, _ = c.begin()
	c.put(row, gen)
	if got, ok := c.get(7); !ok || got.Username != "ada" {
		t.Fatal("not kept while listening")
	}

	// Older than cacheTTL: read again.
	now = now.Add(cacheTTL)
	if _, ok := c.get(7); ok {
		t.Fatal("an entry older than cacheTTL answered")
	}

	// A change heard while a read was under way: that read is not kept.
	gen, _ = c.begin()
	c.forget(7)
	c.put(row, gen)
	if _, ok := c.get(7); ok {
		t.Fatal("a read from before a change was kept")
	}

	// A change heard drops the account.
	gen, _ = c.begin()
	c.put(row, gen)
	c.forget(7)
	if _, ok := c.get(7); ok {
		t.Fatal("a changed account still answered")
	}

	// The connection lost: everything goes, nothing is kept until back.
	gen, _ = c.begin()
	c.put(row, gen)
	c.setLive(false)
	if _, ok := c.get(7); ok || c.size() != 0 {
		t.Fatal("kept across a lost connection")
	}

	// Bounded: twice cacheMax accounts, one a millisecond, never more
	// than cacheMax kept, and the newest are the ones kept.
	c.setLive(true)
	for i := range int64(2 * cacheMax) {
		now = now.Add(time.Millisecond)
		gen, _ := c.begin()
		c.put(store.User{ID: i + 1}, gen)
		if n := c.size(); n > cacheMax {
			t.Fatalf("%d accounts kept, more than %d", n, cacheMax)
		}
	}
	if _, ok := c.get(2 * cacheMax); !ok {
		t.Fatal("the newest account was dropped")
	}
	if _, ok := c.get(1); ok {
		t.Fatal("the oldest account was kept past the bound")
	}
}

// Against the database: an account read is kept while the instance
// listens, and any change to its row, by Hearth's code or by plain SQL,
// and its removal drop it (the trigger of migration 00217).
func TestRowCacheHearsChanges(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &Service{pool: pool}
	go s.RunCache(ctx)
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !ok() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out: %s", what)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	waitFor("listening", s.Listening)
	var id int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, kind, webauthn_handle)
		VALUES ('ada', 'x', 'user', decode(repeat('ab', 32), 'hex')) RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	read := func() store.User {
		t.Helper()
		r, err := s.Row(ctx, id)
		if err != nil || r == nil {
			t.Fatalf("row: %v %v", r, err)
		}
		return *r
	}
	if read().IsAdmin || s.CachedRows() != 1 {
		t.Fatalf("not kept: %d", s.CachedRows())
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET is_admin = true WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	waitFor("the change heard", func() bool { return s.CachedRows() == 0 })
	if !read().IsAdmin {
		t.Fatal("the old row after the change was heard")
	}
	if _, err := pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	waitFor("the removal heard", func() bool { return s.CachedRows() == 0 })
	if r, err := s.Row(ctx, id); err != nil || r != nil {
		t.Fatalf("a removed account: %v %v", r, err)
	}
}
