package files_test

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/storage"
)

// Three faults an independent review proved in uploads put together in
// place, each kept here as the test that showed it (all three failed on
// 832fd1b1c). They use only what that commit already had, so they can be
// run against it.

// TestUploadInPlaceLateWriter guards the published file against a chunk
// that is still arriving when the finish runs. The fault: the finish
// hashed and scanned the staged file and renamed it to its place while a
// chunk request held it open, and the rest of that chunk was then written
// into the published file ("AAAAAEVIL!" under the hash of "AAAAABBBBB").
// Now the finish waits until no chunk is being written and seals the
// file before it reads it, so what is published is what was hashed,
// whatever the late chunk brought.
func TestUploadInPlaceLateWriter(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	if _, err := e.svc.StartUploadInPlace(e.ctx, dan, "up-l", "/l.bin", 10); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.PutPart(e.ctx, dan, "up-l", 1, 0, strings.NewReader("AAAAA"), 5); err != nil {
		t.Fatal(err)
	}
	// Chunk 2, slowly: its first byte is written, the rest is held back.
	pr, pw := io.Pipe()
	late := make(chan error, 1)
	go func() { late <- e.svc.PutPart(e.ctx, dan, "up-l", 2, 5, pr, 5) }()
	if _, err := pw.Write([]byte("E")); err != nil {
		t.Fatal(err)
	}
	// The same chunk again, whole (a sender that gave up on the first
	// try): recorded, so the upload now looks complete.
	if err := e.svc.PutPart(e.ctx, dan, "up-l", 2, 5, strings.NewReader("BBBBB"), 5); err != nil {
		t.Fatal(err)
	}
	type finished struct {
		n   files.Node
		err error
	}
	fin := make(chan finished, 1)
	go func() {
		n, _, err := e.svc.FinishUpload(e.ctx, dan, "up-l", "", 10, files.WriteOptions{})
		fin <- finished{n, err}
	}()
	// The finish must not come back while the slow chunk is under way.
	// Whether it does (the fault) or waits, the slow chunk then sends
	// its rest, and the published file must be the one that was hashed.
	var f finished
	early := false
	select {
	case f = <-fin:
		early = true
	case <-time.After(300 * time.Millisecond):
	}
	pw.Write([]byte("VIL!"))
	pw.Close()
	t.Logf("the slow chunk: %v", <-late)
	if !early {
		f = <-fin
	}
	if f.err != nil {
		t.Fatal(f.err)
	}
	got := e.read(dan, "/l.bin")
	row, err := e.q.GetEntryByID(e.ctx, f.n.ID)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(got))
	if !bytes.Equal(row.ContentHash, sum[:]) {
		t.Fatalf("the published file %q is not the bytes that were hashed (the finish came back before the slow chunk ended: %v)", got, early)
	}
	if early {
		t.Fatal("the finish did not wait for a chunk that was still being written")
	}
}

// TestUploadInPlaceOutOfPlan guards the cut of an upload: the review's
// late writer was a chunk 3 lying over the recorded chunk 1, a number and
// a place no cut of the file has, and it was taken. A chunk that does not
// fit the recorded ones is refused before a byte of it is read.
func TestUploadInPlaceOutOfPlan(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	if _, err := e.svc.StartUploadInPlace(e.ctx, dan, "up-o", "/o.bin", 10); err != nil {
		t.Fatal(err)
	}
	put := func(n int, off int64, body string) error {
		return e.svc.PutPart(e.ctx, dan, "up-o", n, off, strings.NewReader(body), int64(len(body)))
	}
	if err := put(1, 0, "AAAAA"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		n    int
		off  int64
		body string
		why  string
	}{
		{3, 0, "EVIL!", "over a recorded chunk under another number"},
		{2, 3, "EVIL!", "partly over the chunk before it"},
		{2, 6, "BBBB", "not touching the chunk before it"},
		{3, 5, "BBBBB", "leaving no byte for the chunk between"},
		{4, 2, "BB", "before chunks with smaller numbers can end"},
	} {
		if err := put(c.n, c.off, c.body); !is(err, files.ErrPartOther) {
			t.Fatalf("a chunk %s: %v", c.why, err)
		}
	}
	if err := put(2, 5, "BBBBB"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.FinishUpload(e.ctx, dan, "up-o", "", 10, files.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := e.read(dan, "/o.bin"); got != "AAAAABBBBB" {
		t.Fatalf("the file is %q", got)
	}
}

// TestUploadInPlaceRestart guards an upload's chunks against a second
// start of its id. The fault: the second start gave the upload a new,
// empty staged file and kept the first one's records, so the finish took
// the upload for whole and published six zero bytes. Now an id is
// started once, and the upload goes on as it was.
func TestUploadInPlaceRestart(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	if _, err := e.svc.StartUploadInPlace(e.ctx, dan, "up-h", "/h.bin", 6); err != nil {
		t.Fatal(err)
	}
	for i, c := range []string{"abc", "def"} {
		if err := e.svc.PutPart(e.ctx, dan, "up-h", i+1, int64(3*i), strings.NewReader(c), 3); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.svc.StartUploadInPlace(e.ctx, dan, "up-h", "/h.bin", 6); statusOf(err) != 409 {
		t.Errorf("a second start of the id: %v", err)
	}
	if _, err := e.svc.StartUpload(e.ctx, dan, "up-h", "", -1); statusOf(err) != 409 {
		t.Errorf("a second start of the id, as an upload that keeps its chunks: %v", err)
	}
	if st, err := e.svc.UploadStatus(e.ctx, dan, "up-h"); err != nil || len(st.Chunks) != 2 {
		t.Fatalf("the upload after the second start: %+v %v", st, err)
	}
	if _, _, err := e.svc.FinishUpload(e.ctx, dan, "up-h", "", 6, files.WriteOptions{}); err != nil {
		t.Fatalf("the finish: %v", err)
	}
	if got := e.read(dan, "/h.bin"); got != "abcdef" {
		t.Fatalf("published with a hole: %q", got)
	}
}

// TestUploadInPlaceHeld guards the quota against chunks that fail
// part-way. The fault: such a chunk left its bytes in the staged file
// with no record, nothing counted them, and every further upload could
// do the same: three uploads held nearly three times the quota. Now what
// lies in a staged file counts as held, recorded or not, so the next
// upload is refused; and the upload that was cut short may still send
// its chunk again and finish, since that takes no new room.
func TestUploadInPlaceHeld(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	// Large enough that every file system gives the bytes blocks of
	// their own.
	limit := int64(1 << 20)
	if _, err := e.q.SetUserQuota(e.ctx, store.SetUserQuotaParams{ID: dan.ID, QuotaBytes: &limit}); err != nil {
		t.Fatal(err)
	}
	e.svc.Invalidate()
	most := strings.Repeat("x", int(limit)-4096)
	for _, id := range []string{"q-a", "q-b", "q-c"} {
		if _, err := e.svc.StartUploadInPlace(e.ctx, dan, id, "/"+id, limit); err != nil {
			if is(err, files.ErrQuota) {
				continue
			}
			t.Fatalf("start %s: %v", id, err)
		}
		body := io.MultiReader(strings.NewReader(most), iotest.ErrReader(errors.New("connection dropped")))
		if err := e.svc.PutPart(e.ctx, dan, id, 1, 0, body, limit); err == nil {
			t.Fatal("a dropped chunk was taken")
		}
	}
	var held int
	dir := filepath.Join(e.root, storage.StagingDir)
	list, _ := os.ReadDir(dir)
	for _, f := range list {
		b, _ := os.ReadFile(filepath.Join(dir, f.Name()))
		held += len(b) - bytes.Count(b, []byte{0})
	}
	if held > int(limit) {
		t.Fatalf("%d bytes held on disk by unfinished uploads, quota %d", held, limit)
	}
	if held == 0 {
		t.Fatal("no upload was cut short: the test proves nothing")
	}
	whole := strings.Repeat("y", int(limit))
	if err := e.svc.PutPart(e.ctx, dan, "q-a", 1, 0, strings.NewReader(whole), limit); err != nil {
		t.Fatalf("the chunk cut short, sent again: %v", err)
	}
	if _, _, err := e.svc.FinishUpload(e.ctx, dan, "q-a", "", limit, files.WriteOptions{}); err != nil {
		t.Fatalf("the finish: %v", err)
	}
	if got := e.read(dan, "/q-a"); got != whole {
		t.Fatal("the file is not the chunk that was sent again")
	}
}

// TestUploadChunkTwiceStaysRecorded: a chunk that arrives a second time
// never takes the record of the first away, not for an instant: a finish
// that looked just then called a whole upload incomplete.
func TestUploadChunkTwiceStaysRecorded(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	for i := range 200 {
		id := fmt.Sprint("up-t", i)
		if _, err := e.svc.StartUploadInPlace(e.ctx, dan, id, "/t.bin", 10); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.PutPart(e.ctx, dan, id, 1, 0, strings.NewReader("AAAAA"), 5); err != nil {
			t.Fatal(err)
		}
		pr, pw := io.Pipe()
		late := make(chan error, 1)
		go func() { late <- e.svc.PutPart(e.ctx, dan, id, 2, 5, pr, 5) }()
		if _, err := pw.Write([]byte("B")); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.PutPart(e.ctx, dan, id, 2, 5, strings.NewReader("BBBBB"), 5); err != nil {
			t.Fatal(err)
		}
		go func() {
			pw.Write([]byte("BBBB"))
			pw.Close()
		}()
		for done := false; !done; {
			select {
			case err := <-late:
				if err != nil {
					t.Fatal(err)
				}
				done = true
			default:
			}
			up, err := e.svc.UploadStatus(e.ctx, dan, id)
			if err != nil {
				t.Fatal(err)
			}
			if len(up.Chunks) != 2 {
				t.Fatalf("round %d: both chunks were answered as kept, the upload now lists %v", i, up.Chunks)
			}
		}
		if err := e.svc.AbortUpload(e.ctx, dan, id); err != nil {
			t.Fatal(err)
		}
	}
}
