package nightly

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"hearth/internal/jobs"
	"hearth/internal/secretbox"
	"hearth/internal/testenv"
)

// Off until set up; then due once a night, inside the night window, as
// backlog in its own lane; the key sealed, opening only for its own
// account and address; turned off again by removing it.
func TestNightly(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := context.Background()
	box, _ := secretbox.New(make([]byte, 32))
	night, _ := jobs.ParseHours("01:00-07:00", time.UTC)
	now := time.Date(2026, 11, 25, 2, 0, 0, 0, time.UTC)
	s := New(Deps{Pool: pool, Box: box, Jobs: jobs.New(pool, slog.Default(), 1), Log: slog.Default(), Night: night,
		Now: func() time.Time { return now }})
	s.Register()
	runs := func() int {
		var n int
		_ = pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE kind = 'photoimport.run' AND state = 'pending'`).Scan(&n)
		return n
	}
	// Nothing set up: nothing queued.
	if err := s.tick(ctx, nil); err != nil || runs() != 0 {
		t.Fatalf("queued with no source: %d (%v)", runs(), err)
	}
	var uid int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, webauthn_handle) VALUES ('nora', 'x', decode(repeat('cd', 32), 'hex')) RETURNING id`).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(ctx, uid, "https://photos.test", "the-key", true, false); err != nil {
		t.Fatal(err)
	}
	var sealed []byte
	_ = pool.QueryRow(ctx, `SELECT key_sealed FROM photo_import_sources`).Scan(&sealed)
	if string(sealed) == "the-key" || len(sealed) < 20 {
		t.Fatal("the key is not sealed")
	}
	if k, err := box.Open(sealed, sealContext(uid, "https://photos.test")); err != nil || string(k) != "the-key" {
		t.Errorf("the key does not open for its source: %v", err)
	}
	if _, err := box.Open(sealed, sealContext(uid+1, "https://photos.test")); err == nil {
		t.Error("the key opens for another account")
	}
	// By day: not due.
	now = time.Date(2026, 11, 25, 14, 0, 0, 0, time.UTC)
	if err := s.tick(ctx, nil); err != nil || runs() != 0 {
		t.Fatalf("queued by day: %d (%v)", runs(), err)
	}
	// At night: queued as backlog in its lane.
	now = time.Date(2026, 11, 26, 2, 0, 0, 0, time.UTC)
	if err := s.tick(ctx, nil); err != nil || runs() != 1 {
		t.Fatalf("not queued at night: %d (%v)", runs(), err)
	}
	var lane string
	var prio int
	_ = pool.QueryRow(ctx, `SELECT lane, priority FROM jobs WHERE kind = 'photoimport.run'`).Scan(&lane, &prio)
	if lane != "photos-import" || prio != jobs.PriorityBulk {
		t.Errorf("lane %q priority %d", lane, prio)
	}
	// Started an hour ago: not due again tonight.
	if _, err := pool.Exec(ctx, `DELETE FROM jobs WHERE kind = 'photoimport.run'`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE photo_import_sources SET last_started = $1`, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.tick(ctx, nil); err != nil || runs() != 0 {
		t.Fatalf("queued twice in a night: %d (%v)", runs(), err)
	}
	ss, err := s.List(ctx)
	if err != nil || len(ss) != 1 || ss[0].Username != "nora" || !ss[0].Albums || ss[0].People {
		t.Errorf("list %+v %v", ss, err)
	}
	if ok, err := s.Remove(ctx, uid); !ok || err != nil {
		t.Errorf("remove %v %v", ok, err)
	}
	now = now.Add(24 * time.Hour)
	if err := s.tick(ctx, nil); err != nil || runs() != 0 {
		t.Errorf("queued after it was turned off: %d", runs())
	}
}
