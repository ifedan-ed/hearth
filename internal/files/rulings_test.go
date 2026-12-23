package files_test

import (
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hearth/internal/files"
	"hearth/internal/storage"
)

// The server's acceptance tests from the contract's rulings of
// 2026-11-25 that concern the write path (docs/sync-api.md 18.7): R-hash
// (R38) and P-moved (R40). Each names how it was seen to fail.

// TestRHash (R38): a replacing move whose occupant's condition is a hash
// that does not hold is refused as `replace.ifHash`, one given as an etag
// as `replace.ifMatch`; an occupant whose hash is not known answers
// hash_unknown. Nothing moves in any of them. Seen to fail before the
// name: the hash's failure was reported as `replace.ifMatch`.
func TestRHash(t *testing.T) {
	e := newRaceEnv(t)
	e.write(e.u, "/occupant.txt", "the occupant")
	e.write(e.u, "/mover.txt", "the mover")
	occ, mov := e.row("/occupant.txt"), e.row("/mover.txt")
	root := e.row("/")
	other := sha256.Sum256([]byte("some other bytes"))

	move := func(c files.Cond) error {
		_, err := e.svc.MoveTo(e.ctx, e.u, mov.ID, root.ID, "occupant.txt", files.MoveOptions{
			Cond: files.Cond{IfMatch: mov.Etag}, Replace: &files.Replace{ID: occ.ID, Cond: c}})
		return err
	}
	failedAs := func(err error, want string) {
		t.Helper()
		ref, ok := files.RefusedOf(err)
		if !errors.Is(err, files.ErrPrecondition) || !ok || ref.Failed != want {
			t.Fatalf("refused with %v (%+v), want 412 %q", err, ref, want)
		}
	}
	failedAs(move(files.Cond{IfHash: other[:]}), files.FailedReplaceIfHash)
	failedAs(move(files.Cond{IfMatch: "not-the-etag"}), files.FailedReplaceIfMatch)

	// A hash condition on an occupant whose hash is unknown.
	if _, err := e.pool.Exec(e.ctx, `UPDATE fs_entries SET content_hash = NULL WHERE id = $1`, occ.ID); err != nil {
		t.Fatal(err)
	}
	if err := move(files.Cond{IfHash: occ.ContentHash}); !errors.Is(err, files.ErrHashUnknown) {
		t.Fatalf("an unknown hash answered %v, want hash_unknown", err)
	}
	if e.read(e.u, "/occupant.txt") != "the occupant" || e.read(e.u, "/mover.txt") != "the mover" {
		t.Fatal("a refused move changed the files")
	}
}

// heldBody is a request body that stops after its first bytes until it is
// let go: the test moves the folder written into while the body arrives.
type heldBody struct {
	first, rest string
	started     chan struct{}
	release     chan struct{}
	stage       int
}

func newHeldBody(body string) *heldBody {
	return &heldBody{first: body[:1], rest: body[1:], started: make(chan struct{}), release: make(chan struct{})}
}

func (b *heldBody) Read(p []byte) (int, error) {
	switch b.stage {
	case 0:
		b.stage = 1
		close(b.started)
		return copy(p, b.first), nil
	case 1: // in as many reads as the reader's buffer takes
		<-b.release
		n := copy(p, b.rest)
		if b.rest = b.rest[n:]; b.rest == "" {
			b.stage = 2
		}
		return n, nil
	}
	return 0, io.EOF
}

// TestPMoved (R40): a create names its folder by id; the folder is
// renamed while the body arrives, then moved to another storage (a team
// folder), and in a third run trashed. The first two make exactly one
// file, in the folder where it now is, with the body's bytes and hash,
// and nothing at the old place; the third answers 404 and makes nothing,
// and no staged bytes are left behind. Seen to fail: with the folder's
// id not checked under the hold (judged on its old path) the create into
// the renamed folder answered 404 instead of following it.
func TestPMoved(t *testing.T) {
	e := newRaceEnv(t)
	spaceLibrary(t, e.svc, "Family", 1, e.u.ID)

	const body = "made while its folder moved"
	sum := sha256.Sum256([]byte(body))
	// create starts a create in folder dir (by id) and, once its body has
	// begun, runs meanwhile, then lets the body finish.
	create := func(dir string, meanwhile func()) (files.Done, error) {
		if _, err := e.svc.Mkdir(e.ctx, e.u, dir); err != nil {
			t.Fatal(err)
		}
		n, err := e.svc.Stat(e.ctx, e.u, dir)
		if err != nil {
			t.Fatal(err)
		}
		b := newHeldBody(body)
		type result struct {
			d   files.Done
			err error
		}
		out := make(chan result, 1)
		go func() {
			d, err := e.svc.WriteTo(e.ctx, e.u, files.Target{Parent: n.ID, Name: "new.txt"}, b, int64(len(body)),
				files.WriteOptions{IfNoneMatch: "*", Hash: sum[:]})
			out <- result{d, err}
		}()
		<-b.started
		meanwhile()
		close(b.release)
		r := <-out
		return r.d, r.err
	}
	gone := func(p string) {
		t.Helper()
		if _, err := e.svc.Stat(e.ctx, e.u, p); !errors.Is(err, files.ErrNotFound) {
			t.Fatalf("%s is there: %v", p, err)
		}
	}
	made := func(d files.Done, err error, p string) {
		t.Helper()
		if err != nil {
			t.Fatalf("the create: %v", err)
		}
		n, serr := e.svc.Stat(e.ctx, e.u, p)
		if serr != nil || n.ID != d.Row.ID || !d.Created {
			t.Fatalf("the file is not at %s: %+v %v (answered %+v)", p, n, serr, d.Row)
		}
		if got := e.read(e.u, p); got != body {
			t.Fatalf("%s holds %q", p, got)
		}
		if string(d.Row.ContentHash) != string(sum[:]) {
			t.Fatal("the row's hash is not the body's")
		}
	}

	// Renamed.
	d, err := create("/one", func() {
		if _, _, err := e.svc.Move(e.ctx, e.u, "/one", "/one-renamed", false, nil); err != nil {
			t.Fatal(err)
		}
	})
	made(d, err, "/one-renamed/new.txt")
	gone("/one")

	// Moved to another storage: staged again for its place there.
	d, err = create("/two", func() {
		if _, _, err := e.svc.Move(e.ctx, e.u, "/two", "/Family/two", false, nil); err != nil {
			t.Fatal(err)
		}
	})
	made(d, err, "/Family/two/new.txt")
	if !strings.HasPrefix(d.Row.StorageKey, "tf:") {
		t.Fatalf("recorded in %s, not the team folder", d.Row.StorageKey)
	}
	gone("/two")

	// Trashed: nothing is made anywhere.
	_, err = create("/three", func() {
		if err := e.svc.Delete(e.ctx, e.u, "/three", nil); err != nil {
			t.Fatal(err)
		}
	})
	if !errors.Is(err, files.ErrNotFound) {
		t.Fatalf("a create into a trashed folder answered %v, want 404", err)
	}
	gone("/three")
	if n := e.count(`SELECT count(*) FROM fs_entries WHERE name = 'new.txt'`); n != 2 {
		t.Fatalf("%d files called new.txt, want the two made", n)
	}
	if n := e.count(`SELECT count(*) FROM fs_intents`); n != 0 {
		t.Fatalf("%d intents left", n)
	}
	if left, _ := os.ReadDir(filepath.Join(e.root, storage.StagingDir)); len(left) != 0 {
		t.Fatalf("staged bytes left behind: %v", left)
	}
}
