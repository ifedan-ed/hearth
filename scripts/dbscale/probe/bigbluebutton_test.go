//go:build dbprobe

package probe

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/testenv"
)

// TestProbeBigBlueButton applies migration 251 to 100,000 invitations.
// Both visitor types and both an idle and a backed-up worker must reach
// only indexed rows, even with an older queue on another server.
func TestProbeBigBlueButton(t *testing.T) {
	ctx := t.Context()
	pool, _ := testenv.FreshDatabase(t)
	if err := db.MigrateTo(ctx, pool, 250); err != nil {
		t.Fatal(err)
	}
	fillAccounts(t, pool)
	before, after, ok := strings.Cut(scaleFixture(t, "bigbluebutton"), "-- Apply migration 251 here in TestProbeBigBlueButton.")
	if !ok {
		t.Fatal("missing migration boundary")
	}
	exec(t, pool, before)
	r := &probeRead{Pool: pool}
	const token = "b000000000000000000001"
	lookup := func(phase string) {
		r.sql, r.args = `SELECT m.*,coalesce(u.display_name,'')::text,coalesce(u.username,'')::text
			FROM talk_meetings m LEFT JOIN users u ON u.id=m.owner_id WHERE m.token=$1`, []any{token}
		r.measure(t, "TalkMeetingByToken "+phase+" 251", "talk_meetings")
	}
	lookup("before")
	start := time.Now()
	if err := db.MigrateTo(ctx, pool, 251); err != nil {
		t.Fatal(err)
	}
	t.Logf("migration 00251 took %s", time.Since(start).Round(time.Millisecond))
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM talk_meetings
		WHERE bigbluebutton_room_id IS NULL AND bigbluebutton_connection_id IS NULL`).Scan(&count); err != nil || count != 100000 {
		t.Fatal("migration changed existing meetings", err)
	}
	exec(t, pool, after)
	exec(t, pool, "VACUUM (ANALYZE) talk_meetings, talk_guests, bigbluebutton_cleanup")
	lookup("after")
	indexed := []string{"talk_meetings", "talk_guests", "bigbluebutton_cleanup"}
	q := store.New(r)
	var a store.BigBlueButtonAdmissionParams
	var meetingID, guest int64
	err := pool.QueryRow(ctx, `SELECT m.id,m.owner_id,m.title,m.expires_at,m.bigbluebutton_connection_id,
		m.bigbluebutton_room_id,g.id FROM talk_meetings m JOIN talk_guests g ON g.room_id=m.room_id
		WHERE m.token=$1 AND g.name='Visitor 1'`, token).Scan(
		&meetingID, &a.OwnerID, &a.Title, &a.ExpiresAt, &a.ConnectionID, &a.RoomID, &guest)
	if err != nil {
		t.Fatal(err)
	}
	a.Visitor = a.OwnerID
	if name, err := q.BigBlueButtonAdmission(ctx, a); err != nil || name == "" {
		t.Fatal("active organiser missing", err)
	}
	r.measure(t, "BigBlueButtonAdmission organiser", indexed...)
	a.Visitor, a.Guest = 0, guest
	if name, err := q.BigBlueButtonAdmission(ctx, a); err != nil || name != "Visitor 1" {
		t.Fatal("registered visitor missing", err)
	}
	r.measure(t, "BigBlueButtonAdmission guest", indexed...)
	measureWrite(t, r, "BigBlueButtonReserve", -1, indexed, func(q *store.Queries) error {
		row, err := q.BigBlueButtonReserve(ctx, store.BigBlueButtonReserveParams{
			RoomID: a.RoomID, ConnectionID: a.ConnectionID, OwnerID: a.OwnerID,
			ParticipantLimit: 100, ExpiresAt: a.ExpiresAt,
		})
		if row.SessionID != "session-1" || row.CreateTime != 1715261728001 || row.Generation != 0 {
			t.Error("reservation lost current session")
		}
		return err
	})
	measureWrite(t, r, "BigBlueButtonReopen", -1, indexed, func(q *store.Queries) error {
		generation, err := q.BigBlueButtonReopen(ctx, store.BigBlueButtonReopenParams{
			RoomID: a.RoomID, ConnectionID: a.ConnectionID, ExpiresAt: a.ExpiresAt,
			SessionID: "session-1", CreateTime: 1715261728001,
		})
		if generation != 1 {
			t.Error("reopening did not advance the generation")
		}
		return err
	})
	measureWrite(t, r, "BigBlueButtonBind", 1, indexed, func(q *store.Queries) error {
		_, err := q.BigBlueButtonBind(ctx, store.BigBlueButtonBindParams{
			RoomID: a.RoomID, ConnectionID: a.ConnectionID, SessionID: "session-1", CreateTime: 1715261728001,
		})
		return err
	})
	measureWrite(t, r, "BigBlueButtonIssued", 1, indexed, func(q *store.Queries) error {
		_, err := q.BigBlueButtonIssued(ctx, store.BigBlueButtonIssuedParams{
			RoomID: a.RoomID, ConnectionID: a.ConnectionID, ExpiresAt: a.ExpiresAt,
			SessionID: "session-1", CreateTime: 1715261728001,
		})
		return err
	})
	measureWrite(t, r, "BigBlueButton retirement", -1, indexed, func(q *store.Queries) error {
		room, err := q.TalkEndMeeting(ctx, meetingID)
		if room == nil {
			t.Error("active meeting not retired")
		}
		return err
	})
	claim := func(q *store.Queries, n int) error {
		poll, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		rows, err := q.BigBlueButtonClaimCleanup(poll, a.ConnectionID)
		if err != nil {
			return err
		}
		if len(rows) != n {
			return fmt.Errorf("claimed %d rooms, want %d", len(rows), n)
		}
		for _, row := range rows {
			if row.Generation != 1 || row.CreateTime < 1715261733001 || row.CreateTime > 1715261733009 {
				return fmt.Errorf("claimed another server's room or the wrong generation")
			}
		}
		return nil
	}
	measureWrite(t, r, "BigBlueButtonClaimCleanup full", -1, indexed, func(q *store.Queries) error { return claim(q, 8) })
	// A second worker may take the ninth room without waiting for the
	// first worker to finish its eight claims.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if err := claim(store.New(tx), 8); err != nil {
		t.Fatal(err)
	}
	if err := claim(store.New(pool), 1); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	measureWrite(t, r, "BigBlueButtonClaimCleanup idle", -1, indexed, func(q *store.Queries) error { return claim(q, 0) })
	measureWrite(t, r, "BigBlueButtonCleanupDone", 1, indexed, func(q *store.Queries) error {
		return q.BigBlueButtonCleanupDone(ctx, store.BigBlueButtonCleanupDoneParams{
			RoomID: fmt.Sprintf("%032x", 5001), ConnectionID: a.ConnectionID, Generation: 1,
		})
	})
	measureWrite(t, r, "BigBlueButtonPurgeCleanup", 1000, indexed, func(q *store.Queries) error {
		return q.BigBlueButtonPurgeCleanup(ctx)
	})
}
