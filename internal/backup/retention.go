package backup

import (
	"encoding/json"
	"sort"
	"time"

	"hearth/internal/backup/dbcopy"
)

// Policy is how many runs are kept: the newest of each of so many days,
// weeks, months and years, as restic's own forget counts them (a run kept
// for a day may also be the one kept for its week).
type Policy struct {
	Daily, Weekly, Monthly, Yearly int
}

type runTime struct {
	ID string
	At time.Time
}

// keepRuns is the set of run ids the policy keeps. Days, weeks (ISO),
// months and years are counted in zone, the schedule's own. The newest
// run is always kept.
func keepRuns(list []runTime, p Policy, zone *time.Location) map[string]bool {
	sorted := append([]runTime(nil), list...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].At.After(sorted[j].At) })
	keep := map[string]bool{}
	if len(sorted) > 0 {
		keep[sorted[0].ID] = true
	}
	bucket := func(n int, key func(time.Time) string) {
		seen := map[string]bool{}
		for _, r := range sorted {
			if len(seen) >= n {
				return
			}
			k := key(r.At.In(zone))
			if !seen[k] {
				seen[k] = true
				keep[r.ID] = true
			}
		}
	}
	bucket(p.Daily, func(t time.Time) string { return t.Format("2006-01-02") })
	bucket(p.Weekly, func(t time.Time) string { y, w := t.ISOWeek(); return itoa(int64(y)) + "-W" + itoa(int64(w)) })
	bucket(p.Monthly, func(t time.Time) string { return t.Format("2006-01") })
	bucket(p.Yearly, func(t time.Time) string { return t.Format("2006") })
	return keep
}

// dbSummary reads the database part's summary for the manifest.
func (s *Service) dbSummary(raw json.RawMessage) *dbcopy.Summary {
	if len(raw) == 0 {
		return nil
	}
	var sum dbcopy.Summary
	if json.Unmarshal(raw, &sum) != nil {
		return nil
	}
	return &sum
}
