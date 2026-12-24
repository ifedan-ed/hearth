package lookback_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/lookback"
	"hearth/internal/testenv"
)

// A locked database refuses every change to every table but adding to the
// three logs, from any connection; what it is a copy of is read back.
func TestLock(t *testing.T) {
	pool, url := testenv.FreshDatabase(t)
	ctx := context.Background()
	if c, err := lookback.Read(ctx, pool); c != nil || err != nil {
		t.Fatalf("an ordinary database: %v, %v", c, err)
	}
	if err := lookback.Begin(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if _, err := lookback.Read(ctx, pool); err == nil {
		t.Fatal("a restore cut short was not refused")
	}
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if _, err := lookback.Read(ctx, pool); err == nil {
		t.Fatal("a restore cut short after the load was not refused")
	}
	// A row to change in a few tables, and settings as a server has them.
	if _, err := pool.Exec(ctx, `INSERT INTO users (username, password_hash, webauthn_handle) VALUES ('ada', 'x', sha256('ada'));
		INSERT INTO audit_log (actor_name, action) VALUES ('ada', 'signin.ok')`); err != nil {
		t.Fatal(err)
	}
	if err := lookback.Settle(ctx, pool); err != nil {
		t.Fatal(err)
	}
	taken := time.Date(2026, 12, 12, 3, 30, 0, 0, time.UTC)
	if err := lookback.Lock(ctx, pool, lookback.Copy{Run: "r1", Taken: taken}); err != nil {
		t.Fatal(err)
	}
	c, err := lookback.Read(ctx, pool)
	if err != nil || c.Run != "r1" || !c.Taken.Equal(taken) {
		t.Fatalf("%v, %v", c, err)
	}

	// Another connection, as an ordinary Hearth or psql would come.
	other, err := db.Open(ctx, url, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	rows, err := other.Query(ctx, `SELECT c.relname, (SELECT coalesce(string_agg(pg_get_triggerdef(g.oid), ';' ORDER BY g.tgname), '')
			FROM pg_trigger g WHERE g.tgrelid = c.oid AND g.tgname LIKE 'look_back%' AND g.tgenabled = 'O')
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p')`)
	if err != nil {
		t.Fatal(err)
	}
	defs := map[string]string{}
	for rows.Next() {
		var name, def string
		if err := rows.Scan(&name, &def); err != nil {
			t.Fatal(err)
		}
		defs[name] = def
	}
	if len(defs) < 200 {
		t.Fatalf("only %d tables", len(defs))
	}
	adding := map[string]bool{"audit_log": true, "audit_reads": true, "audit_anchors": true}
	for name, def := range defs {
		// (Postgres writes the events in an order of its own.)
		if !strings.Contains(def, "DELETE") || !strings.Contains(def, "TRUNCATE") ||
			!adding[name] && (!strings.Contains(def, "INSERT") || !strings.Contains(def, "UPDATE")) {
			t.Errorf("%s is open: %q", name, def)
		}
		if _, err := other.Exec(ctx, "TRUNCATE "+name+" CASCADE"); err == nil || !lookback.Refused(err) && !adding[name] {
			t.Errorf("TRUNCATE %s: %v", name, err)
		}
	}
	for _, s := range []string{
		"INSERT INTO users (username, password_hash, webauthn_handle) VALUES ('eve', 'x', sha256('eve'))", "UPDATE users SET display_name = 'Eve'", "DELETE FROM users",
		"INSERT INTO jobs (kind, run_at) VALUES ('x', now())", "UPDATE theming SET name = 'x'",
	} {
		if _, err := other.Exec(ctx, s); !lookback.Refused(err) {
			t.Errorf("%s: %v", s, err)
		}
	}
	if _, err := other.Exec(ctx, "SELECT set_config('hearth.audit_prune', 'on', false); DELETE FROM audit_log"); err == nil {
		t.Error("the audit log lost an entry")
	}
	// Reading settings makes the row there is not: it is, so it goes on.
	if err := store.New(other).EnsureTheming(ctx); err != nil {
		t.Errorf("reading settings: %v", err)
	}
	if err := lookback.Settle(ctx, other); err != nil {
		t.Errorf("settings not made before the copy was closed: %v", err)
	}
	if _, err := other.Exec(ctx, "INSERT INTO audit_log (actor_name, action) VALUES ('x', 'signin.ok')"); err != nil {
		t.Errorf("the audit log takes no entry: %v", err)
	}

	// Another schema than this program's is not started on.
	if _, err := pool.Exec(ctx, `ALTER TABLE goose_db_version DISABLE TRIGGER USER; DELETE FROM goose_db_version WHERE version_id = (SELECT max(version_id) FROM goose_db_version)`); err != nil {
		t.Fatal(err)
	}
	if _, err := lookback.Read(ctx, pool); err == nil || !strings.Contains(err.Error(), "schema") {
		t.Fatalf("an older schema: %v", err)
	}
}
