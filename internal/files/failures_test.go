package files_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/files"
	"hearth/internal/kv"
	"hearth/internal/storage"
	"hearth/internal/storage/local"
	"hearth/internal/testenv"
)

// What is left behind when a step fails: nothing half made, and nothing
// lost that was to be replaced.

// farFailing is external storage that, once on, takes no file named b.txt
// and renames nothing that is named New.
type farFailing struct {
	storage.Backend
	on bool
}

func (f *farFailing) Write(ctx context.Context, p string, r io.Reader, size int64) (storage.Info, error) {
	if f.on && storage.Name(p) == "b.txt" {
		return storage.Info{}, errors.New("the server went away")
	}
	return f.Backend.Write(ctx, p, r, size)
}

func (f *farFailing) Rename(ctx context.Context, from, to string) error {
	if f.on && storage.Name(from) == "New" {
		return errors.New("the server went away")
	}
	return f.Backend.Rename(ctx, from, to)
}

// onDisk names what is in a folder of a disk.
func onDisk(t *testing.T, dir string) string {
	t.Helper()
	list, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range list {
		names = append(names, f.Name())
	}
	return strings.Join(names, " ")
}

func TestFailedFolderCopies(t *testing.T) {
	var disk *farFailing
	e, dan, far := farEnvOn(t, func(b storage.Backend) storage.Backend {
		disk = &farFailing{Backend: b}
		return disk
	})
	for _, d := range []string{"/Src", "/Far/Old", "/Far/New"} {
		if _, err := e.svc.Mkdir(e.ctx, dan, d); err != nil {
			t.Fatal(err)
		}
	}
	e.write(dan, "/Src/a.txt", "a")
	e.write(dan, "/Src/b.txt", "b")
	e.write(dan, "/Far/Old/keep.txt", "keep")
	e.write(dan, "/Far/New/n.txt", "n")
	disk.on = true
	for _, c := range []struct {
		what string
		do   func() error
	}{
		{"copy to a free name", func() error { _, _, err := e.svc.Copy(e.ctx, dan, "/Src", "/Far/Copy", false, nil); return err }},
		{"move to a free name", func() error { _, _, err := e.svc.Move(e.ctx, dan, "/Src", "/Far/Copy", false, nil); return err }},
		{"copy over a folder", func() error { _, _, err := e.svc.Copy(e.ctx, dan, "/Src", "/Far/Old", true, nil); return err }},
		{"move over a folder", func() error { _, _, err := e.svc.Move(e.ctx, dan, "/Src", "/Far/Old", true, nil); return err }},
		{"rename over a folder", func() error { _, _, err := e.svc.Move(e.ctx, dan, "/Far/New", "/Far/Old", true, nil); return err }},
	} {
		if err := c.do(); err == nil {
			t.Errorf("%s: answered as made", c.what)
		}
		if got := onDisk(t, far); got != "New Old" {
			t.Errorf("%s: left %q", c.what, got)
		}
		if got := onDisk(t, filepath.Join(far, "Old")); got != "keep.txt" {
			t.Errorf("%s: the folder to replace holds %q", c.what, got)
		}
		if got := e.read(dan, "/Src/b.txt") + e.read(dan, "/Far/New/n.txt") + e.read(dan, "/Far/Old/keep.txt"); got != "bnkeep" {
			t.Errorf("%s: then read %q", c.what, got)
		}
	}
	disk.on = false
	if n, isNew, err := e.svc.Copy(e.ctx, dan, "/Src", "/Far/Old", true, nil); err != nil || isNew || n.Path != "/Far/Old" {
		t.Fatalf("copy over: %+v %v %v", n, isNew, err)
	}
	if got := onDisk(t, far) + ": " + onDisk(t, filepath.Join(far, "Old")); got != "New Old: a.txt b.txt" {
		t.Fatalf("after the copy: %s", got)
	}
	if _, isNew, err := e.svc.Move(e.ctx, dan, "/Far/New", "/Far/Old", true, nil); err != nil || isNew {
		t.Fatalf("rename over: %v %v", isNew, err)
	}
	if got := onDisk(t, far) + ": " + onDisk(t, filepath.Join(far, "Old")); got != "Old: n.txt" {
		t.Fatalf("after the rename: %s", got)
	}
	if got := e.read(dan, "/Far/Old/n.txt"); got != "n" {
		t.Fatalf("read %q", got)
	}
}

// stubborn is a primary store that does not remove one path.
type stubborn struct {
	*local.Backend
	keep string
}

func (b *stubborn) Remove(ctx context.Context, p string) error {
	if p == b.keep {
		return errors.New("input/output error")
	}
	return b.Backend.Remove(ctx, p)
}

// TestTrashExpiryGoesOn: an old item that cannot be removed does not keep
// the others in the trash.
func TestTrashExpiryGoesOn(t *testing.T) {
	plain := newEnv(t, nil)
	kv := testenv.Valkey(t)
	disk, err := local.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	primary := &stubborn{Backend: disk}
	svc := files.New(files.Deps{Pool: plain.pool, Primary: primary, Hub: events.NewHub(kv, slog.Default()), Log: slog.Default(), Locks: files.NewLocks(kv)})
	e := &env{t: t, pool: plain.pool, svc: svc, ctx: context.Background(), q: plain.q, us: plain.us}
	dan := e.user("dan")
	for _, p := range []string{"/a.txt", "/b.txt", "/c.txt"} {
		e.write(dan, p, p)
		if err := e.svc.Delete(e.ctx, dan, p, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.pool.Exec(e.ctx, `UPDATE trash_items SET deleted_at = now() - interval '10 years'`); err != nil {
		t.Fatal(err)
	}
	var first int64
	if err := e.pool.QueryRow(e.ctx, `SELECT min(id) FROM trash_items`).Scan(&first); err != nil {
		t.Fatal(err)
	}
	primary.keep = "trash/" + strconv.FormatInt(first, 10)
	if n, err := e.svc.ExpireTrash(e.ctx); n != 2 || err == nil {
		t.Errorf("with one that stays: %d removed, %v", n, err)
	}
	primary.keep = ""
	if n, err := e.svc.ExpireTrash(e.ctx); n != 1 || err != nil {
		t.Errorf("after: %d removed, %v", n, err)
	}
}

// TestEndedLocksLeaveTheList: a lock that ran out is off its storage's list
// once the folder it was in is looked at, and a live one stays.
func TestEndedLocksLeaveTheList(t *testing.T) {
	client := testenv.Valkey(t)
	l, ctx := files.NewLocks(client), context.Background()
	if _, err := l.Acquire(ctx, 1, "home:1", "a/gone.txt", false, false, "", 50*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Acquire(ctx, 1, "home:1", "a/open.txt", false, false, "", time.Minute); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if err := l.CheckTree(ctx, "home:1", "a", nil); !is(err, files.ErrLocked) {
		t.Fatalf("a folder with a locked file: %v", err)
	}
	left, err := client.Do(ctx, client.B().Smembers().Key(kv.Prefix+"locks:home:1").Build()).AsStrSlice()
	if err != nil || len(left) != 1 || left[0] != "a/open.txt" {
		t.Fatalf("still listed: %v %v", left, err)
	}
}

// TestLockOfAnother: a reader of a shared file, who is told its lock's
// token, can neither end nor extend the lock; an editor can.
func TestLockOfAnother(t *testing.T) {
	e := newEnv(t, nil)
	dan, eve := e.user("dan"), e.user("eve")
	n := e.write(dan, "/plan.txt", "x")
	share := func(perm files.Perm) {
		t.Helper()
		if _, err := e.pool.Exec(e.ctx, `DELETE FROM shares`); err != nil {
			t.Fatal(err)
		}
		if _, err := e.q.CreateShareRow(e.ctx, store.CreateShareRowParams{AutoPlace: true, OwnerID: dan.ID, FileID: n.ID, ShareType: "user", WithUserID: &eve.ID, Permissions: int32(perm)}); err != nil {
			t.Fatal(err)
		}
		e.svc.Invalidate()
	}
	lk, err := e.svc.LockPath(e.ctx, dan, "/plan.txt", false, false, "dan's editor", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	share(files.PermRead)
	if _, err := e.svc.RefreshLock(e.ctx, eve, "/plan.txt", lk.Token, time.Hour); statusOf(err) != 403 {
		t.Errorf("a reader extends it: %v", err)
	}
	if err := e.svc.UnlockPath(e.ctx, eve, "/plan.txt", lk.Token); statusOf(err) != 403 {
		t.Errorf("a reader ends it: %v", err)
	}
	if _, err := e.svc.RefreshLock(e.ctx, dan, "/plan.txt", lk.Token, time.Hour); err != nil {
		t.Errorf("its own person extends it: %v", err)
	}
	// Who may only add things locks nothing that is there.
	share(files.PermRead | files.PermCreate)
	if _, err := e.svc.LockPath(e.ctx, eve, "/plan.txt", false, true, "eve's", time.Minute); statusOf(err) != 403 {
		t.Errorf("somebody who may not change it locks it: %v", err)
	}
	// A link's visitor has dan's id, and dan's lock is not theirs.
	visitor, _, err := e.svc.ScopedUser(e.ctx, dan, n.ID, files.PermRead)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RefreshLock(e.ctx, visitor, "/", lk.Token, time.Hour); statusOf(err) != 403 {
		t.Errorf("a visitor who may only look extends it: %v", err)
	}
	if err := e.svc.UnlockPath(e.ctx, visitor, "/", lk.Token); statusOf(err) != 403 {
		t.Errorf("a visitor who may only look ends it: %v", err)
	}
	share(files.PermRead | files.PermUpdate)
	if err := e.svc.UnlockPath(e.ctx, eve, "/plan.txt", lk.Token); err != nil {
		t.Errorf("an editor ends it: %v", err)
	}
}

// TestRecentBesideAShare: what somebody changes beside a folder they
// share takes no place in the other person's Recent.
func TestRecentBesideAShare(t *testing.T) {
	e := newEnv(t, nil)
	dan, eve := e.user("dan"), e.user("eve")
	e.write(eve, "/mine.txt", "x")
	shared, err := e.svc.Mkdir(e.ctx, dan, "/Shared")
	if err != nil {
		t.Fatal(err)
	}
	e.write(dan, "/Shared/theirs.txt", "x")
	for i := range 10 {
		e.write(dan, "/own"+strconv.Itoa(i)+".txt", "x")
	}
	if _, err := e.q.CreateShareRow(e.ctx, store.CreateShareRowParams{AutoPlace: true, OwnerID: dan.ID, FileID: shared.ID, ShareType: "user", WithUserID: &eve.ID, Permissions: int32(files.PermRead)}); err != nil {
		t.Fatal(err)
	}
	e.svc.Invalidate()
	got, err := e.svc.Recent(e.ctx, eve, 2)
	if err != nil || len(got) != 2 || got[0].Name != "theirs.txt" || got[1].Name != "mine.txt" {
		t.Fatalf("recent: %+v %v", got, err)
	}
}

// TestHashingWhileBusy: a run that finds no room for its whole time ends,
// rather than ask the database again and again until then.
func TestHashingWhileBusy(t *testing.T) {
	e := newEnv(t, nil)
	e.write(e.user("dan"), "/a.txt", "x")
	if _, err := e.pool.Exec(e.ctx, `UPDATE fs_entries SET content_hash = NULL`); err != nil {
		t.Fatal(err)
	}
	asked := 0
	h := e.svc.NewHasher(1<<20, func() bool { asked++; return true })
	if run, err := h.Run(e.ctx, 3*time.Second); err != nil || run.Files != 0 || asked != 1 {
		t.Fatalf("%+v %v, asked %d times", run, err, asked)
	}
}
