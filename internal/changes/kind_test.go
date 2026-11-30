package changes

import (
	"fmt"
	"strings"
	"testing"
)

// The scanner's rulings on what changed behind Hearth's back (R37,
// docs/sync-api.md 6.10): an id never changes its type, and a removal it
// finds is a removal for good, also on a mount with a trash.

// homeDisk is where a person's home lives on the world's disk.
func homeDisk(w *world, uid int64) string {
	return fmt.Sprintf("users/%d/files", uid)
}

// changesSince is one mount's feed after cursor, all of it.
func changesSince(t *testing.T, w *world, c *client) []Change {
	t.Helper()
	p, err := w.feed.Changes(w.ctx, c.u, c.mount, c.cursor, 0)
	if err != nil {
		t.Fatal(err)
	}
	return p.Changes
}

// TestKKind (R37): a file replaced on the backend by a folder of its name,
// then scanned: a gone `deleted` for the old id, then an upsert of a new
// id with type folder, with consecutive numbers. Never an upsert of the
// old id with another type.
func TestKKind(t *testing.T) {
	w := newWorld(t)
	ada := w.user("ada")
	old := w.write(ada, "/x", "a file")
	c := w.client(ada, "home")
	c.catchUp(0)
	dir := homeDisk(w, ada.ID)
	if err := w.disk.Remove(w.ctx, dir+"/x"); err != nil {
		t.Fatal(err)
	}
	if err := w.disk.MakeDir(w.ctx, dir+"/x"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.files.Scan(w.ctx, fmt.Sprintf("home:%d", ada.ID)); err != nil {
		t.Fatal(err)
	}
	chs := changesSince(t, w, c)
	var gone *Gone
	var up *Entry
	for _, ch := range chs {
		switch {
		case ch.Gone != nil && ch.Gone.ID == EntryID(old.ID):
			gone = ch.Gone
		case ch.Upsert != nil && ch.Upsert.Name == "x":
			if ch.Upsert.ID == EntryID(old.ID) {
				t.Fatalf("the old id came back as a %s", ch.Upsert.Type)
			}
			up = ch.Upsert
		}
	}
	if gone == nil || gone.Reason != "deleted" {
		t.Fatalf("the old id's marker: %+v (changes %+v)", gone, chs)
	}
	if up == nil || up.Type != "folder" || up.Seq != gone.Seq+1 {
		t.Fatalf("the new entry: %+v after marker %+v", up, gone)
	}
	c.catchUp(0)
	c.check("")
}

// TestKGone (R37): a file removed on the backend of a mount with a trash,
// then scanned: gone `deleted`, not `trashed` (the trash does not have it).
func TestKGone(t *testing.T) {
	w := newWorld(t)
	ada := w.user("ada")
	f := w.write(ada, "/f.txt", "here")
	c := w.client(ada, "home")
	c.catchUp(0)
	if err := w.disk.Remove(w.ctx, homeDisk(w, ada.ID)+"/f.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.files.Scan(w.ctx, fmt.Sprintf("home:%d", ada.ID)); err != nil {
		t.Fatal(err)
	}
	for _, ch := range changesSince(t, w, c) {
		if ch.Gone != nil && ch.Gone.ID == EntryID(f.ID) {
			if ch.Gone.Reason != "deleted" {
				t.Fatalf("a removal behind Hearth's back: marker %q", ch.Gone.Reason)
			}
			return
		}
	}
	t.Fatal("no marker for the removed file")
}

// TestKKindFolder (R37): a folder with files in it replaced on the backend
// by a file of its name, then scanned: one gone `deleted` for the folder
// (nothing for what was in it), then an upsert of a new id with type file,
// consecutive numbers; the folder's children have no rows left.
func TestKKindFolder(t *testing.T) {
	w := newWorld(t)
	ada := w.user("ada")
	dirNode := w.mkdir(ada, "/x")
	in1 := w.write(ada, "/x/a.txt", "a")
	w.write(ada, "/x/b.txt", "b")
	c := w.client(ada, "home")
	c.catchUp(0)
	dir := homeDisk(w, ada.ID)
	if err := w.disk.Remove(w.ctx, dir+"/x"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.disk.Write(w.ctx, dir+"/x", strings.NewReader("now a file"), -1); err != nil {
		t.Fatal(err)
	}
	if _, err := w.files.Scan(w.ctx, fmt.Sprintf("home:%d", ada.ID)); err != nil {
		t.Fatal(err)
	}
	var gone *Gone
	var up *Entry
	for _, ch := range changesSince(t, w, c) {
		switch {
		case ch.Gone != nil && ch.Gone.ID == EntryID(dirNode.ID):
			gone = ch.Gone
		case ch.Gone != nil:
			t.Fatalf("a marker for %s: what was in the folder goes with it", ch.Gone.ID)
		case ch.Upsert != nil && ch.Upsert.Name == "x":
			if ch.Upsert.ID == EntryID(dirNode.ID) {
				t.Fatalf("the folder's id came back as a %s", ch.Upsert.Type)
			}
			up = ch.Upsert
		}
	}
	if gone == nil || gone.Reason != "deleted" || up == nil || up.Type != "file" || up.Seq != gone.Seq+1 {
		t.Fatalf("marker %+v, new entry %+v", gone, up)
	}
	var left int
	if err := w.pool.QueryRow(w.ctx, "SELECT count(*) FROM fs_entries WHERE id = $1", in1.ID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("the folder's file still has a row (%d, %v)", left, err)
	}
	c.catchUp(0)
	c.check("")
}
