package files_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/files"
	"hearth/internal/storage"
	"hearth/internal/storage/local"
	"hearth/internal/testenv"
)

// The write path's edges that the independent review of merge 2 found
// open (2026-11-25): each test was seen to fail on the code before its
// fix, as its comment says.

// TestPurgeDuringRestore: "delete forever" (or the trash's expiry) of an
// item while its restore is between two steps. The purge waits for the
// restore's hold and then finds nothing to purge: the file is back, with
// its id, and no intent is left. Seen to fail before purge held the
// item's place: the restore answered 503 for good, its intent could never
// be finished, and every later write of the file was refused.
func TestPurgeDuringRestore(t *testing.T) {
	for _, at := range []string{"untrash:intent", "untrash:shown"} {
		t.Run(at, func(t *testing.T) {
			e := newRaceEnv(t)
			n := e.write(e.u, "/a.txt", "come back")
			if err := e.svc.Delete(e.ctx, e.u, "/a.txt", nil); err != nil {
				t.Fatal(err)
			}
			items, _ := e.svc.Trash(e.ctx, e.u)
			purged := make(chan error, 1)
			started := false
			e.svc.SetCrashHook(func(point string) {
				if point == at && !started {
					// The purge runs now, while the restore is between its
					// steps: the restore goes on once the purge is done, or
					// after a moment when the purge waits for its hold.
					started = true
					done := make(chan struct{})
					go func() { purged <- e.svc.DeleteTrash(context.Background(), e.u, items[0].ID); close(done) }()
					select {
					case <-done:
					case <-time.After(500 * time.Millisecond):
					}
				}
			})
			got, err := e.svc.RestoreTrash(e.ctx, e.u, items[0].ID)
			e.svc.SetCrashHook(nil)
			if err != nil {
				t.Fatalf("the restore: %v", err)
			}
			if err := <-purged; err != nil && !errors.Is(err, files.ErrNotFound) {
				t.Fatalf("the purge: %v", err)
			}
			if got.ID != n.ID || e.read(e.u, "/a.txt") != "come back" {
				t.Fatalf("restored as %+v", got)
			}
			if c := e.count(`SELECT count(*) FROM fs_intents`); c != 0 {
				t.Fatalf("%d intents left", c)
			}
			e.write(e.u, "/a.txt", "written after")
		})
	}
}

// TestGoneBehindTheBack: a file whose bytes were removed on the disk
// behind Hearth's back, its row still there. A delete records it as
// removed for good ("deleted"), never as trashed; a move answers 404 and
// forgets it; neither leaves a trash item or an intent. Seen to fail
// before the check: the delete answered "trashed" and made a trash item
// holding nothing.
func TestGoneBehindTheBack(t *testing.T) {
	e := newRaceEnv(t)
	n := e.write(e.u, "/gone.txt", "x")
	m := e.write(e.u, "/gone2.txt", "y")
	home := filepath.Join(e.root, "users", strconv.FormatInt(e.u.ID, 10), "files")
	for _, f := range []string{"gone.txt", "gone2.txt"} {
		if err := os.Remove(filepath.Join(home, f)); err != nil {
			t.Fatal(err)
		}
	}
	g, err := e.svc.DeleteOf(e.ctx, e.u, n.ID, files.DeleteOptions{Cond: files.Cond{IfMatch: n.ETag}})
	if err != nil || g.Trashed {
		t.Fatalf("delete: %+v %v, want removed for good", g, err)
	}
	if r := e.count(`SELECT count(*) FROM fs_gone WHERE entry_id = $1 AND reason = 'deleted'`, n.ID); r != 1 {
		t.Fatalf("%d deleted markers", r)
	}
	if _, _, err := e.svc.Move(e.ctx, e.u, "/gone2.txt", "/moved.txt", false, nil); !errors.Is(err, files.ErrNotFound) {
		t.Fatalf("move: %v, want 404", err)
	}
	if _, err := e.svc.Stat(e.ctx, e.u, "/moved.txt"); !errors.Is(err, files.ErrNotFound) {
		t.Fatalf("the move made %s anyway: %v", "/moved.txt", err)
	}
	_ = m
	if c := e.count(`SELECT count(*) FROM trash_items`); c != 0 {
		t.Fatalf("%d trash items for bytes that are nowhere", c)
	}
	if c := e.count(`SELECT count(*) FROM fs_intents`); c != 0 {
		t.Fatalf("%d intents left", c)
	}
}

// TestExternalRefusalKeepsFile: on external storage (here a local folder
// mounted as one) a replace whose body is not the announced bytes is
// refused, 422, and the file there is as it was. Seen to fail before
// bodies for such storage were received out of sight first: the body was
// written over the file, then the file removed.
func TestExternalRefusalKeepsFile(t *testing.T) {
	plain := newEnv(t, nil)
	kv := testenv.Valkey(t)
	primary, err := local.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	far, err := local.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc := files.New(files.Deps{Pool: plain.pool, Primary: primary, Hub: events.NewHub(kv, slog.Default()), Log: slog.Default(), Locks: files.NewLocks(kv),
		External: func(context.Context, files.ExternalMount) (storage.Backend, error) { return far, nil }})
	e := &env{t: t, pool: plain.pool, svc: svc, ctx: context.Background(), q: plain.q, us: plain.us}
	u := e.user("dan")
	if _, err := e.q.CreateExternalMount(e.ctx, store.CreateExternalMountParams{OwnerID: &u.ID, Name: "Far", Kind: "local", Params: []byte(`{}`), GroupIds: []int64{}}); err != nil {
		t.Fatal(err)
	}
	e.svc.Invalidate()
	e.write(u, "/Far/keep.txt", "the far copy")
	before, _ := e.svc.Stat(e.ctx, u, "/Far/keep.txt")
	wrong := sha256.Sum256([]byte("something else"))
	body := "a corrupted body"
	_, _, err = e.svc.Write(e.ctx, u, "/Far/keep.txt", strings.NewReader(body), int64(len(body)), files.WriteOptions{Hash: wrong[:]})
	if !errors.Is(err, files.ErrHashMismatch) {
		t.Fatalf("answered %v, want hash_mismatch", err)
	}
	if got := e.read(u, "/Far/keep.txt"); got != "the far copy" {
		t.Fatalf("the far copy is now %q", got)
	}
	if after, err := e.svc.Stat(e.ctx, u, "/Far/keep.txt"); err != nil || after.ID != before.ID || after.ETag != before.ETag {
		t.Fatalf("the entry changed: %+v %v, was %+v", after, err, before)
	}
}

// fullDisk is storage that takes no more bytes once full is set.
type fullDisk struct {
	storage.Backend
	full bool
}

func (f *fullDisk) Write(ctx context.Context, p string, r io.Reader, size int64) (storage.Info, error) {
	if f.full {
		return storage.Info{}, errors.New("no space left on device")
	}
	return f.Backend.Write(ctx, p, r, size)
}

// TestExternalReplaceFailsKeepsFile: a copy or a move over a file of
// external storage, which has no trash, leaves that file as it was when
// the new bytes cannot be written; and takes its place when they can.
func TestExternalReplaceFailsKeepsFile(t *testing.T) {
	plain := newEnv(t, nil)
	kv := testenv.Valkey(t)
	primary, err := local.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	disk, err := local.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	far := &fullDisk{Backend: disk}
	svc := files.New(files.Deps{Pool: plain.pool, Primary: primary, Hub: events.NewHub(kv, slog.Default()), Log: slog.Default(), Locks: files.NewLocks(kv),
		External: func(context.Context, files.ExternalMount) (storage.Backend, error) { return far, nil }})
	e := &env{t: t, pool: plain.pool, svc: svc, ctx: context.Background(), q: plain.q, us: plain.us}
	u := e.user("dan")
	if _, err := e.q.CreateExternalMount(e.ctx, store.CreateExternalMountParams{OwnerID: &u.ID, Name: "Far", Kind: "local", Params: []byte(`{}`), GroupIds: []int64{}}); err != nil {
		t.Fatal(err)
	}
	e.svc.Invalidate()
	e.write(u, "/Far/keep.txt", "the far copy")
	e.write(u, "/new.txt", "the new one")
	far.full = true
	if _, _, err := e.svc.Copy(e.ctx, u, "/new.txt", "/Far/keep.txt", true, nil); err == nil {
		t.Fatal("a copy onto a full disk was answered as made")
	}
	if got, err := io.ReadAll(must(disk.Read(e.ctx, "keep.txt", 0, -1))); err != nil || string(got) != "the far copy" {
		t.Errorf("after the failed copy: %q %v", got, err)
	}
	far.full = false
	e.write(u, "/Far/keep.txt", "the far copy")
	far.full = true
	if _, _, err := e.svc.Move(e.ctx, u, "/new.txt", "/Far/keep.txt", true, nil); err == nil {
		t.Fatal("a move onto a full disk was answered as made")
	}
	if got, err := io.ReadAll(must(disk.Read(e.ctx, "keep.txt", 0, -1))); err != nil || string(got) != "the far copy" {
		t.Errorf("after the failed move: %q %v", got, err)
	}
	if got := e.read(u, "/new.txt"); got != "the new one" {
		t.Fatalf("the source is now %q", got)
	}
	far.full = false
	if _, isNew, err := e.svc.Copy(e.ctx, u, "/new.txt", "/Far/keep.txt", true, nil); err != nil || isNew {
		t.Fatalf("copy over: new %v, %v", isNew, err)
	}
	if got := e.read(u, "/Far/keep.txt"); got != "the new one" {
		t.Fatalf("after the copy: %q", got)
	}
	e.write(u, "/new.txt", "newer still")
	if _, isNew, err := e.svc.Move(e.ctx, u, "/new.txt", "/Far/keep.txt", true, nil); err != nil || isNew {
		t.Fatalf("move over: new %v, %v", isNew, err)
	}
	if got := e.read(u, "/Far/keep.txt"); got != "newer still" {
		t.Fatalf("after the move: %q", got)
	}
}

// omits is storage whose listings leave out the files named *.gdoc, as
// Google Drive's leave out its documents.
type omits struct{ storage.Backend }

func (o omits) List(ctx context.Context, dir string) ([]storage.Info, error) {
	list, err := o.Backend.List(ctx, dir)
	return slices.DeleteFunc(list, func(i storage.Info) bool { return strings.HasSuffix(i.Name, ".gdoc") }), err
}

func (o omits) LeavesOut(ctx context.Context, dir string) (bool, error) {
	list, err := o.Backend.List(ctx, dir)
	return slices.ContainsFunc(list, func(i storage.Info) bool { return strings.HasSuffix(i.Name, ".gdoc") }), err
}

// TestMoveKeepsWhatIsNotListed: a folder of external storage that holds
// something its listing leaves out is not moved away: the move is refused
// and everything stays. Without that thing it moves.
func TestMoveKeepsWhatIsNotListed(t *testing.T) {
	e, dan, far := farEnvOn(t, func(b storage.Backend) storage.Backend { return omits{b} })
	if _, err := e.svc.Mkdir(e.ctx, dan, "/Far/Trip"); err != nil {
		t.Fatal(err)
	}
	e.write(dan, "/Far/Trip/ticket.pdf", "ticket")
	doc := filepath.Join(far, "Trip", "plan.gdoc")
	if err := os.WriteFile(doc, []byte("plan"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.Move(e.ctx, dan, "/Far/Trip", "/Trip", false, nil); !is(err, files.ErrLeavesOut) {
		t.Errorf("a move that would leave something behind: %v", err)
	}
	if b, err := os.ReadFile(doc); err != nil || string(b) != "plan" {
		t.Fatalf("what the listing leaves out: %q %v", b, err)
	}
	if got := e.read(dan, "/Far/Trip/ticket.pdf"); got != "ticket" {
		t.Fatalf("the rest of the folder: %q", got)
	}
	if _, err := e.svc.Stat(e.ctx, dan, "/Trip"); !is(err, files.ErrNotFound) {
		t.Fatalf("something was made at the target: %v", err)
	}
	// Nor does a device delete it, or another folder take its place.
	if _, err := e.svc.DeleteEntry(e.ctx, dan, "/Far/Trip", files.DeleteOptions{KeepUnlisted: true}); !is(err, files.ErrLeavesOut) {
		t.Errorf("a device's delete: %v", err)
	}
	for _, p := range []string{"/Home", "/Far/Other"} {
		if _, err := e.svc.Mkdir(e.ctx, dan, p); err != nil {
			t.Fatal(err)
		}
		if _, _, err := e.svc.Copy(e.ctx, dan, p, "/Far/Trip", true, nil); !is(err, files.ErrLeavesOut) {
			t.Errorf("a copy of %s over it: %v", p, err)
		}
		if _, _, err := e.svc.Move(e.ctx, dan, p, "/Far/Trip", true, nil); !is(err, files.ErrLeavesOut) {
			t.Errorf("a move of %s over it: %v", p, err)
		}
	}
	if got := onDisk(t, far) + ": " + onDisk(t, filepath.Join(far, "Trip")); got != "Other Trip: plan.gdoc ticket.pdf" {
		t.Fatalf("after the refusals: %s", got)
	}
	if err := os.Remove(doc); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.Move(e.ctx, dan, "/Far/Trip", "/Trip", false, nil); err != nil {
		t.Fatal(err)
	}
	if got := e.read(dan, "/Trip/ticket.pdf"); got != "ticket" {
		t.Fatalf("after the move: %q", got)
	}
}

// must is a reader that opened, or an empty one: what was kept is then
// missing, which the comparison says.
func must(r io.ReadCloser, err error) io.Reader {
	if err != nil {
		return strings.NewReader("")
	}
	return r
}
