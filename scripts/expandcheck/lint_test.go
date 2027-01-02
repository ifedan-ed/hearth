package main

import (
	"strings"
	"testing"
)

// lintNew lints files as migrations new in this release, on top of a
// released one that made the tables they change.
func lintNew(t *testing.T, files ...string) []finding {
	t.Helper()
	base := []migration{{Name: "00001_base.sql", Version: 1, SQL: "-- +goose Up\nCREATE TABLE users (id bigint, name text, note text);\n"}}
	head := append([]migration{}, base...)
	for i, sql := range files {
		head = append(head, migration{Name: "0010" + string(rune('0'+i)) + "_new.sql", Version: int64(100 + i), SQL: sql})
	}
	return lint(diffReleases(base, head))
}

func reasons(fs []finding) string {
	var b strings.Builder
	for _, f := range fs {
		b.WriteString(f.String() + "\n")
	}
	return b.String()
}

// TestLintFlagsWhatBreaksThePreviousRelease: each destructive kind of
// statement is a finding, with its line.
func TestLintFlagsWhatBreaksThePreviousRelease(t *testing.T) {
	cases := map[string]string{
		"ALTER TABLE users DROP COLUMN note;":                             "drops column users.note",
		"ALTER TABLE users DROP note;":                                    "drops column users.note",
		"ALTER TABLE users RENAME COLUMN note TO notes;":                  "renames in users",
		"ALTER TABLE users RENAME TO people;":                             "renames in users",
		"ALTER TABLE users ALTER COLUMN name TYPE varchar(40);":           "changes the type of users.name",
		"ALTER TABLE users ALTER name SET DATA TYPE int USING 0;":         "changes the type of users.name",
		"ALTER TABLE users ALTER COLUMN name SET NOT NULL;":               "sets NOT NULL on users.name",
		"ALTER TABLE users ALTER COLUMN name DROP DEFAULT;":               "drops the default of users.name",
		"ALTER TABLE users ADD COLUMN email text NOT NULL;":               "adds users.email NOT NULL without a default",
		"ALTER TABLE users ADD CONSTRAINT n CHECK (name <> '');":          "adds a check constraint to users",
		"ALTER TABLE users ADD UNIQUE (name);":                            "adds a unique constraint to users",
		`ALTER TABLE "public"."users" ADD FOREIGN KEY (id) REFERENCES x;`: "adds a foreign key constraint to users",
		"CREATE UNIQUE INDEX users_name ON users (name);":                 "adds a unique index to users",
		"DROP TABLE users;":                            "drops table users",
		"DROP TABLE IF EXISTS a, users CASCADE;":       "drops table users",
		"DROP FUNCTION touch(bigint, text);":           "drops function touch",
		"DROP TRIGGER users_touch ON users;":           "drops trigger",
		"ALTER TYPE mood RENAME VALUE 'ok' TO 'fine';": "renames",
	}
	for sql, want := range cases {
		got := reasons(lintNew(t, "-- +goose Up\n-- a comment\n\n"+sql+"\n-- +goose Down\nSELECT 1;\n"))
		if !strings.Contains(got, want) {
			t.Errorf("%s\n  want a finding with %q, got:\n%s", sql, want, got)
		}
		if !strings.Contains(got, "00100_new.sql:4:") {
			t.Errorf("%s: finding not on line 4:\n%s", sql, got)
		}
	}
}

// TestLintLetsAdditiveChangesThrough: expanding is free, and so is
// anything done to what this same release created.
func TestLintLetsAdditiveChangesThrough(t *testing.T) {
	safe := []string{
		"ALTER TABLE users ADD COLUMN email text;",
		"ALTER TABLE users ADD COLUMN n int NOT NULL DEFAULT 0;",
		"ALTER TABLE users ADD COLUMN id2 bigint GENERATED ALWAYS AS IDENTITY NOT NULL;",
		"ALTER TABLE users ALTER COLUMN name SET DEFAULT 'x', ALTER COLUMN note DROP NOT NULL;",
		"ALTER TABLE users DROP CONSTRAINT users_name_check;",
		"ALTER TABLE users SET (autovacuum_vacuum_scale_factor = 0.01);",
		"CREATE INDEX users_name ON users (name);",
		"DROP INDEX users_name;",
		"CREATE TABLE things (id bigint NOT NULL, name text);\nALTER TABLE things DROP COLUMN name, ADD CONSTRAINT c CHECK (id > 0);\nCREATE UNIQUE INDEX t ON things (id);\nDROP TABLE things;",
		"ALTER TABLE users ADD COLUMN tmp text;\nALTER TABLE users RENAME COLUMN tmp TO tmp2;",
		"ALTER TABLE users ADD COLUMN tag text;\nALTER TABLE users ADD CONSTRAINT u UNIQUE (tag);",
		"CREATE FUNCTION f() RETURNS int LANGUAGE sql AS $$ DROP TABLE users; SELECT 1 $$;\nDROP FUNCTION f();",
		"UPDATE users SET note = 'DROP COLUMN name' WHERE id = 1;",
		"/* ALTER TABLE users DROP COLUMN note; */ SELECT 1;",
	}
	for _, sql := range safe {
		if got := lintNew(t, "-- +goose Up\n"+sql+"\n-- +goose Down\nDROP TABLE users;\n"); len(got) > 0 {
			t.Errorf("%s\n  flagged:\n%s", sql, reasons(got))
		}
	}
}

// TestLintSeesAcrossTheReleasesFiles: a table created by one new
// migration may be changed by the next.
func TestLintSeesAcrossTheReleasesFiles(t *testing.T) {
	got := lintNew(t, "-- +goose Up\nCREATE TABLE t (a int);\n", "-- +goose Up\nALTER TABLE t DROP COLUMN a;\n")
	if len(got) > 0 {
		t.Fatalf("flagged a table of this release:\n%s", reasons(got))
	}
}

// TestSafeMarker: a reasoned marker right above a statement lets that
// statement through and no other; one without a reason, or on a statement
// that breaks nothing, is a finding of its own.
func TestSafeMarker(t *testing.T) {
	ok := "-- +goose Up\n-- previous-release-safe: users.note unread since 00090, released 2026-12-01\nALTER TABLE users DROP COLUMN note;\nALTER TABLE users DROP COLUMN name;\n"
	got := reasons(lintNew(t, ok))
	if strings.Contains(got, "users.note") || !strings.Contains(got, "users.name") {
		t.Fatalf("the marker should cover its own statement only:\n%s", got)
	}
	// Separated by a blank line, a marker belongs to nothing.
	got = reasons(lintNew(t, "-- +goose Up\n-- previous-release-safe: reason\n\nALTER TABLE users DROP COLUMN note;\n"))
	if !strings.Contains(got, "users.note") {
		t.Fatalf("a marker above a blank line covered the statement:\n%s", got)
	}
	got = reasons(lintNew(t, "-- +goose Up\n-- previous-release-safe:\nALTER TABLE users DROP COLUMN note;\n"))
	if !strings.Contains(got, "needs its reason") {
		t.Fatalf("a marker without a reason passed:\n%s", got)
	}
	got = reasons(lintNew(t, "-- +goose Up\n-- previous-release-safe: why not\nALTER TABLE users ADD COLUMN x int;\n"))
	if !strings.Contains(got, "does not flag") {
		t.Fatalf("an unneeded marker passed:\n%s", got)
	}
}

// TestDeclaredBreak: a file that declares breaks-previous-release keeps
// its findings, marked accepted, and names itself as an exception.
func TestDeclaredBreak(t *testing.T) {
	sql := "-- +goose Up\n-- breaks-previous-release: the old sign-in table leaked hashes; old servers must stop first\nDROP TABLE users;\n"
	fs := lintNew(t, sql)
	if len(fs) != 1 || !fs[0].Accepted {
		t.Fatalf("want one accepted finding, got:\n%s", reasons(fs))
	}
	base := []migration{{Name: "00001_base.sql", SQL: "CREATE TABLE users (id int);"}}
	d := diffReleases(base, append(base, migration{Name: "00002_x.sql", SQL: sql}))
	if ex := declaredBreaks(d); len(ex) != 1 || !strings.Contains(ex[0], "old servers must stop first") {
		t.Fatalf("exceptions: %v", ex)
	}
	if fs := lintNew(t, "-- +goose Up\n-- breaks-previous-release:\nDROP TABLE users;\n"); !strings.Contains(reasons(fs), "needs its reason") {
		t.Fatalf("a declared break without a reason passed:\n%s", reasons(fs))
	}
}

// TestReleasedMigrationsStayAsTheyWere: a released file's statements may
// not change (its comments may), and a released file must not be missing.
func TestReleasedMigrationsStayAsTheyWere(t *testing.T) {
	base := []migration{
		{Name: "00001_a.sql", SQL: "-- +goose Up\n-- old words\nCREATE TABLE a (id int);\n"},
		{Name: "00002_b.sql", SQL: "-- +goose Up\nCREATE TABLE b (id int);\n"},
		{Name: "00003_c.sql", SQL: "-- +goose Up\nCREATE TABLE c (id int);\n"},
		{Name: "00004_d.sql", SQL: "-- +goose Up\nCREATE TABLE d (kind text CHECK (kind IN ('a', 'b')));\n"},
		{Name: "00005_e.sql", SQL: "-- +goose Up\nCREATE FUNCTION e() RETURNS int LANGUAGE sql AS $$ SELECT 1 $$;\n"},
		{Name: "00006_f.sql", SQL: "-- +goose Up\nCREATE TABLE f (kind text DEFAULT 'x');\n"},
	}
	head := []migration{
		{Name: "00001_a.sql", SQL: "-- +goose Up\n-- better words\nCREATE TABLE a (\n  id int\n);\n"},
		{Name: "00002_b.sql", SQL: "-- +goose Up\nCREATE TABLE b (id bigint);\n"},
		{Name: "00004_d.sql", SQL: "-- +goose Up\nCREATE TABLE d (kind text CHECK (kind IN ('a', 'b', 'c')));\n"},
		{Name: "00005_e.sql", SQL: "-- +goose Up\nCREATE FUNCTION e() RETURNS int LANGUAGE sql AS $$ SELECT 2 $$;\n"},
		{Name: "00006_f.sql", SQL: "-- +goose Up\nCREATE TABLE f (\n  kind text DEFAULT 'x' -- a word\n);\n"},
	}
	got := reasons(lint(diffReleases(base, head)))
	for _, name := range []string{"00004_d", "00005_e"} {
		if !strings.Contains(got, name+".sql:1: a released migration was changed") {
			t.Errorf("%s: a change inside a string or a body was not seen", name)
		}
	}
	if strings.Contains(got, "00001_a") || strings.Contains(got, "00006_f") || !strings.Contains(got, "00002_b.sql:1: a released migration was changed") ||
		!strings.Contains(got, "00003_c.sql:1: the previous release has this migration") {
		t.Fatalf("got:\n%s", got)
	}
}

// TestSplitStatements: quotes, dollar bodies, block comments and line
// numbers.
func TestSplitStatements(t *testing.T) {
	sql := "-- head\n\n-- mine\nSELECT 'a;b' ;\nCREATE FUNCTION f() AS $body$ x; y $body$;\n/* c;\n */ UPDATE x SET y = 1;"
	st := splitStatements(sql, 1)
	if len(st) != 3 {
		t.Fatalf("got %d statements: %+v", len(st), st)
	}
	if st[0].Text != "SELECT ''" || st[0].Line != 4 || len(st[0].Comments) != 1 || st[0].Comments[0] != "mine" {
		t.Errorf("first: %+v", st[0])
	}
	if st[1].Text != "CREATE FUNCTION F() AS $$" || st[1].Line != 5 {
		t.Errorf("second: %+v", st[1])
	}
	if st[2].Text != "UPDATE X SET Y = 1" || st[2].Line != 7 {
		t.Errorf("third: %+v", st[2])
	}
}
