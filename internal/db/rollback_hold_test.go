package db_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/backup/dbcopy"
	"hearth/internal/testenv"
)

// The hold scripts in deploy/rollback, which ops-ansible's rollback and
// the upgrades page run around a Hearth from before migration 00171
// (docs/manual/admin/upgrades.md, "Going back past app passwords for
// mail").
const (
	holdSQL    = "../../deploy/rollback/mail-app-passwords-hold.sql"
	releaseSQL = "../../deploy/rollback/mail-app-passwords-release.sql"
)

// runScript runs one of the scripts as psql would: the whole file as one
// simple-protocol statement.
func runScript(t *testing.T, pool *pgxpool.Pool, path string) {
	t.Helper()
	sql, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(context.Background(), string(sql), pgx.QueryExecModeSimpleProtocol); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

// oldLookup is how a Hearth from before 00171 finds an app password: by
// its token hash alone (credentials.sql, GetAppPasswordByHash, before the
// scope). It answers the password's name, or "" when none matches.
func oldLookup(t *testing.T, pool *pgxpool.Pool, hash []byte) string {
	t.Helper()
	var name string
	err := pool.QueryRow(context.Background(), `SELECT name FROM app_passwords WHERE token_hash = $1`, hash).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return name
}

func hash(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }

// held is how many passwords the hold keeps.
func held(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM app_password_holds`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestMailAppPasswordHold: held, a Mail app password no longer opens
// anything for a Hearth that knows no scopes, while Files and DAV ones
// still do and nothing is deleted; holding again changes nothing held and
// holds new ones; released, exactly the held ones work again with their
// own hashes, one deleted meanwhile stays deleted, and the hold is gone.
func TestMailAppPasswordHold(t *testing.T) {
	ctx := context.Background()
	pool := testenv.Postgres(t)
	var user int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, webauthn_handle) VALUES ('hold', 'x', decode(repeat('cd', 32), 'hex')) RETURNING id`).Scan(&user); err != nil {
		t.Fatal(err)
	}
	add := func(name string, h []byte, scope string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO app_passwords (user_id, name, token_hash, scope) VALUES ($1, $2, $3, $4)`, user, name, h, scope); err != nil {
			t.Fatal(err)
		}
	}
	add("Laptop", hash(1), "dav")
	add("Phone mail", hash(2), "mail")
	add("Tablet mail", hash(3), "mail")

	// Nothing held yet: release changes nothing.
	runScript(t, pool, releaseSQL)
	if oldLookup(t, pool, hash(2)) != "Phone mail" {
		t.Fatal("release with nothing held changed a password")
	}

	runScript(t, pool, holdSQL)
	if got := oldLookup(t, pool, hash(1)); got != "Laptop" {
		t.Fatalf("a Files and DAV password after the hold: %q", got)
	}
	for _, h := range [][]byte{hash(2), hash(3)} {
		if got := oldLookup(t, pool, h); got != "" {
			t.Fatalf("a held Mail password still opens for an older Hearth: %q", got)
		}
	}
	var rows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM app_passwords WHERE user_id = $1 AND scope = 'mail'`, user).Scan(&rows); err != nil || rows != 2 {
		t.Fatalf("Mail passwords after the hold: %d, %v; want both kept", rows, err)
	}
	// Hearth's own backup carries the hold (a table of the public schema):
	// a backup taken now and restored later still holds the real hashes.
	var dump bytes.Buffer
	sum, err := dbcopy.Dump(ctx, pool, &dump)
	if err != nil {
		t.Fatal(err)
	}
	inBackup := false
	for _, tb := range sum.Tables {
		if tb.Name == "public.app_password_holds" && tb.Rows == 2 {
			inBackup = true
		}
	}
	if !inBackup {
		t.Fatal("Hearth's backup does not carry the two held passwords")
	}
	var placeholders [][]byte
	if err := pool.QueryRow(ctx, `SELECT array_agg(token_hash ORDER BY id) FROM app_passwords WHERE scope = 'mail'`).Scan(&placeholders); err != nil {
		t.Fatal(err)
	}

	// Again: what is held stays as it is.
	runScript(t, pool, holdSQL)
	var again [][]byte
	if err := pool.QueryRow(ctx, `SELECT array_agg(token_hash ORDER BY id) FROM app_passwords WHERE scope = 'mail'`).Scan(&again); err != nil {
		t.Fatal(err)
	}
	if len(again) != 2 || !bytes.Equal(again[0], placeholders[0]) || !bytes.Equal(again[1], placeholders[1]) {
		t.Fatal("holding again changed a held password")
	}

	// Meanwhile the older Hearth deletes one and makes a Files and DAV
	// password (it writes no scope: the default), and a Mail one appears
	// (made before the rollback finished) and is held by the next hold.
	if _, err := pool.Exec(ctx, `DELETE FROM app_passwords WHERE name = 'Tablet mail'`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO app_passwords (user_id, name, token_hash) VALUES ($1, 'Desktop', $2)`, user, hash(4)); err != nil {
		t.Fatal(err)
	}
	add("Watch mail", hash(5), "mail")
	runScript(t, pool, holdSQL)
	if got := oldLookup(t, pool, hash(5)); got != "" {
		t.Fatalf("a Mail password made later is not held: %q", got)
	}

	runScript(t, pool, releaseSQL)
	for h, want := range map[byte]string{1: "Laptop", 2: "Phone mail", 3: "", 4: "Desktop", 5: "Watch mail"} {
		if got := oldLookup(t, pool, hash(h)); got != want {
			t.Errorf("after release, hash %02x: %q, want %q", h, got, want)
		}
	}
	if n := held(t, pool); n != 0 {
		t.Fatalf("%d still held after release", n)
	}
	runScript(t, pool, releaseSQL) // twice: nothing to do
}

// TestMailAppPasswordHoldBefore00171: on a database from before the
// scope there is no Mail password, and the hold does nothing.
func TestMailAppPasswordHoldBefore00171(t *testing.T) {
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
	runScript(t, pool, holdSQL)
	runScript(t, pool, releaseSQL)
}

// TestMailAppPasswordHoldBefore00196: on a database with Mail passwords
// but no app_password_holds the hold refuses and changes nothing (the
// real hashes would have nowhere to go); without Mail passwords it has
// nothing to do.
func TestMailAppPasswordHoldBefore00196(t *testing.T) {
	ctx := context.Background()
	pool := testenv.Postgres(t)
	p, version := provider(t, pool, "_app_password_holds.sql")
	if _, err := p.DownTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := p.Up(ctx); err != nil {
			t.Errorf("migrate up again: %v", err)
		}
	})
	runScript(t, pool, holdSQL) // no Mail password: nothing to do
	var user int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, webauthn_handle) VALUES ('hold2', 'x', decode(repeat('ce', 32), 'hex')) RETURNING id`).Scan(&user); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO app_passwords (user_id, name, token_hash, scope) VALUES ($1, 'Phone mail', $2, 'mail')`, user, hash(7)); err != nil {
		t.Fatal(err)
	}
	sql, err := os.ReadFile(holdSQL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, string(sql), pgx.QueryExecModeSimpleProtocol); err == nil || !strings.Contains(err.Error(), "00196") {
		t.Fatalf("hold without its table: %v", err)
	}
	if oldLookup(t, pool, hash(7)) != "Phone mail" {
		t.Fatal("the refused hold changed the password")
	}
}
