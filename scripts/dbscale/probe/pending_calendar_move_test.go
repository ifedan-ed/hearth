//go:build dbprobe

package probe

import (
	"testing"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/testenv"
)

// TestProbePendingCalendarMove measures the reservation and the claim
// made inside Calendar's transaction. The old statements are frozen here
// because generated RETURNING lists already include the new columns.
func TestProbePendingCalendarMove(t *testing.T) {
	ctx := t.Context()
	pool, _ := testenv.FreshDatabase(t)
	if err := db.MigrateTo(ctx, pool, 247); err != nil {
		t.Fatal(err)
	}
	fillAccounts(t, pool)
	exec(t, pool, scaleFixture(t, "appointments"))
	exec(t, pool, `INSERT INTO pim_collections(owner_id,kind,uri,name,components)
		SELECT id,'calendar','appointments','Appointments',ARRAY['VEVENT'] FROM users;
		INSERT INTO pim_objects(collection_id,uri,uid,etag,component,data,size,first_start,last_end)
		SELECT c.id,b.event_uri,b.event_uid,md5(b.event_uid),'VEVENT','fixture',7,b.starts_at,b.ends_at
		FROM appt_bookings b JOIN pim_collections c ON c.owner_id=b.owner_id AND c.uri='appointments'
		WHERE b.status='booked';
		UPDATE appt_bookings b SET calendar_id=c.id FROM pim_collections c
		WHERE c.owner_id=b.owner_id AND c.uri='appointments' AND b.starts_at='2026-01-15 00:00:00+00';
		ANALYZE pim_objects, appt_bookings`)
	var id, owner, calendar, object, file int64
	var uid, uri string
	var start, end time.Time
	if err := pool.QueryRow(ctx, `SELECT b.id,b.owner_id,b.calendar_id,b.event_uid,b.event_uri,b.starts_at,b.ends_at,
		o.id,pg_relation_filenode('appt_bookings')::bigint
		FROM appt_bookings b JOIN pim_objects o ON o.collection_id=b.calendar_id AND o.uri=b.event_uri
		ORDER BY b.owner_id LIMIT 1`).Scan(&id, &owner, &calendar, &uid, &uri, &start, &end, &object, &file); err != nil {
		t.Fatal(err)
	}
	at := start.Add(30 * 24 * time.Hour)
	next := at.Add(end.Sub(start))
	indexed := []string{"appt_bookings", "pim_objects"}
	r := &probeRead{Pool: pool}
	r.sql = "UPDATE appt_bookings SET starts_at=$2, ends_at=$3 WHERE id=$1 AND status='booked' RETURNING *"
	r.args = []any{id, at, next}
	r.measure(t, "before 248 public move", indexed...)
	r.sql = `SELECT b.id FROM appt_bookings b WHERE b.id=$1 AND b.owner_id=$2 AND b.status='booked'
		AND b.starts_at=$3 AND b.ends_at=$4 AND b.event_uid=$5 AND b.event_uri=$6 AND b.calendar_id=$7 FOR SHARE OF b`
	r.args = []any{id, owner, start, end, uid, uri, calendar}
	r.measure(t, "before 248 calendar claim", indexed...)

	begin := time.Now()
	if err := db.MigrateTo(ctx, pool, 248); err != nil {
		t.Fatal(err)
	}
	t.Logf("migration 00248 through commit (uncontended writer lock upper bound) %s", time.Since(begin).Round(time.Millisecond))
	var intact, original int64
	if err := pool.QueryRow(ctx, `SELECT count(*),pg_relation_filenode('appt_bookings')::bigint FROM appt_bookings
		WHERE pending_calendar_object_id IS NULL AND pending_calendar_start IS NULL
		AND pending_calendar_end IS NULL AND calendar_move_revision=0`).Scan(&intact, &original); err != nil || intact != 100050 || original != file {
		t.Fatalf("migration rewrote the heap or changed historic bookings: %d intact, %v", intact, err)
	}
	latest, err := db.LatestMigration()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.MigrateTo(ctx, pool, latest); err != nil {
		t.Fatal(err)
	}
	move := store.ApptReserveMoveParams{ID: id, StartsAt: at, EndsAt: next}
	measureWrite(t, r, "ApptReserveMove", -1, indexed, func(q *store.Queries) error {
		_, err := q.ApptReserveMove(ctx, move)
		return err
	})
	q := store.New(r)
	b, err := q.ApptReserveMove(ctx, move)
	if err != nil || b.PendingCalendarObjectID == nil || *b.PendingCalendarObjectID != object ||
		b.PendingCalendarStart == nil || !b.PendingCalendarStart.Equal(start) || b.CalendarMoveRevision != 1 {
		t.Fatal("wrong original calendar slot", err)
	}
	measureWrite(t, r, "ApptReserveMove while pending", -1, indexed, func(q *store.Queries) error {
		_, err := q.ApptReserveMove(ctx, store.ApptReserveMoveParams{ID: id, StartsAt: at.Add(time.Hour), EndsAt: next.Add(time.Hour)})
		return err
	})
	if _, err := q.ApptBookingByID(ctx, id); err != nil {
		t.Fatal(err)
	}
	r.measure(t, "ApptBookingByID before repair", indexed...)
	if _, err := q.ApptBookingByUID(ctx, uid); err != nil {
		t.Fatal(err)
	}
	r.measure(t, "ApptBookingByUID for external title", indexed...)
	measureWrite(t, r, "ApptFinishCalendarMove", -1, indexed, func(q *store.Queries) error {
		_, err := q.ApptFinishCalendarMove(ctx, store.ApptFinishCalendarMoveParams{ID: id, OwnerID: owner,
			CalendarID: &calendar, EventUid: uid, EventUri: uri, StartsAt: at, EndsAt: next, CalendarMoveRevision: 1})
		return err
	})
}
