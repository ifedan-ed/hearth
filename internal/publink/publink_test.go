package publink_test

import (
	"context"
	"testing"
	"time"

	"hearth/internal/auth/password"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/publink"
	"hearth/internal/testenv"
)

type countdown struct{ left int }

func (c *countdown) Allow(context.Context, string) (bool, error) { c.left--; return c.left >= 0, nil }

// A link opens by its token for its own kind only, asks for its password,
// ends at its end, counts submissions, and goes with its thing.
func TestLinks(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := context.Background()
	q := store.New(pool)
	var by int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, webauthn_handle) VALUES ('ada', 'x', sha256('ada')) RETURNING id`).Scan(&by); err != nil {
		t.Fatal(err)
	}
	limit := &countdown{left: 2}
	s := publink.New(pool, password.NewHasher(password.Params{MemoryKiB: 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}, 2, ""), limit)
	open, err := s.Create(ctx, q, publink.KindForm, 7, by, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(open.Token) != 22 || open.HasPassword {
		t.Fatalf("link %+v", open)
	}
	if _, err := s.Open(ctx, open.Token, publink.KindForm, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Open(ctx, open.Token, publink.KindPage, ""); err != fault.NotFound {
		t.Fatalf("another kind opened: %v", err)
	}
	locked, err := s.Create(ctx, q, publink.KindForm, 7, by, "sesame", nil)
	if err != nil || !locked.HasPassword {
		t.Fatal(err)
	}
	for _, pw := range []string{"", "wrong"} {
		if _, err := s.Open(ctx, locked.Token, publink.KindForm, pw); err != publink.ErrPassword {
			t.Fatalf("password %q: %v", pw, err)
		}
	}
	if _, err := s.Open(ctx, locked.Token, publink.KindForm, "sesame"); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Minute)
	if _, err := s.Create(ctx, q, publink.KindForm, 7, by, "", &past); err == nil {
		t.Fatal("a link that has already ended was made")
	}
	if _, err := pool.Exec(ctx, "UPDATE public_links SET expires_at = now() - interval '1 second' WHERE id = $1", open.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Open(ctx, open.Token, publink.KindForm, ""); err != fault.NotFound {
		t.Fatalf("an ended link opened: %v", err)
	}
	if !s.Allow(ctx, locked) || !s.Allow(ctx, locked) || s.Allow(ctx, locked) {
		t.Fatal("the limit did not stop the third submission")
	}
	if err := s.Delete(ctx, q, publink.KindForm, 8, locked.ID); err != fault.NotFound {
		t.Fatalf("another thing's link deleted: %v", err)
	}
	if err := s.DeleteAllOf(ctx, q, publink.KindForm, 7); err != nil {
		t.Fatal(err)
	}
	if links, _ := s.Of(ctx, q, publink.KindForm, 7); len(links) != 0 {
		t.Fatalf("links outlived their thing: %v", links)
	}
}
