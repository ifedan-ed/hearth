package db_test

import (
	"context"
	"testing"

	"hearth/internal/testenv"
)

// TestPhotoImportTickGone: the retired Immich import's hourly job, failed
// with no handler as on live, goes with the migration; every other job,
// a recurring one among them, stays.
func TestPhotoImportTickGone(t *testing.T) {
	ctx := context.Background()
	pool := testenv.Postgres(t)
	p, version := provider(t, pool, "_photo_import_tick_gone.sql")
	if _, err := p.DownTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := p.Up(ctx); err != nil {
			t.Errorf("migrate up again: %v", err)
		}
	})
	var kept, gone int64
	if err := pool.QueryRow(ctx, `INSERT INTO jobs (kind, key, run_at, state, attempts, last_error, finished_at)
		VALUES ('photoimport.tick', 'recurring', now(), 'failed', 1, 'no handler for this kind', now()) RETURNING id`).Scan(&gone); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO jobs (kind, key, run_at) VALUES ('photos.catchup', 'recurring', now()) RETURNING id`).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM jobs WHERE id = $1`, kept) })
	if _, err := p.UpTo(ctx, version); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE kind = 'photoimport.tick'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("photoimport.tick rows left: %d %v", n, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE id = $1`, kept).Scan(&n); err != nil || n != 1 {
		t.Fatalf("another recurring job went too: %d %v", n, err)
	}
}
