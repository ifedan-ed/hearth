package changes

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"sync"
	"testing"

	"hearth/internal/files"
)

// The tests of the ruling R30 (docs/sync-api.md 18.7): one answer, one
// instant. Both failed before settle.go: the mounts' root paths were
// read before the page's snapshot, from the files service's mount table
// (cached for seconds, and per process). TestSRename lost 55 of 400
// changes (the review of 2026-11-25, finding 2); TestSOther gave the
// recipient the private folder that took the share's old name.

// sRenameFiles is how many files TestSRename changes (400 in the
// contract; SYNC_S_RENAME_FILES lowers it for a quick run).
func sRenameFiles() int {
	if n, err := strconv.Atoi(os.Getenv("SYNC_S_RENAME_FILES")); err == nil && n > 0 {
		return n
	}
	return 400
}

// TestSRename: 400 files in a share, each changed once, while the owner
// renames the share's top 51 times and the recipient's device reads the
// feed throughout. Caught up, the device has every change, each with the
// number the server gave it.
func TestSRename(t *testing.T) {
	w := newWorld(t)
	ada, bob := w.user("ada"), w.user("bob")
	w.mkdir(ada, "/S0")
	n := sRenameFiles()
	ids := make([]int64, n)
	for i := range ids {
		ids[i] = w.write(ada, fmt.Sprintf("/S0/f%03d.txt", i), "x").ID
	}
	share := w.share(ada, "/S0", bob)
	c := w.client(bob, "share:"+strconv.FormatInt(share, 10))

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	wg.Add(2)
	go func() { // the changes, by id: the path keeps moving
		defer wg.Done()
		x := true
		for _, id := range ids {
			// An entry that keeps moving away while its id is looked up is
			// answered 503 after a few tries (byid.go); a client asks again.
			for {
				_, err := w.files.SetMetaOf(w.ctx, ada, id, files.MetaOptions{Exec: &x})
				if errors.Is(err, files.ErrUnavailable) {
					continue
				}
				if err != nil {
					errs <- fmt.Errorf("exec of %d: %w", id, err)
					return
				}
				break
			}
		}
	}()
	go func() { // the renames of the shared top
		defer wg.Done()
		for i := 0; i < 51; i++ {
			if _, _, err := w.files.Move(w.ctx, ada, fmt.Sprintf("/S%d", i), fmt.Sprintf("/S%d", i+1), false, nil); err != nil {
				errs <- fmt.Errorf("rename %d: %w", i, err)
				return
			}
		}
	}()
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	reads := 0
	for running := true; running; {
		select {
		case <-done:
			running = false
		default:
			c.step(50)
			reads++
		}
	}
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	c.catchUp(0)
	missed := 0
	for _, id := range ids {
		row := w.entryRow(id)
		h, ok := c.held[EntryID(id)]
		if !ok || !h.Exec || h.Seq != row.ChangeSeq {
			missed++
		}
	}
	t.Logf("%d reads, %d answered 503 while the mounts changed", reads, c.unsettled)
	if missed > 0 {
		t.Fatalf("%d of %d changes never reached the device", missed, n)
	}
}

// TestSOther: two server processes on one database. The recipient's
// device has listed the share through the second. On the first, the owner
// changes a file in the share, renames the shared folder away and makes a
// folder of the old name with a private file. Read through the second,
// the device is never given the private folder or file, and is given the
// change.
func TestSOther(t *testing.T) {
	w := newWorld(t)
	ada, bob := w.user("ada"), w.user("bob")
	w.mkdir(ada, "/Shared")
	a := w.write(ada, "/Shared/a.txt", "a")
	share := w.share(ada, "/Shared", bob)
	mount := "share:" + strconv.FormatInt(share, 10)

	// The second process: its own files service (and so its own mount
	// table, which it fills now by serving bob) and feed, on the same
	// database, disk and key.
	second := files.New(files.Deps{Pool: w.pool, Primary: w.disk, Hub: w.hub, Log: slog.Default(), Locks: files.NewLocks(w.kv)})
	feed2, err := New(Deps{Pool: w.pool, Files: second, Store: w.disk, Hub: w.hub, MasterKey: w.master, GoneDays: 90, LineageDir: w.lineage, Log: slog.Default()})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := second.List(w.ctx, bob, "/Shared"); err != nil {
		t.Fatal(err)
	}
	c := w.client(bob, mount)
	first := w.feed
	w.feed = feed2 // the device reads through the second from here
	defer func() { w.feed = first }()

	x := true
	changed, err := w.files.SetMeta(w.ctx, ada, "/Shared/a.txt", files.MetaOptions{Exec: &x})
	if err != nil {
		t.Fatal(err)
	}
	w.move(ada, "/Shared", "/Elsewhere")
	w.mkdir(ada, "/Shared")
	private := w.write(ada, "/Shared/private.txt", "not shared")
	private2 := w.mkdir(ada, "/Shared/inner")

	c.catchUp(0)
	for _, id := range []int64{private.ID, private2.ID} {
		if _, ok := c.held[EntryID(id)]; ok {
			t.Fatalf("the device was given entry %d, which was never shared", id)
		}
	}
	h, ok := c.held[EntryID(a.ID)]
	if !ok || !h.Exec || h.Seq != changed.Row.ChangeSeq {
		t.Fatalf("the shared file's change was not given: %+v (held %v)", h, ok)
	}
	// And the mounts answer on the second shows the share's root where it
	// is now, by id.
	ms, err := feed2.Mounts(w.ctx, bob)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range ms.Mounts {
		if m.ID == mount && m.Root != EntryID(*w.entryRow(a.ID).ParentID) {
			t.Fatalf("the share's root is %s", m.Root)
		}
	}
}
