package db_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"hearth/internal/testenv"
)

// TestIntentsMigration: the migration that replaces the folder-move
// hotfix's record of renames (fs_moves) by the intents refuses, whole,
// while fs_moves has a row (the schema stays where it was, fs_moves with
// its row, no fs_intents), goes through once it is empty, and goes back
// down to fs_moves without intents.
func TestIntentsMigration(t *testing.T) {
	ctx := context.Background()
	pool := testenv.Postgres(t)
	p, version := provider(t, pool, "_fs_intents.sql")
	if _, err := p.DownTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, `DELETE FROM fs_moves`); err != nil && !isUndefinedTable(err) {
			t.Error(err)
		}
		if _, err := p.Up(ctx); err != nil {
			t.Errorf("migrate up again: %v", err)
		}
	})
	exists := func(rel string) bool {
		t.Helper()
		var ok bool
		if err := pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, rel).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	current := func() int64 {
		t.Helper()
		v, err := p.GetDBVersion(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	before := current()
	if _, err := pool.Exec(ctx, `INSERT INTO fs_moves (from_key, from_path, to_key, to_path) VALUES ('home:1', 'a', 'home:1', 'b')`); err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, version); err == nil {
		t.Fatal("the migration went through with a rename left in fs_moves")
	}
	if v := current(); v != before || !exists("fs_moves") || exists("fs_intents") {
		t.Fatalf("after the refusal: version %d (want %d), fs_moves %v, fs_intents %v", v, before, exists("fs_moves"), exists("fs_intents"))
	}
	if _, err := pool.Exec(ctx, `DELETE FROM fs_moves`); err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, version); err != nil {
		t.Fatalf("with fs_moves empty: %v", err)
	}
	if exists("fs_moves") || !exists("fs_intents") {
		t.Fatal("up: fs_moves still there or no fs_intents")
	}
	if _, err := p.DownTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	if !exists("fs_moves") || exists("fs_intents") {
		t.Fatal("down: no fs_moves or fs_intents left")
	}
}

// isUndefinedTable: Postgres says the table does not exist (42P01).
func isUndefinedTable(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "42P01"
}
