package db_test

import (
	"context"
	"testing"

	"hearth/internal/testenv"
)

// TestPhoneKeyMigrationDownUp: 00312 goes down and up again over phones
// already registered, and a registration as the release before it writes
// one still works beside it.
func TestPhoneKeyMigrationDownUp(t *testing.T) {
	ctx := context.Background()
	pool := testenv.Postgres(t)
	p, version := provider(t, pool, "_phone_key.sql")
	exec := func(sql string) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO users (username, password_hash, webauthn_handle) VALUES ('ada', 'x', sha256('ada'))`)
	register := `INSERT INTO push_devices (user_id, session_id, platform, token, kind, talk_servers)
		SELECT id, 's', 'android', 'token', 'alert', false FROM users WHERE username = 'ada'
		ON CONFLICT (token) DO UPDATE SET last_used_at = now()`
	exec(register)
	exec(`UPDATE push_devices SET phone_key = '\x01'`)
	if _, err := p.DownTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	exec(register)
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	exec(register)
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM push_devices WHERE phone_key IS NULL`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("%d phones without a key, want 1 (%v)", n, err)
	}
}
