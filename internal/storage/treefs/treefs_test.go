package treefs

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/storage"
	"hearth/internal/storage/storagetest"
)

// memOps is the plainest possible native file system: a map. It checks
// the adapter's rules, not a protocol.
type memOps struct {
	mu    sync.Mutex
	files map[string][]byte
	dirs  map[string]bool
	mtime map[string]time.Time
}

func newMem() *memOps {
	return &memOps{files: map[string][]byte{}, dirs: map[string]bool{"": true}, mtime: map[string]time.Time{}}
}

func (m *memOps) Stat(_ context.Context, p string) (storage.Info, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.dirs[p] {
		return storage.Info{IsDir: true, ModTime: time.Unix(1, 0)}, nil
	}
	if b, ok := m.files[p]; ok {
		return storage.Info{Size: int64(len(b)), ModTime: m.mtime[p]}, nil
	}
	return storage.Info{}, storage.ErrNotFound
}

func (m *memOps) List(_ context.Context, dir string) ([]storage.Info, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []storage.Info
	for p := range m.dirs {
		if p != "" && storage.Parent(p) == dir {
			out = append(out, storage.Info{Name: storage.Name(p), IsDir: true})
		}
	}
	for p, b := range m.files {
		if storage.Parent(p) == dir {
			out = append(out, storage.Info{Name: storage.Name(p), Size: int64(len(b)), ModTime: m.mtime[p]})
		}
	}
	return out, nil
}

func (m *memOps) Open(_ context.Context, p string, off int64) (io.ReadCloser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.files[p]
	if !ok {
		return nil, storage.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(b[off:])), nil
}

func (m *memOps) Create(_ context.Context, p string, r io.Reader, _ int64) error {
	b, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.files[p] = b
	m.mtime[p] = time.Now()
	return nil
}

func (m *memOps) Mkdir(_ context.Context, p string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dirs[p] = true
	return nil
}

func (m *memOps) RemoveFile(_ context.Context, p string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.files, p)
	return nil
}

func (m *memOps) RemoveDir(_ context.Context, p string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.dirs, p)
	return nil
}

func (m *memOps) Rename(_ context.Context, from, to string, replace bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if replace {
		delete(m.files, to)
	}
	move := func(k string) string {
		if k == from {
			return to
		}
		if strings.HasPrefix(k, from+"/") {
			return to + k[len(from):]
		}
		return k
	}
	nf := map[string][]byte{}
	for k, v := range m.files {
		nf[move(k)] = v
		m.mtime[move(k)] = m.mtime[k]
	}
	nd := map[string]bool{}
	for k := range m.dirs {
		nd[move(k)] = true
	}
	m.files, m.dirs = nf, nd
	return nil
}

func TestContractOverMemory(t *testing.T) {
	storagetest.Run(t, func(t *testing.T) storage.Backend { return New(newMem(), storage.Caps{NativeRename: true}) })
}

// oddOps is a file system whose listings also carry names that are no
// entry of the folder listed, as a hostile or broken server's may.
type oddOps struct {
	*memOps
	odd []string
}

func (o oddOps) List(ctx context.Context, dir string) ([]storage.Info, error) {
	out, err := o.memOps.List(ctx, dir)
	for _, n := range o.odd {
		out = append(out, storage.Info{Name: n})
	}
	return out, err
}

// TestListedNamesAreOneEntry: a name from the other side is joined onto
// the folder's path only when it is one entry of it. "..", a name with a
// slash or backslash, a control character or bytes that are not UTF-8 are
// left out of the listing, and removing or copying a folder never follows
// them out of it.
func TestListedNamesAreOneEntry(t *testing.T) {
	ctx := context.Background()
	m := newMem()
	b := New(oddOps{memOps: m, odd: []string{"..", ".", "", "../victim.txt", "sub/../../victim.txt", `back\slash`, "ctl\x01", "\xff\xfe"}}, storage.Caps{})
	if err := b.MakeDir(ctx, "d"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"victim.txt", "d/kept.txt"} {
		if _, err := b.Write(ctx, p, strings.NewReader("x"), 1); err != nil {
			t.Fatal(err)
		}
	}
	list, err := b.List(ctx, "d")
	if err != nil || len(list) != 1 || list[0].Path != "d/kept.txt" {
		t.Fatalf("listing: %+v %v", list, err)
	}
	if err := b.Copy(ctx, "d", "e"); err != nil {
		t.Fatal(err)
	}
	if list, _ := b.List(ctx, "e"); len(list) != 1 || list[0].Name != "kept.txt" {
		t.Fatalf("the copy: %+v", list)
	}
	// Removing d follows no name out of it: victim.txt, beside it, stays.
	if err := b.Remove(ctx, "d"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Stat(ctx, "victim.txt"); err != nil {
		t.Fatalf("removing a folder removed a file outside it: %v", err)
	}
}

// linkOps is a file system with links to folders that Stat follows, as an
// SFTP server's does.
type linkOps struct {
	*memOps
	links map[string]string
}

func (o linkOps) at(p string) string {
	for from, to := range o.links {
		if p == from || strings.HasPrefix(p, from+"/") {
			return to + p[len(from):]
		}
	}
	return p
}

func (o linkOps) Stat(ctx context.Context, p string) (storage.Info, error) {
	return o.memOps.Stat(ctx, o.at(p))
}

func (o linkOps) List(ctx context.Context, p string) ([]storage.Info, error) {
	return o.memOps.List(ctx, o.at(p))
}

func (o linkOps) RemoveFile(ctx context.Context, p string) error {
	return o.memOps.RemoveFile(ctx, o.at(p))
}

func (o linkOps) RemoveLink(_ context.Context, p string) (bool, error) {
	_, ok := o.links[p]
	delete(o.links, p)
	return ok, nil
}

// TestRemoveLink: removing a link to a folder leaves the folder as it was.
func TestRemoveLink(t *testing.T) {
	ctx := context.Background()
	o := linkOps{memOps: newMem(), links: map[string]string{"photos": "real"}}
	b := New(o, storage.Caps{})
	if err := b.MakeDir(ctx, "real"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Write(ctx, "real/kept.txt", strings.NewReader("x"), 1); err != nil {
		t.Fatal(err)
	}
	if err := b.Remove(ctx, "photos"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Stat(ctx, "real/kept.txt"); err != nil {
		t.Fatalf("removing the link emptied its folder: %v", err)
	}
	if _, err := b.Stat(ctx, "photos"); err == nil {
		t.Fatal("the link is still there")
	}
}
