package mounts

import (
	"context"
	"testing"

	"hearth/internal/secretbox"
	"hearth/internal/testenv"
)

// TestRotatedTokenTouchesNothingElse: a token a provider replaced is
// stored on its own. Secrets changed since the storage was opened stay,
// and so does the token of a storage connected anew.
func TestRotatedTokenTouchesNothingElse(t *testing.T) {
	ctx := context.Background()
	pool := testenv.Postgres(t)
	box, err := secretbox.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{pool: pool, box: box}
	var id int64
	if err := pool.QueryRow(ctx, "INSERT INTO external_mounts (name, kind, params) VALUES ('d', 'onedrive', '{}') RETURNING id").Scan(&id); err != nil {
		t.Fatal(err)
	}
	stored := func() map[string]string {
		t.Helper()
		var b []byte
		if err := pool.QueryRow(ctx, "SELECT secret_enc FROM external_mounts WHERE id = $1", id).Scan(&b); err != nil {
			t.Fatal(err)
		}
		m, err := s.secrets(id, b)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	sealed, err := s.seal(id, map[string]string{"client_secret": "new", "refresh_token": "r1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "UPDATE external_mounts SET secret_enc = $2 WHERE id = $1", id, sealed); err != nil {
		t.Fatal(err)
	}
	if err := s.keepRotated(ctx, id, "refresh_token", "r1", "r2"); err != nil {
		t.Fatal(err)
	}
	if m := stored(); m["refresh_token"] != "r2" || m["client_secret"] != "new" {
		t.Errorf("after a rotation: %v", m)
	}
	if err := s.keepRotated(ctx, id, "refresh_token", "r1", "r1b"); err != nil {
		t.Fatal(err)
	}
	if m := stored(); m["refresh_token"] != "r2" {
		t.Errorf("a storage opened before overwrote the newer token: %v", m)
	}
}
