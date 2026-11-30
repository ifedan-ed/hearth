package local

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hearth/internal/storage"
	"hearth/internal/storage/storagetest"
)

func newBackend(t *testing.T) storage.Backend {
	b, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return b
}

// TestContract runs the shared storage contract on a temp folder.
func TestContract(t *testing.T) { storagetest.Run(t, newBackend) }

// TestSymlinkEscape: a symlink planted inside the tree that points outside
// it is never followed, for reading, listing or writing.
func TestSymlinkEscape(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("s3cret"), 0o600); err != nil {
		t.Fatal(err)
	}
	rootDir := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(rootDir, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret"), filepath.Join(rootDir, "secretlink")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootDir, "inside"), []byte("in"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("inside", filepath.Join(rootDir, "innerlink")); err != nil {
		t.Fatal(err)
	}
	b, err := New(rootDir)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ctx := context.Background()

	if _, err := b.Read(ctx, "escape/secret", 0, -1); err == nil {
		t.Fatal("read through an escaping folder link")
	}
	if _, err := b.Read(ctx, "secretlink", 0, -1); err == nil {
		t.Fatal("read through an escaping file link")
	}
	if _, err := b.List(ctx, "escape"); err == nil {
		t.Fatal("listed through an escaping link")
	}
	if _, err := b.Write(ctx, "escape/new", nil, 0); err == nil {
		t.Fatal("wrote through an escaping link")
	}
	if _, err := os.Stat(filepath.Join(outside, "new")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a file appeared outside the root")
	}
	// Listing the root shows the real file and the link that stays inside,
	// and hides the escaping ones.
	list, err := b.List(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, in := range list {
		got = append(got, in.Name)
	}
	if len(got) != 2 || got[0] != "innerlink" || got[1] != "inside" {
		t.Fatalf("List = %v, want [innerlink inside]", got)
	}
	// Removing the link removes the link, not the folder outside.
	if err := b.Remove(ctx, "escape"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(outside, "secret")); err != nil {
		t.Fatal("Remove of a link deleted what it pointed at")
	}
}

// TestPlainFiles: what Hearth writes is an ordinary file at the same name,
// readable without Hearth, and no temp file is left behind.
func TestPlainFiles(t *testing.T) {
	dir := t.TempDir()
	b, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ctx := context.Background()
	if err := b.MakeDir(ctx, "Documents"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Write(ctx, "Documents/note.txt", strings.NewReader("plain"), 5); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(dir, "Documents", "note.txt"))
	if err != nil || string(body) != "plain" {
		t.Fatalf("on disk: %q, %v", body, err)
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "Documents"))
	if len(entries) != 1 {
		t.Fatalf("folder holds %d entries, want 1 (temp file left?)", len(entries))
	}
}
