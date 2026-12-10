package caldav_test

// SPEED (docs/mail-integration.md, step 5): the bridge's first sync of a
// realistic account against Hearth's DAV: 2,000 events, 1,000 contacts,
// 200 tasks and 100 notes. What is measured is what the bridge does for
// a phone that was just set up: find the account and list its folders
// (FolderSync), then for each default folder one sync-collection from
// an empty token and the items in windows of 100 (one multiget each).
//
// The times depend on the machine and are printed; the statements do
// not, and are held: no request may cost a statement per item.

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"hearth/internal/db"
	"hearth/internal/pim"
)

// perRequest is the most statements one DAV request of the first sync
// may run, whatever the folder holds: signing in with the app password,
// finding the collection and reading what was asked for. A listing or a
// multiget that asked once per item would run hundreds.
const perRequest = 30

func TestBridgeFirstSyncSpeed(t *testing.T) {
	if testing.Short() {
		t.Skip("seeds a 3,300-item account")
	}
	e := newEnv(t)
	ada := e.phone("ada", "Ada")
	ctx, u := context.Background(), e.pimUser(ada)
	b := newBridge(t, e, ada)
	fs := b.list()

	// The account, stored as a copy (no scheduling, as an import does).
	seed := func(class string, n int, body func(uid, word string) string, ext string) {
		c, _ := e.collAt(ada, defaultOf(t, fs, class).href)
		for i := 0; i < n; i++ {
			uid := fmt.Sprintf("%s-%04d", strings.ToLower(class), i)
			if _, _, err := e.app.PIM.PutObject(ctx, u, c, uid+ext, []byte(body(uid, fmt.Sprintf("Item %d", i))), pim.Put{Origin: pim.OriginImport}); err != nil {
				t.Fatal(err)
			}
		}
	}
	seed("Calendar", 2000, bridgeEvent, ".ics")
	seed("Contacts", 1000, bridgeCard, ".vcf")
	seed("Tasks", 200, bridgeTask, ".ics")
	seed("Notes", 100, func(uid, word string) string { return bridgeNote(uid, word, strings.Repeat("A line of a note. ", 20)) }, ".ics")

	// measure runs one step and holds every request of it to perRequest.
	measure := func(what string, items int, fn func()) {
		t.Helper()
		before, sent := db.QueryCount(), 0
		for _, n := range b.sent {
			sent += n
		}
		start := time.Now()
		fn()
		took := time.Since(start)
		reqs := -sent
		for _, n := range b.sent {
			reqs += n
		}
		stmts := db.QueryCount() - before
		t.Logf("%-28s %5d items  %2d requests  %4d statements  %s", what, items, reqs, stmts, took.Round(time.Millisecond))
		if stmts > int64(reqs*perRequest) {
			t.Errorf("%s: %d statements for %d requests over %d items (more than %d a request: something asks once per item)",
				what, stmts, reqs, items, perRequest)
		}
	}

	b = newBridge(t, e, ada)
	measure("folders (FolderSync)", len(fs), func() {
		if got := b.list(); len(got) != len(fs) {
			t.Fatalf("folders %+v", got)
		}
	})
	total := time.Now()
	for _, c := range []struct {
		class string
		n     int
	}{{"Calendar", 2000}, {"Contacts", 1000}, {"Tasks", 200}, {"Notes", 100}} {
		coll := defaultOf(t, fs, c.class).href
		f := newFolder()
		measure(c.class+" sync-collection", c.n, func() {
			if d, ch := b.changes(coll, f); len(d) != 0 || len(ch) != 0 || len(f.pending) != c.n {
				t.Fatalf("%s: %d listed, want %d", c.class, len(f.pending), c.n)
			}
		})
		measure(c.class+" items (windows of 100)", c.n, func() {
			for len(f.pending) > 0 {
				if got := b.pull(coll, c.class == "Contacts", f, nil, 100); len(got) == 0 {
					t.Fatalf("%s: a window came back empty", c.class)
				}
			}
			if len(f.have) != c.n {
				t.Fatalf("%s: %d items read, want %d", c.class, len(f.have), c.n)
			}
		})
		measure(c.class+" Ping check", c.n, func() {
			if b.hasChanges(coll, f) {
				t.Fatalf("%s: changes straight after the first sync", c.class)
			}
		})
	}
	t.Logf("first sync of all four folders: %s", time.Since(total).Round(time.Millisecond))
}
