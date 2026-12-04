package dbcopy_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/backup/dbcopy"
	"hearth/internal/testenv"
)

// fill puts rows in tables with what makes a copy hard: a self-referencing
// foreign key (fs_entries' parent), the audit log's no-change and
// no-truncate triggers, identity columns, bytea and jsonb.
func fill(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	for i := range 20 {
		h := make([]byte, 32)
		_, _ = rand.Read(h)
		if _, err := pool.Exec(ctx, `INSERT INTO users (username, password_hash, webauthn_handle, display_name) VALUES ($1, 'x', $2, $3)`,
			fmt.Sprintf("u%d", i), h, fmt.Sprintf("Person «%d» ẹ́", i)); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO audit_log (action, details) VALUES ('test.fill', $1)`, map[string]any{"i": i, "s": "a\tb\nc"}); err != nil {
			t.Fatal(err)
		}
	}
	var parent int64
	if err := pool.QueryRow(ctx, `INSERT INTO fs_entries (storage_key, path, name, is_dir, mtime, etag) VALUES ('home:1', 'Docs', 'Docs', true, now(), 'e') RETURNING id`).Scan(&parent); err != nil {
		t.Fatal(err)
	}
	for i := range 50 {
		if _, err := pool.Exec(ctx, `INSERT INTO fs_entries (storage_key, path, parent_id, name, is_dir, size, mtime, etag) VALUES ('home:1', $1, $2, $3, false, $4, now(), 'e')`,
			fmt.Sprintf("Docs/f%d", i), parent, fmt.Sprintf("f%d", i), i*10); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE theming SET name = 'Copy test', slogan = $1`, "with\x01bytes? no, text"); err != nil {
		t.Fatal(err)
	}
}

// fingerprints is every table's rows, sorted, hashed: equal fingerprints
// are equal contents.
func fingerprints(t *testing.T, ctx context.Context, pool *pgxpool.Pool) map[string]string {
	t.Helper()
	rows, err := pool.Query(ctx, `SELECT format('%I', tablename) FROM pg_tables WHERE schemaname = 'public' AND tablename <> 'goose_db_version'`)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for rows.Next() {
		var n string
		_ = rows.Scan(&n)
		names = append(names, n)
	}
	rows.Close()
	out := map[string]string{}
	for _, n := range names {
		var fp string
		if err := pool.QueryRow(ctx, `SELECT md5(coalesce(string_agg(t::text, '|' ORDER BY t::text), '')) FROM `+n+` t`).Scan(&fp); err != nil {
			t.Fatal(n, err)
		}
		out[n] = fp
	}
	return out
}

func TestDumpAndLoad(t *testing.T) {
	ctx := context.Background()
	src := testenv.Postgres(t)
	fill(t, ctx, src)
	var buf bytes.Buffer
	sum, err := dbcopy.Dump(ctx, src, &buf)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Rows()["public.users"] != 20 || sum.Rows()["public.fs_entries"] != 51 || sum.Header.Migration == 0 {
		t.Fatalf("summary: users %d, fs_entries %d, migration %d", sum.Rows()["public.users"], sum.Rows()["public.fs_entries"], sum.Header.Migration)
	}
	dst, _ := testenv.FreshDatabase(t)
	got, err := dbcopy.Load(ctx, dst, bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if diff := dbcopy.CompareRows(sum.Rows(), got.Rows()); len(diff) > 0 {
		t.Fatalf("rows differ: %v", diff)
	}
	counts, err := dbcopy.Count(ctx, dst)
	if err != nil {
		t.Fatal(err)
	}
	if diff := dbcopy.CompareRows(sum.Rows(), counts); len(diff) > 0 {
		t.Fatalf("restored counts differ: %v", diff)
	}
	want, have := fingerprints(t, ctx, src), fingerprints(t, ctx, dst)
	for n, fp := range want {
		if have[n] != fp {
			t.Errorf("%s differs after the restore", n)
		}
	}
	// Identity sequences carry on past the restored rows.
	var id int64
	h := make([]byte, 32)
	_, _ = rand.Read(h)
	if err := dst.QueryRow(ctx, `INSERT INTO users (username, password_hash, webauthn_handle) VALUES ('after', 'x', $1) RETURNING id`, h).Scan(&id); err != nil {
		t.Fatal(err)
	}
	var maxID int64
	_ = src.QueryRow(ctx, `SELECT max(id) FROM users`).Scan(&maxID)
	if id <= maxID {
		t.Fatalf("new id %d does not follow the restored %d", id, maxID)
	}
	// The audit log's guards are back on.
	if _, err := dst.Exec(ctx, `UPDATE audit_log SET action = 'x'`); err == nil {
		t.Fatal("the audit log accepts changes after a restore")
	}
	// A second load into the now-full database is refused.
	if _, err := dbcopy.Load(ctx, dst, bytes.NewReader(buf.Bytes())); !errors.Is(err, dbcopy.ErrNotEmpty) {
		t.Fatalf("load into a full database: %v", err)
	}
}

// TestDamagedStream: a flipped byte or a cut stream fails the load and
// commits nothing.
func TestDamagedStream(t *testing.T) {
	ctx := context.Background()
	src := testenv.Postgres(t)
	fill(t, ctx, src)
	var buf bytes.Buffer
	if _, err := dbcopy.Dump(ctx, src, &buf); err != nil {
		t.Fatal(err)
	}
	b := buf.Bytes()
	idx := bytes.Index(b, []byte("Person"))
	if idx < 0 {
		t.Fatal("no user row in the stream")
	}
	flipped := append([]byte{}, b...)
	flipped[idx] ^= 0x20
	for name, stream := range map[string][]byte{"flipped": flipped, "cut": b[:len(b)/2]} {
		dst, _ := testenv.FreshDatabase(t)
		if _, err := dbcopy.Load(ctx, dst, bytes.NewReader(stream)); err == nil {
			t.Fatalf("%s: the load succeeded", name)
		}
		var n int
		_ = dst.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n)
		if n != 0 {
			t.Fatalf("%s: %d users committed from a damaged stream", name, n)
		}
	}
}

// TestLoadTables: only the named tables come back, row for row, with the
// rest left empty; a table the schema lacks is refused.
func TestLoadTables(t *testing.T) {
	ctx := context.Background()
	src := testenv.Postgres(t)
	fill(t, ctx, src)
	var buf bytes.Buffer
	if _, err := dbcopy.Dump(ctx, src, &buf); err != nil {
		t.Fatal(err)
	}
	dst, _ := testenv.FreshDatabase(t)
	// fs_entries points at nothing loaded (its parent rows are loaded, the
	// storage's owners are not): the foreign keys stay dropped.
	sum, err := dbcopy.LoadTables(ctx, dst, bytes.NewReader(buf.Bytes()), "fs_entries", "theming")
	if err != nil {
		t.Fatal(err)
	}
	if len(sum.Tables) != 2 {
		t.Fatalf("loaded %+v", sum.Tables)
	}
	want, have := fingerprints(t, ctx, src), fingerprints(t, ctx, dst)
	for _, n := range []string{"fs_entries", "theming"} {
		if have[n] != want[n] {
			t.Errorf("%s differs", n)
		}
	}
	var users int
	if err := dst.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&users); err != nil || users != 0 {
		t.Fatalf("users loaded too: %d %v", users, err)
	}
	other, _ := testenv.FreshDatabase(t)
	if _, err := dbcopy.LoadTables(ctx, other, bytes.NewReader(buf.Bytes()), "no_such_table"); err == nil {
		t.Fatal("a table the schema lacks was accepted")
	}
}
