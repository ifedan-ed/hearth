// Command expandcheck is the expand-and-contract check's Go half
// (scripts/test-expand-contract.sh drives it; AGENTS.md, "Migrations:
// expand and contract"). A migration must leave the previous release
// working, because Kubernetes' migration Job and any rolling deploy run
// it while the previous release's servers still serve. This proves it
// three ways for the migrations a tree adds:
//
//	expandcheck new --base DIR --head DIR
//	    the migrations HEAD adds to BASE (both are migrations folders),
//	    one name a line; nothing when it adds none
//	expandcheck lint --base DIR --head DIR
//	    the destructive statements in those migrations (drops, renames,
//	    type changes, NOT NULL on a column the old code may leave out, a
//	    tightened constraint), released migrations changed, BASE's
//	    migrations missing from HEAD. Exit 1 on any finding.
//	expandcheck exceptions --base DIR --head DIR
//	    the new files that declare breaks-previous-release, with reasons
//	expandcheck createdb --admin URL --name NAME | dropdb --admin URL --name NAME
//	    a throwaway database on the test server; createdb prints its URL
//	expandcheck migrate --db URL
//	    this tree's migrations, exactly as `hearth migrate` applies them
//	expandcheck queries --old-src DIR --old-db URL --new-db URL
//	    every SQL statement the previous release's source sends, described
//	    and planned on its own schema and on the new one. Exit 1 when one
//	    fails or changes shape on the new schema.
//	expandcheck smoke --url URL --db URL --log FILE --openapi FILE --password-file FILE --out FILE
//	    drive a running server (the previous release's binary) and write
//	    what it saw as JSON
//	expandcheck compare --baseline FILE --candidate FILE
//	    what the candidate run did worse than the baseline. Exit 1 on any.
//	expandcheck freeport
//	    a free TCP port on 127.0.0.1, for the server under test
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/url"
	"os"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db"
)

func main() {
	if len(os.Args) < 2 {
		fail(fmt.Errorf("usage: expandcheck new|lint|exceptions|createdb|dropdb|migrate|queries|smoke|compare|freeport ... (see main.go)"))
	}
	cmd, args := os.Args[1], os.Args[2:]
	fl := flag.NewFlagSet(cmd, flag.ExitOnError)
	str := func(name, usage string) *string { return fl.String(name, "", usage) }
	var run func() (bool, error)
	switch cmd {
	case "new", "lint", "exceptions":
		base, head := str("base", "the previous release's migrations folder"), str("head", "this tree's migrations folder")
		run = func() (bool, error) { return releaseCommand(cmd, need(base, "base"), need(head, "head")) }
	case "createdb", "dropdb":
		admin, name := str("admin", "a superuser URL of the test server"), str("name", "the database's name")
		run = func() (bool, error) { return true, database(cmd, need(admin, "admin"), need(name, "name")) }
	case "migrate":
		u := str("db", "the database to migrate")
		run = func() (bool, error) { return true, migrate(need(u, "db")) }
	case "queries":
		src, oldDB, newDB := str("old-src", "the previous release's source tree"), str("old-db", "a database on its schema"), str("new-db", "a database on this tree's schema")
		run = func() (bool, error) {
			return queriesCommand(need(src, "old-src"), need(oldDB, "old-db"), need(newDB, "new-db"))
		}
	case "smoke":
		u, d, log, spec := str("url", "the server's address"), str("db", "the server's database"),
			str("log", "the server's log file"), str("openapi", "the server binary's own OpenAPI document")
		pwFile, out := str("password-file", "the accounts' password"), str("out", "where to write the result")
		run = func() (bool, error) {
			c := smokeConfig{URL: need(u, "url"), DB: need(d, "db"), Log: need(log, "log"), OpenAPI: need(spec, "openapi")}
			pw, err := os.ReadFile(need(pwFile, "password-file"))
			if err != nil {
				return false, err
			}
			c.Password = strings.TrimSpace(string(pw))
			return smokeCommand(c, need(out, "out"))
		}
	case "compare":
		base, cand := str("baseline", "the run on the previous release's schema"), str("candidate", "the run on the new schema")
		run = func() (bool, error) { return compareCommand(need(base, "baseline"), need(cand, "candidate")) }
	case "freeport":
		run = freePort
	default:
		fail(fmt.Errorf("unknown command %q", cmd))
	}
	_ = fl.Parse(args)
	ok, err := run()
	if err != nil {
		fail(err)
	}
	if !ok {
		os.Exit(1)
	}
}

// need returns a flag's value, stopping when it was not given: every
// setting is explicit, none has a default.
func need(v *string, name string) string {
	if *v == "" {
		fail(fmt.Errorf("-%s is required", name))
	}
	return *v
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "expandcheck:", err)
	os.Exit(2)
}

// releaseCommand is new, lint and exceptions: they read the same two
// folders.
func releaseCommand(cmd, baseDir, headDir string) (bool, error) {
	base, err := readMigrations(baseDir)
	if err != nil {
		return false, err
	}
	head, err := readMigrations(headDir)
	if err != nil {
		return false, err
	}
	d := diffReleases(base, head)
	switch cmd {
	case "new":
		for _, m := range d.New {
			fmt.Println(m.Name)
		}
		return true, nil
	case "exceptions":
		for _, e := range declaredBreaks(d) {
			fmt.Println(e)
		}
		return true, nil
	}
	ok := true
	for _, f := range lint(d) {
		fmt.Println(f)
		ok = ok && f.Accepted
	}
	return ok, nil
}

var dbName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

// database makes or drops a throwaway database next to the one admin
// names; createdb prints the new database's URL.
func database(cmd, admin, name string) error {
	if !dbName.MatchString(name) {
		return fmt.Errorf("database name %q: lower-case letters, digits and _ only", name)
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	if cmd == "dropdb" {
		_, err = conn.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		return err
	}
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		return err
	}
	u, err := url.Parse(admin)
	if err != nil {
		return err
	}
	u.Path = "/" + name
	fmt.Println(u.String())
	return nil
}

// migrate applies this tree's migrations with internal/db's Migrate, the
// function `hearth migrate` calls, so the new schema is built exactly as
// a deploy builds it, without building the server.
func migrate(dbURL string) error {
	ctx := context.Background()
	pool, err := db.Open(ctx, dbURL, 2)
	if err != nil {
		return err
	}
	defer pool.Close()
	return db.Migrate(ctx, pool)
}

func queriesCommand(src, oldURL, newURL string) (bool, error) {
	qs, err := extractQueries(src)
	if err != nil {
		return false, err
	}
	ctx := context.Background()
	oldConn, err := pgx.Connect(ctx, oldURL)
	if err != nil {
		return false, err
	}
	defer oldConn.Close(ctx)
	newConn, err := pgx.Connect(ctx, newURL)
	if err != nil {
		return false, err
	}
	defer newConn.Close(ctx)
	r, err := compareQueries(ctx, oldConn, newConn, qs)
	if err != nil {
		return false, err
	}
	fmt.Printf("queries: %d statements of the previous release found, %d checked on both schemas, %d not describable on its own schema either\n",
		len(qs), r.Checked, r.Unplanned)
	for _, b := range r.Breaks {
		fmt.Printf("%s: %s\n    %s\n", b.Where, b.Reason, b.SQL)
	}
	return len(r.Breaks) == 0, nil
}

func smokeCommand(c smokeConfig, out string) (bool, error) {
	r, err := runSmoke(context.Background(), c)
	if err != nil {
		return false, err
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return false, err
	}
	fmt.Printf("smoke: %d steps, %d GETs, %d timed jobs, %d database errors in the log\n", len(r.Steps), len(r.Gets), len(r.Jobs), len(r.LogErrors))
	return true, os.WriteFile(out, b, 0o644)
}

// freePort prints a port the kernel picks: never a fixed one another
// run on the machine may hold.
func freePort() (bool, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return false, err
	}
	defer l.Close()
	fmt.Println(l.Addr().(*net.TCPAddr).Port)
	return true, nil
}

func compareCommand(baseFile, candFile string) (bool, error) {
	var base, cand smokeResult
	for f, r := range map[string]*smokeResult{baseFile: &base, candFile: &cand} {
		b, err := os.ReadFile(f)
		if err != nil {
			return false, err
		}
		if err := json.Unmarshal(b, r); err != nil {
			return false, fmt.Errorf("%s: %w", f, err)
		}
	}
	diffs := compareSmoke(base, cand)
	for _, d := range diffs {
		fmt.Println(d)
	}
	return len(diffs) == 0, nil
}
