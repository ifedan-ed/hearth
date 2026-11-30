package db_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"

	"hearth/internal/testenv"
)

// TestRetireAppMenuMigration takes an instance and two people who had
// chosen an app menu, with their own order of the apps, through the
// migration that retires the choice: the columns go, each person's order
// and hidden apps are exactly as they were, and going back brings the
// columns with their defaults (the choices themselves are not kept).
func TestRetireAppMenuMigration(t *testing.T) {
	ctx := context.Background()
	pool := testenv.Postgres(t)
	p, version := provider(t, pool, "_retire_app_menu.sql")
	if _, err := p.DownTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := p.Up(ctx); err != nil {
			t.Errorf("migrate up again: %v", err)
		}
	})
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	columns := func() int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE column_name = 'app_menu' AND table_name IN ('theming', 'user_theming')`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if columns() != 2 {
		t.Fatalf("before the migration: %d app_menu columns, want 2", columns())
	}
	// The instance's row, as it is or made here (the test database may
	// hold none); put back as it was at the end.
	var had bool
	var wasOrder, wasHidden []string
	if err := pool.QueryRow(ctx, `SELECT true, app_order, app_hidden FROM theming`).Scan(&had, &wasOrder, &wasHidden); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if had {
			exec(`UPDATE theming SET app_order = $1, app_hidden = $2`, wasOrder, wasHidden)
		} else {
			exec(`DELETE FROM theming`)
		}
	})
	exec(`INSERT INTO theming (app_menu, app_order, app_hidden) VALUES ('menu', '{files,mail}', '{teams}')
		ON CONFLICT (id) DO UPDATE SET app_menu = excluded.app_menu, app_order = excluded.app_order, app_hidden = excluded.app_hidden`)
	var ada, ben int64
	for name, id := range map[string]*int64{"ada": &ada, "ben": &ben} {
		if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, webauthn_handle) VALUES ($1::text, 'x', sha256(convert_to($1::text, 'UTF8'))) RETURNING id`, name).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO user_theming (user_id, theme, app_menu, app_custom, app_order, app_hidden) VALUES ($1, 'dark', 'icons', true, '{notes,home}', '{mail}')`, ada)
	exec(`INSERT INTO user_theming (user_id, app_menu) VALUES ($1, 'menu')`, ben)

	if _, err := p.UpTo(ctx, version); err != nil {
		t.Fatal(err)
	}
	if columns() != 0 {
		t.Fatalf("after the migration: %d app_menu columns left", columns())
	}
	// What people arranged is untouched.
	var theme, order, hidden string
	var custom bool
	if err := pool.QueryRow(ctx, `SELECT theme, app_custom, app_order::text, app_hidden::text FROM user_theming WHERE user_id = $1`, ada).Scan(&theme, &custom, &order, &hidden); err != nil {
		t.Fatal(err)
	}
	if theme != "dark" || !custom || order != "{notes,home}" || hidden != "{mail}" {
		t.Fatalf("a person's theming changed: %s %v %s %s", theme, custom, order, hidden)
	}
	if err := pool.QueryRow(ctx, `SELECT app_order::text, app_hidden::text FROM theming`).Scan(&order, &hidden); err != nil {
		t.Fatal(err)
	}
	if order != "{files,mail}" || hidden != "{teams}" {
		t.Fatalf("the admins' order changed: %s %s", order, hidden)
	}

	// Back: the columns return with their defaults.
	if _, err := p.DownTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	var instance, mine string
	if err := pool.QueryRow(ctx, `SELECT app_menu FROM theming`).Scan(&instance); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT app_menu FROM user_theming WHERE user_id = $1`, ben).Scan(&mine); err != nil {
		t.Fatal(err)
	}
	if instance != "icons" || mine != "instance" {
		t.Fatalf("going back: instance %q, person %q", instance, mine)
	}
	exec(`DELETE FROM users WHERE id IN ($1, $2)`, ada, ben)
}
