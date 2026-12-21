//go:build dbprobe

package probe

import (
	"strings"
	"testing"

	"hearth/internal/db"
	"hearth/internal/testenv"
)

// The profile table is per linked phone and mailbox. Isolate both versions
// with identical indexes, 10,000 accounts and 10,000 active profiles.
func TestProbeDeviceOwnership(t *testing.T) {
	ctx := t.Context()
	pool, _ := testenv.FreshDatabase(t)
	latest, err := db.LatestMigration()
	if err != nil {
		t.Fatal(err)
	}
	if err = db.MigrateTo(ctx, pool, latest); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	run := func(query string) {
		t.Helper()
		if _, err := tx.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	run(`SET LOCAL search_path = pg_temp, pg_catalog;
CREATE TEMP TABLE mail_accounts (LIKE public.mail_accounts INCLUDING ALL);
CREATE TEMP TABLE app_passwords (LIKE public.app_passwords INCLUDING ALL);
CREATE TEMP TABLE mail_provisioned (LIKE public.mail_provisioned INCLUDING ALL);
CREATE TEMP TABLE mail_device_passwords (LIKE public.mail_device_passwords INCLUDING ALL);
INSERT INTO mail_accounts (user_id, kind, auth, server, username, secret, owned)
SELECT n, 'jmap', 'password', 'https://mail.example.org', n || '@example.org', '\x00', true FROM generate_series(1,10000) n;
INSERT INTO app_passwords (user_id, name, token_hash)
SELECT id, 'Phone', sha256(id::text::bytea) FROM mail_accounts ORDER BY id;
INSERT INTO mail_provisioned (user_id, address, remote_id, assigned)
SELECT id, username, id::text, true FROM mail_accounts;
INSERT INTO mail_device_passwords (app_password_id, address, remote_account, credential_id)
SELECT id, username, id::text, 'old' FROM mail_accounts;
ANALYZE mail_accounts;
ANALYZE app_passwords;
ANALYZE mail_provisioned;
ANALYZE mail_device_passwords;`)
	plan := func(label, sql string) {
		t.Helper()
		rows, err := tx.Query(ctx, "EXPLAIN (ANALYZE, BUFFERS, TIMING OFF) "+sql)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(line, "Scan") || strings.Contains(line, "Execution Time") || strings.Contains(line, "Buffers:") {
				t.Log(label, line)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
	}
	plan("issue before", `INSERT INTO mail_device_passwords (app_password_id, address, remote_account, credential_id)
VALUES (5000, '5000@example.org', '5000', 'before') RETURNING *;`)
	plan("issue after", `INSERT INTO mail_device_passwords (app_password_id, address, remote_account, credential_id)
VALUES ((SELECT a.id FROM mail_accounts m JOIN app_passwords a ON a.user_id = m.user_id
         WHERE m.id = 5000 AND m.user_id = 5000 AND a.id = 5000
           AND m.auth = 'password' AND lower(m.username) = '5000@example.org'
           AND NOT EXISTS (SELECT 1 FROM mail_provisioned p WHERE p.address = '5000@example.org'
               AND (m.native OR m.owned) AND (p.user_id IS DISTINCT FROM m.user_id OR p.delete_at IS NOT NULL))
         FOR SHARE OF m, a), '5000@example.org', '5000', 'after') RETURNING *;`)
	run(`INSERT INTO mail_device_passwords (app_password_id, address, remote_account, credential_id)
VALUES (5001, '5000@example.org', '5000', 'current');`)
	plan("old lookup", `SELECT * FROM mail_device_passwords WHERE lower(address) = '5000@example.org' ORDER BY id;`)
	plan("detach", `UPDATE mail_device_passwords d SET app_password_id = NULL
WHERE lower(d.address) = '5000@example.org' AND NOT EXISTS (
    SELECT 1 FROM app_passwords a WHERE a.id = d.app_password_id AND a.user_id = 5001)
RETURNING *;`)
	var kept, detached int
	if err := tx.QueryRow(ctx, `SELECT count(*) FILTER(WHERE app_password_id=5001),count(*) FILTER(WHERE app_password_id IS NULL) FROM mail_device_passwords WHERE lower(address)='5000@example.org'`).Scan(&kept, &detached); err != nil || kept != 1 || detached != 3 {
		t.Fatal("one new password should survive, three old ones must be detached", kept, detached, err)
	}
}
