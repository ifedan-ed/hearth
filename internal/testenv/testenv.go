// Package testenv gives integration tests the real services: a migrated,
// emptied Postgres and an emptied Valkey. Never stand-ins: the constraints,
// triggers and expiry under test are the real ones.
//
// TEST_DATABASE_URL and TEST_VALKEY_URL point at throwaway servers
// (scripts/test.sh starts them; CI has them as service containers). A test
// without them is skipped with a message, never run against something else.
// Tests that use them must not run in parallel with each other.
package testenv

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"os"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/valkey-io/valkey-go"

	"hearth/internal/db"
	"hearth/internal/kv"
)

var (
	pgOnce sync.Once
	pool   *pgxpool.Pool
	pgErr  error
	kvOnce sync.Once
	kvc    valkey.Client
	kvErr  error
)

// Postgres returns the shared pool with every table emptied.
func Postgres(t testing.TB) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set; run scripts/test.sh")
	}
	pgOnce.Do(func() {
		ctx := context.Background()
		pool, pgErr = db.Open(ctx, url, 10)
		if pgErr == nil {
			pgErr = db.Migrate(ctx, pool)
		}
	})
	if pgErr != nil {
		t.Fatalf("test database: %v", pgErr)
	}
	if err := empty(context.Background()); err != nil {
		t.Fatalf("emptying the test database: %v", err)
	}
	return pool
}

// empty clears every table. The audit log refuses TRUNCATE (migration
// 00002); session_replication_role = replica turns its triggers off for this
// one connection, which needs the superuser only a throwaway test database
// runs as. The server's own role never has it.
func empty(ctx context.Context) error {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	_, err = conn.Exec(ctx, `SET session_replication_role = replica;
		DO $$ DECLARE t text; BEGIN
			SELECT string_agg(format('%I', tablename), ', ') INTO t FROM pg_tables
			WHERE schemaname = 'public' AND tablename <> 'goose_db_version';
			IF t IS NOT NULL THEN EXECUTE 'TRUNCATE ' || t || ' RESTART IDENTITY CASCADE'; END IF;
		END $$;
		SET session_replication_role = origin;`)
	return err
}

// Valkey returns the shared client with its database emptied.
func Valkey(t testing.TB) valkey.Client {
	t.Helper()
	url := os.Getenv("TEST_VALKEY_URL")
	if url == "" {
		t.Skip("TEST_VALKEY_URL not set; run scripts/test.sh")
	}
	kvOnce.Do(func() { kvc, kvErr = kv.Open(context.Background(), url) })
	if kvErr != nil {
		t.Fatalf("test valkey: %v", kvErr)
	}
	if err := kvc.Do(context.Background(), kvc.B().Flushdb().Build()).Error(); err != nil {
		t.Fatalf("emptying test valkey: %v", err)
	}
	return kvc
}

// FreshDatabase makes a new, empty database (no schema) on the test
// server, for tests that restore into a database of their own (a backup's
// restore, internal/backup), and drops it when the test ends. It needs
// the test server's superuser, as the rest of this package does.
func FreshDatabase(t testing.TB) (*pgxpool.Pool, string) {
	t.Helper()
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		t.Skip("TEST_DATABASE_URL not set; run scripts/test.sh")
	}
	ctx := context.Background()
	// Its own connection: Postgres(t) would empty the shared database the
	// test may already have filled.
	admin, err := db.Open(ctx, base, 2)
	if err != nil {
		t.Fatal(err)
	}
	var b [6]byte
	_, _ = rand.Read(b[:])
	name := "hearth_fresh_" + hex.EncodeToString(b[:])
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("creating %s: %v", name, err)
	}
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	p, err := db.Open(ctx, u.String(), 10)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		p.Close()
		if _, err := admin.Exec(context.Background(), "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)"); err != nil {
			t.Errorf("dropping %s: %v", name, err)
		}
		admin.Close()
	})
	return p, u.String()
}
