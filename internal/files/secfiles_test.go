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

	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/storage"
	"hearth/internal/storage/local"
	"hearth/internal/testenv"
)

// The file system's security and data-loss tests (the audit of
// 2026-12-04). Each was seen failing on the code before its fix; how is
// said at each.

// statusOf is the HTTP status a refusal answers with (0: not a refusal).
func statusOf(err error) int {
	var f *fault.Error
	if errors.As(err, &f) {
		return f.Status
	}
	return 0
}

// counted counts the bytes read through it.
type counted struct {
	r io.Reader
	n int64
}

func (c *counted) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// TestChunksAreBounded: the chunks of unfinished uploads are held to the
// length the upload announced and to the room the quota has left, over
// all of a person's uploads; and a write of no announced length is
// received only as far as the quota has room. Seen failing before the
// fix: every chunk was stored whatever its upload had announced and
// whatever the quota, and a length-less body was received whole (4 MiB
// here) before the quota refused it.
func TestChunksAreBounded(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	limit := int64(10)
	if _, err := e.q.SetUserQuota(e.ctx, store.SetUserQuotaParams{ID: dan.ID, QuotaBytes: &limit}); err != nil {
		t.Fatal(err)
	}
	e.svc.Invalidate()
	put := func(id string, n int, body string, size int64) error {
		return e.svc.PutChunk(e.ctx, dan, id, n, strings.NewReader(body), size)
	}

	// No length announced (the older chunked upload): the quota bounds
	// the chunks, across upload ids.
	if _, err := e.svc.StartUpload(e.ctx, dan, "up-q", "", -1); err != nil {
		t.Fatal(err)
	}
	if err := put("up-q", 1, "12345678", 8); err != nil {
		t.Fatalf("a chunk within the quota: %v", err)
	}
	if err := put("up-q", 2, "12345678", 8); !is(err, files.ErrQuota) {
		t.Fatalf("a chunk past the quota: %v", err)
	}
	if _, err := e.svc.StartUpload(e.ctx, dan, "up-r", "/r.bin", -1); err != nil {
		t.Fatal(err)
	}
	if err := put("up-r", 1, "123", 3); !is(err, files.ErrQuota) {
		t.Fatalf("another upload's chunk past the quota: %v", err)
	}
	// Whatever length the request gives: the body itself is cut off.
	if err := put("up-r", 1, "123", -1); !is(err, files.ErrQuota) {
		t.Fatalf("a chunk of no length past the quota: %v", err)
	}
	// The same chunk sent again replaces itself.
	if err := put("up-q", 1, "abcdefgh", 8); err != nil {
		t.Fatalf("a chunk sent again: %v", err)
	}
	if st, err := e.svc.UploadStatus(e.ctx, dan, "up-q"); err != nil || len(st.Chunks) != 1 || st.Chunks[0].Size != 8 {
		t.Fatalf("what is kept: %+v %v", st, err)
	}
	for _, id := range []string{"up-q", "up-r"} {
		if err := e.svc.AbortUpload(e.ctx, dan, id); err != nil {
			t.Fatal(err)
		}
	}

	// A length announced: no more than it, in all.
	if _, err := e.svc.StartUpload(e.ctx, dan, "up-d", "/d.bin", 4); err != nil {
		t.Fatal(err)
	}
	if err := put("up-d", 1, "abc", 3); err != nil {
		t.Fatal(err)
	}
	if err := put("up-d", 2, "defg", 4); statusOf(err) != 413 {
		t.Fatalf("a chunk past the announced length: %v", err)
	}
	if err := put("up-d", 2, "defg", -1); statusOf(err) != 413 {
		t.Fatalf("a chunk of no length past the announced length: %v", err)
	}
	if err := put("up-d", 2, "d", 1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.FinishUpload(e.ctx, dan, "up-d", "", 4, files.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := e.read(dan, "/d.bin"); got != "abcd" {
		t.Fatalf("joined %q", got)
	}
	// Replacing a file gives its size back: 4 of 10 used, and 9 fit
	// where 4 are replaced (no length announced: one announced is held
	// against the room as it is, when the upload starts).
	if _, err := e.svc.StartUpload(e.ctx, dan, "up-e", "/d.bin", -1); err != nil {
		t.Fatal(err)
	}
	if err := put("up-e", 1, "123456789", 9); err != nil {
		t.Fatalf("a chunk replacing a file: %v", err)
	}
	if err := e.svc.AbortUpload(e.ctx, dan, "up-e"); err != nil {
		t.Fatal(err)
	}

	// A write of no announced length stops where the room ends.
	body := &counted{r: io.LimitReader(zeros{}, 4<<20)}
	if _, _, err := e.svc.Write(e.ctx, dan, "/long.bin", body, -1, files.WriteOptions{}); !is(err, files.ErrQuota) {
		t.Fatalf("a long write of no length: %v", err)
	}
	if body.n >= 1<<20 {
		t.Fatalf("%d bytes were received before the quota refused the write", body.n)
	}
	// One that fits is written as ever.
	if _, _, err := e.svc.Write(e.ctx, dan, "/short.bin", strings.NewReader("123456"), -1, files.WriteOptions{}); err != nil {
		t.Fatalf("a short write of no length: %v", err)
	}
}

// zeros is an endless body.
type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

// farEnv is an env whose first user, dan, has an external storage at
// /Far: a folder on disk (far), which keeps no trash and no versions.
func farEnv(t *testing.T) (e *env, dan files.User, far string) {
	t.Helper()
	return farEnvOn(t, func(b storage.Backend) storage.Backend { return b })
}

// farEnvOn is farEnv with the external storage as wrap makes it.
func farEnvOn(t *testing.T, wrap func(storage.Backend) storage.Backend) (e *env, dan files.User, far string) {
	t.Helper()
	plain := newEnv(t, nil)
	kv := testenv.Valkey(t)
	far = t.TempDir()
	disk, err := local.New(far)
	if err != nil {
		t.Fatal(err)
	}
	farDisk := wrap(disk)
	primary, err := local.New(plain.root)
	if err != nil {
		t.Fatal(err)
	}
	svc := files.New(files.Deps{Pool: plain.pool, Primary: primary, Hub: events.NewHub(kv, slog.Default()), Log: slog.Default(), Locks: files.NewLocks(kv),
		External: func(context.Context, files.ExternalMount) (storage.Backend, error) { return farDisk, nil }})
	e = &env{t: t, pool: plain.pool, svc: svc, ctx: context.Background(), q: plain.q, us: plain.us, root: plain.root}
	dan = e.user("dan")
	if _, err := e.q.CreateExternalMount(e.ctx, store.CreateExternalMountParams{OwnerID: &dan.ID, Name: "Far", Kind: "local", Params: []byte(`{}`), GroupIds: []int64{}}); err != nil {
		t.Fatal(err)
	}
	e.svc.Invalidate()
	return e, dan, far
}

// TestNothingTakesItsParentsPlace: a move or copy onto a folder the
// source is in is refused, and an overwriting copy that cannot be made
// leaves what was at the target. Seen failing before the fix: MOVE
// /Far/a/b to /Far/a (overwrite, WebDAV's default) removed /Far/a with
// everything in it from the external storage before the rename failed; a
// copy over a file was refused by the quota, or could not read its
// source, after the file it would replace was already deleted; and
// moving or copying "/" into its own subfolder was not refused as into
// itself.
func TestNothingTakesItsParentsPlace(t *testing.T) {
	e, dan, far := farEnv(t)
	for _, top := range []string{"/Far", "/Home"} {
		if top == "/Home" {
			if _, err := e.svc.Mkdir(e.ctx, dan, top); err != nil {
				t.Fatal(err)
			}
		}
		for _, dir := range []string{top + "/a", top + "/a/b"} {
			if _, err := e.svc.Mkdir(e.ctx, dan, dir); err != nil {
				t.Fatal(err)
			}
		}
		e.write(dan, top+"/a/keep.txt", "keep")
		e.write(dan, top+"/a/b/f.txt", "f")
		if _, _, err := e.svc.Move(e.ctx, dan, top+"/a/b", top+"/a", true, nil); statusOf(err) != 409 {
			t.Fatalf("%s: a move onto the folder it is in: %v", top, err)
		}
		if _, _, err := e.svc.Copy(e.ctx, dan, top+"/a/b", top+"/a", true, nil); statusOf(err) != 409 {
			t.Fatalf("%s: a copy onto the folder it is in: %v", top, err)
		}
		if _, _, err := e.svc.Move(e.ctx, dan, top+"/a/b/f.txt", top+"/a", true, nil); statusOf(err) != 409 {
			t.Fatalf("%s: a file moved onto its folder's folder: %v", top, err)
		}
		if got := e.read(dan, top+"/a/keep.txt"); got != "keep" {
			t.Fatalf("%s: what was beside the source: %q", top, got)
		}
		if got := e.read(dan, top+"/a/b/f.txt"); got != "f" {
			t.Fatalf("%s: the source: %q", top, got)
		}
	}
	if _, err := os.Stat(filepath.Join(far, "a", "keep.txt")); err != nil {
		t.Fatalf("on the external storage: %v", err)
	}

	// An overwriting copy whose source cannot be read leaves the target
	// (external storage: no trash to get it back from).
	e.write(dan, "/Far/src.txt", "source")
	e.write(dan, "/Far/dst.txt", "target")
	if err := os.Remove(filepath.Join(far, "src.txt")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.Copy(e.ctx, dan, "/Far/src.txt", "/Far/dst.txt", true, nil); err == nil {
		t.Fatal("a copy of a file that is gone succeeded")
	}
	if b, err := os.ReadFile(filepath.Join(far, "dst.txt")); err != nil || string(b) != "target" {
		t.Fatalf("the target of a copy that failed: %q %v", b, err)
	}

	// And one the quota refuses.
	limit := int64(10)
	if _, err := e.q.SetUserQuota(e.ctx, store.SetUserQuotaParams{ID: dan.ID, QuotaBytes: &limit}); err != nil {
		t.Fatal(err)
	}
	e.svc.Invalidate()
	if err := e.svc.Delete(e.ctx, dan, "/Home", nil); err != nil {
		t.Fatal(err)
	}
	e.write(dan, "/big.txt", "123456")
	e.write(dan, "/small.txt", "1")
	if _, _, err := e.svc.Copy(e.ctx, dan, "/big.txt", "/small.txt", true, nil); !is(err, files.ErrQuota) {
		t.Fatalf("a copy past the quota: %v", err)
	}
	if got := e.read(dan, "/small.txt"); got != "1" {
		t.Fatalf("the target of a copy the quota refused: %q", got)
	}
	// One that fits replaces it, as before.
	e.write(dan, "/tiny.txt", "22")
	if _, isNew, err := e.svc.Copy(e.ctx, dan, "/tiny.txt", "/small.txt", true, nil); err != nil || isNew {
		t.Fatalf("an overwriting copy: new %v, %v", isNew, err)
	}
	if got := e.read(dan, "/small.txt"); got != "22" {
		t.Fatalf("after an overwriting copy: %q", got)
	}

	// The whole tree goes nowhere inside itself.
	if _, _, err := e.svc.Move(e.ctx, dan, "/", "/inside", false, nil); statusOf(err) != 409 {
		t.Fatalf("the root moved into itself: %v", err)
	}
	if _, _, err := e.svc.Copy(e.ctx, dan, "/", "/inside", false, nil); statusOf(err) != 409 {
		t.Fatalf("the root copied into itself: %v", err)
	}
}

// emptied removes everything in the primary store's folder, as a disk
// that is not mounted leaves it (the folder itself stays).
func emptied(t *testing.T, root string) {
	t.Helper()
	names, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if err := os.RemoveAll(filepath.Join(root, n.Name())); err != nil {
			t.Fatal(err)
		}
	}
}

// TestAnEmptyStoreIsNotEverythingDeleted: while the primary store's
// folder is empty (the disk is not mounted), nothing is recorded as
// deleted, whatever is listed or uploaded meanwhile, and a server does
// not start on such a store. Seen failing before the fix: one listing of
// the person's files removed every row at the top, with all below them,
// and the share of the folder with them (shares.file_id cascades); no
// upload was needed for it, because a storage's own missing folder reads
// as an empty one. With an upload first (which makes the folder again)
// the same. A new service on the empty folder started as if nothing
// were wrong.
func TestAnEmptyStoreIsNotEverythingDeleted(t *testing.T) {
	e := newEnv(t, nil)
	dan, eve := e.user("dan"), e.user("eve")
	if _, err := e.svc.Mkdir(e.ctx, dan, "/Docs"); err != nil {
		t.Fatal(err)
	}
	a := e.write(dan, "/Docs/a.txt", "a")
	b := e.write(dan, "/b.txt", "b")
	docs, _ := e.svc.Stat(e.ctx, dan, "/Docs")
	if _, err := e.q.CreateShareRow(e.ctx, store.CreateShareRowParams{AutoPlace: true, OwnerID: dan.ID, FileID: docs.ID, ShareType: "user", WithUserID: &eve.ID, Permissions: int32(files.PermRead)}); err != nil {
		t.Fatal(err)
	}
	e.svc.Invalidate()
	kept := func(when string) {
		t.Helper()
		for _, id := range []int64{docs.ID, a.ID, b.ID} {
			if _, err := e.q.GetEntryByID(e.ctx, id); err != nil {
				t.Fatalf("%s: entry %d: %v", when, id, err)
			}
		}
		var shares int
		if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM shares WHERE file_id = $1`, docs.ID).Scan(&shares); err != nil || shares != 1 {
			t.Fatalf("%s: %d shares of the folder, %v", when, shares, err)
		}
	}

	// What a deleted file looks like is still recorded while the store is
	// there.
	c := e.write(dan, "/c.txt", "c")
	if err := os.Remove(filepath.Join(e.root, "users", strconv.FormatInt(dan.ID, 10), "files", "c.txt")); err != nil {
		t.Fatal(err)
	}
	if _, list, err := e.svc.List(e.ctx, dan, "/"); err != nil || len(list) != 2 {
		t.Fatalf("a listing after one file was removed by hand: %d entries, %v", len(list), err)
	}
	if _, err := e.q.GetEntryByID(e.ctx, c.ID); err == nil {
		t.Fatal("a file removed by hand is still listed")
	}

	// The disk goes: the folder is empty.
	emptied(t, e.root)
	if _, _, err := e.svc.List(e.ctx, dan, "/"); statusOf(err) != 503 {
		t.Fatalf("a listing while the store is empty: %v", err)
	}
	kept("after a listing of an empty store")
	// An upload meanwhile makes the person's folder again.
	if _, _, err := e.svc.Write(e.ctx, dan, "/new.txt", strings.NewReader("n"), 1, files.WriteOptions{}); err != nil {
		t.Logf("an upload while the store is empty: %v", err)
	}
	if _, _, err := e.svc.List(e.ctx, dan, "/"); statusOf(err) != 503 {
		t.Fatalf("a listing after an upload into an empty store: %v", err)
	}
	if _, _, err := e.svc.List(e.ctx, eve, "/"); err != nil {
		t.Fatalf("the other person's listing: %v", err)
	}
	if _, _, err := e.svc.Move(e.ctx, dan, "/b.txt", "/b2.txt", false, nil); err == nil {
		t.Fatal("a move of a file that is not there succeeded")
	}
	// A delete asked for meanwhile takes nothing from the records either.
	if err := e.svc.Delete(e.ctx, dan, "/b.txt", nil); statusOf(err) != 503 {
		t.Fatalf("a delete while the store is empty: %v", err)
	}
	kept("after an upload, a move and a delete in an empty store")

	// A server does not start on an empty store while the database lists
	// files; it does once someone says the store is meant to be empty.
	empty := t.TempDir()
	kv := testenv.Valkey(t)
	open := func() (err error) {
		defer func() {
			if r := recover(); r != nil {
				err = errors.New("refused")
			}
		}()
		p, perr := local.New(empty)
		if perr != nil {
			t.Fatal(perr)
		}
		files.New(files.Deps{Pool: e.pool, Primary: p, Hub: events.NewHub(kv, slog.Default()), Log: slog.Default(), Locks: files.NewLocks(kv)})
		return nil
	}
	if open() == nil {
		t.Fatal("a service started on an empty store while the database lists files")
	}
	if err := os.WriteFile(filepath.Join(empty, ".hearth-store"), nil, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := open(); err != nil {
		t.Fatal("a service did not start on an empty store that carries the mark")
	}
	// A store from before the mark (its folders are there) is marked at
	// the first start.
	before := t.TempDir()
	if err := os.MkdirAll(filepath.Join(before, "users", "1", "files"), 0o750); err != nil {
		t.Fatal(err)
	}
	empty = before
	if err := open(); err != nil {
		t.Fatal("a service did not start on a store from before the mark")
	}
	if _, err := os.Stat(filepath.Join(before, ".hearth-store")); err != nil {
		t.Fatalf("a store from before the mark was not marked: %v", err)
	}
	kept("at the end")
}
