package shares_test

import (
	"testing"
	"time"

	"hearth/internal/shares"
)

// TestChangesAtOnce: two changes of one share at the same moment both
// stay; a password just set is not taken off by a new limit.
func TestChangesAtOnce(t *testing.T) {
	e := newEnv(t, false)
	dan := e.user("dan", "user")
	e.write(dan, "/a.txt", "x")
	l, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/a.txt", Type: shares.TypeLink})
	if err != nil {
		t.Fatal(err)
	}
	// The row is held until both have read it and wait to write.
	tx, err := e.pool.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(e.ctx)
	if _, err := tx.Exec(e.ctx, "SELECT 1 FROM shares WHERE id = $1 FOR UPDATE", l.ID); err != nil {
		t.Fatal(err)
	}
	limit := int32(5)
	changes := []shares.Request{{Password: str("a long password")}, {DownloadLimit: &limit}}
	done := make(chan error, len(changes))
	for _, r := range changes {
		go func() {
			_, err := e.sh.Update(e.ctx, dan, l.ID, r)
			done <- err
		}()
	}
	time.Sleep(time.Second)
	if err := tx.Rollback(e.ctx); err != nil {
		t.Fatal(err)
	}
	for range changes {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	row, err := e.q.GetShare(e.ctx, l.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.PasswordHash == nil || row.DownloadLimit == nil || *row.DownloadLimit != 5 {
		t.Errorf("password kept: %v, limit: %v", row.PasswordHash != nil, row.DownloadLimit)
	}
}
