package db_test

import (
	"context"
	"strconv"
	"testing"

	"hearth/internal/testenv"
)

// TestNotebookLinksMigration: links and mailed links on a notebook or a
// section folder are lowered to reading; one that could only upload, a
// link on a folder elsewhere, one on _resources, one on a page file and
// shares with a person keep their rights.
func TestNotebookLinksMigration(t *testing.T) {
	ctx := context.Background()
	pool := testenv.Postgres(t)
	p, version := providerFor(t, pool, "_notebook_links_view_only.sql")
	if _, err := p.DownTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := p.Up(ctx); err != nil {
			t.Errorf("migrate up again: %v", err)
		}
	})
	one := func(sql string, args ...any) int64 {
		t.Helper()
		var id int64
		if err := pool.QueryRow(ctx, sql, args...).Scan(&id); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return id
	}
	owner := one(`INSERT INTO users (username, password_hash, webauthn_handle) VALUES ('nlo', 'x', sha256('nlo')) RETURNING id`)
	friend := one(`INSERT INTO users (username, password_hash, webauthn_handle) VALUES ('nlf', 'x', sha256('nlf')) RETURNING id`)
	key := "home:" + strconv.FormatInt(owner, 10)
	entry := func(p string, dir bool) int64 {
		return one(`INSERT INTO fs_entries (storage_key, path, name, parent_id, is_dir, size, mtime, etag)
			VALUES ($1, $2, $2, NULL, $3, 0, now(), 'e') RETURNING id`, key, p, dir)
	}
	n := 0
	share := func(file int64, typ string, perm int) int64 {
		n++
		if typ == "user" {
			return one(`INSERT INTO shares (owner_id, file_id, share_type, with_user_id, permissions) VALUES ($1, $2, 'user', $3, $4) RETURNING id`, owner, file, friend, perm)
		}
		return one(`INSERT INTO shares (owner_id, file_id, share_type, with_text, permissions, token) VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`,
			owner, file, typ, map[string]string{"email": "a@example.org"}[typ], perm, "tok"+strconv.Itoa(n))
	}
	book := entry("Notebooks/Shared", true)
	section := entry("Notebooks/Shared/General", true)
	res := entry("Notebooks/Shared/_resources", true)
	page := entry("Notebooks/Shared/General/Page.md", false)
	other := entry("Documents", true)
	want := map[int64]int{
		share(book, "link", 15):    1, // Maintainer's case: edit on a notebook
		share(book, "link", 11):    1,
		share(section, "link", 7):  1,
		share(section, "email", 5): 1,
		share(book, "link", 4):     4, // upload only: left, refused at opening
		share(book, "link", 1):     1,
		share(book, "user", 15):    15,
		share(res, "link", 15):     15,
		share(page, "link", 3):     3,
		share(other, "link", 15):   15,
	}
	if _, err := p.UpTo(ctx, version); err != nil {
		t.Fatal(err)
	}
	for id, perm := range want {
		if got := one(`SELECT permissions FROM shares WHERE id = $1`, id); got != int64(perm) {
			t.Errorf("share %d: permissions %d, want %d", id, got, perm)
		}
	}
}
