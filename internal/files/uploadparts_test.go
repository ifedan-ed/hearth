package files_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/storage"
)

// stagedFiles are the staged files on the primary store's disk, with
// their sizes.
func stagedFiles(t *testing.T, root string) map[string]int64 {
	t.Helper()
	out := map[string]int64{}
	list, err := os.ReadDir(filepath.Join(root, storage.StagingDir))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, f := range list {
		if fi, err := f.Info(); err == nil {
			out[f.Name()] = fi.Size()
		}
	}
	return out
}

// TestUploadInPlace: an upload whose chunks say where they go is put
// together as they arrive, in any order, and its finish publishes the
// staged file as it lies: no byte is written a second time. Seen failing
// before the change (StartUploadInPlace and PutPart did not exist; the
// finish of every chunked upload copied the whole file into a new staged
// file, which the file count below shows: one staged file of the whole
// length exists from the start, and none is made at the finish).
func TestUploadInPlace(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	body := strings.Repeat("0123456789", 10) // 100 bytes in chunks of 40, 40, 20
	part := func(n int, off, size int64) error {
		return e.svc.PutPart(e.ctx, dan, "up-p", n, off, strings.NewReader(body[off:off+size]), size)
	}
	if _, err := e.svc.StartUploadInPlace(e.ctx, dan, "up-p", "/whole.bin", 100); err != nil {
		t.Fatal(err)
	}
	staged := stagedFiles(t, e.root)
	if len(staged) != 1 {
		t.Fatalf("staged files at the start: %v", staged)
	}
	for _, size := range staged {
		if size != 100 {
			t.Fatalf("the staged file is %d long", size)
		}
	}
	// Out of order, as three senders at once deliver them.
	if err := part(3, 80, 20); err != nil {
		t.Fatal(err)
	}
	if err := part(1, 0, 40); err != nil {
		t.Fatal(err)
	}
	st, err := e.svc.UploadStatus(e.ctx, dan, "up-p")
	if err != nil || len(st.Chunks) != 2 || st.Chunks[0] != (files.UploadPart{N: 1, Size: 40}) || st.Chunks[1] != (files.UploadPart{N: 3, Size: 20}) {
		t.Fatalf("status: %+v %v", st, err)
	}
	// Not whole yet: the finish refuses and keeps the upload.
	if _, _, err := e.svc.FinishUpload(e.ctx, dan, "up-p", "", 100, files.WriteOptions{}); statusOf(err) != 409 {
		t.Fatalf("a finish with a chunk missing: %v", err)
	}
	if err := part(2, 40, 40); err != nil {
		t.Fatal(err)
	}
	n, created, err := e.svc.FinishUpload(e.ctx, dan, "up-p", "", 100, files.WriteOptions{})
	if err != nil || !created || n.Size != 100 {
		t.Fatalf("finish: %+v %v %v", n, created, err)
	}
	if got := e.read(dan, "/whole.bin"); got != body {
		t.Fatalf("the file is %q", got)
	}
	// The content hash is the bytes' own, as for any write.
	row, err := e.q.GetEntryByID(e.ctx, n.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := sha256.Sum256([]byte(body)); !bytes.Equal(row.ContentHash, want[:]) {
		t.Fatalf("content hash %x, want %x", row.ContentHash, want)
	}
	// The staged file became the file: nothing is left staged, and the
	// upload is gone.
	if left := stagedFiles(t, e.root); len(left) != 0 {
		t.Fatalf("left staged: %v", left)
	}
	if _, err := e.svc.UploadStatus(e.ctx, dan, "up-p"); !is(err, files.ErrNotFound) {
		t.Fatalf("the upload after its finish: %v", err)
	}
}

// TestUploadInPlaceRules: what a chunk written in place may and may not
// be, and what a refused finish leaves.
func TestUploadInPlaceRules(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	if _, err := e.svc.StartUploadInPlace(e.ctx, dan, "up-r", "/r.bin", 10); err != nil {
		t.Fatal(err)
	}
	put := func(n int, off int64, body string, size int64) error {
		return e.svc.PutPart(e.ctx, dan, "up-r", n, off, strings.NewReader(body), size)
	}
	// A chunk must say where it goes and how long it is, and lie inside.
	if err := e.svc.PutChunk(e.ctx, dan, "up-r", 1, strings.NewReader("abcde"), 5); !is(err, files.ErrPartOffset) {
		t.Fatalf("a chunk without its place: %v", err)
	}
	if err := put(1, 0, "abcde", -1); !is(err, files.ErrPartOffset) {
		t.Fatalf("a chunk without its length: %v", err)
	}
	if err := put(1, 6, "abcde", 5); !is(err, files.ErrPartRange) {
		t.Fatalf("a chunk past the end: %v", err)
	}
	// A body shorter or longer than it said is not recorded.
	if err := put(1, 0, "abc", 5); err == nil {
		t.Fatal("a short chunk was taken")
	}
	if err := put(1, 0, "abcdefg", 5); err == nil {
		t.Fatal("a long chunk was taken")
	}
	if st, _ := e.svc.UploadStatus(e.ctx, dan, "up-r"); len(st.Chunks) != 0 {
		t.Fatalf("recorded after failures: %+v", st.Chunks)
	}
	if err := put(1, 0, "abcde", 5); err != nil {
		t.Fatal(err)
	}
	// Sent again (the answer was lost): answered, the stored bytes kept.
	if err := put(1, 0, "XXXXX", 5); err != nil {
		t.Fatalf("a chunk sent again: %v", err)
	}
	// The same number elsewhere is another cut of the file: refused.
	if err := put(1, 5, "abcde", 5); !is(err, files.ErrPartOther) {
		t.Fatalf("a chunk sent again at another place: %v", err)
	}
	// A chunk whose number cannot lie where it says among the recorded
	// ones is no chunk of this cut (chunk 2 would have no byte): refused.
	if err := put(3, 5, "fghij", 5); !is(err, files.ErrPartOther) {
		t.Fatalf("chunk 3 right after chunk 1: %v", err)
	}
	// Chunks that do not lie one after the other never make a file.
	if err := put(3, 7, "hij", 3); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.FinishUpload(e.ctx, dan, "up-r", "", 10, files.WriteOptions{}); statusOf(err) != 409 {
		t.Fatalf("a finish of chunks 1 and 3: %v", err)
	}
	// The refused finish sealed nothing: the missing chunk is taken.
	if err := put(2, 5, "fg", 2); err != nil {
		t.Fatalf("the missing chunk after a refused finish: %v", err)
	}
	// A record made for another staged file proves nothing of this one.
	planted := filepath.Join(e.root, "uploads", strconv.FormatInt(dan.ID, 10), "up-r", "00000000000000000004.10.5.0123456789abcdef")
	if err := os.WriteFile(planted, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if st, err := e.svc.UploadStatus(e.ctx, dan, "up-r"); err != nil || len(st.Chunks) != 3 {
		t.Fatalf("status beside another file's record: %+v %v", st, err)
	}
	if err := e.svc.AbortUpload(e.ctx, dan, "up-r"); err != nil {
		t.Fatal(err)
	}
	if left := stagedFiles(t, e.root); len(left) != 0 {
		t.Fatalf("left staged after the abort: %v", left)
	}

	// A finish that is refused keeps the upload, and the next one makes
	// the file from the same staged bytes.
	e.write(dan, "/taken.bin", "there")
	if _, err := e.svc.StartUploadInPlace(e.ctx, dan, "up-t", "/taken.bin", 4); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.PutPart(e.ctx, dan, "up-t", 1, 0, strings.NewReader("abcd"), 4); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.FinishUpload(e.ctx, dan, "up-t", "", 4, files.WriteOptions{IfNoneMatch: "*"}); err == nil {
		t.Fatal("a finish onto a name that is taken")
	}
	if got := e.read(dan, "/taken.bin"); got != "there" {
		t.Fatalf("after the refused finish the file is %q", got)
	}
	if _, created, err := e.svc.FinishUpload(e.ctx, dan, "up-t", "", 4, files.WriteOptions{}); err != nil || created {
		t.Fatalf("the finish asked again: %v %v", created, err)
	}
	if got := e.read(dan, "/taken.bin"); got != "abcd" {
		t.Fatalf("the file is %q", got)
	}
	if left := stagedFiles(t, e.root); len(left) != 0 {
		t.Fatalf("left staged: %v", left)
	}

	// The same bytes again change nothing; the staged bytes are dropped.
	if _, err := e.svc.StartUploadInPlace(e.ctx, dan, "up-s", "/taken.bin", 4); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.PutPart(e.ctx, dan, "up-s", 1, 0, strings.NewReader("abcd"), 4); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.FinishUpload(e.ctx, dan, "up-s", "", 4, files.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	if left := stagedFiles(t, e.root); len(left) != 0 {
		t.Fatalf("left staged after an unchanged file: %v", left)
	}
}

// TestUploadInPlaceBounds: uploads put together in place count against
// the quota across a person's uploads: what one holds is room the others
// do not have, and an upload whose whole file no longer fits is refused
// at its start or at its next chunk.
func TestUploadInPlaceBounds(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	limit := int64(10)
	if _, err := e.q.SetUserQuota(e.ctx, store.SetUserQuotaParams{ID: dan.ID, QuotaBytes: &limit}); err != nil {
		t.Fatal(err)
	}
	e.svc.Invalidate()
	if _, err := e.svc.StartUploadInPlace(e.ctx, dan, "up-a", "/a.bin", 8); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.StartUploadInPlace(e.ctx, dan, "up-b", "/b.bin", 8); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.PutPart(e.ctx, dan, "up-a", 1, 0, strings.NewReader("12345678"), 8); err != nil {
		t.Fatal(err)
	}
	// 8 of 10 are held by the first upload: the second, whose whole file
	// is 8, no longer fits beside it, however small the chunk.
	if err := e.svc.PutPart(e.ctx, dan, "up-b", 1, 0, strings.NewReader("12"), 2); !is(err, files.ErrQuota) {
		t.Fatalf("a chunk of a file past the quota: %v", err)
	}
	// Nor is a third upload of that size started.
	if _, err := e.svc.StartUploadInPlace(e.ctx, dan, "up-d", "/d.bin", 8); !is(err, files.ErrQuota) {
		t.Fatalf("a start past the quota: %v", err)
	}
	// A kept chunk of another upload is bounded by what the staged file
	// holds too.
	if _, err := e.svc.StartUpload(e.ctx, dan, "up-c", "", -1); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.PutChunk(e.ctx, dan, "up-c", 1, strings.NewReader("123"), 3); !is(err, files.ErrQuota) {
		t.Fatalf("a kept chunk past the quota: %v", err)
	}
	if err := e.svc.PutChunk(e.ctx, dan, "up-c", 1, strings.NewReader("12"), 2); err != nil {
		t.Fatalf("a kept chunk within the quota: %v", err)
	}
	// The first upload dropped, the second has its room.
	if err := e.svc.AbortUpload(e.ctx, dan, "up-a"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.AbortUpload(e.ctx, dan, "up-c"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.PutPart(e.ctx, dan, "up-b", 1, 0, strings.NewReader("12345678"), 8); err != nil {
		t.Fatalf("a chunk once there is room: %v", err)
	}
}

// TestUploadInPlaceCrash: a death between a chunk's bytes and its record
// leaves the chunk not recorded, so it is sent again; nothing is taken
// for whole that was not flushed.
func TestUploadInPlaceCrash(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	if _, err := e.svc.StartUploadInPlace(e.ctx, dan, "up-x", "/x.bin", 6); err != nil {
		t.Fatal(err)
	}
	type died struct{}
	e.svc.SetCrashHook(func(point string) {
		if point == "upload:part-written" {
			panic(died{})
		}
	})
	func() {
		defer func() {
			if _, ok := recover().(died); !ok {
				t.Fatal("the crash point was not reached")
			}
		}()
		_ = e.svc.PutPart(e.ctx, dan, "up-x", 1, 0, strings.NewReader("abc"), 3)
	}()
	e.svc.SetCrashHook(nil)
	if st, err := e.svc.UploadStatus(e.ctx, dan, "up-x"); err != nil || len(st.Chunks) != 0 {
		t.Fatalf("recorded without its record: %+v %v", st, err)
	}
	for i, c := range []string{"abc", "def"} {
		if err := e.svc.PutPart(e.ctx, dan, "up-x", i+1, int64(3*i), strings.NewReader(c), 3); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := e.svc.FinishUpload(e.ctx, dan, "up-x", "", 6, files.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := e.read(dan, "/x.bin"); got != "abcdef" {
		t.Fatalf("the file is %q", got)
	}
}

// TestUploadInPlaceSealed: into a folder encrypted at rest nothing is put
// together in place (a sealed file is one stream): the same calls keep
// the chunks and the finish seals the whole. And an upload put together
// for a plain place whose folder was encrypted before the finish is
// sealed by the finish too.
func TestUploadInPlaceSealed(t *testing.T) {
	e := newCryptEnv(t)
	alice := e.user("alice")
	if _, err := e.svc.Mkdir(e.ctx, alice, "/Secret"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Mkdir(e.ctx, alice, "/Later"); err != nil {
		t.Fatal(err)
	}
	e.set(alice, "/Secret", files.CryptRest, nil)
	body := strings.Repeat("plain words that must not lie on disk. ", 50)
	half := int64(len(body) / 2)
	send := func(id, dest string) {
		t.Helper()
		if _, err := e.svc.StartUploadInPlace(e.ctx, alice, id, dest, int64(len(body))); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.PutPart(e.ctx, alice, id, 2, half, strings.NewReader(body[half:]), int64(len(body))-half); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.PutPart(e.ctx, alice, id, 1, 0, strings.NewReader(body[:half]), half); err != nil {
			t.Fatal(err)
		}
	}
	send("up-s", "/Secret/a.txt")
	if left := stagedFiles(t, e.root); len(left) != 0 {
		t.Fatalf("staged in place for a sealed folder: %v", left)
	}
	if _, _, err := e.svc.FinishUpload(e.ctx, alice, "up-s", "", int64(len(body)), files.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	// Encryption turned on between the chunks and the finish.
	send("up-l", "/Later/b.txt")
	if left := stagedFiles(t, e.root); len(left) != 1 {
		t.Fatalf("not staged in place for a plain folder: %v", left)
	}
	e.set(alice, "/Later", files.CryptRest, nil)
	if _, _, err := e.svc.FinishUpload(e.ctx, alice, "up-l", "", int64(len(body)), files.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/Secret/a.txt", "/Later/b.txt"} {
		if got := e.read(alice, p); got != body {
			t.Fatalf("%s reads back wrong", p)
		}
		if e.keyedBy(home(alice, p)) == "" || bytes.Contains(e.stored(home(alice, p)), []byte("plain words")) {
			t.Fatalf("%s is not sealed on disk", p)
		}
	}
	if left := stagedFiles(t, e.root); len(left) != 0 {
		t.Fatalf("left staged: %v", left)
	}
}

// guardFunc is a storage's guard made of a function.
type guardFunc func()

func (g guardFunc) CheckChange(context.Context, files.User, string, string, int64, files.Op) error {
	g()
	return nil
}

// TestUploadAbortedInItsFinish: an upload cancelled from elsewhere while
// its finish is under way makes no file and keeps the one there; the name
// stays usable. The guard is asked inside the finish's hold, after the
// bytes were read.
func TestUploadAbortedInItsFinish(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	e.write(dan, "/old.bin", "old bytes!")
	abort := false
	e.svc.SetHooks("home", guardFunc(func() {
		if abort {
			if err := e.svc.AbortUpload(e.ctx, dan, "up-x"); err != nil {
				t.Errorf("abort: %v", err)
			}
		}
	}), nil, nil)
	for _, p := range []string{"/new.bin", "/old.bin"} {
		if _, err := e.svc.StartUploadInPlace(e.ctx, dan, "up-x", p, 10); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.PutPart(e.ctx, dan, "up-x", 1, 0, strings.NewReader("new bytes!"), 10); err != nil {
			t.Fatal(err)
		}
		abort = true
		_, _, err := e.svc.FinishUpload(e.ctx, dan, "up-x", "", 10, files.WriteOptions{})
		abort = false
		if !is(err, files.ErrNotFound) {
			t.Errorf("%s: the finish of a cancelled upload: %v", p, err)
		}
	}
	if _, err := e.svc.Stat(e.ctx, dan, "/new.bin"); !is(err, files.ErrNotFound) {
		t.Errorf("the new name: %v", err)
	}
	if got := e.read(dan, "/old.bin"); got != "old bytes!" {
		t.Errorf("the file there: %q", got)
	}
	e.write(dan, "/new.bin", "usable")
}
