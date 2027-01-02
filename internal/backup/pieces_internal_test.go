package backup

import (
	"errors"
	"testing"
	"time"

	"hearth/internal/backup/restic"
)

// TestRestoreSaysWhatIsMissing: the notice of a restore counts what could
// not be restored, all of it and not only the twenty named.
func TestRestoreSaysWhatIsMissing(t *testing.T) {
	rep := PiecesReport{Folder: "/Restored", Files: 3}
	if got := rep.told(""); got != "Files restored into /Restored" {
		t.Errorf("a whole restore: %q", got)
	}
	for range 25 {
		rep.fail("a.txt", errors.New("the quota is full"))
	}
	if got := rep.told(""); got != "Files restored into /Restored. Could not be restored: 25" || len(rep.Errors) != 20 {
		t.Errorf("%q with %d errors", got, len(rep.Errors))
	}
}

// TestPickRun: a run is found by the beginning of its id, the newest of
// those that begin so.
func TestPickRun(t *testing.T) {
	var snaps []restic.Snapshot
	for i, run := range []string{"20261211T010000Z", "20261212T010000Z", "20261212T130000Z", "20261213T010000Z"} {
		snaps = append(snaps, restic.Snapshot{ID: run, Time: time.Unix(int64(i), 0), Tags: []string{"run=" + run}})
	}
	for run, want := range map[string]string{"": "20261213T010000Z", "latest": "20261213T010000Z",
		"20261212": "20261212T130000Z", "20261212T010000Z": "20261212T010000Z"} {
		if got := pickRun(snaps, run); got == nil || got.ID != want {
			t.Errorf("run %q: %+v, want %s", run, got, want)
		}
	}
	if got := pickRun(snaps, "2025"); got != nil {
		t.Errorf("a run that is not there: %+v", got)
	}
}
