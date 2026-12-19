//go:build dbprobe

package probe

import (
	"context"
	"slices"
	"testing"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/testenv"
)

// TestProbeBookingWindow measures the owner's calendar overlap check,
// including the long history of a busy owner, on both sides of 243.
func TestProbeBookingWindow(t *testing.T) {
	ctx := context.Background()
	pool, _ := testenv.FreshDatabase(t)
	if err := db.MigrateTo(ctx, pool, 242); err != nil {
		t.Fatal(err)
	}
	fillAccounts(t, pool)
	exec(t, pool, scaleFixture(t, "appointments"))
	var owners []int64
	if err := pool.QueryRow(ctx, "SELECT ARRAY(SELECT id FROM users ORDER BY id LIMIT 2)").Scan(&owners); err != nil || len(owners) != 2 {
		t.Fatalf("need both owners, got %v, %v", owners, err)
	}
	start := time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC)
	var moving int64
	if err := pool.QueryRow(ctx, "SELECT id FROM appt_bookings WHERE owner_id = $1 AND starts_at = $2",
		owners[0], start.Add(30*time.Minute)).Scan(&moving); err != nil {
		t.Fatal(err)
	}
	r := &probeRead{Pool: pool}
	q := store.New(r)
	before := make(map[string][]int64)
	for _, phase := range []string{"before", "after"} {
		if phase == "after" {
			at := time.Now()
			if err := db.MigrateTo(ctx, pool, 243); err != nil {
				t.Fatal(err)
			}
			t.Logf("migration 00243 took %s", time.Since(at).Round(time.Millisecond))
			var legacy int64
			if err := pool.QueryRow(ctx, "SELECT count(*) FROM appt_bookings WHERE booked_location IS NULL AND booked_link IS NULL").Scan(&legacy); err != nil || legacy != 100050 {
				t.Fatalf("legacy bookings got %d, %v, want 100050", legacy, err)
			}
		}
		for _, c := range []struct {
			name          string
			owner, except int64
			from, until   time.Duration
			want          int
		}{
			{"busy owner day", owners[0], 0, 0, 24 * time.Hour, 39},
			{"second owner day", owners[1], 0, 0, 24 * time.Hour, 39},
			{"rescheduling", owners[0], moving, 0, 24 * time.Hour, 38},
			{"both edges overlap", owners[0], 0, 15 * time.Minute, 75 * time.Minute, 3},
			{"cancelled between adjacent slots", owners[0], 0, 120 * time.Minute, 150 * time.Minute, 0},
		} {
			arg := store.ApptBookedBetweenParams{
				OwnerID: c.owner, ExceptID: c.except, Since: start.Add(c.from), Until: start.Add(c.until),
			}
			rows, err := q.ApptBookedBetween(ctx, arg)
			if err != nil || len(rows) != c.want {
				t.Fatalf("%s %s got %d bookings, %v, want %d", phase, c.name, len(rows), err, c.want)
			}
			ids := make([]int64, len(rows))
			pages := make(map[int64]bool)
			for i, row := range rows {
				if row.ID == c.except || row.PageID == nil || !row.StartsAt.Before(arg.Until) || !row.EndsAt.After(arg.Since) ||
					(i > 0 && !rows[i-1].StartsAt.Before(row.StartsAt)) {
					t.Fatalf("%s %s unexpected booking %+v", phase, c.name, row)
				}
				pages[*row.PageID] = true
				ids[i] = row.ID
			}
			if c.want > 0 && len(pages) != 2 {
				t.Fatalf("%s %s did not include both pages", phase, c.name)
			}
			if phase == "before" {
				before[c.name] = ids
			} else if !slices.Equal(ids, before[c.name]) {
				t.Fatalf("migration 243 changed %s", c.name)
			}
			r.measure(t, "ApptBookedBetween "+phase+" 243 "+c.name, "appt_bookings")
		}
	}
}
