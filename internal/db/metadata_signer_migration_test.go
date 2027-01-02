package db_test

import (
	"context"
	"testing"

	"hearth/internal/testenv"
)

// TestMetadataSignerMigration: 00315 puts beside the metadata stored before
// it the keys it was signed with where the signer still has them, and
// nothing where they have new ones or are gone; and the statement of the
// release before still writes a row.
func TestMetadataSignerMigration(t *testing.T) {
	ctx := context.Background()
	pool := testenv.Postgres(t)
	p, version := provider(t, pool, "_metadata_signer.sql")
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	if _, err := p.DownTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	// The folder is named after what became of its signer.
	for _, f := range []struct{ name, envelope string }{
		{"kept", `{"v":1,"body":"e30=","signer":"fp-kept","sig":""}`},
		{"renewed", `{"v":1,"body":"e30=","signer":"fp-before","sig":""}`},
		{"odd", "\xff\x00 no JSON"},
	} {
		exec(`INSERT INTO users (username, password_hash, webauthn_handle) VALUES ($1, 'x', sha256($1::text::bytea))`, f.name)
		exec(`INSERT INTO crypt_identities (user_id, public_bundle, fingerprint, sealed_private, pass_wrap, recovery_wrap)
			SELECT id, username::bytea, 'fp-' || username, '', '', '' FROM users WHERE username = $1`, f.name)
		exec(`INSERT INTO fs_entries (storage_key, path, name, is_dir, mtime, etag)
			SELECT 'home:' || id, username, username, true, now(), 'e' FROM users WHERE username = $1`, f.name)
		exec(`INSERT INTO crypt_metadata (entry_id, counter, envelope, updated_by)
			SELECT e.id, 1, $2, u.id FROM users u JOIN fs_entries e ON e.path = u.username WHERE u.username = $1`, f.name, []byte(f.envelope))
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"kept": "kept", "renewed": "", "odd": ""} {
		var got []byte
		if err := pool.QueryRow(ctx, `SELECT m.signer_public FROM crypt_metadata m JOIN fs_entries e ON e.id = m.entry_id WHERE e.path = $1`, name).Scan(&got); err != nil || string(got) != want {
			t.Errorf("%s: %q, want %q (%v)", name, got, want, err)
		}
	}
	exec(`UPDATE crypt_metadata SET counter = counter + 1, updated_at = now()`)
}
