package db_test

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"hearth/internal/db"
)

// TestMigrateTogether: several instances starting on one empty database
// at once each run Migrate; every one succeeds and each migration is
// applied once. Seen to fail before Migrate held goose's session lock:
// two ran the intents' migration side by side and one stopped on "relation
// fs_moves does not exist".
func TestMigrateTogether(t *testing.T) {
	raw := os.Getenv("TEST_DATABASE_URL")
	if raw == "" {
		t.Skip("TEST_DATABASE_URL not set; run scripts/test.sh")
	}
	ctx := context.Background()
	admin, err := db.Open(ctx, raw, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	name := fmt.Sprintf("migrate_together_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)")
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	const n = 4
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pool, err := db.Open(ctx, u.String(), 4)
			if err != nil {
				errs[i] = err
				return
			}
			defer pool.Close()
			errs[i] = db.Migrate(ctx, pool)
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("instance %d: %v", i, err)
		}
	}
	check, err := db.Open(ctx, u.String(), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer check.Close()
	var dup int
	if err := check.QueryRow(ctx, `SELECT count(*) FROM (SELECT version_id FROM goose_db_version WHERE is_applied GROUP BY version_id HAVING count(*) > 1) d`).Scan(&dup); err != nil || dup != 0 {
		t.Fatalf("%d migrations applied more than once (%v)", dup, err)
	}
}
