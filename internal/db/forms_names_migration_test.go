package db_test

import (
	"context"
	"testing"

	"hearth/internal/testenv"
)

// TestFormAnswersNamesMigration: the answers given before 00219 get their
// respondent's name from the account as it is now (the shown name, else
// the user name); an answer nobody signed in to give gets none, and the
// name stays when the account is deleted afterwards.
func TestFormAnswersNamesMigration(t *testing.T) {
	ctx := context.Background()
	pool := testenv.Postgres(t)
	p, version := provider(t, pool, "_form_answers_names.sql")
	if _, err := p.DownTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := p.Up(ctx); err != nil {
			t.Errorf("migrate up again: %v", err)
		}
	})
	user := func(name, shown string) int64 {
		t.Helper()
		var id int64
		if err := pool.QueryRow(ctx, `INSERT INTO users (username, display_name, password_hash, webauthn_handle)
			VALUES ($1::text, $2, 'x', sha256(convert_to($1::text, 'UTF8'))) RETURNING id`, name, shown).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	owner, ada, bo := user("fnowner", ""), user("fnada", "Ada Lovelace"), user("fnbo", "")
	var table, form int64
	if err := pool.QueryRow(ctx, `INSERT INTO tbl_tables (title, template, owner_id) VALUES ('Names', 'answers', $1) RETURNING id`, owner).Scan(&table); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO forms (table_id, token, title) VALUES ($1, 'names-migration-token', 'Names') RETURNING id`, table).Scan(&form); err != nil {
		t.Fatal(err)
	}
	answer := func(who *int64) int64 {
		t.Helper()
		var row int64
		if err := pool.QueryRow(ctx, `INSERT INTO tbl_rows (table_id, created_by) VALUES ($1, $2) RETURNING id`, table, who).Scan(&row); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO form_answers (row_id, form_id, respondent_id) VALUES ($1, $2, $3)`, row, form, who); err != nil {
			t.Fatal(err)
		}
		return row
	}
	byAda, byBo, byNobody := answer(&ada), answer(&bo), answer(nil)

	if _, err := p.UpTo(ctx, version); err != nil {
		t.Fatal(err)
	}
	name := func(row int64) *string {
		t.Helper()
		var n *string
		if err := pool.QueryRow(ctx, `SELECT respondent_name FROM form_answers WHERE row_id = $1`, row).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := name(byAda); n == nil || *n != "Ada Lovelace" {
		t.Fatalf("a shown name: %v", n)
	}
	if n := name(byBo); n == nil || *n != "fnbo" {
		t.Fatalf("no shown name, the user name: %v", n)
	}
	if n := name(byNobody); n != nil {
		t.Fatalf("an answer nobody signed in to give: %q", *n)
	}

	// The account goes: the answer and its name stay, the reference does not.
	if _, err := pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, ada); err != nil {
		t.Fatal(err)
	}
	var who *int64
	var n *string
	if err := pool.QueryRow(ctx, `SELECT respondent_id, respondent_name FROM form_answers WHERE row_id = $1`, byAda).Scan(&who, &n); err != nil {
		t.Fatal(err)
	}
	if who != nil || n == nil || *n != "Ada Lovelace" {
		t.Fatalf("after the account went: %v %v", who, n)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM forms WHERE id = $1`, form); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM tbl_tables WHERE id = $1`, table); err != nil {
		t.Fatal(err)
	}
}
