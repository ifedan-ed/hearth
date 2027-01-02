package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"hearth/internal/testenv"
)

// TestExtractQueries: sqlc's constants, literals and package constants
// passed to Exec, Query, QueryRow and Queue, and a CopyFrom as its INSERT;
// not test files, not SQL built at run time, not LISTEN.
func TestExtractQueries(t *testing.T) {
	root := t.TempDir()
	write := func(rel, src string) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("internal/db/store/a.sql.go", "package store\nconst getA = `-- name: GetA :one\nSELECT id FROM a WHERE id = $1\n`\n"+
		"func (q *Queries) C() { q.db.CopyFrom(ctx, []string{\"rows\"}, []string{\"a\", \"b\"}, src) }\n")
	write("internal/x/x.go", "package x\nconst del = `DELETE FROM a WHERE id = $1`\n"+
		"func f() {\n pool.Exec(ctx, \"UPDATE a SET n = n + 1\")\n pool.QueryRow(ctx, del, 1)\n b.Queue(`INSERT INTO a (id) VALUES ($1)`, 1)\n"+
		" pool.Exec(ctx, \"LISTEN x\")\n pool.Exec(ctx, fmt.Sprintf(\"DROP TABLE %s\", t))\n}\n")
	write("cmd/hearth/main.go", "package main\nfunc main() {}\n")
	write("internal/x/x_test.go", "package x\nfunc g() { pool.Exec(ctx, \"SELECT 1 FROM test_only\") }\n")
	qs, err := extractQueries(root)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, q := range qs {
		got = append(got, strings.TrimSpace(q.SQL))
	}
	all := strings.Join(got, "\n")
	for _, want := range []string{"SELECT id FROM a WHERE id = $1", "INSERT INTO rows (a, b) VALUES ($1, $2)", "UPDATE a SET n = n + 1",
		"DELETE FROM a WHERE id = $1", "INSERT INTO a (id) VALUES ($1)"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in:\n%s", want, all)
		}
	}
	for _, not := range []string{"test_only", "LISTEN", "DROP"} {
		if strings.Contains(all, not) {
			t.Errorf("should not have %q:\n%s", not, all)
		}
	}
	if len(qs) != 5 {
		t.Errorf("want 5 statements, got %d:\n%s", len(qs), all)
	}
}

// TestCompareQueries: on two real schemas, every way an expand-only
// change leaves the old statements alone and every way a contract breaks
// them (a dropped or renamed column, a type change, a lost ON CONFLICT
// index, a new required column) is told apart.
func TestCompareQueries(t *testing.T) {
	ctx := context.Background()
	schema := func(sql string) *pgx.Conn {
		_, u := testenv.FreshDatabase(t)
		c, err := pgx.Connect(ctx, u)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close(context.Background()) })
		if _, err := c.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
		return c
	}
	const old = `CREATE TABLE a (id bigint PRIMARY KEY, name text, n int NOT NULL DEFAULT 0, k text);
		CREATE UNIQUE INDEX a_k ON a (k);`
	oldConn := schema(old)
	qs := []query{
		{Where: "name", SQL: "SELECT name FROM a WHERE id = $1"},
		{Where: "count", SQL: "SELECT n FROM a WHERE id = $1"},
		{Where: "upsert", SQL: "INSERT INTO a (id, k) VALUES ($1, $2) ON CONFLICT (k) DO NOTHING"},
		{Where: "insert", SQL: "INSERT INTO a (id, name) VALUES ($1, $2)"},
		{Where: "two", SQL: "SELECT 1; SELECT 2"},
	}

	// Expand: new columns and tables, a new index. Nothing breaks.
	expand := schema(old + `ALTER TABLE a ADD COLUMN email text, ADD COLUMN m int NOT NULL DEFAULT 1; CREATE TABLE b (id int NOT NULL);`)
	r, err := compareQueries(ctx, oldConn, expand, qs)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Breaks) != 0 || r.Checked != 4 || r.Unplanned != 1 {
		t.Fatalf("expand: %+v", r)
	}

	// Contract too early: each statement breaks in its own way.
	contract := schema(`CREATE TABLE a (id bigint PRIMARY KEY, full_name text, n bigint NOT NULL DEFAULT 0, k text, email text NOT NULL);`)
	r, err = compareQueries(ctx, oldConn, contract, qs)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"name":   "fails on the new schema: column \"name\" does not exist",
		"count":  "its result changes",
		"upsert": "cannot be planned on the new schema: there is no unique or exclusion constraint matching the ON CONFLICT specification",
		"insert": "fails on the new schema",
	}
	got := map[string]string{}
	for _, b := range r.Breaks {
		got[b.Where] = b.Reason
	}
	for where, w := range want {
		if !strings.Contains(got[where], w) {
			t.Errorf("%s: want %q, got %q", where, w, got[where])
		}
	}

	// A required column the old INSERT leaves out.
	required := schema(old + `ALTER TABLE a ADD COLUMN email text NOT NULL;`)
	r, err = compareQueries(ctx, oldConn, required, qs[3:4])
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Breaks) != 1 || !strings.Contains(r.Breaks[0].Reason, "requires: email") {
		t.Fatalf("required column: %+v", r)
	}
}

// TestCompareSmoke: only what the new schema made worse counts, and a
// baseline that fails means the smoke itself needs fixing.
func TestCompareSmoke(t *testing.T) {
	base := smokeResult{
		Steps:     map[string]int{"upload": 201, "list": 207},
		Gets:      map[string]int{"alice /a": 200, "alice /b": 502, "alice /c": 404},
		Jobs:      map[string]string{"trash": "done", "mail": "error: no server"},
		LogErrors: []string{"x: ERROR: y (SQLSTATE #)"},
	}
	same := smokeResult{Steps: base.Steps, Gets: base.Gets, Jobs: base.Jobs, LogErrors: base.LogErrors}
	if d := compareSmoke(base, same); len(d) != 0 {
		t.Fatalf("identical runs: %v", d)
	}
	worse := smokeResult{
		Steps:     map[string]int{"upload": 500, "list": 207},
		Gets:      map[string]int{"alice /a": 500, "alice /b": 502, "alice /c": 200},
		Jobs:      map[string]string{"trash": "error: column \"x\" does not exist (SQLSTATE #)", "mail": "error: no server"},
		LogErrors: []string{"x: ERROR: y (SQLSTATE #)", "list: column \"name\" does not exist (SQLSTATE #)"},
	}
	d := strings.Join(compareSmoke(base, worse), "\n")
	for _, w := range []string{`step "upload": 201`, "GET alice /a: 200", "job trash", `log: list: column "name"`} {
		if !strings.Contains(d, w) {
			t.Errorf("missing %q in:\n%s", w, d)
		}
	}
	for _, not := range []string{"alice /b", "alice /c", "job mail"} {
		if strings.Contains(d, not) {
			t.Errorf("should not report %q:\n%s", not, d)
		}
	}
	broken := smokeResult{Steps: map[string]int{"upload": 401}}
	if d := compareSmoke(broken, broken); len(d) != 1 || !strings.Contains(d[0], "the smoke needs fixing") {
		t.Fatalf("a failing baseline: %v", d)
	}
	idle := smokeResult{Jobs: map[string]string{"trash": notRun, "mail": "done"}}
	if d := compareSmoke(idle, idle); len(d) != 1 || !strings.Contains(d[0], "job trash") {
		t.Fatalf("a timed job that ran in neither: %v", d)
	}
}

// TestJobOutcome: a job still running when the wait ends has not passed,
// though its attempt is counted already.
func TestJobOutcome(t *testing.T) {
	for _, c := range []struct {
		state    string
		attempts int
		lastErr  string
		want     string
	}{
		{"done", 1, "", "done"},
		{"running", 1, "", notRun},
		{"pending", 0, "", notRun},
		{"pending", 1, "", "done"},
		{"pending", 1, "no column 7", "error: no column #"},
		{"failed", 5, "no column 7", "error: no column #"},
	} {
		if got := jobOutcome(c.state, c.attempts, c.lastErr); got != c.want {
			t.Errorf("%s after %d: %q, want %q", c.state, c.attempts, got, c.want)
		}
	}
}
