package files_test

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"hearth/internal/files"
	"hearth/internal/sealstream"
	"hearth/internal/storage"
)

// Files inside an end-to-end folder are sealed ones, whichever way they
// come: a program that knows a random name but not the keys cannot store
// plain content under it (encryption.go, checkSealed).

// sealedBody is text sealed as a device seals it.
func sealedBody(text string) []byte {
	h, err := sealstream.NewHeader(12, [16]byte{3})
	if err != nil {
		panic(err)
	}
	r, err := sealstream.Encrypt(strings.NewReader(text), h, bytes.Repeat([]byte{5}, 32))
	if err != nil {
		panic(err)
	}
	b, err := io.ReadAll(r)
	if err != nil {
		panic(err)
	}
	return b
}

// markE2EE makes the folder at p end to end without its keys: the mark
// alone, so that a test can put what it needs in it first.
func (e *cryptEnv) markE2EE(u files.User, p string) {
	e.t.Helper()
	n, err := e.svc.Stat(e.ctx, u, p)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO crypt_folders (entry_id, mode, state) VALUES ($1, 'e2ee', 'on')`, n.ID); err != nil {
		e.t.Fatal(err)
	}
}

const (
	nameA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	nameB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	nameC = "cccccccccccccccccccccccccccccccc"
)

func TestE2EEFolderTakesOnlySealedFiles(t *testing.T) {
	e := newCryptEnv(t)
	alice := e.user("alice")
	dir, err := e.svc.Mkdir(e.ctx, alice, "/Vault")
	if err != nil {
		t.Fatal(err)
	}
	// Left from before the folder was guarded: one plain file, and one
	// whose older version is plain.
	e.write(alice, "/Vault/"+nameC, "plain from before")
	e.write(alice, "/Vault/"+nameA, "a plain older version")
	good := sealedBody("sealed on the device")
	e.write(alice, "/Vault/"+nameA, string(good))
	e.markE2EE(alice, "/Vault")
	at := "/Vault/" + nameA
	a, err := e.svc.Stat(e.ctx, alice, at)
	if err != nil {
		t.Fatal(err)
	}
	keyed := append([]byte(nil), good...)
	keyed[7] = 1 // sealed at rest: the server would hold its key
	long := bytes.Repeat([]byte("plain text, a program's own. "), 200_000)

	write := func(p string, b []byte, size int64, o files.WriteOptions) error {
		_, _, err := e.svc.Write(e.ctx, alice, p, bytes.NewReader(b), size, o)
		return err
	}
	upload := func(id, dest string, b []byte, inPlace bool) error {
		start := e.svc.StartUpload
		if inPlace {
			start = e.svc.StartUploadInPlace
		}
		if _, err := start(e.ctx, alice, id, dest, int64(len(b))); err != nil {
			return err
		}
		if inPlace {
			err = e.svc.PutPart(e.ctx, alice, id, 1, 0, bytes.NewReader(b), int64(len(b)))
		} else {
			err = e.svc.PutChunk(e.ctx, alice, id, 1, bytes.NewReader(b), int64(len(b)))
		}
		if err != nil {
			t.Fatalf("chunk of %s: %v", id, err)
		}
		_, _, err := e.svc.FinishUpload(e.ctx, alice, id, "", int64(len(b)), files.WriteOptions{})
		return err
	}
	vs, err := e.svc.Versions(e.ctx, alice, at)
	if err != nil || len(vs) != 1 {
		t.Fatalf("versions %+v %v", vs, err)
	}

	for name, do := range map[string]func() error{
		"over a file":       func() error { return write(at, []byte("plain"), 5, files.WriteOptions{}) },
		"with its etag":     func() error { return write(at, long, int64(len(long)), files.WriteOptions{IfMatch: a.ETag}) },
		"of unknown length": func() error { return write(at, long, -1, files.WriteOptions{}) },
		"a new name":        func() error { return write("/Vault/"+nameB, []byte("plain"), 5, files.WriteOptions{}) },
		"nothing":           func() error { return write("/Vault/"+nameB, nil, 0, files.WriteOptions{}) },
		"the mark alone":    func() error { return write(at, good[:8], 8, files.WriteOptions{}) },
		"sealed at rest":    func() error { return write(at, keyed, int64(len(keyed)), files.WriteOptions{}) },
		"by its id": func() error {
			_, err := e.svc.WriteTo(e.ctx, alice, files.Target{File: a.ID}, bytes.NewReader(long), int64(len(long)), files.WriteOptions{})
			return err
		},
		"by the folder's id": func() error {
			_, err := e.svc.WriteTo(e.ctx, alice, files.Target{Parent: dir.ID, Name: nameB}, bytes.NewReader(long), int64(len(long)), files.WriteOptions{})
			return err
		},
		"an upload in chunks": func() error { return upload("up-chunks", at, long, false) },
		"an upload in place":  func() error { return upload("up-place", at, long, true) },
		"an older version": func() error {
			_, err := e.svc.RestoreVersion(e.ctx, alice, at, vs[0].ID)
			return err
		},
		"a copy": func() error {
			_, _, err := e.svc.Copy(e.ctx, alice, "/Vault/"+nameC, "/Vault/"+nameB, false, nil)
			return err
		},
		"a copy over a file": func() error {
			_, _, err := e.svc.Copy(e.ctx, alice, "/Vault/"+nameC, at, true, nil)
			return err
		},
	} {
		if err := do(); !errors.Is(err, files.ErrCryptNotSealed) {
			t.Errorf("%s: %v", name, err)
		}
	}
	s := startReplace(t, e.env, alice, "sess_plain_01", a.ID, a.ETag, long)
	s.putAll(t)
	if _, err := s.finish(); !errors.Is(err, files.ErrCryptNotSealed) {
		t.Errorf("a session: %v", err)
	}
	// From outside, whatever the bytes: the edge's own refusal.
	e.write(alice, "/loose", string(good))
	if _, _, err := e.svc.Move(e.ctx, alice, "/loose", at, true, nil); !errors.Is(err, files.ErrCryptBoundary) {
		t.Errorf("a move in: %v", err)
	}
	if _, _, err := e.svc.Copy(e.ctx, alice, "/loose", at, true, nil); !errors.Is(err, files.ErrCryptBoundary) {
		t.Errorf("a copy in: %v", err)
	}
	// The file there is as it was, and nothing came beside it.
	if n, err := e.svc.Stat(e.ctx, alice, at); err != nil || n.ETag != a.ETag || e.read(alice, at) != string(good) {
		t.Fatalf("the sealed file changed: %+v %v", n, err)
	}
	if _, err := e.svc.Stat(e.ctx, alice, "/Vault/"+nameB); !errors.Is(err, files.ErrNotFound) {
		t.Fatalf("a refused file is there: %v", err)
	}

	// Sealed bytes go in by each of them.
	big := sealedBody(string(long))
	if err := write(at, big, int64(len(big)), files.WriteOptions{IfMatch: a.ETag}); err != nil {
		t.Fatal(err)
	}
	if err := upload("up-chunks-2", "/Vault/"+nameB, big, false); err != nil {
		t.Fatal(err)
	}
	if err := upload("up-place-2", "/Vault/"+strings.Repeat("d", 32), big, true); err != nil {
		t.Fatal(err)
	}
	n, err := e.svc.Stat(e.ctx, alice, at)
	if err != nil {
		t.Fatal(err)
	}
	s = startReplace(t, e.env, alice, "sess_sealed_01", n.ID, n.ETag, sealedBody("again"))
	s.putAll(t)
	if _, err := s.finish(); err != nil {
		t.Fatal(err)
	}
	if e.read(alice, "/Vault/"+nameB) != string(big) || e.read(alice, "/Vault/"+strings.Repeat("d", 32)) != string(big) || e.read(alice, at) != string(sealedBody("again")) {
		t.Fatal("sealed bytes changed on the way")
	}
	if _, _, err := e.svc.Copy(e.ctx, alice, at, "/Vault/"+strings.Repeat("e", 32), false, nil); err != nil {
		t.Fatal(err)
	}
	// Outside, plain bytes are nobody's business.
	if err := write("/"+nameA, []byte("plain"), 5, files.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
}

// trashed deletes p and gives its trash item.
func (e *cryptEnv) trashed(u files.User, p string) int64 {
	e.t.Helper()
	if err := e.svc.Delete(e.ctx, u, p, nil); err != nil {
		e.t.Fatal(err)
	}
	items, err := e.svc.Trash(e.ctx, u)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, it := range items {
		if storage.Name(it.OriginalPath) == storage.Name(p) {
			return it.ID
		}
	}
	e.t.Fatalf("%s is not in the trash", p)
	return 0
}

// Deleted before the folder was end to end, a plain item does not come
// back into it; one deleted since does.
func TestE2EEFolderUntrash(t *testing.T) {
	e := newCryptEnv(t)
	alice := e.user("alice")
	for _, p := range []string{"/Vault", "/Vault/" + nameB} {
		if _, err := e.svc.Mkdir(e.ctx, alice, p); err != nil {
			t.Fatal(err)
		}
	}
	e.write(alice, "/Vault/report.pdf", "plain")
	e.write(alice, "/Vault/"+nameA, "plain")
	e.write(alice, "/Vault/"+nameB+"/x.txt", "plain")
	named, file, folder := e.trashed(alice, "/Vault/report.pdf"), e.trashed(alice, "/Vault/"+nameA), e.trashed(alice, "/Vault/"+nameB)
	e.markE2EE(alice, "/Vault")
	for what, c := range map[string]struct {
		id   int64
		want error
	}{"a plain name": {named, files.ErrCryptE2EEName}, "plain content": {file, files.ErrCryptNotSealed}, "an older folder": {folder, files.ErrCryptNotSealed}} {
		if _, err := e.svc.RestoreTrash(e.ctx, alice, c.id); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", what, err)
		}
	}
	e.write(alice, "/Vault/"+nameC, string(sealedBody("kept")))
	if _, err := e.svc.RestoreTrash(e.ctx, alice, e.trashed(alice, "/Vault/"+nameC)); err != nil {
		t.Fatal(err)
	}
	sub := strings.Repeat("d", 32)
	if _, err := e.svc.Mkdir(e.ctx, alice, "/Vault/"+sub); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RestoreTrash(e.ctx, alice, e.trashed(alice, "/Vault/"+sub)); err != nil {
		t.Fatal(err)
	}
}
