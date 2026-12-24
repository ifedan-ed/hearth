// Command resetdb empties a throwaway test database and Valkey before an
// end-to-end run (scripts/e2e-server.sh). It refuses anything that is not
// on localhost or a CI service name, so it cannot be pointed at a live
// server by mistake. With DATABASE it makes that database anew beside
// POSTGRES_URL's, which it leaves alone (scripts/e2e-look-back.sh).
package main

import (
	"context"
	"fmt"
	"net/url"
	"os"

	"github.com/jackc/pgx/v5"

	"hearth/internal/kv"
)

func main() {
	if len(os.Args) != 3 && len(os.Args) != 4 {
		fail(fmt.Errorf("usage: resetdb POSTGRES_URL VALKEY_URL [DATABASE]"))
	}
	for _, raw := range os.Args[1:3] {
		u, err := url.Parse(raw)
		if err != nil {
			fail(err)
		}
		switch u.Hostname() {
		case "127.0.0.1", "localhost", "postgres", "valkey":
		default:
			fail(fmt.Errorf("refusing to reset %s: not a local test service", u.Hostname()))
		}
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, os.Args[1])
	if err != nil {
		fail(err)
	}
	reset := []string{"DROP SCHEMA public CASCADE; CREATE SCHEMA public"}
	if len(os.Args) == 4 {
		name := pgx.Identifier{os.Args[3]}.Sanitize()
		reset = []string{"DROP DATABASE IF EXISTS " + name + " WITH (FORCE)", "CREATE DATABASE " + name}
	}
	for _, s := range reset {
		if _, err := conn.Exec(ctx, s); err != nil {
			fail(err)
		}
	}
	conn.Close(ctx)
	c, err := kv.Open(ctx, os.Args[2])
	if err != nil {
		fail(err)
	}
	defer c.Close()
	if err := c.Do(ctx, c.B().Flushdb().Build()).Error(); err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "resetdb:", err)
	os.Exit(1)
}
