package files_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/changes"
	"hearth/internal/db/store"
	"hearth/internal/files"
)

// The device's epochs on a write (docs/sync-api.md 8.1, changelog (l);
// internal/files epochs.go): judged under the hold of every change, and
// ordered against new epochs by the fence.
//
// Seen to fail: with the judgment taken out of holdAs (hold.go), the
// first change of TestEpochUnderTheHold that has no early check (a change
// of mtime) was made on the restored state; with the fence left out of
// the hold's set,
// TestEpochFence's new epochs committed while the write it waited for was
// still between its judgment and its record (its "without the fence"
// case shows that order, which is the fault the fence prevents).

// epochEnv is a race env with the feed that makes new epochs, as `hearth
// sync new-epoch` and the restore guard do.
type epochEnv struct {
	*raceEnv
	feed *changes.Feed
}

func newEpochEnv(t *testing.T) *epochEnv {
	e := newRaceEnv(t)
	key := make([]byte, 32)
	rand.Read(key)
	f, err := changes.New(changes.Deps{Pool: e.pool, Files: e.svc, MasterKey: key, GoneDays: 90, Outside: changes.FolderOutside(t.TempDir())})
	if err != nil {
		t.Fatal(err)
	}
	return &epochEnv{raceEnv: e, feed: f}
}

// home is the person's storage key.
func (e *epochEnv) home() string { return "home:" + strconv.FormatInt(e.u.ID, 10) }

// epoch is a storage's present epoch, its head made if it has none.
func (e *epochEnv) epoch(key string) string {
	e.t.Helper()
	if err := e.q.EnsureHead(e.ctx, key); err != nil {
		e.t.Fatal(err)
	}
	h, err := e.q.GetHead(e.ctx, key)
	if err != nil {
		e.t.Fatal(err)
	}
	return h.Epoch
}

// epochHead is a storage's last number.
func (e *epochEnv) epochHead(key string) int64 {
	return e.count(`SELECT coalesce((SELECT seq FROM fs_feed_heads WHERE storage_key = $1), 0)`, key)
}

// restore stands in for a restore of the server: new epochs, as the
// restore playbook's `hearth sync new-epoch` makes them.
func (e *epochEnv) restore() {
	e.t.Helper()
	if err := e.feed.NewEpoch(e.ctx); err != nil {
		e.t.Fatal(err)
	}
}

// TestEpochUnderTheHold: a device plans each change on the epoch it
// holds; the server is "restored" (new epochs) after the plan, and every
// change of every kind is refused 412 epoch with nothing changed: no
// number, no version, no trash item, no entry. The same change with the
// present epoch succeeds, as does one that names no epochs at all (WebDAV,
// the web app, a client built before the feature).
func TestEpochUnderTheHold(t *testing.T) {
	e := newEpochEnv(t)
	e.write(e.u, "/f.txt", "restored")
	e.write(e.u, "/other.txt", "other")
	if _, err := e.svc.Mkdir(e.ctx, e.u, "/dir"); err != nil {
		t.Fatal(err)
	}
	f, dir := e.row("/f.txt"), e.row("/dir")
	planned := files.WithEpochs(e.ctx, []string{e.epoch(e.home())})

	e.restore()
	head := e.head()
	counts := func() [3]int64 {
		return [3]int64{e.count(`SELECT count(*) FROM file_versions`), e.count(`SELECT count(*) FROM trash_items`), e.count(`SELECT count(*) FROM fs_entries`)}
	}
	before := counts()
	refused := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, files.ErrEpoch) {
			t.Fatalf("%s on a past epoch: %v, want 412 epoch", what, err)
		}
		if e.head() != head || counts() != before {
			t.Fatalf("%s on a past epoch changed something: head %d (was %d), counts %v (were %v)", what, e.head(), head, counts(), before)
		}
	}
	body := "the device's plan"
	sum := sha256.Sum256([]byte(body))
	_, err := e.svc.WriteTo(planned, e.u, files.Target{File: f.ID}, strings.NewReader(body), int64(len(body)),
		files.WriteOptions{IfMatch: f.Etag, Hash: sum[:]})
	refused("a replace", err)
	_, err = e.svc.WriteTo(planned, e.u, files.Target{Parent: dir.ID, Name: "new.txt"}, strings.NewReader(body), int64(len(body)),
		files.WriteOptions{IfNoneMatch: "*", Hash: sum[:]})
	refused("a create", err)
	mt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	_, err = e.svc.SetMetaOf(planned, e.u, f.ID, files.MetaOptions{MTime: &mt, Cond: files.Cond{IfMatch: f.Etag}})
	refused("a change of mtime", err)
	_, err = e.svc.MoveTo(planned, e.u, f.ID, dir.ID, "f.txt", files.MoveOptions{Cond: files.Cond{IfMatch: f.Etag}})
	refused("a move", err)
	_, err = e.svc.DeleteOf(planned, e.u, f.ID, files.DeleteOptions{Cond: files.Cond{IfMatch: f.Etag}})
	refused("a delete", err)
	_, err = e.svc.MkdirIn(planned, e.u, dir.ID, "sub")
	refused("a folder", err)
	_, err = e.svc.CopyTo(planned, e.u, f.ID, dir.ID, "copy.txt", files.CopyOptions{IfHash: f.ContentHash})
	refused("a copy", err)
	if got := e.read(e.u, "/f.txt"); got != "restored" {
		t.Fatalf("the restored file holds %q", got)
	}

	// The restore happens while the body arrives: after the early check,
	// before the hold. The hold's judgment is what refuses it.
	b := newHeldBody(body)
	present := files.WithEpochs(e.ctx, []string{e.epoch(e.home())})
	out := make(chan error, 1)
	go func() {
		_, err := e.svc.WriteTo(present, e.u, files.Target{File: f.ID}, b, int64(len(body)), files.WriteOptions{IfMatch: f.Etag, Hash: sum[:]})
		out <- err
	}()
	<-b.started
	e.restore()
	head = e.head()
	close(b.release)
	refused("a replace whose body arrived across a restore", <-out)

	// On the present epoch it is made.
	now := files.WithEpochs(e.ctx, []string{e.epoch(e.home())})
	d, err := e.svc.WriteTo(now, e.u, files.Target{File: f.ID}, strings.NewReader(body), int64(len(body)), files.WriteOptions{IfMatch: f.Etag, Hash: sum[:]})
	if err != nil || e.read(e.u, "/f.txt") != body {
		t.Fatalf("a replace on the present epoch: %v", err)
	}
	if _, err := e.svc.MoveTo(now, e.u, d.Row.ID, dir.ID, "f.txt", files.MoveOptions{Cond: files.Cond{IfMatch: d.Row.Etag}}); err != nil {
		t.Fatalf("a move on the present epoch: %v", err)
	}
	if _, err := e.svc.MkdirIn(now, e.u, dir.ID, "sub"); err != nil {
		t.Fatalf("a folder on the present epoch: %v", err)
	}
	// Without epochs, the doors that never send them write as before.
	if _, _, err := e.svc.Write(e.ctx, e.u, "/other.txt", strings.NewReader("webdav"), 6, files.WriteOptions{}); err != nil {
		t.Fatalf("a write without epochs: %v", err)
	}
	// An epoch named that is present, but of another storage, leaves home
	// unnamed: home is judged by its ordinary conditions alone
	// (changelog (m)). A stale etag is the ordinary 412; the right one is
	// made.
	tfKey := teamFolder(t, e.raceEnv)
	other := files.WithEpochs(e.ctx, []string{e.epoch(tfKey)})
	o := e.row("/other.txt")
	if _, err := e.svc.DeleteOf(other, e.u, o.ID, files.DeleteOptions{Cond: files.Cond{IfMatch: "stale"}}); errors.Is(err, files.ErrEpoch) || !errors.Is(err, files.ErrPrecondition) {
		t.Fatalf("a delete in home, unnamed, on a stale etag: %v, want the ordinary 412", err)
	}
	if _, err := e.svc.DeleteOf(other, e.u, o.ID, files.DeleteOptions{Cond: files.Cond{IfMatch: o.Etag}}); err != nil {
		t.Fatalf("a delete in home, unnamed, on its etag: %v", err)
	}
}

// teamFolder gives the person a space's library ("/Family", on a team
// folder's storage) and answers its storage key.
func teamFolder(t *testing.T, e *raceEnv) string {
	t.Helper()
	return spaceLibrary(t, e.svc, "Family", 1, e.u.ID)
}

// TestEpochUnnamedStorage is the simulator's C1 (changelog (m)): a device
// plans a move inside its home mount; the web moves the same file into a
// team folder meanwhile; the device's move, naming home's epoch alone,
// now also touches the team folder's storage, which its plan never read.
// That is no restore: the answer is the ordinary 412 with the entry as it
// is now (the web's move renewed its etag), never 412 epoch, and nothing
// changed. A named epoch that is stale is still 412 epoch with the same
// storage unnamed. A copy whose source is in a storage not named is
// judged by its ifHash alone: made when the source has those bytes, the
// ordinary 412 when it has not.
//
// Seen to fail: with the judgment per storage touched (changelog (l)'s
// judgeEpochs over the hold's places), the device's move was 412 epoch
// and the copy from the team folder with home's epoch was 412 epoch.
func TestEpochUnnamedStorage(t *testing.T) {
	e := newEpochEnv(t)
	tfKey := teamFolder(t, e.raceEnv)
	e.write(e.u, "/f.txt", "moving")
	if _, err := e.svc.Mkdir(e.ctx, e.u, "/dir"); err != nil {
		t.Fatal(err)
	}
	f, dir := e.row("/f.txt"), e.row("/dir")
	planned := files.WithEpochs(e.ctx, []string{e.epoch(e.home())})

	// The web moves it into the team folder (no epochs: the web holds none).
	if _, _, err := e.svc.Move(e.ctx, e.u, "/f.txt", "/Family/f.txt", false, nil); err != nil {
		t.Fatal(err)
	}
	head, tfHead := e.head(), e.epochHead(tfKey)
	_, err := e.svc.MoveTo(planned, e.u, f.ID, dir.ID, "f.txt", files.MoveOptions{Cond: files.Cond{IfMatch: f.Etag}})
	if errors.Is(err, files.ErrEpoch) {
		t.Fatalf("the device's move after the web's: 412 epoch, want the ordinary 412 (no restore happened)")
	}
	ref, ok := files.RefusedOf(err)
	if !errors.Is(err, files.ErrPrecondition) || !ok || ref.Failed != files.FailedIfMatch || ref.Entry == nil ||
		ref.Entry.ID != f.ID || ref.Entry.StorageKey != tfKey {
		t.Fatalf("the device's move after the web's: %v %+v, want 412 ifMatch with the entry in the team folder", err, ref)
	}
	if e.head() != head || e.epochHead(tfKey) != tfHead {
		t.Fatal("the refused move took a number")
	}
	// Planned again on the entry it was given (its etag, the team folder's
	// epoch now named too): made.
	both := files.WithEpochs(e.ctx, []string{e.epoch(e.home()), e.epoch(tfKey)})
	d, err := e.svc.MoveTo(both, e.u, f.ID, dir.ID, "f.txt", files.MoveOptions{Cond: files.Cond{IfMatch: ref.Entry.Etag}})
	if err != nil || d.Row.StorageKey != e.home() {
		t.Fatalf("the move planned again: %v %+v", err, d.Row)
	}

	// A copy from the team folder with home's epoch alone: the source's
	// storage is judged by ifHash only.
	e.write(e.u, "/Family/src.txt", "source")
	n, err := e.svc.Stat(e.ctx, e.u, "/Family/src.txt")
	if err != nil {
		t.Fatal(err)
	}
	src, err := e.q.GetEntryByID(e.ctx, n.ID)
	if err != nil {
		t.Fatal(err)
	}
	homeOnly := files.WithEpochs(e.ctx, []string{e.epoch(e.home())})
	wrong := sha256.Sum256([]byte("other bytes"))
	_, err = e.svc.CopyTo(homeOnly, e.u, src.ID, dir.ID, "bad.txt", files.CopyOptions{IfHash: wrong[:]})
	if ref, ok := files.RefusedOf(err); errors.Is(err, files.ErrEpoch) || !ok || ref.Failed != files.FailedIfHash {
		t.Fatalf("a copy from an unnamed storage on another hash: %v, want the ordinary 412 ifHash", err)
	}
	if _, err := e.svc.CopyTo(homeOnly, e.u, src.ID, dir.ID, "c.txt", files.CopyOptions{IfHash: src.ContentHash}); err != nil {
		t.Fatalf("a copy from an unnamed storage on its hash: %v", err)
	}
	if got := e.read(e.u, "/dir/c.txt"); got != "source" {
		t.Fatalf("the copy holds %q", got)
	}

	// A named epoch that is stale is a restore, whatever else is unnamed.
	g := e.row("/dir/f.txt")
	e.restore()
	head = e.head()
	fam, err := e.svc.Stat(e.ctx, e.u, "/Family")
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.MoveTo(planned, e.u, g.ID, fam.ID, "f.txt", files.MoveOptions{Cond: files.Cond{IfMatch: g.Etag}})
	if !errors.Is(err, files.ErrEpoch) || e.head() != head {
		t.Fatalf("a move to the team folder naming home's stale epoch: %v, want 412 epoch and nothing changed", err)
	}
}

// TestFolderNumberOfAnotherStorage: every storage counts its own changes,
// so a folder the web moves from home into a team folder can carry there
// the very number it had at home (seed 217183 of the sync simulator: the
// first thing to arrive in an empty share). The device's rename, planned
// at home, meets that number and must be refused like any other change it
// had not heard of: 412 ifSeq with the entry where it is now. The same for
// a folder's delete whose cursor is of the storage it has left.
//
// Seen to fail: without judgeNumber the device's rename took the folder
// back out of the team folder.
func TestFolderNumberOfAnotherStorage(t *testing.T) {
	e := newEpochEnv(t)
	tfKey := teamFolder(t, e.raceEnv)
	for i := range 20 {
		e.write(e.u, "/"+strconv.Itoa(i)+".txt", "x")
	}
	for _, p := range []string{"/first", "/second", "/d"} {
		if _, err := e.svc.Mkdir(e.ctx, e.u, p); err != nil {
			t.Fatal(err)
		}
	}
	e.epoch(tfKey)
	// Which number an arriving folder takes, counted from the head (the
	// second one: the first may bring the folder it goes into along).
	var head int64
	var came store.FsEntry
	for _, p := range []string{"/first", "/second"} {
		head, came = e.epochHead(tfKey), e.row(p)
		if _, _, err := e.svc.Move(e.ctx, e.u, p, "/Family"+p, false, nil); err != nil {
			t.Fatal(err)
		}
		var err error
		if came, err = e.q.GetEntryByID(e.ctx, came.ID); err != nil {
			t.Fatal(err)
		}
	}
	d := e.row("/d")
	e.write(e.u, "/other.txt", "x")
	// So the next one takes the number the folder has at home.
	want := d.ChangeSeq - (came.ChangeSeq - head)
	if n := e.count(`UPDATE fs_feed_heads SET seq = $1 WHERE storage_key = $2 AND seq < $1 RETURNING seq`, want, tfKey); n != want {
		t.Fatalf("the team folder's head: %d", n)
	}
	homeOnly := files.WithEpochs(e.ctx, []string{e.epoch(e.home())})
	top, err := e.svc.Stat(e.ctx, e.u, "/")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.Move(e.ctx, e.u, "/d", "/Family/d", false, nil); err != nil {
		t.Fatal(err)
	}
	now, err := e.q.GetEntryByID(e.ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if now.StorageKey != tfKey || now.ChangeSeq != d.ChangeSeq {
		t.Fatalf("the numbers do not coincide: %d in %s, was %d", now.ChangeSeq, now.StorageKey, d.ChangeSeq)
	}
	rename := func(ctx context.Context) (files.Done, error) {
		return e.svc.MoveTo(ctx, e.u, d.ID, top.ID, "renamed", files.MoveOptions{Cond: files.Cond{IfSeq: &d.ChangeSeq}})
	}
	_, err = rename(homeOnly)
	ref, ok := files.RefusedOf(err)
	if !errors.Is(err, files.ErrPrecondition) || !ok || ref.Failed != files.FailedIfSeq || ref.Entry == nil || ref.Entry.StorageKey != tfKey {
		t.Fatalf("the device's rename on home's number: %v %+v, want 412 ifSeq with the entry in the team folder", err, ref)
	}
	if _, err := rename(e.ctx); !errors.Is(err, files.ErrEpochUnnamed) {
		t.Fatalf("a rename that names no epoch: %v, want 428", err)
	}
	upTo := e.head()
	_, err = e.svc.DeleteOf(homeOnly, e.u, d.ID, files.DeleteOptions{Cond: files.Cond{UnchangedSince: &upTo, UnchangedIn: e.home()}})
	if ref, ok := files.RefusedOf(err); !ok || ref.Failed != files.FailedUnchangedSince {
		t.Fatalf("a delete on home's number: %v, want 412 unchangedSince", err)
	}
	// Planned again, the team folder's epoch named: made.
	both := files.WithEpochs(e.ctx, []string{e.epoch(e.home()), e.epoch(tfKey)})
	if done, err := rename(both); err != nil || done.Row.StorageKey != e.home() {
		t.Fatalf("the rename planned again: %v %+v", err, done.Row)
	}
}

// TestEpochLayers: epochs added to a context that has some are kept beside
// them (an upload session's and its finishing request's), without repeats,
// so each list must still hold.
func TestEpochLayers(t *testing.T) {
	ctx := files.WithEpochs(context.Background(), []string{"e_a", "e_b"})
	if got := files.EpochsOf(files.WithEpochs(ctx, []string{"e_b", "e_c"})); !slices.Equal(got, []string{"e_a", "e_b", "e_c"}) {
		t.Fatalf("layered to %v", got)
	}
	if got := files.EpochsOf(files.WithEpochs(ctx, nil)); len(got) != 2 {
		t.Fatalf("an empty list layered to %v", got)
	}
	if got := files.EpochsOf(files.WithEpochs(context.Background(), nil)); got != nil {
		t.Fatalf("no epochs became %v", got)
	}
}

// TestEpochFence: new epochs wait for a write that was judged on the old
// epoch until it is recorded, so the write is wholly before them; the
// next write on the old epoch is refused. Without the fence (a service
// whose holds hold nothing) the new epochs commit between the write's
// judgment and its record: the fault the fence prevents.
func TestEpochFence(t *testing.T) {
	run := func(t *testing.T, fence bool) {
		e := newEpochEnv(t)
		if !fence {
			e.svc.WithoutHolds()
		}
		e.write(e.u, "/f.txt", "restored")
		f := e.row("/f.txt")
		old := e.epoch(e.home())
		judged, release := make(chan struct{}), make(chan struct{})
		// The first write to be judged waits; any later one goes on (a
		// sync.Once would make the later ones wait for the first).
		var first atomic.Bool
		e.svc.SetCrashHook(func(point string) {
			if point == "write:judged" && first.CompareAndSwap(false, true) {
				close(judged)
				<-release
			}
		})
		body := "planned on the old epoch"
		sum := sha256.Sum256([]byte(body))
		wrote := make(chan error, 1)
		go func() {
			_, err := e.svc.WriteTo(files.WithEpochs(e.ctx, []string{old}), e.u, files.Target{File: f.ID}, strings.NewReader(body), int64(len(body)),
				files.WriteOptions{IfMatch: f.Etag, Hash: sum[:]})
			wrote <- err
		}()
		<-judged
		e.write(e.u, "/other.txt", "before")
		made := make(chan error, 1)
		go func() { made <- e.feed.NewEpoch(e.ctx) }()
		select {
		case err := <-made:
			close(release)
			<-wrote
			if fence {
				t.Fatalf("new epochs were made (%v) while a write judged on the old one was not recorded", err)
			}
			t.Log("without the fence: new epochs were made between a write's judgment and its record")
			return
		case <-time.After(500 * time.Millisecond):
		}
		if !fence {
			close(release)
			<-wrote
			<-made
			t.Fatal("without the fence the new epochs still waited: the test shows nothing")
		}
		// While the new epochs wait: a write that names no epochs (WebDAV,
		// the web app) and a read go on; a sync write on the old epoch
		// waits for them, and is then judged against them.
		other := e.row("/other.txt")
		late := make(chan error, 1)
		go func() {
			_, err := e.svc.DeleteOf(files.WithEpochs(e.ctx, []string{old}), e.u, other.ID, files.DeleteOptions{Cond: files.Cond{IfMatch: other.Etag}})
			late <- err
		}()
		quick := make(chan error, 1)
		go func() {
			_, _, err := e.svc.Write(e.ctx, e.u, "/third.txt", strings.NewReader("by webdav"), 9, files.WriteOptions{})
			if err == nil && e.read(e.u, "/other.txt") != "before" {
				err = errors.New("the read gave other bytes")
			}
			quick <- err
		}()
		select {
		case err := <-quick:
			if err != nil {
				t.Fatalf("a write without epochs while new epochs wait: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("a write without epochs waited for the new epochs")
		}
		select {
		case err := <-late:
			t.Fatalf("a sync write did not wait for the new epochs: %v", err)
		case <-time.After(200 * time.Millisecond):
		}
		close(release)
		if err := <-wrote; err != nil {
			t.Fatalf("the write judged before the new epochs: %v", err)
		}
		if err := <-made; err != nil {
			t.Fatal(err)
		}
		if e.epoch(e.home()) == old {
			t.Fatal("no new epoch")
		}
		if err := <-late; !errors.Is(err, files.ErrEpoch) {
			t.Fatalf("the sync write that waited for the new epochs: %v, want 412 epoch", err)
		}
		g := e.row("/f.txt")
		if _, err := e.svc.DeleteOf(files.WithEpochs(e.ctx, []string{old}), e.u, g.ID, files.DeleteOptions{Cond: files.Cond{IfMatch: g.Etag}}); !errors.Is(err, files.ErrEpoch) {
			t.Fatalf("a delete on the old epoch after the new ones: %v", err)
		}
	}
	t.Run("with the fence", func(t *testing.T) { run(t, true) })
	t.Run("without the fence", func(t *testing.T) { run(t, false) })
}
