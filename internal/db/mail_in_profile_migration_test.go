package db_test

import (
	"context"
	"testing"

	"hearth/internal/testenv"
)

// TestMailInProfileOnMigration: mail in phone profiles becomes on by
// default. An install whose stored false was never touched (no save in
// the audit log ever had it on) is turned on; one where an admin once
// switched it on and later off keeps its off; a new row is on.
func TestMailInProfileOnMigration(t *testing.T) {
	ctx := context.Background()
	pool := testenv.Postgres(t)
	p, version := provider(t, pool, "_mail_in_profile_on.sql")
	down := func() {
		t.Helper()
		if _, err := p.DownTo(ctx, version-1); err != nil {
			t.Fatal(err)
		}
	}
	up := func() {
		t.Helper()
		if _, err := p.UpTo(ctx, version); err != nil {
			t.Fatal(err)
		}
	}
	stored := func() bool {
		t.Helper()
		var on bool
		if err := pool.QueryRow(ctx, `SELECT mail_in_profile FROM mail_provisioning`).Scan(&on); err != nil {
			t.Fatal(err)
		}
		return on
	}
	clear := func() {
		_, _ = pool.Exec(ctx, `DELETE FROM mail_provisioning`)
		_, _ = pool.Exec(ctx, `DELETE FROM audit_log WHERE action = 'admin.mail_provisioning_changed'`)
	}
	t.Cleanup(func() {
		clear()
		if _, err := p.Up(ctx); err != nil {
			t.Errorf("migrate up again: %v", err)
		}
	})
	saved := `INSERT INTO mail_provisioning (enabled, domain, pattern, quota_mb, retention_days, mail_in_profile)
		VALUES (true, 'example.org', 'first.last', 0, 30, false)`
	audit := `INSERT INTO audit_log (action, target_type, target_name, details) VALUES ('admin.mail_provisioning_changed', 'mail', 'example.org', $1::jsonb)`

	// Untouched: saved with the switch at its old default, never on.
	down()
	clear()
	if _, err := pool.Exec(ctx, saved); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, audit, `{"enabled": true, "mailInProfile": false}`); err != nil {
		t.Fatal(err)
	}
	up()
	if !stored() {
		t.Fatal("an untouched install stays off")
	}

	// An admin's choice: on once, then off again.
	down()
	clear()
	if _, err := pool.Exec(ctx, saved); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{`{"mailInProfile": true}`, `{"mailInProfile": false}`} {
		if _, err := pool.Exec(ctx, audit, d); err != nil {
			t.Fatal(err)
		}
	}
	up()
	if stored() {
		t.Fatal("an admin's off was turned on")
	}

	// A new row (a new install's first save) is on.
	clear()
	if _, err := pool.Exec(ctx, `INSERT INTO mail_provisioning (enabled, domain, pattern, quota_mb, retention_days)
		VALUES (false, 'example.org', 'first.last', 0, 30)`); err != nil {
		t.Fatal(err)
	}
	if !stored() {
		t.Fatal("a new row is off")
	}
}
