//go:build dbprobe

package probe

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/testenv"
)

// TestProbeConferenceOccurrences times migration 250, plain Talk before
// and after, and each scheduled command on 100,000 occurrence receipts.
func TestProbeConferenceOccurrences(t *testing.T) {
	ctx := t.Context()
	pool, _ := testenv.FreshDatabase(t)
	if err := db.MigrateTo(ctx, pool, 249); err != nil {
		t.Fatal(err)
	}
	fillAccounts(t, pool)
	exec(t, pool, scaleFixture(t, "conference_connections"))
	legacy, rest, migration := strings.Cut(scaleFixture(t, "conference_occurrences"), "-- Apply migration 250 here in TestProbeConferenceOccurrences.")
	active, queued, backlog := strings.Cut(rest, "-- Queue work here after measuring idle ConferenceClaim.")
	if !migration || !backlog {
		t.Fatal("missing conference fixture boundary")
	}
	exec(t, pool, legacy)
	exec(t, pool, "VACUUM (ANALYZE) talk_meetings")
	r := &probeRead{Pool: pool}
	q := store.New(r)
	indexed := []string{"conference_occurrences", "talk_meetings", "conference_connections"}
	const old = "l000000000000000000001"
	// Use a single SQL shape across the change to talk_meetings.*.
	plain := func(phase string) {
		t.Helper()
		r.sql, r.args = `SELECT m.*,coalesce(u.display_name,'')::text,coalesce(u.username,'')::text
			FROM talk_meetings m LEFT JOIN users u ON u.id=m.owner_id WHERE m.token=$1`, []any{old}
		r.measure(t, "TalkMeetingByToken "+phase, indexed...)
		r.sql = `UPDATE talk_meetings SET title='Revised' WHERE token=$1 AND ended_at IS NULL RETURNING *`
		r.measure(t, "Talk title change "+phase, indexed...)
		r.sql = `UPDATE talk_meetings SET ended_at=now(), room_id=NULL WHERE token=$1 AND ended_at IS NULL`
		r.measure(t, "Talk end "+phase, indexed...)
	}
	plain("before 250")
	start := time.Now()
	if err := db.MigrateTo(ctx, pool, 250); err != nil {
		t.Fatal(err)
	}
	t.Logf("migration 00250 through commit on 100,000 Talk links took %s", time.Since(start).Round(time.Millisecond))
	plain("after 250")
	var count int64
	err := pool.QueryRow(ctx, `SELECT count(*) FROM talk_meetings WHERE conference_provider IS NULL
		AND conference_connection_id IS NULL AND conference_revision IS NULL`).Scan(&count)
	if err != nil || count != 100000 {
		t.Fatalf("untouched links %d: %v", count, err)
	}
	exec(t, pool, active)
	exec(t, pool, "VACUUM (ANALYZE) conference_occurrences, talk_meetings")
	token := "q000000000000000000001"
	var access store.ConferenceAccessParams
	err = pool.QueryRow(ctx, `SELECT id,owner_id,conference_provider,conference_connection_id,conference_revision
		FROM talk_meetings WHERE token=$1`, token).Scan(&access.MeetingID, &access.OwnerID, &access.Provider, &access.ConnectionID, &access.Revision)
	if err != nil || access.Revision != 1 || access.Provider != "zoom" {
		t.Fatalf("missing active reservation: %v", err)
	}
	current, err := q.ConferenceAccess(ctx, access)
	if err != nil || current.State != "ready" || current.AppliedRevision != access.Revision || current.ScheduleRevision != access.Revision || len(current.GuestSealed) != 192 {
		t.Fatalf("reservation not ready: %v", err)
	}
	r.measure(t, "ConferenceAccess", indexed...)
	schedule, err := q.ConferenceSchedule(ctx, store.ConferenceScheduleParams{
		MeetingID: access.MeetingID, OwnerID: access.OwnerID, Revision: access.Revision, Provider: access.Provider, ConnectionID: access.ConnectionID,
	})
	if err != nil || schedule.Title != "Conference 1" || schedule.EndsAt == nil || !schedule.Unexpired {
		t.Fatalf("wrong schedule: %v", err)
	}
	r.measure(t, "ConferenceSchedule", indexed...)
	r.sql, r.args = `UPDATE talk_meetings SET title='Moved' WHERE token=$1 RETURNING *`, []any{token}
	r.measure(t, "provider change trigger", indexed...)
	r.sql = `UPDATE talk_meetings SET expires_at=expires_at+interval '1 hour',invitees=ARRAY[107]::bigint[] WHERE token=$1 RETURNING *`
	r.measure(t, "local admission change", indexed...)
	r.sql = `DELETE FROM talk_meetings WHERE token=$1`
	r.measure(t, "provider removal trigger", indexed...)
	claim := func(phase string, want int) {
		t.Helper()
		measureWrite(t, r, "ConferenceClaim "+phase, -1, indexed, func(q *store.Queries) error {
			got, err := q.ConferenceClaim(ctx, 4)
			if len(got) != want {
				t.Errorf("claimed %d, want %d", len(got), want)
			}
			return err
		})
		conferenceGenericClaim(t, r, phase)
	}
	claim("idle", 0)
	exec(t, pool, queued)
	exec(t, pool, "VACUUM (ANALYZE) conference_occurrences")
	claim("1,000 waiting and 25 expired", 4)
	claimed, err := q.ConferenceClaim(ctx, 4)
	if err != nil || len(claimed) != 4 {
		t.Fatalf("claim: %v", err)
	}
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM conference_occurrences").Scan(&count); err != nil || count != 99975 {
		t.Fatalf("receipt retention kept %d rows: %v", count, err)
	}
	item := claimed[0]
	ack := store.ConferenceCompleteParams{
		MeetingID: item.MeetingID, Revision: item.Revision, OwnerID: item.OwnerID, Provider: item.Provider, ConnectionID: item.ConnectionID,
		RemoteID: item.RemoteID, Generation: item.Generation, GuestSealed: item.GuestSealed, AppliedRevision: item.Revision,
		Result: "ready", DelaySeconds: -1,
	}
	measureWrite(t, r, "ConferenceComplete", 1, indexed, func(q *store.Queries) error {
		_, err := q.ConferenceComplete(ctx, ack)
		return err
	})
}

// Workers reuse the prepared claim on every wakeup. Check its generic
// plan too, where the planner cannot see the caller's batch size.
func conferenceGenericClaim(t *testing.T, r *probeRead, phase string) {
	t.Helper()
	ctx := t.Context()
	tx, err := r.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SET LOCAL plan_cache_mode = force_generic_plan"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "PREPARE conference_claim AS "+r.sql); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = tx.Exec(ctx, "DEALLOCATE conference_claim") }()
	var raw []byte
	err = tx.QueryRow(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE conference_claim(4)").Scan(&raw)
	if err != nil {
		t.Fatal(err)
	}
	var plans []struct {
		Plan map[string]any `json:"Plan"`
		MS   float64        `json:"Execution Time"`
	}
	if err := json.Unmarshal(raw, &plans); err != nil || len(plans) != 1 {
		t.Fatalf("generic claim plan: %v", err)
	}
	var p explained
	walk(plans[0].Plan, &p)
	t.Logf("ConferenceClaim generic %s %.3f ms, %d buffers, %v", phase, plans[0].MS, p.buffers, p.scans)
	if slices.Contains(p.scans, "Seq Scan conference_occurrences") {
		t.Fatalf("generic %s claim scanned all occurrences", phase)
	}
}
