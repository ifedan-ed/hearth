package httpapi_test

import (
	"strings"
	"testing"
	"time"
)

// A change whose transaction is still open when an alert is sent is told
// with it, not lost.
func TestSpaceAlertTellsChangesWhileSending(t *testing.T) {
	w := newSpaceWorld(t)
	ctx, pool := t.Context(), w.e.app.Pool
	id := num(t, must(t, w.owner.do("POST", w.base+"/lists", map[string]any{"title": "Parts"}), 201).body, "id")
	must(t, w.visitor.do("PUT", w.base+"/alerts", map[string]any{"listId": id, "frequency": "daily"}), 204)
	must(t, w.member.do("POST", w.base+"/lists/"+itoa(id)+"/items", map[string]any{"data": map[string]any{"title": "Bolt"}}), 201)
	var alert int64
	if err := pool.QueryRow(ctx, "SELECT id FROM space_alerts WHERE list_id = $1", id).Scan(&alert); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "UPDATE space_alerts SET pending = pending || 'milo added Nut to Parts'::text WHERE id = $1", alert); err != nil {
		t.Fatal(err)
	}
	w.e.runJobs()
	if _, err := w.e.app.Jobs.Enqueue(ctx, "spaces.alert", "", map[string]int64{"id": alert}, time.Now()); err != nil {
		t.Fatal(err)
	}
	// The job is at the alert, waiting for the change.
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		var waiting bool
		if err := pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND query LIKE '%space_alerts%')").Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the alert was not sent")
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		raw := string(must(t, w.visitor.do("GET", "/api/v1/notifications", nil), 200).raw)
		if strings.Contains(raw, "Bolt") {
			if !strings.Contains(raw, "Nut") {
				t.Fatalf("the change made meanwhile is not told: %s", raw)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no notification: %s", raw)
		}
	}
}
