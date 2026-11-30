package db_test

import (
	"context"
	"testing"

	"hearth/internal/testenv"
)

// TestSyncMigrationsDownUp takes the schema back past the upload sessions'
// and the rulings' migrations of sync merge 3 and forward again: their
// tables and the retired-token column go, then come back, and the
// migrations above them (if any) go and come with them.
func TestSyncMigrationsDownUp(t *testing.T) {
	ctx := context.Background()
	pool := testenv.Postgres(t)
	p, version := provider(t, pool, "_sync_uploads.sql")
	_, rulings := provider(t, pool, "_sync_rulings.sql")
	if rulings <= version {
		t.Fatalf("the rulings' migration (%d) must come after the sessions' (%d): the deploy order", rulings, version)
	}
	present := func() int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM information_schema.tables WHERE table_name IN ('sync_uploads', 'sync_upload_chunks', 'sync_lineage', 'sync_new_epochs'))
			+ (SELECT count(*) FROM information_schema.columns WHERE table_name = 'sync_device_tokens' AND column_name = 'retired_at')`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if got := present(); got != 5 {
		t.Fatalf("before: %d of the 5 tables and columns", got)
	}
	if _, err := p.DownTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	if got := present(); got != 0 {
		t.Fatalf("after going down: %d left", got)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	if got := present(); got != 5 {
		t.Fatalf("after going up again: %d of 5", got)
	}
}

// TestBlocksMigrationDownUp takes the schema back past block transfer's
// migration and forward again, with rows of both kinds of session in it:
// going down removes the block uploads (their plans and their chunks,
// which a section 10 schema could not hold: n = 0) and block transfer's
// tables, and leaves every section 10 session and chunk as it was; going
// up again accepts them.
func TestBlocksMigrationDownUp(t *testing.T) {
	ctx := context.Background()
	pool := testenv.Postgres(t)
	p, version := provider(t, pool, "_sync_blocks.sql")
	var uid, chunked, block int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, display_name, password_hash, webauthn_handle) VALUES ('mig', 'Mig', 'x', sha256('mig')) RETURNING id`).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	hash := make([]byte, 32)
	if err := pool.QueryRow(ctx, `INSERT INTO sync_uploads (user_id, upload_id, kind, file_id, size, hash, chunk_size, mtime, active_at)
		VALUES ($1, 'u_chunked01', 'chunks', 1, 10, $2, 1048576, now(), now()) RETURNING id`, uid, hash).Scan(&chunked); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO sync_uploads (user_id, upload_id, kind, file_id, size, hash, sources, mtime, active_at)
		VALUES ($1, 'b_blocks001', 'blocks', 1, 9000000, $2, '{}', now(), now()) RETURNING id`, uid, hash).Scan(&block); err != nil {
		t.Fatal(err)
	}
	for _, in := range []struct {
		q    string
		args []any
	}{
		{`INSERT INTO sync_upload_chunks (upload_id, n, size, hash, staged) VALUES ($1, 1, 10, $2, 'a')`, []any{chunked, hash}},
		{`INSERT INTO sync_upload_chunks (upload_id, n, size, hash, staged) VALUES ($1, 0, 9000000, $2, 'b')`, []any{block, hash}},
		{`INSERT INTO sync_upload_plans (upload_id, hashes, sizes) VALUES ($1, $2, '\x00895440')`, []any{block, hash}},
		{`INSERT INTO sync_manifests (file_id, storage_key, content_hash, size, hashes, sizes) VALUES (1, 'home:1', $1, 9000000, $1, '\x00895440')`, []any{hash}},
		{`INSERT INTO sync_manifest_chunks (file_id, chunk_hash, storage_key, content_hash, off, len) VALUES (1, $1, 'home:1', $1, 0, 9000000)`, []any{hash}},
	} {
		if _, err := pool.Exec(ctx, in.q, in.args...); err != nil {
			t.Fatalf("%s: %v", in.q, err)
		}
	}
	counts := func() (sessions, chunks, tables int) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM sync_uploads), (SELECT count(*) FROM sync_upload_chunks),
			(SELECT count(*) FROM information_schema.tables WHERE table_name IN ('sync_upload_plans', 'sync_manifests', 'sync_manifest_chunks'))
			+ (SELECT count(*) FROM information_schema.columns WHERE table_name = 'sync_uploads' AND column_name IN ('kind', 'sources'))
			+ (SELECT count(*) FROM pg_indexes WHERE indexname IN ('fs_entries_large', 'sync_upload_chunks_hash'))`).Scan(&sessions, &chunks, &tables); err != nil {
			t.Fatal(err)
		}
		return
	}
	if s, c, n := counts(); s != 2 || c != 2 || n != 7 {
		t.Fatalf("before: %d sessions, %d chunks, %d of 7 tables, columns and indexes", s, c, n)
	}
	if _, err := p.DownTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	if s, c, n := counts(); s != 1 || c != 1 || n != 0 {
		t.Fatalf("after going down: %d sessions, %d chunks, %d of block transfer's things left", s, c, n)
	}
	// The section 10 session is as the schema before knew it.
	var size int64
	if err := pool.QueryRow(ctx, `SELECT chunk_size FROM sync_uploads WHERE id = $1`, chunked).Scan(&size); err != nil || size != 1048576 {
		t.Fatalf("the section 10 session after going down: %d %v", size, err)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	var kind string
	if err := pool.QueryRow(ctx, `SELECT kind FROM sync_uploads WHERE id = $1`, chunked).Scan(&kind); err != nil || kind != "chunks" {
		t.Fatalf("the section 10 session after going up again: %q %v", kind, err)
	}
	if s, c, n := counts(); s != 1 || c != 1 || n != 7 {
		t.Fatalf("after going up again: %d sessions, %d chunks, %d of 7", s, c, n)
	}
}
