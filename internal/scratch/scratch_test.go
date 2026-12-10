package scratch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// After Use, the temporary files every writer makes with no folder land
// in the scratch folder, not the system's.
func TestUseMovesTemporaryFiles(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", os.TempDir())
	if err := Use(dir); err != nil {
		t.Fatal(err)
	}
	f, err := os.CreateTemp("", Prefix+"upload-*")
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if filepath.Dir(f.Name()) != dir {
		t.Fatalf("temporary file at %s, want in %s", f.Name(), dir)
	}
}

// Sweep removes Hearth's leftovers, files and folders, and nothing else.
func TestSweepRemovesOnlyHearthsLeftovers(t *testing.T) {
	dir := t.TempDir()
	for _, p := range []string{"hearth-pdf-123/in.pdf", "hearth-upload-9", "lost+found/x", "keep.txt"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, p)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, p), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	n, err := Sweep(dir)
	if err != nil || n != 2 {
		t.Fatalf("removed %d, %v", n, err)
	}
	ents, _ := os.ReadDir(dir)
	var left []string
	for _, e := range ents {
		left = append(left, e.Name())
	}
	if len(left) != 2 || left[0] != "keep.txt" || left[1] != "lost+found" {
		t.Fatalf("left %v", left)
	}
}

// A leftover Sweep cannot remove is named in the error, and every other
// one is still removed: the sweep never stops at the first.
func TestSweepGoesOnPastWhatItCannotRemove(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"hearth-a-root-owned", "hearth-b", "hearth-c"} {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	removeAll = func(p string) error {
		if filepath.Base(p) == "hearth-a-root-owned" {
			return os.ErrPermission
		}
		return os.RemoveAll(p)
	}
	t.Cleanup(func() { removeAll = os.RemoveAll })
	n, err := Sweep(dir)
	if n != 2 || err == nil || !strings.Contains(err.Error(), "hearth-a-root-owned") {
		t.Fatalf("removed %d, %v", n, err)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 1 {
		t.Fatalf("left %d entries, want the one it could not remove", len(ents))
	}
}
