package db_test

import (
	"context"
	"testing"

	"hearth/internal/testenv"
)

// TestAppPasswordScopeMigration: an app password made before the scope
// existed reads as Files and DAV afterwards, and going back down removes
// Mail passwords rather than leave them to code that would let them open
// files (it knows no scope), while Files and DAV ones stay.
func TestAppPasswordScopeMigration(t *testing.T) {
	ctx := context.Background()
	pool := testenv.Postgres(t)
	p, version := provider(t, pool, "_app_password_scope.sql")
	if _, err := p.DownTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := p.Up(ctx); err != nil {
			t.Errorf("migrate up again: %v", err)
		}
	})
	var user int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, webauthn_handle) VALUES ('scope', 'x', decode(repeat('ab', 32), 'hex')) RETURNING id`).Scan(&user); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, user) })
	if _, err := pool.Exec(ctx, `INSERT INTO app_passwords (user_id, name, token_hash) VALUES ($1, 'Laptop', decode(repeat('01', 32), 'hex'))`, user); err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, version); err != nil {
		t.Fatal(err)
	}
	var scope string
	if err := pool.QueryRow(ctx, `SELECT scope FROM app_passwords WHERE user_id = $1 AND name = 'Laptop'`, user).Scan(&scope); err != nil || scope != "dav" {
		t.Fatalf("an app password from before: scope %q, %v; want dav", scope, err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO app_passwords (user_id, name, token_hash, scope) VALUES ($1, 'Phone', decode(repeat('02', 32), 'hex'), 'mail')`, user); err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	var names []string
	rows, err := pool.Query(ctx, `SELECT name FROM app_passwords WHERE user_id = $1 ORDER BY name`, user)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		names = append(names, n)
	}
	if rows.Err() != nil || len(names) != 1 || names[0] != "Laptop" {
		t.Fatalf("after going down: %v, %v; want the Files and DAV password only", names, rows.Err())
	}
}
