package changes

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/atrest"
	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/storage"
	"hearth/internal/storage/local"
	"hearth/internal/testenv"
)

// The feed's guarantees F1 to F9 and the hash column's B1, B3, B4, B5
// (docs/sync-api.md 6.9 and 18.2), each a test of that name; the model
// test (model_test.go) runs them all together on random operations.

// TestF1 has twenty writers number changes in one storage while a client
// reads the feed over and over in small pages: no change ever comes with
// a number at or below a cursor it was already handed (the client's own
// check), and the tree it ends with is the person's.
func TestF1(t *testing.T) {
	w := newWorld(t)
	ada := w.user("ada")
	w.mkdir(ada, "/w")
	c := w.client(ada, "home")
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for g := 0; g < 20; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 15; i++ {
				p := fmt.Sprintf("/w/g%d-%d.txt", g, i%5)
				if _, _, err := w.files.Write(w.ctx, ada, p, strings.NewReader(p+fmt.Sprint(i)), -1, files.WriteOptions{}); err != nil {
					t.Error(err)
					return
				}
			}
		}(g)
	}
	reads := 0
	go func() { wg.Wait(); close(stop) }()
	for done := false; !done; {
		select {
		case <-stop:
			done = true
		default:
		}
		c.catchUp(3)
		reads++
	}
	c.catchUp(7)
	c.check("")
	if reads < 2 {
		t.Fatalf("the reader read only %d times while the writers wrote", reads)
	}
}

// TestF2 applies the same changes twice (a retry from an old cursor, a
// listing after the feed): the tree is the same.
func TestF2(t *testing.T) {
	w := newWorld(t)
	ada := w.user("ada")
	c := w.client(ada, "home")
	old := c.cursor
	w.mkdir(ada, "/a")
	w.write(ada, "/a/x.txt", "one")
	w.move(ada, "/a/x.txt", "/y.txt")
	c.catchUp(2)
	c.check("")
	// Again from the old cursor, and a listing of the root on top.
	c.cursor, c.lastSeq = old, c.seqOf(old)
	c.catchUp(1)
	c.listFolder(c.rootID())
	c.check("")
}

func (c *client) rootID() string {
	for id, e := range c.held {
		if e.Parent == nil {
			return id
		}
	}
	c.w.t.Fatal("no root held")
	return ""
}

// TestF3 reads a page that ends between a child and its parent's latest
// change (a folder renamed after a file was made in it): the page carries
// the folder too, numbered with the page's end, and the folder's own
// change still follows.
func TestF3(t *testing.T) {
	w := newWorld(t)
	ada := w.user("ada")
	c := w.client(ada, "home")
	w.mkdir(ada, "/p")
	w.write(ada, "/p/child.txt", "c")
	w.move(ada, "/p", "/q") // the folder's number is now above its child's
	p, err := w.feed.Changes(w.ctx, ada, "home", c.cursor, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !p.More || len(p.Changes) != 2 || p.Changes[0].Upsert == nil || p.Changes[1].Upsert == nil {
		t.Fatalf("the first page of one should hold the child and its folder, with more: %+v", p)
	}
	child, folder := p.Changes[0].Upsert, p.Changes[1].Upsert
	if child.Name != "child.txt" || folder.Name != "q" || *child.Parent != folder.ID || folder.Seq != c.seqOf(p.Cursor) {
		t.Fatalf("the first page of one holds %+v and %+v", child, folder)
	}
	next, err := w.feed.Changes(w.ctx, ada, "home", p.Cursor, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(next.Changes) != 1 || next.Changes[0].Upsert == nil || next.Changes[0].Upsert.ID != folder.ID || next.Changes[0].Upsert.Seq <= folder.Seq {
		t.Fatalf("the second page should hold the folder's own change: %+v", next)
	}
	c.catchUp(1)
	c.check("")
}

// TestFolderLeavesBetweenPages: a client has read a page that ends between
// an entry and the latest change of the folder it is in, and a folder
// further up leaves the mount before the next page. Its one marker must
// take everything with it: the entry once stayed with the client for good,
// in a folder it was never told of.
func TestFolderLeavesBetweenPages(t *testing.T) {
	for name, change := range map[string]func(w *world, ada files.User){
		"renamed": func(w *world, ada files.User) {
			w.mkdir(ada, "/top/new")
			w.write(ada, "/top/new/x.txt", "x")
			w.move(ada, "/top/new", "/top/named")
		},
		// What comes from another storage is numbered in id order: the
		// older folder inside before the newer one around it.
		"from another storage": func(w *world, ada files.User) {
			w.mkdir(ada, "/Team/inner")
			w.mkdir(ada, "/Team/outer")
			w.move(ada, "/Team/inner", "/Team/outer/inner")
			w.move(ada, "/Team/outer", "/top/outer")
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			ada := w.user("ada")
			w.teamFolder("Team", ada)
			w.mkdir(ada, "/top")
			c := w.client(ada, "home")
			change(w, ada)
			if !c.step(1) {
				t.Fatal("one page of one held every change")
			}
			if err := w.files.Delete(w.ctx, ada, "/top", nil); err != nil {
				t.Fatal(err)
			}
			c.catchUp(1)
			c.check("")
		})
	}
}

// TestFolderLeavesDuringListing is the same in a listing, which pages by
// id: an old file in newer folders comes before them, and the upper folder
// is trashed between two pages.
func TestFolderLeavesDuringListing(t *testing.T) {
	w := newWorld(t)
	ada := w.user("ada")
	c := w.client(ada, "home")
	w.write(ada, "/x.txt", "x")
	w.mkdir(ada, "/top")
	w.mkdir(ada, "/top/one")
	w.mkdir(ada, "/top/one/two")
	w.move(ada, "/x.txt", "/top/one/two/x.txt")
	c.betweenPages = func() {
		if err := w.files.Delete(w.ctx, ada, "/top", nil); err != nil {
			t.Fatal(err)
		}
	}
	c.list()
	if c.betweenPages != nil {
		t.Fatal("the listing had one page")
	}
	c.catchUp(0)
	c.check("")
}

// TestPlacedFolderChangedAgain: a folder with old contents is restored,
// and changes once more (its encryption is turned on) before a device that
// reads page by page is told of it. The device's cursor has then passed
// the restore's number: the folder must still say that it is to be listed,
// or its contents never come.
func TestPlacedFolderChangedAgain(t *testing.T) {
	w, _ := newCryptWorld(t)
	ada := w.user("ada")
	w.mkdir(ada, "/Secret")
	w.write(ada, "/Secret/old.txt", "old")
	if err := w.files.Delete(w.ctx, ada, "/Secret", nil); err != nil {
		t.Fatal(err)
	}
	c := w.client(ada, "home")
	items, err := w.files.Trash(w.ctx, ada)
	if err != nil || len(items) != 1 {
		t.Fatalf("the trash: %v %v", items, err)
	}
	if _, err := w.files.RestoreTrash(w.ctx, ada, items[0].ID); err != nil {
		t.Fatal(err)
	}
	w.write(ada, "/other.txt", "other")
	if _, err := w.files.SetEncryption(w.ctx, ada, "/Secret", files.CryptRest, nil); err != nil {
		t.Fatal(err)
	}
	if !c.step(1) {
		t.Fatal("one page of one held every change")
	}
	c.catchUp(1)
	c.check("")
}

// TestFolderAheadIsOlderThanItsMarker: the folder a page carries early may
// have left the mount and come back since the entry's change. Its marker,
// in the next page, must still count for the client, which holds what was
// removed from the folder while it was away.
func TestFolderAheadIsOlderThanItsMarker(t *testing.T) {
	w := newWorld(t)
	ada, bob := w.user("ada"), w.user("bob")
	w.mkdir(ada, "/Shared")
	w.mkdir(ada, "/Shared/a")
	w.write(ada, "/Shared/a/old.txt", "old")
	c := w.client(bob, fmt.Sprintf("share:%d", w.share(ada, "/Shared", bob)))
	w.write(ada, "/Shared/a/new.txt", "new")
	w.move(ada, "/Shared/a", "/a")
	if err := w.files.Delete(w.ctx, ada, "/a/old.txt", nil); err != nil {
		t.Fatal(err)
	}
	w.move(ada, "/a", "/Shared/a")
	if !c.step(1) {
		t.Fatal("one page of one held every change")
	}
	c.catchUp(1)
	c.check("Shared")
}

// TestF4 moves a file between a person's home and a team folder over and
// over while a reader looks at both storages in one snapshot each time:
// the marker in one storage and the entry in the other are always seen
// together (both halves of the move commit as one).
func TestF4(t *testing.T) {
	w := newWorld(t)
	ada := w.user("ada")
	w.teamFolder("Team", ada)
	n := w.write(ada, "/f.txt", "moving")
	home, team := "home:"+fmt.Sprint(ada.ID), "tf:1"
	stop := make(chan struct{})
	var moves int
	go func() {
		defer close(stop)
		from, to := "/f.txt", "/Team/f.txt"
		for i := 0; i < 40; i++ {
			if _, _, err := w.files.Move(w.ctx, ada, from, to, false, nil); err != nil {
				t.Error(err)
				return
			}
			from, to = to, from
			moves++
		}
	}()
	looks := 0
	for done := false; !done; looks++ {
		select {
		case <-stop:
			done = true
		default:
		}
		err := pgx.BeginTxFunc(w.ctx, w.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
			var where string
			var inHome, inTeam int
			if err := tx.QueryRow(w.ctx, "SELECT storage_key FROM fs_entries WHERE id = $1", n.ID).Scan(&where); err != nil {
				return err
			}
			if err := tx.QueryRow(w.ctx, "SELECT count(*) FILTER (WHERE storage_key = $2), count(*) FILTER (WHERE storage_key = $3) FROM fs_gone WHERE entry_id = $1 AND reason = 'moved'",
				n.ID, home, team).Scan(&inHome, &inTeam); err != nil {
				return err
			}
			// Starting at home: each move away leaves a marker where it was.
			if (where == team) != (inHome == inTeam+1) || (where == home) != (inHome == inTeam) {
				return fmt.Errorf("half a move seen: entry in %s, %d markers at home, %d in the team folder", where, inHome, inTeam)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if moves != 40 {
		t.Fatalf("%d moves", moves)
	}
	t.Logf("%d snapshots during 40 moves", looks)
}

// TestF5 follows a person's mounts from listings made at different
// moments through a mixed run of changes: after more is false each
// client holds exactly the person's tree.
func TestF5(t *testing.T) {
	w := newWorld(t)
	ada, bob := w.user("ada"), w.user("bob")
	w.mkdir(ada, "/Shared")
	w.share(ada, "/Shared", bob)
	early := w.client(bob, "share:1")
	w.mkdir(ada, "/Shared/a")
	w.write(ada, "/Shared/a/1.txt", "1")
	w.write(ada, "/Shared/2.txt", "2")
	late := w.client(bob, "share:1")
	w.move(ada, "/Shared/a", "/out")        // leaves the share
	w.move(ada, "/out", "/Shared/back")     // and comes back: gone, then upsert with list
	w.write(ada, "/Shared/back/3.txt", "3") // made while it was back
	if err := w.files.Delete(w.ctx, ada, "/Shared/2.txt", nil); err != nil {
		t.Fatal(err)
	}
	for _, c := range []*client{early, late} {
		c.catchUp(2)
		c.check("Shared")
	}
}

// TestF6 lists a mount in pages while it changes between the pages; the
// listing plus the feed from its cursor is exactly the tree.
func TestF6(t *testing.T) {
	w := newWorld(t)
	ada := w.user("ada")
	for i := 0; i < 12; i++ {
		w.write(ada, fmt.Sprintf("/f%02d.txt", i), "x")
	}
	c := &client{w: w, u: ada, mount: "home", held: map[string]Entry{}, resyncs: map[string]int{}}
	page, cur := "", ""
	for i := 0; ; i++ {
		tp, err := w.feed.Tree(w.ctx, ada, "home", "", page, 4)
		if err != nil {
			t.Fatal(err)
		}
		if cur == "" {
			cur = tp.Cursor
		}
		for _, e := range tp.Entries {
			c.held[e.ID] = e
		}
		// Between pages: one new, one renamed, one deleted, one replaced.
		w.write(ada, fmt.Sprintf("/new%d.txt", i), "n")
		w.move(ada, fmt.Sprintf("/f%02d.txt", i), fmt.Sprintf("/renamed%02d.txt", i))
		if err := w.files.Delete(w.ctx, ada, fmt.Sprintf("/f%02d.txt", 11-i), nil); err != nil && !errors.Is(err, files.ErrNotFound) {
			t.Fatal(err)
		}
		w.write(ada, fmt.Sprintf("/new%d.txt", i), "replaced")
		if tp.Page == nil {
			break
		}
		page = *tp.Page
	}
	c.cursor, c.lastSeq = cur, c.seqOf(cur)
	c.catchUp(5)
	c.check("")
}

// TestF7 waits with nothing changed, then a file changes: the wait
// answers within 2 seconds of the commit, through the event stream and
// also without it (a change the scanner finds sends no event).
func TestF7(t *testing.T) {
	w := newWorld(t)
	ada := w.user("ada")
	c := w.client(ada, "home")
	ms, err := w.feed.Mounts(w.ctx, ada)
	if err != nil {
		t.Fatal(err)
	}
	for _, how := range []string{"write", "behind Hearth's back"} {
		got := make(chan WaitResult, 1)
		go func() {
			r, err := w.feed.Wait(w.ctx, ada, map[string]string{"home": c.cursor}, ms.Tag, 20*time.Second, nil)
			if err != nil {
				t.Error(err)
			}
			got <- r
		}()
		time.Sleep(300 * time.Millisecond)
		var committed time.Time
		if how == "write" {
			w.write(ada, "/w.txt", time.Now().String())
			committed = time.Now()
		} else {
			if _, err := w.disk.Write(w.ctx, fmt.Sprintf("users/%d/files/disk.txt", ada.ID), strings.NewReader(time.Now().String()), -1); err != nil {
				t.Fatal(err)
			}
			if _, err := w.files.Scan(w.ctx, fmt.Sprintf("home:%d", ada.ID)); err != nil {
				t.Fatal(err)
			}
			committed = time.Now()
		}
		select {
		case r := <-got:
			if late := time.Since(committed); late > 2*time.Second || len(r.Changed) != 1 || r.Changed[0] != "home" {
				t.Fatalf("%s: answered %+v %v after the commit", how, r, late)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: no answer within 2 seconds of the commit", how)
		}
		c.catchUp(0)
	}
	// Nothing new: the wait runs its time and answers with nothing.
	start := time.Now()
	r, err := w.feed.Wait(w.ctx, ada, map[string]string{"home": c.cursor}, ms.Tag, 2*time.Second, nil)
	if err != nil || len(r.Changed) != 0 || r.MountsChanged || time.Since(start) < 2*time.Second {
		t.Fatalf("an idle wait: %+v %v after %v", r, err, time.Since(start))
	}
	// Another tag: at once.
	r, err = w.feed.Wait(w.ctx, ada, map[string]string{"home": c.cursor}, "m_other", 30*time.Second, nil)
	if err != nil || !r.MountsChanged || r.MountsTag != ms.Tag {
		t.Fatalf("a stale mounts tag: %+v %v", r, err)
	}
}

// TestF8 checks that the entry a write leaves is the one the feed then
// delivers, with the same number.
func TestF8(t *testing.T) {
	w := newWorld(t)
	ada := w.user("ada")
	c := w.client(ada, "home")
	n := w.write(ada, "/a.txt", "a")
	at, err := w.feed.Locate(w.ctx, ada, EntryID(n.ID))
	if err != nil {
		t.Fatal(err)
	}
	p, err := w.feed.Changes(w.ctx, ada, "home", c.cursor, 0)
	if err != nil {
		t.Fatal(err)
	}
	var fed *Entry
	for _, ch := range p.Changes {
		if ch.Upsert != nil && ch.Upsert.ID == EntryID(n.ID) {
			fed = ch.Upsert
		}
	}
	if fed == nil || fed.Seq != at.Entry.Seq || *fed.ETag != *at.Entry.ETag || *fed.Hash != *at.Entry.Hash || at.Mount != "home" {
		t.Fatalf("written %+v, fed %+v", at, fed)
	}
}

// TestF9 restarts the server between changes: cursors handed out before
// still work, and every change is in the feed with the number it had.
func TestF9(t *testing.T) {
	w := newWorld(t)
	ada := w.user("ada")
	c := w.client(ada, "home")
	w.write(ada, "/before.txt", "b")
	a, err := w.feed.Changes(w.ctx, ada, "home", c.cursor, 0)
	if err != nil {
		t.Fatal(err)
	}
	w.restart()
	b, err := w.feed.Changes(w.ctx, ada, "home", c.cursor, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Changes) != 1 || len(b.Changes) != 1 || a.Changes[0].Upsert.Seq != b.Changes[0].Upsert.Seq || a.Cursor != b.Cursor {
		t.Fatalf("before the restart %+v, after %+v", a, b)
	}
	w.write(ada, "/after.txt", "a")
	c.catchUp(0)
	c.check("")
}

// TestB1 writes through each door that exists today and checks that the
// stored hash is the SHA-256 of what a read returns. The doors are the
// files service's calls the HTTP layers make: Write is WebDAV's PUT, the
// web app's upload and editors, Office's save (internal/office, wopi.go)
// and the PDF tools'; FinishUpload is the chunked upload (the sync apps' v2
// and the web app's); Copy, RestoreVersion and RestoreTrash are their own.
// The sync API's own doors come with its HTTP layer.
func TestB1(t *testing.T) {
	w := newWorld(t)
	ada := w.user("ada")
	check := func(door, p string) {
		t.Helper()
		n, err := w.files.Stat(w.ctx, ada, p)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(w.read(ada, p))
		if e := w.entryRow(n.ID); !bytes.Equal(e.ContentHash, sum[:]) {
			t.Fatalf("%s: stored hash %x, content %x", door, e.ContentHash, sum)
		}
	}
	w.write(ada, "/put.txt", "one")
	check("write (create)", "/put.txt")
	w.write(ada, "/put.txt", "two, longer")
	check("write (replace)", "/put.txt")
	// Same length, same time: the bytes differ, so must the hash and etag.
	same := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, body := range []string{"aaaa", "bbbb"} {
		if _, _, err := w.files.Write(w.ctx, ada, "/same.txt", strings.NewReader(body), 4, files.WriteOptions{MTime: same}); err != nil {
			t.Fatal(err)
		}
		check("write (same size and time)", "/same.txt")
	}
	if _, err := w.files.StartUpload(w.ctx, ada, "up-b1-0000000001", "/chunked.bin", 6); err != nil {
		t.Fatal(err)
	}
	for i, part := range []string{"abc", "def"} {
		if err := w.files.PutChunk(w.ctx, ada, "up-b1-0000000001", i+1, strings.NewReader(part), 3); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := w.files.FinishUpload(w.ctx, ada, "up-b1-0000000001", "/chunked.bin", 6, files.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	check("chunked upload", "/chunked.bin")
	if _, _, err := w.files.Copy(w.ctx, ada, "/chunked.bin", "/copy.bin", false, nil); err != nil {
		t.Fatal(err)
	}
	check("copy", "/copy.bin")
	vs, err := w.files.Versions(w.ctx, ada, "/put.txt")
	if err != nil || len(vs) == 0 {
		t.Fatalf("versions: %v %v", vs, err)
	}
	if _, err := w.files.RestoreVersion(w.ctx, ada, "/put.txt", vs[0].ID); err != nil {
		t.Fatal(err)
	}
	check("version restore", "/put.txt")
	if err := w.files.Delete(w.ctx, ada, "/copy.bin", nil); err != nil {
		t.Fatal(err)
	}
	trash, err := w.files.Trash(w.ctx, ada)
	if err != nil || len(trash) != 1 {
		t.Fatalf("trash: %v %v", trash, err)
	}
	if _, err := w.files.RestoreTrash(w.ctx, ada, trash[0].ID); err != nil {
		t.Fatal(err)
	}
	check("trash restore", "/copy.bin")
}

// TestB3 changes a file on the disk behind Hearth's back: after the scan
// its hash is unknown, with a new etag and a new number; after the
// background job the hash is right, the etag the same, the number newer.
func TestB3(t *testing.T) {
	w := newWorld(t)
	ada := w.user("ada")
	n := w.write(ada, "/f.txt", "before")
	before := w.entryRow(n.ID)
	if _, err := w.disk.Write(w.ctx, fmt.Sprintf("users/%d/files/f.txt", ada.ID), strings.NewReader("after, and longer"), -1); err != nil {
		t.Fatal(err)
	}
	if _, err := w.files.Scan(w.ctx, fmt.Sprintf("home:%d", ada.ID)); err != nil {
		t.Fatal(err)
	}
	scanned := w.entryRow(n.ID)
	if scanned.ContentHash != nil || scanned.Etag == before.Etag || scanned.ChangeSeq <= before.ChangeSeq {
		t.Fatalf("after the scan: hash %x, etag %s (was %s), number %d (was %d)", scanned.ContentHash, scanned.Etag, before.Etag,
			scanned.ChangeSeq, before.ChangeSeq)
	}
	run, err := w.files.NewHasher(0, func() bool { return false }).Run(w.ctx, time.Minute)
	if err != nil || run.Files != 1 || run.Remaining != 0 {
		t.Fatalf("the job: %+v %v", run, err)
	}
	hashed := w.entryRow(n.ID)
	sum := sha256.Sum256([]byte("after, and longer"))
	if !bytes.Equal(hashed.ContentHash, sum[:]) || hashed.Etag != scanned.Etag || hashed.ChangeSeq <= scanned.ChangeSeq {
		t.Fatalf("after the job: hash %x, etag %s (was %s), number %d (was %d)", hashed.ContentHash, hashed.Etag, scanned.Etag,
			hashed.ChangeSeq, scanned.ChangeSeq)
	}
}

// newCryptWorld is newWorld on a primary store that can encrypt at rest,
// with the store as it lies on the disk.
func newCryptWorld(t *testing.T) (*world, storage.Backend) {
	t.Helper()
	raw, err := local.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pool := testenv.Postgres(t)
	master := make([]byte, 32)
	rand.Read(master)
	keys, err := atrest.NewKeyring(pool, master)
	if err != nil {
		t.Fatal(err)
	}
	return newWorldOn(t, atrest.Wrap(raw, keys, files.NewCryptPolicy(pool, keys)), keys), raw
}

// TestB4 writes into a folder encrypted at rest: the hash is of the plain
// bytes (what a read returns), not of what lies on the disk.
func TestB4(t *testing.T) {
	w, raw := newCryptWorld(t)
	ada := w.user("ada")
	dir := w.mkdir(ada, "/Secret")
	made := w.entryRow(dir.ID).ChangeSeq
	if _, err := w.files.SetEncryption(w.ctx, ada, "/Secret", files.CryptRest, nil); err != nil {
		t.Fatal(err)
	}
	plain := "nobody reads this on the disk"
	n := w.write(ada, "/Secret/s.txt", plain)
	stored, err := raw.Read(w.ctx, fmt.Sprintf("users/%d/files/Secret/s.txt", ada.ID), 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	onDisk, _ := io.ReadAll(stored)
	stored.Close()
	sum := sha256.Sum256([]byte(plain))
	if bytes.Contains(onDisk, []byte(plain)) || !bytes.Equal(w.entryRow(n.ID).ContentHash, sum[:]) {
		t.Fatalf("sealed on disk %v; stored hash %x, of the plain bytes %x", !bytes.Contains(onDisk, []byte(plain)), w.entryRow(n.ID).ContentHash, sum)
	}
	// The folder's encryption is a change sync clients see: it was numbered.
	if w.entryRow(dir.ID).ChangeSeq <= made {
		t.Fatal("turning encryption on did not number the folder")
	}
}

// TestExec sets a file's execute bit: a new etag and number when it
// changes, nothing when it is already so.
func TestExec(t *testing.T) {
	w := newWorld(t)
	ada := w.user("ada")
	n := w.write(ada, "/run.sh", "#!/bin/sh")
	before := w.entryRow(n.ID)
	if _, err := w.files.SetExec(w.ctx, ada, "/run.sh", true, nil); err != nil {
		t.Fatal(err)
	}
	set := w.entryRow(n.ID)
	if !set.Exec || set.Etag == before.Etag || set.ChangeSeq <= before.ChangeSeq {
		t.Fatalf("set: %+v", set)
	}
	if _, err := w.files.SetExec(w.ctx, ada, "/run.sh", true, nil); err != nil {
		t.Fatal(err)
	}
	if again := w.entryRow(n.ID); again.Etag != set.Etag || again.ChangeSeq != set.ChangeSeq {
		t.Fatalf("setting it again changed it: %+v", again)
	}
}

// TestB5 runs a short model (model_test.go), which checks after every
// quiet point that each hash a client holds is the hash of a read.
func TestB5(t *testing.T) {
	runModel(t, 5, 60)
}

// TestNewEpochCommand: `hearth sync new-epoch` gives every storage a new
// epoch, and a client's cursor is answered "expired, epoch" (the restore
// guard's own tests are lineage_test.go's).
func TestNewEpochCommand(t *testing.T) {
	w := newWorld(t)
	ada := w.user("ada")
	c := w.client(ada, "home")
	w.write(ada, "/a.txt", "a")
	c.catchUp(0)
	if err := w.feed.NewEpoch(w.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := w.feed.Changes(w.ctx, ada, "home", c.cursor, 0); !isExpired(err, ReasonEpoch) {
		t.Fatalf("an old cursor after new-epoch: %v", err)
	}
	c.catchUp(0)
	if c.resyncs[ReasonEpoch] != 1 {
		t.Fatalf("resyncs %v", c.resyncs)
	}
	c.check("")
}

// TestCursorRefusals: a cursor of another mount or another server is
// invalid; one past the head is "ahead"; one below dropped markers is
// "retention".
func TestCursorRefusals(t *testing.T) {
	w := newWorld(t)
	ada := w.user("ada")
	w.teamFolder("Team", ada)
	home := w.client(ada, "home")
	if _, err := w.feed.Changes(w.ctx, ada, "team:1", home.cursor, 0); !errors.Is(err, ErrCursorInvalid) {
		t.Fatalf("another mount's cursor: %v", err)
	}
	other, err := New(Deps{Pool: w.pool, Files: w.files, Store: w.disk, MasterKey: bytes.Repeat([]byte{7}, 32), GoneDays: 90, Outside: w.outside(), Log: w.feed.d.Log})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Changes(w.ctx, ada, "home", home.cursor, 0); !errors.Is(err, ErrCursorInvalid) {
		t.Fatalf("another server's cursor: %v", err)
	}
	cur, _ := w.feed.openCursor(home.cursor, "home")
	cur.Seq += 10
	if _, err := w.feed.Changes(w.ctx, ada, "home", w.feed.sealCursor(cur), 0); !isExpired(err, ReasonAhead) {
		t.Fatalf("a cursor past the head: %v", err)
	}
	n := w.write(ada, "/a.txt", "a")
	if err := w.files.Delete(w.ctx, ada, "/a.txt", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := w.pool.Exec(w.ctx, "UPDATE fs_gone SET at = now() - interval '91 days'"); err != nil {
		t.Fatal(err)
	}
	if dropped, err := w.feed.Prune(w.ctx); err != nil || dropped != 1 {
		t.Fatalf("prune: %d %v", dropped, err)
	}
	if _, err := w.feed.Changes(w.ctx, ada, "home", home.cursor, 0); !isExpired(err, ReasonRetention) {
		t.Fatalf("a cursor below a dropped marker: %v", err)
	}
	home.catchUp(0)
	if home.resyncs[ReasonRetention] != 1 || home.held[EntryID(n.ID)].ID != "" {
		t.Fatalf("after the resync: %v", home.resyncs)
	}
	home.check("")
}

// TestOverlappingShares: a folder shared with bob and, separately, a
// folder inside it: each entry comes through one mount, the inner root as
// an empty folder in the outer one, and a file moving between them is
// gone from one and new in the other.
func TestOverlappingShares(t *testing.T) {
	w := newWorld(t)
	ada, bob := w.user("ada"), w.user("bob")
	w.mkdir(ada, "/Outer")
	w.mkdir(ada, "/Outer/Inner")
	w.write(ada, "/Outer/Inner/deep.txt", "d")
	w.write(ada, "/Outer/top.txt", "t")
	w.share(ada, "/Outer", bob)
	w.share(ada, "/Outer/Inner", bob)
	outer, inner := w.client(bob, "share:1"), w.client(bob, "share:2")
	if len(outer.held) != 3 || len(inner.held) != 2 {
		t.Fatalf("outer holds %d (want Outer, top.txt, Inner), inner %d (Inner, deep.txt)", len(outer.held), len(inner.held))
	}
	n := w.move(ada, "/Outer/top.txt", "/Outer/Inner/top.txt")
	outer.catchUp(0)
	inner.catchUp(0)
	if _, ok := outer.held[EntryID(n.ID)]; ok {
		t.Fatal("the outer mount still holds a file that moved into the inner one")
	}
	if _, ok := inner.held[EntryID(n.ID)]; !ok {
		t.Fatal("the inner mount does not hold the file that moved into it")
	}
	w.move(ada, "/Outer/Inner/deep.txt", "/Outer/deep.txt")
	outer.catchUp(0)
	inner.catchUp(0)
	if len(outer.held) != 3 || len(inner.held) != 2 {
		t.Fatalf("after the moves: outer %d, inner %d", len(outer.held), len(inner.held))
	}
}

// TestMovedInThenTrashed is hearth-sync's contract question Q6: a file
// moved inside the mount into a folder, then the folder trashed, both
// after the client's cursor. The client still holds the file at its old
// place; the folder's marker cannot reach it, the file's move marker
// does (docs/sync-api.md 6.3). Also when the folder itself moved after
// the file came in, and when it left the mount by a move instead.
func TestMovedInThenTrashed(t *testing.T) {
	w := newWorld(t)
	ada, bob := w.user("ada"), w.user("bob")
	w.mkdir(ada, "/Shared")
	w.share(ada, "/Shared", bob)
	w.mkdir(ada, "/Shared/a")
	w.mkdir(ada, "/Shared/b")
	w.mkdir(ada, "/Shared/c")
	w.write(ada, "/Shared/a/f.txt", "f")
	w.write(ada, "/Shared/a/g.txt", "g")
	home, share := w.client(ada, "home"), w.client(bob, "share:1")
	w.move(ada, "/Shared/a/f.txt", "/Shared/b/f.txt")
	if err := w.files.Delete(w.ctx, ada, "/Shared/b", nil); err != nil {
		t.Fatal(err)
	}
	w.move(ada, "/Shared/a/g.txt", "/Shared/c/g.txt")
	w.move(ada, "/Shared/c", "/Shared/a/c")  // the folder moves after g came in
	w.move(ada, "/Shared/a/c", "/elsewhere") // and leaves the share
	for _, c := range []*client{home, share} {
		c.catchUp(1)
		c.check(map[string]string{"home": "", "share:1": "Shared"}[c.mount])
	}
}

// TestMovedInBetweenPagesThenTrashed: an entry the client holds moves into
// a folder and changes once more, and a page ends between the two: the
// page passes the move's number, the entry comes only with its last one.
// The folder is trashed before the next page. The client must have been
// told of the move by then, or the folder's marker takes nothing of what
// it still holds at the old place, for good.
func TestMovedInBetweenPagesThenTrashed(t *testing.T) {
	for name, change := range map[string]struct {
		move, again func(w *world, ada files.User)
	}{
		"file": {
			move:  func(w *world, ada files.User) { w.move(ada, "/f.txt", "/into/f.txt") },
			again: func(w *world, ada files.User) { w.write(ada, "/into/f.txt", "edited") },
		},
		"folder": {
			move:  func(w *world, ada files.User) { w.move(ada, "/dir", "/into/dir") },
			again: func(w *world, ada files.User) { w.move(ada, "/into/dir", "/into/named") },
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			ada := w.user("ada")
			w.mkdir(ada, "/into")
			w.write(ada, "/f.txt", "f")
			w.mkdir(ada, "/dir")
			w.write(ada, "/dir/x.txt", "x")
			c := w.client(ada, "home")
			change.move(w, ada)
			w.write(ada, "/other.txt", "other") // the page of one ends here
			change.again(w, ada)
			if !c.step(1) {
				t.Fatal("one page of one held every change")
			}
			if err := w.files.Delete(w.ctx, ada, "/into", nil); err != nil {
				t.Fatal(err)
			}
			c.catchUp(1)
			c.check("")
		})
	}
}

// device makes a sync device row for u (as the grant would).
func (w *world) device(u files.User) int64 {
	w.t.Helper()
	d, err := store.New(w.pool).CreateSyncDevice(w.ctx, store.CreateSyncDeviceParams{UserID: u.ID, Name: "laptop", Platform: "linux",
		Client: "test/1", Auth: "token"})
	if err != nil {
		w.t.Fatal(err)
	}
	return d.ID
}

// TestAck records a device's cursors, and skips what does not open.
func TestAck(t *testing.T) {
	w := newWorld(t)
	ada := w.user("ada")
	c := w.client(ada, "home")
	dev := w.device(ada)
	if err := w.feed.Ack(w.ctx, ada, dev, map[string]string{"home": c.cursor, "share:9": c.cursor, "team:1": "nonsense"}); err != nil {
		t.Fatal(err)
	}
	acks, err := store.New(w.pool).AcksOfDevice(w.ctx, dev)
	if err != nil || len(acks) != 1 || acks[0].Mount != "home" || acks[0].Seq != c.lastSeq {
		t.Fatalf("acks %+v %v", acks, err)
	}
}

// TestPruneAcked drops markers early only once every device of everyone
// who sees the storage has acknowledged past them: a second device that
// has not, or a share's recipient whose device has not, holds them; and a
// device behind the dropped markers is told "expired, retention", never
// given a page with markers missing.
func TestPruneAcked(t *testing.T) {
	w := newWorld(t)
	ada, bob := w.user("ada"), w.user("bob")
	w.mkdir(ada, "/Shared")
	w.write(ada, "/Shared/a.txt", "a")
	w.write(ada, "/b.txt", "b")
	mount := "share:" + strconv.FormatInt(w.share(ada, "/Shared", bob), 10)
	laptop, phone := w.device(ada), w.device(ada)
	bobs := w.device(bob)
	home := w.client(ada, "home")
	shared := w.client(bob, mount)
	stale := home.cursor
	if err := w.files.Delete(w.ctx, ada, "/b.txt", nil); err != nil {
		t.Fatal(err)
	}
	if err := w.files.Delete(w.ctx, ada, "/Shared/a.txt", nil); err != nil {
		t.Fatal(err)
	}
	home.catchUp(0)
	shared.catchUp(0)
	markers := func() int64 {
		n, err := store.New(w.pool).GoneCount(w.ctx)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	prune := func() {
		if _, err := w.feed.PruneAcked(w.ctx); err != nil {
			t.Fatal(err)
		}
	}
	ack := func(u files.User, dev int64, mount, cursor string) {
		if err := w.feed.Ack(w.ctx, u, dev, map[string]string{mount: cursor}); err != nil {
			t.Fatal(err)
		}
	}
	if markers() != 2 {
		t.Fatalf("markers %d, want 2", markers())
	}
	ack(ada, laptop, "home", home.cursor)
	prune()
	if markers() != 2 {
		t.Fatal("dropped although the phone has not acknowledged")
	}
	ack(ada, phone, "home", home.cursor)
	prune()
	if markers() != 2 {
		t.Fatal("dropped although the share's recipient has not acknowledged")
	}
	ack(bob, bobs, mount, shared.cursor)
	prune()
	if markers() != 0 {
		t.Fatalf("markers %d after every device acknowledged", markers())
	}
	if _, err := w.feed.Changes(w.ctx, ada, "home", stale, 0); !isExpired(err, ReasonRetention) {
		t.Fatalf("a cursor behind the dropped markers: %v", err)
	}
	if _, err := w.feed.Changes(w.ctx, ada, "home", home.cursor, 0); err != nil {
		t.Fatalf("an acknowledged cursor: %v", err)
	}
}

func isExpired(err error, reason string) bool {
	var e *ExpiredError
	return errors.As(err, &e) && e.Reason == reason
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for !ok() {
		select {
		case <-ctx.Done():
			t.Fatal("timed out")
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// TestSharedOnMountGoes: a share somebody made of what was shared with
// them is a mount only while they have it themselves. When that ends it
// goes from the mounts under a new tag, its listings and pages answer as
// for any share withdrawn, and when they have it again it is the same
// mount, under the tag it had.
func TestSharedOnMountGoes(t *testing.T) {
	w := newWorld(t)
	ada, bob, cal := w.user("ada"), w.user("bob"), w.user("cal")
	w.mkdir(ada, "/Plans")
	w.write(ada, "/Plans/one.txt", "1")
	first := w.share(ada, "/Plans", bob)
	n, err := w.files.Stat(w.ctx, ada, "/Plans")
	if err != nil {
		t.Fatal(err)
	}
	on, err := store.New(w.pool).CreateShareRow(w.ctx, store.CreateShareRowParams{AutoPlace: true, OwnerID: bob.ID, FileID: n.ID, ShareType: "user",
		WithUserID: &cal.ID, Permissions: int32(files.PermAll)})
	if err != nil {
		t.Fatal(err)
	}
	mount := "share:" + strconv.FormatInt(on.ID, 10)
	has := func() (string, int) {
		t.Helper()
		ms, err := w.feed.Mounts(w.ctx, cal)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range ms.Mounts {
			if m.ID == mount {
				return ms.Tag, m.Perms
			}
		}
		return ms.Tag, 0
	}
	tag, perms := has()
	if perms != int(files.PermAll) {
		t.Fatalf("the mount's rights: %d", perms)
	}
	c := w.client(cal, mount)

	// Bob may do less: so may Cal, and the tag says so.
	set := func(p files.Perm) {
		if err := store.New(w.pool).SetSharePermissions(w.ctx, store.SetSharePermissionsParams{ID: first, Permissions: int32(p)}); err != nil {
			t.Fatal(err)
		}
	}
	set(files.PermRead | files.PermShare)
	if less, perms := has(); less == tag || perms != int(files.PermRead|files.PermShare) {
		t.Fatalf("narrowed: rights %d, tag changed %v", perms, less != tag)
	}
	set(files.PermAll)

	// Bob leaves the share.
	leave := func(hidden bool) {
		if err := store.New(w.pool).SetShareMount(w.ctx, store.SetShareMountParams{ShareID: first, UserID: bob.ID, Path: "Plans", Hidden: hidden}); err != nil {
			t.Fatal(err)
		}
	}
	leave(true)
	if gone, perms := has(); gone == tag || perms != 0 {
		t.Fatalf("the mount stays: rights %d, tag changed %v", perms, gone != tag)
	}
	if _, err := w.feed.Tree(w.ctx, cal, mount, "", "", 3); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a listing of the mount that went: %v", err)
	}
	w.write(ada, "/Plans/two.txt", "2")

	leave(false)
	if again, perms := has(); again != tag || perms != int(files.PermAll) {
		t.Fatalf("back: rights %d, the tag it had %v", perms, again == tag)
	}
	c.catchUp(0)
	c.check("Plans")
}

// TestSharedTwiceIsOneMount: an item shared with a person twice is one
// mount with the rights of both. Its rights narrow under the same id when
// the wider share ends, and when the share that holds it ends the answer
// that lacks it has the other's mount, of the same root at the same path:
// no answer in between shows neither.
func TestSharedTwiceIsOneMount(t *testing.T) {
	w := newWorld(t)
	ada, bob := w.user("ada"), w.user("bob")
	w.mkdir(ada, "/Plans")
	w.write(ada, "/Plans/one.txt", "1")
	q := store.New(w.pool)
	set := func(id int64, p files.Perm) {
		if err := q.SetSharePermissions(w.ctx, store.SetSharePermissionsParams{ID: id, Permissions: int32(p)}); err != nil {
			t.Fatal(err)
		}
	}
	only := func(when string) Mount {
		t.Helper()
		ms, err := w.feed.Mounts(w.ctx, bob)
		if err != nil {
			t.Fatal(err)
		}
		var got []Mount
		for _, m := range ms.Mounts {
			if m.Kind == files.MountShare {
				got = append(got, m)
			}
		}
		if len(got) != 1 {
			t.Fatalf("%s: %d mounts of the item: %+v", when, len(got), got)
		}
		return got[0]
	}
	id := func(n int64) string { return "share:" + strconv.FormatInt(n, 10) }
	first := w.share(ada, "/Plans", bob)
	set(first, files.PermRead)
	c := w.client(bob, id(first))
	second := w.share(ada, "/Plans", bob)
	if m := only("both"); m.ID != id(first) || m.Perms != int(files.PermAll) || m.Path != "Plans" {
		t.Fatalf("both: %+v", m)
	}
	set(second, files.PermRead)
	if m := only("the wider share narrowed"); m.ID != id(first) || m.Perms != int(files.PermRead) {
		t.Fatalf("narrowed: %+v", m)
	}
	c.catchUp(0)
	c.check("Plans")

	// While the share that holds it ends, answers go on being asked for.
	was := only("before it ends")
	stop, done := make(chan struct{}), make(chan error, 1)
	go func() {
		for {
			ms, err := w.feed.Mounts(w.ctx, bob)
			if err == nil && len(ms.Mounts) != 2 {
				err = fmt.Errorf("an answer with %d mounts, not home and the item: %+v", len(ms.Mounts), ms.Mounts)
			}
			if err != nil {
				done <- err
				return
			}
			select {
			case <-stop:
				done <- nil
				return
			default:
			}
		}
	}()
	time.Sleep(20 * time.Millisecond)
	if err := q.DeleteShare(w.ctx, first); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	close(stop)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	m := only("the first ended")
	if m.ID != id(second) || m.Root != was.Root || m.Path != was.Path || m.Storage != was.Storage {
		t.Fatalf("the other's mount: %+v, was %+v", m, was)
	}
	if _, err := w.feed.Tree(w.ctx, bob, id(first), "", "", 3); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the ended mount's listing: %v", err)
	}
	c = w.client(bob, id(second))
	c.check("Plans")
}
