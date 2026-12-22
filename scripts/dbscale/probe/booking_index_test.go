//go:build dbprobe

package probe

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/testenv"
)

// TestProbeBookingIndex checks each side of the booking window index
// migration with the same calendars and prepared statements.
func TestProbeBookingIndex(t *testing.T) {
	ctx := t.Context()
	pool, _ := testenv.FreshDatabase(t)
	if err := db.MigrateTo(ctx, pool, 246); err != nil {
		t.Fatal(err)
	}
	fillAccounts(t, pool)
	exec(t, pool, scaleFixture(t, "appointments"))
	r := &probeRead{Pool: pool}
	q := store.New(r)
	day := time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC)
	var owner, other, page, moving, long int64
	if err := pool.QueryRow(ctx, `SELECT owner_id, (SELECT min(id) FROM users WHERE id>b.owner_id), page_id, id
		FROM appt_bookings b WHERE starts_at=$1 ORDER BY owner_id LIMIT 1`, day).Scan(&owner, &other, &page, &moving); err != nil {
		t.Fatal(err)
	}
	// A calendar edit can make a booking longer than any duration offered
	// to visitors. A cutoff based on the booking page's limit would miss it.
	if err := pool.QueryRow(ctx, `UPDATE appt_bookings SET starts_at=$2, ends_at=$3
		WHERE owner_id=$1 AND starts_at=$4 AND status='booked' RETURNING id`,
		owner, day.Add(-73*time.Hour-15*time.Minute), day.Add(15*time.Minute), day.Add(-75*time.Hour)).Scan(&long); err != nil {
		t.Fatal(err)
	}
	// Exercise the real upgrade on populated data. Keep *both* comparison
	// runs on the same final row layout, including later nullable columns
	// used by generated RETURNING queries. Save the exact index definition
	// from the migration before removing it in this isolated test database.
	start := time.Now()
	if err := db.MigrateTo(ctx, pool, 247); err != nil {
		t.Fatal(err)
	}
	t.Logf("migration 00247 through commit (uncontended writer lock upper bound) %s", time.Since(start).Round(time.Millisecond))
	latest, err := db.LatestMigration()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.MigrateTo(ctx, pool, latest); err != nil {
		t.Fatal(err)
	}
	var definition string
	if err := pool.QueryRow(ctx, "SELECT pg_get_indexdef('appt_bookings_booked_end'::regclass)").Scan(&definition); err != nil {
		t.Fatal(err)
	}
	exec(t, pool, "DROP INDEX appt_bookings_booked_end")
	before := map[string][]int64{}
	check := func(name string, ids []int64, n int, overlapsLong bool) {
		t.Helper()
		if len(ids) != n || slices.Contains(ids, long) != overlapsLong {
			t.Fatalf("%s got %d rows, long booking present=%v", name, len(ids), slices.Contains(ids, long))
		}
		if old, ok := before[name]; !ok {
			before[name] = ids
		} else if !slices.Equal(ids, old) {
			t.Fatalf("%s changed the ordered results", name)
		}
	}
	for _, phase := range []string{"before", "after"} {
		// Match visibility and statistics on both sides, then repeat the
		// busiest read after touching live rows again.
		exec(t, pool, "VACUUM (ANALYZE) appt_bookings")
		if phase == "after" {
			exec(t, pool, definition)
			var size, existing int64
			if err := pool.QueryRow(ctx, `SELECT pg_relation_size('appt_bookings_booked_end'),
				pg_relation_size('appt_bookings_owner_booked')`).Scan(&size, &existing); err != nil {
				t.Fatal(err)
			}
			t.Logf("added %d bytes, existing partial index %d bytes", size, existing)
		}
		for _, c := range []struct {
			name         string
			who, except  int64
			since, hours int
			n            int
			long         bool
		}{
			{"busy owner today", owner, 0, 0, 24, 40, true},
			{"busy owner reschedule", owner, moving, 0, 24, 39, true},
			{"busy owner horizon", owner, 0, 0, 720, 401, true},
			{"busy owner empty", owner, 0, 720, 24, 0, false},
			{"busy owner historic", owner, 0, -180 * 24, 24, 38, false},
			{"other owner today", other, 0, 0, 24, 39, false},
		} {
			from := day.Add(time.Duration(c.since) * time.Hour)
			rows, err := q.ApptBookedBetween(ctx, store.ApptBookedBetweenParams{OwnerID: c.who, ExceptID: c.except,
				Since: from, Until: from.Add(time.Duration(c.hours) * time.Hour)})
			if err != nil {
				t.Fatal(err)
			}
			ids := make([]int64, len(rows))
			for i, row := range rows {
				ids[i] = row.ID
			}
			check(c.name, ids, c.n, c.long)
			r.measure(t, phase+" "+c.name, "appt_bookings")
			if c.name == "busy owner today" {
				bookingGenericPlan(t, r, phase)
			}
		}
		upcoming, err := q.ApptBookings(ctx, store.ApptBookingsParams{OwnerID: owner, Since: day})
		if err != nil {
			t.Fatal(err)
		}
		ids := make([]int64, len(upcoming))
		for i, row := range upcoming {
			ids[i] = row.ID
		}
		check("upcoming", ids, 401, true)
		r.measure(t, phase+" ApptBookings", "appt_bookings")
		// The newest page of ten thousand past bookings: seeks both
		// partial indexes, whichever others are there.
		past, err := q.ApptPastBookings(ctx, store.ApptPastBookingsParams{OwnerID: owner, Now: day, Before: day.AddDate(1, 0, 0), N: 26})
		if err != nil {
			t.Fatal(err)
		}
		ids = make([]int64, len(past))
		for i, row := range past {
			ids[i] = row.ID
		}
		check("past", ids, 26, false)
		r.measure(t, phase+" ApptPastBookings", "appt_bookings")
		next := day.Add(31 * 24 * time.Hour)
		bookingWriteCost(t, r, phase+" ApptCreateBooking", "booked", func(q *store.Queries) (store.ApptBooking, error) {
			hash := sha256.Sum256([]byte("dbscale-booking"))
			place, link := "Office", ""
			return q.ApptCreateBooking(ctx, store.ApptCreateBookingParams{
				OwnerID: owner, PageID: &page, Title: "Consultation", StartsAt: next, EndsAt: next.Add(time.Hour),
				Name: "Visitor", Email: "visitor@example.invalid", Zone: "UTC", Answers: []byte("[]"),
				TokenHash: hash[:], EventUid: "appt-dbscale", EventUri: "appt-dbscale.ics", BookedLocation: &place, BookedLink: &link,
			})
		})
		bookingWriteCost(t, r, phase+" ApptMoveBooking", "booked", func(q *store.Queries) (store.ApptBooking, error) {
			return q.ApptMoveBooking(ctx, store.ApptMoveBookingParams{ID: moving, StartsAt: next, EndsAt: next.Add(time.Hour)})
		})
		bookingWriteCost(t, r, phase+" ApptCancelBooking", "cancelled", func(q *store.Queries) (store.ApptBooking, error) {
			return q.ApptCancelBooking(ctx, moving)
		})
		// A newly built index can avoid all heap visits on vacuumed data.
		// Touch a spread of future rows and abort. This clears the affected
		// pages' all-visible bits but keeps live rows in their original heap
		// positions, so the first phase cannot scatter the second one's data.
		touch, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		tag, err := touch.Exec(ctx, `UPDATE appt_bookings SET title=title
			WHERE owner_id=$1 AND starts_at >= $2 AND status='booked' AND id % 7 = 0`, owner, day)
		if abort := touch.Rollback(ctx); err != nil || abort != nil || tag.RowsAffected() == 0 {
			t.Fatalf("touching future rows affected %d: %v, rollback %v", tag.RowsAffected(), err, abort)
		}
		rows, err := q.ApptBookedBetween(ctx, store.ApptBookedBetweenParams{OwnerID: owner, Since: day, Until: day.Add(24 * time.Hour)})
		if err != nil || len(rows) != 40 {
			t.Fatal("recently edited calendar", len(rows), err)
		}
		r.measure(t, phase+" busy owner after edits", "appt_bookings")
	}
}

// Force the reusable prepared plan too. PostgreSQL may choose a different
// index when it cannot inspect the owner's ID or the window.
func bookingGenericPlan(t *testing.T, r *probeRead, phase string) {
	t.Helper()
	ctx := t.Context()
	tx, err := r.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, "SET LOCAL plan_cache_mode = force_generic_plan"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "PREPARE booked_window AS "+r.sql); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = tx.Exec(ctx, "DEALLOCATE booked_window") }()
	args := append([]any{pgx.QueryExecModeSimpleProtocol}, r.args...)
	bookingSamples(t, phase+" busy owner generic", func() ([]byte, error) {
		var raw []byte
		err := tx.QueryRow(ctx, `EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)
			EXECUTE booked_window($1,$2,$3,$4)`, args...).Scan(&raw)
		return raw, err
	})
}

// Capture the real generated statement with its values. Both that first
// call and each EXPLAIN of the write are rolled back before repeating.
func bookingWriteCost(t *testing.T, r *probeRead, name, status string, call func(*store.Queries) (store.ApptBooking, error)) {
	t.Helper()
	ctx := t.Context()
	tx, err := r.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	r.sql = ""
	row, err := call(store.New(&meetingWrite{Tx: tx, read: r}))
	if err != nil || row.ID == 0 || row.Status != status || r.sql == "" {
		t.Fatalf("%s: %v, id %d, status %q", name, err, row.ID, row.Status)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	bookingSamples(t, name, func() ([]byte, error) {
		tx, err := r.Begin(ctx)
		if err != nil {
			return nil, err
		}
		defer func() { _ = tx.Rollback(context.Background()) }()
		var raw []byte
		err = tx.QueryRow(ctx, "EXPLAIN (ANALYZE, BUFFERS, WAL, FORMAT JSON) "+r.sql, r.args...).Scan(&raw)
		return raw, err
	})
}

func bookingSamples(t *testing.T, name string, sample func() ([]byte, error)) {
	t.Helper()
	var ms, wal []float64
	var blocks []int64
	var plan explained
	for range 15 {
		raw, err := sample()
		if err != nil {
			t.Fatal(err)
		}
		var rows []struct {
			Plan map[string]any `json:"Plan"`
			MS   float64        `json:"Execution Time"`
		}
		if err := json.Unmarshal(raw, &rows); err != nil || len(rows) != 1 {
			t.Fatalf("%s EXPLAIN: %v", name, err)
		}
		plan = explained{}
		walk(rows[0].Plan, &plan)
		if slices.Contains(plan.scans, "Seq Scan appt_bookings") {
			t.Fatalf("%s scanned all bookings", name)
		}
		ms = append(ms, rows[0].MS)
		blocks = append(blocks, plan.buffers)
		if b, ok := rows[0].Plan["WAL Bytes"].(float64); ok {
			wal = append(wal, b)
		}
	}
	slices.Sort(ms)
	slices.Sort(blocks)
	slices.Sort(wal)
	if len(wal) == len(ms) {
		t.Logf("%s median %.3f ms, %d buffers, %.0f WAL bytes, %v", name, ms[7], blocks[7], wal[7], plan.scans)
	} else {
		t.Logf("%s median %.3f ms, %d buffers, %v", name, ms[7], blocks[7], plan.scans)
	}
}
