//go:build dbprobe

package probe

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/testenv"
)

// The join and cleanup paths must find an individual room or a short
// batch, even when another account has a long backlog. Only the small
// users table may be cheaper to read in full.
var meetingTables = []string{
	"talk_meetings", "talk_guests", "talk_meeting_waits",
	"plugnmeet_rooms", "plugnmeet_ends", "plugnmeet_cleanup",
}

// Capture sqlc's writes as well as reads. Roll back the first call before
// EXPLAIN ANALYZE runs it again, so a claim, purge or notification measures
// the real update on every pass.
type meetingWrite struct {
	pgx.Tx
	read     *probeRead
	affected int64
}

func (m *meetingWrite) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	m.read.sql, m.read.args = sql, args
	tag, err := m.Tx.Exec(ctx, sql, args...)
	m.affected = tag.RowsAffected()
	return tag, err
}

func (m *meetingWrite) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	m.read.sql, m.read.args = sql, args
	return m.Tx.Query(ctx, sql, args...)
}

func (m *meetingWrite) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	m.read.sql, m.read.args = sql, args
	return m.Tx.QueryRow(ctx, sql, args...)
}

func measureMeetingWrite(t *testing.T, r *probeRead, name string, want int64, call func(*store.Queries) error) {
	t.Helper()
	measureWrite(t, r, name, want, meetingTables, call)
}

func measureWrite(t *testing.T, r *probeRead, name string, want int64, indexed []string, call func(*store.Queries) error) {
	t.Helper()
	ctx := t.Context()
	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	w := &meetingWrite{Tx: tx, read: r}
	r.sql = ""
	if err := call(store.New(w)); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if want >= 0 && w.affected != want {
		t.Fatalf("%s affected %d, want %d", name, w.affected, want)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	// The shared probe takes fewer samples for a DELETE.
	if !strings.HasPrefix(r.sql, "-- name: ") {
		t.Fatalf("%s missing generated SQL", name)
	}
	_, r.sql, _ = strings.Cut(r.sql, "\n")
	r.measure(t, name, indexed...)
}

func TestProbePlugNmeet(t *testing.T) {
	ctx := t.Context()
	pool, _ := testenv.FreshDatabase(t)
	migrate := func(version int64) {
		t.Helper()
		start := time.Now()
		if err := db.MigrateTo(ctx, pool, version); err != nil {
			t.Fatal(err)
		}
		t.Logf("migration up to %05d took %s", version, time.Since(start).Round(time.Millisecond))
	}
	legacy, rest, have244 := strings.Cut(scaleFixture(t, "plugnmeet"), "-- Apply migration 244 here in TestProbePlugNmeet.")
	rooms, queue, have246 := strings.Cut(rest, "-- Apply migration 246 here in TestProbePlugNmeet.")
	if !have244 || !have246 {
		t.Fatal("missing plugNmeet migration boundaries")
	}
	migrate(243)
	fillAccounts(t, pool)
	exec(t, pool, scaleFixture(t, "appointments"))
	exec(t, pool, legacy)
	r := &probeRead{Pool: pool}
	q := store.New(r)
	const token = "m000000000000000000001"
	var owner, visitor int64
	var expiry time.Time
	var room string
	if err := pool.QueryRow(ctx, `SELECT m.owner_id,(SELECT min(id) FROM users WHERE id<>m.owner_id),m.expires_at,md5(m.token)
        FROM talk_meetings m WHERE m.token=$1`, token).Scan(&owner, &visitor, &expiry, &room); err != nil {
		t.Fatal(err)
	}
	r.sql, r.args = `SELECT m.*,coalesce(u.display_name,'')::text,coalesce(u.username,'')::text
        FROM talk_meetings m LEFT JOIN users u ON u.id=m.owner_id WHERE m.token=$1`, []any{token}
	r.measure(t, "TalkMeetingByToken before 246", meetingTables...)
	migrate(244)
	exec(t, pool, rooms)
	conn := strings.Repeat("a", 64)
	member := store.PlugnmeetAdmissionParams{OwnerID: owner, Visitor: visitor, RoomID: room, ConnectionID: conn, Policy: "meeting/100/false", ExpiresAt: expiry}
	checkMember := func(phase string) {
		t.Helper()
		row, err := q.PlugnmeetAdmission(ctx, member)
		if err != nil || !row.Member || row.AccountName == "" || row.PreviousSid != "session-1" || row.Ended {
			t.Fatalf("%s member or current session lost: %+v, %v", phase, row, err)
		}
		r.measure(t, "PlugnmeetAdmission "+phase, meetingTables...)
	}
	checkMember("before 246")
	migrate(245)
	migrate(246)
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM plugnmeet_cleanup c JOIN plugnmeet_rooms r USING (room_id, connection_id)
        WHERE c.due_at=r.expires_at AND c.issued_sid=r.sid`).Scan(&n); err != nil || n != 100000 {
		t.Fatalf("cleanup backfill got %d rooms, want 100000: %v", n, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM appt_bookings WHERE plugnmeet_connection_id IS NULL`).Scan(&n); err != nil || n != 100050 {
		t.Fatalf("untouched bookings got %d, want 100050: %v", n, err)
	}
	exec(t, pool, queue)
	exec(t, pool, "VACUUM (ANALYZE) talk_meetings, talk_guests, talk_meeting_waits, plugnmeet_rooms, plugnmeet_ends, plugnmeet_cleanup")
	checkMember("after 246")
	ended := member
	if err := pool.QueryRow(ctx, `SELECT room_id, owner_id, expires_at FROM plugnmeet_rooms
		WHERE room_id=md5('m'||lpad('2',21,'0'))`).Scan(&ended.RoomID, &ended.OwnerID, &ended.ExpiresAt); err != nil {
		t.Fatal(err)
	}
	receipt, err := q.PlugnmeetAdmission(ctx, ended)
	if err != nil || !receipt.Ended || receipt.PreviousSid != "session-2" {
		t.Fatal("current session receipt ignored", err)
	}
	r.measure(t, "PlugnmeetAdmission ended", meetingTables...)
	// Preserve the original migration comparison before exercising the
	// generated m.* and RETURNING * rows, which include newer providers.
	r.sql, r.args = `SELECT m.*,coalesce(u.display_name,'')::text,coalesce(u.username,'')::text
        FROM talk_meetings m LEFT JOIN users u ON u.id=m.owner_id WHERE m.token=$1`, []any{token}
	r.measure(t, "TalkMeetingByToken after 246", meetingTables...)
	latest, err := db.LatestMigration()
	if err != nil {
		t.Fatal(err)
	}
	migrate(latest)
	meeting, err := q.TalkMeetingByToken(ctx, token)
	if err != nil || meeting.RoomID == nil || meeting.OwnerID != owner || meeting.EndsAt == nil || meeting.ExpiresAt == nil ||
		!meeting.ExpiresAt.Equal(expiry) || meeting.PlugnmeetRoomID == nil || *meeting.PlugnmeetRoomID != room ||
		meeting.PlugnmeetConnectionID == nil || *meeting.PlugnmeetConnectionID != conn {
		t.Fatal("wrong meeting lookup", err)
	}
	r.measure(t, "TalkMeetingByToken current", meetingTables...)
	external, err := q.TalkMeetingUsesPlugNmeet(ctx, token)
	if err != nil || !external {
		t.Fatal("missing provider", err)
	}
	r.measure(t, "TalkMeetingUsesPlugNmeet", meetingTables...)
	enabled, err := q.TalkMeetingHostEnabled(ctx, owner)
	if err != nil || !enabled {
		t.Fatal("missing host", err)
	}
	r.measure(t, "TalkMeetingHostEnabled", meetingTables...)

	hash := sha256.Sum256([]byte(token + "-1"))
	guest, err := q.TalkMeetingGuest(ctx, store.TalkMeetingGuestParams{TokenHash: hash[:], Meeting: token})
	if err != nil || guest.ID == 0 || guest.Name != "Visitor 1" {
		t.Fatal("wrong guest", err)
	}
	r.measure(t, "TalkMeetingGuest", meetingTables...)
	state, err := q.TalkMeetingWaitState(ctx, store.TalkMeetingWaitStateParams{RoomID: *meeting.RoomID, Who: -guest.ID})
	if err != nil || state != "admitted" {
		t.Fatal("wrong admission", err)
	}
	r.measure(t, "TalkMeetingWaitState", meetingTables...)
	anon := member
	anon.Visitor = 0
	visit, err := q.PlugnmeetAdmission(ctx, anon)
	if err != nil || visit.Member || visit.AccountName != "" || visit.Ended || visit.PreviousSid != "session-1" {
		t.Fatal("wrong guest admission", err)
	}
	r.measure(t, "PlugnmeetAdmission guest", meetingTables...)
	other := member
	other.ConnectionID = strings.Repeat("b", 64)
	if _, err := q.PlugnmeetAdmission(ctx, other); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("other connection admitted: %v", err)
	}
	r.measure(t, "PlugnmeetAdmission wrong connection", meetingTables...)

	if ok, err := q.PlugnmeetStillOpening(ctx, store.PlugnmeetStillOpeningParams{RoomID: room, ConnectionID: conn}); err != nil || !ok {
		t.Fatal("lost reservation", err)
	}
	r.measure(t, "PlugnmeetStillOpening", meetingTables...)
	measureMeetingWrite(t, r, "PlugnmeetReserve", -1, func(q *store.Queries) error {
		gen, err := q.PlugnmeetReserve(ctx, store.PlugnmeetReserveParams{RoomID: room, ConnectionID: conn, ExpiresAt: expiry})
		if gen != 0 {
			t.Errorf("unexpected generation %d", gen)
		}
		return err
	})
	measureMeetingWrite(t, r, "PlugnmeetBind replacement", -1, func(q *store.Queries) error {
		id, err := q.PlugnmeetBind(ctx, store.PlugnmeetBindParams{RoomID: room, OwnerID: owner, ConnectionID: conn,
			ExpiresAt: expiry, Policy: member.Policy, Sid: "new-session", PreviousSid: "session-1"})
		if id != room {
			t.Error("replacement changed room")
		}
		return err
	})
	measureMeetingWrite(t, r, "PlugnmeetIssued", 1, func(q *store.Queries) error {
		_, err := q.PlugnmeetIssued(ctx, store.PlugnmeetIssuedParams{RoomID: room, ConnectionID: conn, Sid: "session-1"})
		return err
	})
	measureMeetingWrite(t, r, "PlugnmeetEnd", 1, func(q *store.Queries) error {
		_, err := q.PlugnmeetEnd(ctx, store.PlugnmeetEndParams{RoomID: room, ConnectionID: conn, Sid: "session-1", EventID: "new-end"})
		return err
	})
	measureMeetingWrite(t, r, "TalkScheduleMeeting retirement", -1, func(q *store.Queries) error {
		changed, err := q.TalkScheduleMeeting(ctx, store.TalkScheduleMeetingParams{Token: token, OwnerID: owner,
			StartsAt: meeting.StartsAt, EndsAt: meeting.EndsAt, Title: "Updated consultation", Invitees: meeting.Invitees,
			NextRoomID: strings.Repeat("f", 32), Grace: 3600})
		if changed.PlugnmeetRoomID == nil || *changed.PlugnmeetRoomID == room {
			t.Error("room not rotated")
		}
		return err
	})
	// Exercise the real Calendar guard as well as a direct schedule. One
	// indexed event belongs to a reservation among the 100,050 above.
	// An unrelated ETag must not reach the room or its cleanup queue.
	var calendar, object int64
	if err := pool.QueryRow(ctx, `INSERT INTO pim_collections (owner_id, kind, uri, name, components)
		VALUES ($1, 'calendar', 'meet-scale', 'Meetings', ARRAY['VEVENT']) RETURNING id`, owner).Scan(&calendar); err != nil {
		t.Fatal(err)
	}
	exec(t, pool, `INSERT INTO pim_objects (collection_id, uri, uid, etag, component, data, size, title)
		SELECT $1, 'slot-' || g || '.ics', 'appt-probe-' || g, md5(g::text), 'VEVENT',
			'BEGIN:VEVENT', 12, 'Reservation' FROM generate_series(1, 20000) g`, calendar)
	var tag string
	if err := pool.QueryRow(ctx, "SELECT id, etag FROM pim_objects WHERE collection_id=$1 AND uid='appt-probe-1'", calendar).Scan(&object, &tag); err != nil {
		t.Fatal(err)
	}
	exec(t, pool, `UPDATE appt_bookings SET event_uid='appt-probe-1', event_uri='slot-1.ics', calendar_id=$1,
		meeting=$2, starts_at=$3, ends_at=$4 WHERE id=(SELECT id FROM appt_bookings
		WHERE owner_id=$5 AND status='booked' ORDER BY id LIMIT 1)`, calendar, token, meeting.StartsAt, *meeting.EndsAt, owner)
	exec(t, pool, "ANALYZE pim_objects, appt_bookings")
	tables := append(slices.Clone(meetingTables), "pim_objects", "appt_bookings")
	guard := store.TalkScheduleMeetingParams{Token: token, OwnerID: owner, StartsAt: meeting.StartsAt,
		EndsAt: meeting.EndsAt, Title: "Calendar title", Invitees: meeting.Invitees, Grace: 3600,
		ExpectedObjectID: &object, ExpectedCollectionID: calendar, ExpectedEtag: tag, BookingMove: true,
		NextRoomID: strings.Repeat("e", 32)}
	measureWrite(t, r, "TalkScheduleMeeting guarded booking", -1, tables, func(q *store.Queries) error {
		changed, err := q.TalkScheduleMeeting(ctx, guard)
		if err == nil && (changed.PlugnmeetRoomID == nil || *changed.PlugnmeetRoomID != guard.NextRoomID) {
			t.Error("updated invitation did not rotate the room")
		}
		return err
	})
	guard.ExpectedEtag = "replaced"
	measureWrite(t, r, "TalkScheduleMeeting stale calendar", -1, tables, func(q *store.Queries) error {
		if _, err := q.TalkScheduleMeeting(ctx, guard); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("stale calendar accepted: %v", err)
		}
		return nil
	})
	measureMeetingWrite(t, r, "TalkForgetMeetings with retirement", 25, func(q *store.Queries) error {
		_, err := q.TalkForgetMeetings(ctx, 30)
		return err
	})
	checkMeetingQueue(t, r, conn)
}

// Another account has earlier overdue entries, and cleanup can have
// multiple workers. Verify the exact set claimed, including SKIP LOCKED.
func checkMeetingQueue(t *testing.T, r *probeRead, conn string) {
	t.Helper()
	ctx := t.Context()
	var ids []string
	if err := r.Pool.QueryRow(ctx, `SELECT ARRAY(SELECT md5('m'||lpad(g::text,21,'0')) FROM generate_series(5001,5009) g ORDER BY g)`).Scan(&ids); err != nil || len(ids) != 9 {
		t.Fatal("claim fixture", err)
	}
	claim := func(q *store.Queries, want []string) error {
		// If SKIP LOCKED regresses, the second claim cannot wait for the
		// first worker to commit because this test still holds its locks.
		poll, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		rows, err := q.PlugnmeetClaimCleanup(poll, conn)
		if err != nil {
			return err
		}
		got := make([]string, 0, len(rows))
		for _, row := range rows {
			if row.Generation != 1 {
				return fmt.Errorf("wrong generation %d", row.Generation)
			}
			got = append(got, row.RoomID)
		}
		expected := slices.Clone(want)
		slices.Sort(expected)
		slices.Sort(got)
		if !slices.Equal(got, expected) {
			return fmt.Errorf("wrong claim, got %v, want %v", got, expected)
		}
		return nil
	}
	measureMeetingWrite(t, r, "PlugnmeetClaimCleanup full batch", -1, func(q *store.Queries) error { return claim(q, ids[:8]) })
	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if err := claim(store.New(tx), ids[:8]); err != nil {
		t.Fatal(err)
	}
	if err := claim(store.New(r), ids[8:]); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	measureMeetingWrite(t, r, "PlugnmeetClaimCleanup idle", -1, func(q *store.Queries) error { return claim(q, nil) })
	measureMeetingWrite(t, r, "PlugnmeetCleanupDone", 1, func(q *store.Queries) error {
		return q.PlugnmeetCleanupDone(ctx, store.PlugnmeetCleanupDoneParams{ConnectionID: conn, RoomID: ids[0], Generation: 1})
	})
	measureMeetingWrite(t, r, "PlugnmeetPurgeCleanup", 24, func(q *store.Queries) error { return q.PlugnmeetPurgeCleanup(ctx) })
	measureMeetingWrite(t, r, "PlugnmeetForget and receipts", 25, func(q *store.Queries) error { return q.PlugnmeetForget(ctx) })
}
