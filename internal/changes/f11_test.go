package changes

import (
	"fmt"
	"testing"
	"time"
)

// TestF11 (R25, docs/sync-api.md 6.7 and 6.9): a share's device caught up;
// the owner changes 100 files outside the share, and then removes 250
// (more markers than one look reads): the device's wait may answer, its
// /sync/changes is then empty with a new cursor, and the wait after that
// stays open for its whole time. Never a wait that answers again and
// again for the same changes.
func TestF11(t *testing.T) {
	w := newWorld(t)
	ada, bob := w.user("ada"), w.user("bob")
	w.mkdir(ada, "/share")
	w.write(ada, "/share/in.txt", "in")
	sh := w.share(ada, "/share", bob)
	mount := fmt.Sprintf("share:%d", sh)
	for i := range 250 {
		w.write(ada, fmt.Sprintf("/gone%03d.txt", i), "x")
	}
	c := w.client(bob, mount)
	c.catchUp(0)
	ms, err := w.feed.Mounts(w.ctx, bob)
	if err != nil {
		t.Fatal(err)
	}
	quiet := func(what string) {
		t.Helper()
		// Up to two answers, each followed by a read of the feed; then
		// the wait must stay open for its whole time.
		for range 2 {
			res, err := w.feed.Wait(w.ctx, bob, map[string]string{mount: c.cursor}, ms.Tag, time.Second, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Changed) == 0 {
				return
			}
			p, err := w.feed.Changes(w.ctx, bob, mount, c.cursor, 0)
			if err != nil {
				t.Fatal(err)
			}
			if len(p.Changes) != 0 || p.More {
				t.Fatalf("%s: the share's feed carried %d changes", what, len(p.Changes))
			}
			if p.Cursor == c.cursor {
				t.Fatalf("%s: the wait answered and the feed gave the same cursor", what)
			}
			c.cursor = p.Cursor
		}
		t.Fatalf("%s: the wait kept answering after the device caught up", what)
	}
	for i := range 100 {
		w.write(ada, fmt.Sprintf("/out%03d.txt", i), "changed")
	}
	quiet("100 changes outside the share")
	for i := range 250 {
		if err := w.files.Delete(w.ctx, ada, fmt.Sprintf("/gone%03d.txt", i), nil); err != nil {
			t.Fatal(err)
		}
	}
	quiet("250 removals outside the share")
}
