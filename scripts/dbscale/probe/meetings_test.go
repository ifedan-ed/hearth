//go:build dbprobe

package probe

import (
	"strings"
	"testing"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/testenv"
)

// TestProbeMeetings measures migration 00273 on 105,000 meetings and the
// Meetings page's statements after it, for the account with the longest
// history and for one like the others (scripts/dbscale/meetings.sql).
func TestProbeMeetings(t *testing.T) {
	ctx := t.Context()
	pool, _ := testenv.FreshDatabase(t)
	if err := db.MigrateTo(ctx, pool, 272); err != nil {
		t.Fatal(err)
	}
	fillAccounts(t, pool)
	exec(t, pool, scaleFixture(t, "appointments"))
	// The file's VACUUM cannot share a call with its transaction.
	fill, vacuum, _ := strings.Cut(scaleFixture(t, "meetings"), "COMMIT;\n")
	exec(t, pool, fill+"COMMIT;")
	exec(t, pool, vacuum)
	start := time.Now()
	if err := db.MigrateTo(ctx, pool, 273); err != nil {
		t.Fatal(err)
	}
	t.Logf("migration 00273 took %s", time.Since(start).Round(time.Millisecond))
	// Four came to every past meeting of the year.
	exec(t, pool, `INSERT INTO talk_meeting_times (meeting_id, held_at, seen_at) SELECT id, starts_at, starts_at FROM talk_meetings WHERE ended_at IS NOT NULL`)
	exec(t, pool, `INSERT INTO talk_meeting_people (time_id, user_id) SELECT t.id, u FROM talk_meeting_times t JOIN talk_meetings m ON m.id = t.meeting_id
		CROSS JOIN LATERAL (SELECT DISTINCT unnest(m.invitees || m.owner_id) AS u) p`)
	// Today's schema, and what the first account took off its page: 200 of
	// its events, 100 meetings it was invited to and 50 times. Every other
	// account took off half of its events.
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	exec(t, pool, `INSERT INTO meetings_removed (user_id, object_id) SELECT p.owner_id, o.id FROM pim_objects o JOIN pim_collections p ON p.id = o.collection_id
		WHERE p.owner_id = (SELECT min(id) FROM users) ORDER BY o.id LIMIT 200`)
	exec(t, pool, `INSERT INTO meetings_removed (user_id, meeting_id) SELECT (SELECT min(id) FROM users), id FROM talk_meetings
		WHERE invitees @> ARRAY[(SELECT min(id) FROM users)] ORDER BY id DESC LIMIT 100`)
	exec(t, pool, `INSERT INTO meetings_removed (user_id, time_id) SELECT (SELECT min(id) FROM users), id FROM talk_meeting_times ORDER BY id LIMIT 50`)
	exec(t, pool, `INSERT INTO meetings_removed (user_id, object_id) SELECT p.owner_id, o.id FROM pim_objects o JOIN pim_collections p ON p.id = o.collection_id
		WHERE p.owner_id <> (SELECT min(id) FROM users) AND o.id % 2 = 0`)
	exec(t, pool, `VACUUM (ANALYZE) talk_meetings, talk_meeting_times, talk_meeting_people, meetings_removed`)

	r := &probeRead{Pool: pool}
	q := store.New(r)
	var busy, usual int64
	if err := pool.QueryRow(ctx, `SELECT min(id), min(id) + 50 FROM users`).Scan(&busy, &usual); err != nil {
		t.Fatal(err)
	}
	// Not talk_calls: none are going on here, and an empty table is read whole.
	tables := []string{"talk_meetings", "talk_meeting_times", "talk_meeting_people", "appt_bookings", "pim_objects", "meetings_removed"}
	// The statement as measured, then with the plan Postgres keeps for a
	// prepared one, which no parameter's value can help.
	both := func(name string) {
		t.Helper()
		r.measure(t, name, tables...)
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := tx.Exec(ctx, "SET LOCAL plan_cache_mode = force_generic_plan"); err != nil {
			t.Fatal(err)
		}
		// Prepared by pgx on the first of these; the last is the plan alone.
		var took time.Duration
		n := 0
		for range 3 {
			at := time.Now()
			rows, err := tx.Query(ctx, r.sql, r.args...)
			if err != nil {
				t.Fatal(err)
			}
			for n = 0; rows.Next(); n++ {
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			took = time.Since(at)
		}
		t.Logf("%s, kept plan: %d rows in %s", name, n, took.Round(time.Microsecond))
	}
	now := time.Now()
	for _, who := range []struct {
		name string
		id   int64
	}{{"busiest", busy}, {"usual", usual}} {
		past := store.MeetingsPastParams{UserID: who.id, Now: now, Since: now.AddDate(-1, 0, 0), Before: now.AddDate(10, 0, 0),
			TitleLike: "%", N: 31}
		first, err := q.MeetingsPast(ctx, past)
		if err != nil || len(first) != 31 {
			t.Fatalf("%s: first page of %d, %v", who.name, len(first), err)
		}
		both("MeetingsPast first page, " + who.name)
		deep := past
		deep.Before, deep.BeforeSrc, deep.BeforeID = now.AddDate(0, -8, 0), 1, 1
		if rows, err := q.MeetingsPast(ctx, deep); err != nil || len(rows) != 31 {
			t.Fatalf("%s: a late page of %d, %v", who.name, len(rows), err)
		}
		both("MeetingsPast eight months back, " + who.name)
		rare := past
		rare.TitleLike = "%nothing has this name%"
		if rows, err := q.MeetingsPast(ctx, rare); err != nil || len(rows) != 0 {
			t.Fatalf("%s: found %d, %v", who.name, len(rows), err)
		}
		both("MeetingsPast nothing found, " + who.name)
		coming, err := q.MeetingsComing(ctx, store.MeetingsComingParams{UserID: who.id, Now: now})
		if err != nil || len(coming) == 0 {
			t.Fatalf("%s: coming %d, %v", who.name, len(coming), err)
		}
		both("MeetingsComing, " + who.name)
		var ids []int64
		for _, m := range first {
			if m.Src == 1 {
				ids = append(ids, m.ID)
			}
		}
		if _, err := q.MeetingsByID(ctx, store.MeetingsByIDParams{Ids: ids, UserID: who.id}); err != nil {
			t.Fatal(err)
		}
		both("MeetingsByID a page, " + who.name)
		if _, err := q.MeetingPeopleCount(ctx, store.MeetingPeopleCountParams{Meetings: ids, OwnerID: who.id, Times: []int64{}}); err != nil {
			t.Fatal(err)
		}
		both("MeetingPeopleCount a page, " + who.name)
	}
	var room, meeting, held int64
	if err := pool.QueryRow(ctx, `SELECT room_id, id FROM talk_meetings WHERE room_id IS NOT NULL LIMIT 1`).Scan(&room, &meeting); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT max(meeting_id) FROM talk_meeting_times`).Scan(&held); err != nil {
		t.Fatal(err)
	}
	if _, err := q.MeetingForArrival(ctx, room); err != nil {
		t.Fatal(err)
	}
	r.measure(t, "MeetingForArrival", tables...)
	if _, err := q.MeetingTimeSeen(ctx, store.MeetingTimeSeenParams{MeetingID: held}); err != nil {
		t.Fatal(err)
	}
	r.measure(t, "MeetingTimeSeen", tables...)
}
