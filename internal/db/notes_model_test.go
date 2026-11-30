package db_test

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"hearth/internal/db"
	"hearth/internal/testenv"
)

// TestNotesModelMigration takes Notes' index as it was before step N1
// through the migration and back (docs/notes-v2.md, "N1 as built"):
// links kept (now with their order, by id as before), the old order,
// placements and colours untouched (the readers use them until a
// notebook is migrated), co-editing states without waiting edits dropped
// and those with edits kept; down again, the links as they were.
func TestNotesModelMigration(t *testing.T) {
	ctx := context.Background()
	pool := testenv.Postgres(t)
	p, version := providerFor(t, pool, "_notes_model.sql")
	if _, err := p.DownTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := p.Up(ctx); err != nil {
			t.Errorf("migrate up again: %v", err)
		}
	})
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	one := func(sql string) string {
		t.Helper()
		var s string
		if err := pool.QueryRow(ctx, sql).Scan(&s); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return s
	}
	var user int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, webauthn_handle) VALUES ('nm', 'x', decode(repeat('ab', 32), 'hex')) RETURNING id`).Scan(&user); err != nil {
		t.Fatal(err)
	}
	key := "home:" + strconv.FormatInt(user, 10)
	var files [3]int64
	for i := range files {
		if err := pool.QueryRow(ctx, `INSERT INTO fs_entries (storage_key, path, name, parent_id, is_dir, size, mtime, etag)
			VALUES ($1, $2, $3, NULL, false, 1, now(), 'e') RETURNING id`, key, "Notebooks/N/S/p"+strconv.Itoa(i)+".md", "p"+strconv.Itoa(i)+".md").Scan(&files[i]); err != nil {
			t.Fatal(err)
		}
	}
	for i, id := range []string{"page-aaaa-1", "page-bbbb-2", "page-cccc-3"} {
		exec(`INSERT INTO note_pages (id, file_id, title, etag, position, ystate, yseq, ylast) VALUES ($1, $2, $3, 'e', $4, '\x01', 0, 2)`,
			id, files[i], "P"+strconv.Itoa(i), float64(3-i))
	}
	exec(`INSERT INTO note_updates (page_id, seq, data) VALUES ('page-bbbb-2', 1, '\x02')`)
	exec(`INSERT INTO note_links (from_id, to_id) VALUES ('page-aaaa-1', 'page-bbbb-2'), ('page-aaaa-1', 'page-cccc-3'), ('page-cccc-3', 'page-aaaa-1')`)

	if _, err := p.UpTo(ctx, version); err != nil {
		t.Fatal(err)
	}
	if got := one(`SELECT string_agg(from_id || '>' || seq || '>' || to_id || '>' || target, ',' ORDER BY from_id, seq) FROM note_links`); got !=
		"page-aaaa-1>1>page-bbbb-2>,page-aaaa-1>2>page-cccc-3>,page-cccc-3>1>page-aaaa-1>" {
		t.Errorf("links after the migration: %s", got)
	}
	if got := one(`SELECT string_agg(id || ':' || (ystate IS NOT NULL)::text || ':' || position, ',' ORDER BY id) FROM note_pages`); got !=
		"page-aaaa-1:false:3,page-bbbb-2:true:2,page-cccc-3:false:1" {
		t.Errorf("states and positions after the migration: %s", got)
	}

	if _, err := p.DownTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	if got := one(`SELECT string_agg(from_id || '>' || to_id, ',' ORDER BY from_id, to_id) FROM note_links`); got !=
		"page-aaaa-1>page-bbbb-2,page-aaaa-1>page-cccc-3,page-cccc-3>page-aaaa-1" {
		t.Errorf("links after the way back: %s", got)
	}
}

// providerFor is goose over Hearth's migrations, and the version of the
// one whose file ends with suffix.
func providerFor(t *testing.T, pool *pgxpool.Pool, suffix string) (*goose.Provider, int64) {
	t.Helper()
	files, err := db.Migrations()
	if err != nil {
		t.Fatal(err)
	}
	conn := stdlib.OpenDBFromPool(pool)
	t.Cleanup(func() { conn.Close() })
	p, err := goose.NewProvider(goose.DialectPostgres, conn, files)
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range p.ListSources() {
		if strings.HasSuffix(src.Path, suffix) {
			return p, src.Version
		}
	}
	t.Fatalf("no %s migration", suffix)
	return nil, 0
}
