package db_test

import (
	"context"
	"slices"
	"testing"

	"hearth/internal/testenv"
)

// What people chose in Customize before Home's layouts keeps its
// meaning: the order they gave, and, as hidden, the cards of the old
// dashboard they had left out. A section that came later is in neither
// list, so it shows. A person's own background goes with its columns.
func TestHomeLayoutMigration(t *testing.T) {
	ctx := context.Background()
	pool := testenv.Postgres(t)
	p, version := provider(t, pool, "_home_layout.sql")
	if _, err := p.DownTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := p.Up(ctx); err != nil {
			t.Errorf("migrate up again: %v", err)
		}
	})
	var all, none int64
	for name, id := range map[string]*int64{"all": &all, "none": &none} {
		if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, webauthn_handle) VALUES ($1::text, 'x', sha256(convert_to($1::text, 'UTF8'))) RETURNING id`, name).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	// One person put Tasks first and took Teams and Deck off; another
	// took everything off.
	if _, err := pool.Exec(ctx, `INSERT INTO dashboard_layouts (user_id, widgets) VALUES ($1, '{tasks,important-mail,upcoming-events,recent-files,notes}'), ($2, '{}')`, all, none); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	read := func(user int64) (order, hidden []string) {
		if err := pool.QueryRow(ctx, `SELECT widgets, hidden FROM dashboard_layouts WHERE user_id = $1`, user).Scan(&order, &hidden); err != nil {
			t.Fatal(err)
		}
		slices.Sort(hidden)
		return
	}
	if order, hidden := read(all); !slices.Equal(order, []string{"tasks", "important-mail", "upcoming-events", "recent-files", "notes"}) || !slices.Equal(hidden, []string{"deck", "teams"}) {
		t.Fatalf("order %v, hidden %v", order, hidden)
	}
	if _, hidden := read(none); len(hidden) != 7 {
		t.Fatalf("everything was off, hidden is %v", hidden)
	}
	// The setting's defaults: the instance opens on files, a person
	// follows it.
	var inst, mine string
	// (The one row, as the server puts it back when a test emptied it.)
	if _, err := pool.Exec(ctx, `INSERT INTO theming DEFAULT VALUES ON CONFLICT (id) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT home_layout FROM theming`).Scan(&inst); err != nil || inst != "files" {
		t.Fatalf("instance default %q %v", inst, err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO user_theming (user_id) VALUES ($1)`, all); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT home_layout FROM user_theming WHERE user_id = $1`, all).Scan(&mine); err != nil || mine != "instance" {
		t.Fatalf("personal default %q %v", mine, err)
	}
	var left int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_name = 'user_theming' AND column_name LIKE 'background%'`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("a person's background columns left: %d %v", left, err)
	}
}
