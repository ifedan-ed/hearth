// Package storagetest is the contract every storage backend must meet: one
// suite, run by each backend's own tests (local disk, S3, and later SMB,
// SFTP, WebDAV ...) against a real store. A backend is done when it passes
// all of it; a new rule goes here once, not into each backend's tests.
package storagetest

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"hearth/internal/storage"
)

// New gives a fresh, empty backend for one subtest.
type New func(t *testing.T) storage.Backend

// Run runs the whole contract; each subtest gets its own empty backend.
func Run(t *testing.T, newBackend New) {
	cases := []struct {
		name string
		fn   func(t *testing.T, ctx context.Context, b storage.Backend)
	}{
		{"InvalidPaths", invalidPaths},
		{"RootStat", rootStat},
		{"WriteReadStat", writeReadStat},
		{"WriteNeedsParent", writeNeedsParent},
		{"WriteReplaces", writeReplaces},
		{"WriteFailedKeepsOld", writeFailedKeepsOld},
		{"WriteOntoFolder", writeOntoFolder},
		{"RangeReads", rangeReads},
		{"ReadErrors", readErrors},
		{"MakeDirNested", makeDirNested},
		{"MakeDirThroughFile", makeDirThroughFile},
		{"ListSorted", listSorted},
		{"ListErrors", listErrors},
		{"RemoveFileAndFolder", removeFileAndFolder},
		{"RemoveMissingAndRoot", removeMissingAndRoot},
		{"RenameFile", renameFile},
		{"RenameFolder", renameFolder},
		{"RenameRules", renameRules},
		{"CopyFileAndFolder", copyFileAndFolder},
		{"Unicode", unicodeNames},
		{"LargeUnknownSize", largeUnknownSize},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.fn(t, context.Background(), newBackend(t))
		})
	}
}

// --- helpers ---------------------------------------------------------------

func write(t *testing.T, ctx context.Context, b storage.Backend, p, body string) storage.Info {
	t.Helper()
	in, err := b.Write(ctx, p, strings.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatalf("Write(%q): %v", p, err)
	}
	return in
}

func mkdir(t *testing.T, ctx context.Context, b storage.Backend, p string) {
	t.Helper()
	if err := b.MakeDir(ctx, p); err != nil {
		t.Fatalf("MakeDir(%q): %v", p, err)
	}
}

func read(t *testing.T, ctx context.Context, b storage.Backend, p string, off, n int64) string {
	t.Helper()
	r, err := b.Read(ctx, p, off, n)
	if err != nil {
		t.Fatalf("Read(%q, %d, %d): %v", p, off, n, err)
	}
	defer r.Close()
	body, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("Read(%q) body: %v", p, err)
	}
	return string(body)
}

func names(t *testing.T, ctx context.Context, b storage.Backend, dir string) string {
	t.Helper()
	list, err := b.List(ctx, dir)
	if err != nil {
		t.Fatalf("List(%q): %v", dir, err)
	}
	var out []string
	for _, in := range list {
		n := in.Name
		if in.IsDir {
			n += "/"
		}
		out = append(out, n)
	}
	return strings.Join(out, " ")
}

func wantErr(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("%s: got error %v, want %v", what, err, want)
	}
}

func exists(ctx context.Context, b storage.Backend, p string) bool {
	_, err := b.Stat(ctx, p)
	return err == nil
}

// --- the contract ----------------------------------------------------------

// invalidPaths: every method refuses a path that could leave the root.
func invalidPaths(t *testing.T, ctx context.Context, b storage.Backend) {
	for _, p := range []string{"../x", "a/../../x", "/etc/passwd", "a\\b", "a\x00b", "a\nb", "\xff"} {
		_, err := b.Stat(ctx, p)
		wantErr(t, "Stat "+p, err, storage.ErrInvalidPath)
		_, err = b.Write(ctx, p, strings.NewReader("x"), 1)
		wantErr(t, "Write "+p, err, storage.ErrInvalidPath)
		wantErr(t, "MakeDir "+p, b.MakeDir(ctx, p), storage.ErrInvalidPath)
		wantErr(t, "Remove "+p, b.Remove(ctx, p), storage.ErrInvalidPath)
		_, err = b.Read(ctx, p, 0, -1)
		wantErr(t, "Read "+p, err, storage.ErrInvalidPath)
		_, err = b.List(ctx, p)
		wantErr(t, "List "+p, err, storage.ErrInvalidPath)
	}
	write(t, ctx, b, "ok", "x")
	wantErr(t, "Rename to ..", b.Rename(ctx, "ok", "../ok"), storage.ErrInvalidPath)
	wantErr(t, "Copy to /", b.Copy(ctx, "ok", "/ok"), storage.ErrInvalidPath)
	// Cleaning that stays inside is fine: "a/./b//c" is "a/b/c".
	mkdir(t, ctx, b, "a/./b//c")
	if !exists(ctx, b, "a/b/c") {
		t.Fatal("a/./b//c was not created as a/b/c")
	}
}

func rootStat(t *testing.T, ctx context.Context, b storage.Backend) {
	for _, p := range []string{"", "."} {
		in, err := b.Stat(ctx, p)
		if err != nil || !in.IsDir || in.Path != "" {
			t.Fatalf("Stat(%q) = %+v, %v; want the root folder", p, in, err)
		}
	}
	if got := names(t, ctx, b, ""); got != "" {
		t.Fatalf("a new backend lists %q, want nothing", got)
	}
	_, err := b.Write(ctx, "", strings.NewReader("x"), 1)
	wantErr(t, "Write root", err, storage.ErrInvalidPath)
}

func writeReadStat(t *testing.T, ctx context.Context, b storage.Backend) {
	in := write(t, ctx, b, "hello.txt", "hello world")
	if in.Size != 11 || in.Name != "hello.txt" || in.Path != "hello.txt" || in.IsDir || in.ETag == "" {
		t.Fatalf("Write info = %+v", in)
	}
	st, err := b.Stat(ctx, "hello.txt")
	if err != nil || st.Size != 11 || st.IsDir || st.ETag == "" || st.ModTime.IsZero() {
		t.Fatalf("Stat = %+v, %v", st, err)
	}
	if got := read(t, ctx, b, "hello.txt", 0, -1); got != "hello world" {
		t.Fatalf("Read = %q", got)
	}
	_, err = b.Stat(ctx, "missing.txt")
	wantErr(t, "Stat missing", err, storage.ErrNotFound)
	// A zero-byte file is a file, not a folder.
	write(t, ctx, b, "empty", "")
	if st, err := b.Stat(ctx, "empty"); err != nil || st.IsDir || st.Size != 0 {
		t.Fatalf("empty file Stat = %+v, %v", st, err)
	}
}

func writeNeedsParent(t *testing.T, ctx context.Context, b storage.Backend) {
	_, err := b.Write(ctx, "no/such/dir.txt", strings.NewReader("x"), 1)
	wantErr(t, "Write without parent", err, storage.ErrNotFound)
	write(t, ctx, b, "file", "x")
	_, err = b.Write(ctx, "file/child", strings.NewReader("x"), 1)
	wantErr(t, "Write under a file", err, storage.ErrNotDir)
}

func writeReplaces(t *testing.T, ctx context.Context, b storage.Backend) {
	first := write(t, ctx, b, "f", "one")
	second := write(t, ctx, b, "f", "second version")
	if got := read(t, ctx, b, "f", 0, -1); got != "second version" {
		t.Fatalf("after replace Read = %q", got)
	}
	if first.ETag == second.ETag {
		t.Fatalf("ETag unchanged after a new content: %q", first.ETag)
	}
	if got := names(t, ctx, b, ""); got != "f" {
		t.Fatalf("after replace List = %q (a temp file left?)", got)
	}
}

// writeFailedKeepsOld: a reader that breaks half way leaves the old file.
func writeFailedKeepsOld(t *testing.T, ctx context.Context, b storage.Backend) {
	write(t, ctx, b, "keep", "old")
	broken := io.MultiReader(strings.NewReader("partial"), iotest.ErrReader(errors.New("connection reset")))
	if _, err := b.Write(ctx, "keep", broken, -1); err == nil {
		t.Fatal("Write with a failing reader succeeded")
	}
	if got := read(t, ctx, b, "keep", 0, -1); got != "old" {
		t.Fatalf("after a failed write Read = %q, want the old content", got)
	}
	// A short body (size promised but not delivered) fails too.
	if _, err := b.Write(ctx, "short", strings.NewReader("abc"), 10); err == nil {
		t.Fatal("Write of 3 bytes promised as 10 succeeded")
	}
	if exists(ctx, b, "short") {
		t.Fatal("a short write left a file")
	}
	if got := names(t, ctx, b, ""); got != "keep" {
		t.Fatalf("after failed writes List = %q", got)
	}
}

func writeOntoFolder(t *testing.T, ctx context.Context, b storage.Backend) {
	mkdir(t, ctx, b, "d")
	_, err := b.Write(ctx, "d", strings.NewReader("x"), 1)
	wantErr(t, "Write onto a folder", err, storage.ErrIsDir)
}

func rangeReads(t *testing.T, ctx context.Context, b storage.Backend) {
	write(t, ctx, b, "r", "0123456789")
	for _, c := range []struct {
		off, n int64
		want   string
	}{
		{0, -1, "0123456789"}, {3, -1, "3456789"}, {2, 3, "234"}, {8, 10, "89"},
		{0, 0, ""}, {10, -1, ""}, {50, 5, ""}, {0, 1, "0"}, {9, 1, "9"},
	} {
		if got := read(t, ctx, b, "r", c.off, c.n); got != c.want {
			t.Errorf("Read(r, %d, %d) = %q, want %q", c.off, c.n, got, c.want)
		}
	}
	_, err := b.Read(ctx, "r", -1, 2)
	wantErr(t, "negative offset", err, storage.ErrInvalidRange)
	_, err = b.Read(ctx, "r", 0, -2)
	wantErr(t, "length -2", err, storage.ErrInvalidRange)
}

func readErrors(t *testing.T, ctx context.Context, b storage.Backend) {
	_, err := b.Read(ctx, "nope", 0, -1)
	wantErr(t, "Read missing", err, storage.ErrNotFound)
	mkdir(t, ctx, b, "dir")
	_, err = b.Read(ctx, "dir", 0, -1)
	wantErr(t, "Read folder", err, storage.ErrIsDir)
}

func makeDirNested(t *testing.T, ctx context.Context, b storage.Backend) {
	mkdir(t, ctx, b, "a/b/c")
	for _, p := range []string{"a", "a/b", "a/b/c"} {
		in, err := b.Stat(ctx, p)
		if err != nil || !in.IsDir || in.Size != 0 {
			t.Fatalf("Stat(%q) = %+v, %v", p, in, err)
		}
	}
	mkdir(t, ctx, b, "a/b/c") // again: no error
	mkdir(t, ctx, b, "")      // the root: no error
	if got := names(t, ctx, b, "a/b/c"); got != "" {
		t.Fatalf("empty folder lists %q", got)
	}
	// An empty folder stays after its only file goes.
	write(t, ctx, b, "a/b/c/f", "x")
	if err := b.Remove(ctx, "a/b/c/f"); err != nil {
		t.Fatal(err)
	}
	if in, err := b.Stat(ctx, "a/b/c"); err != nil || !in.IsDir {
		t.Fatalf("emptied folder: %+v, %v", in, err)
	}
}

func makeDirThroughFile(t *testing.T, ctx context.Context, b storage.Backend) {
	write(t, ctx, b, "f", "x")
	wantErr(t, "MakeDir over a file", b.MakeDir(ctx, "f"), storage.ErrNotDir)
	wantErr(t, "MakeDir under a file", b.MakeDir(ctx, "f/sub"), storage.ErrNotDir)
}

func listSorted(t *testing.T, ctx context.Context, b storage.Backend) {
	mkdir(t, ctx, b, "a")
	write(t, ctx, b, "a-b", "1")
	write(t, ctx, b, "Z", "1")
	write(t, ctx, b, "b.txt", "22")
	mkdir(t, ctx, b, "c/deep")
	write(t, ctx, b, "c/deep/x", "1")
	// Byte order: upper case first; "a" before "a-b" though S3 sorts the
	// key "a/" after "a-b".
	if got := names(t, ctx, b, ""); got != "Z a/ a-b b.txt c/" {
		t.Fatalf("List root = %q", got)
	}
	if got := names(t, ctx, b, "c"); got != "deep/" {
		t.Fatalf("List c = %q", got)
	}
	list, err := b.List(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range list {
		if in.Name == "b.txt" && (in.Size != 2 || in.Path != "b.txt") {
			t.Fatalf("b.txt listed as %+v", in)
		}
	}
	list, _ = b.List(ctx, "c/deep")
	if len(list) != 1 || list[0].Path != "c/deep/x" {
		t.Fatalf("List c/deep = %+v", list)
	}
}

func listErrors(t *testing.T, ctx context.Context, b storage.Backend) {
	_, err := b.List(ctx, "missing")
	wantErr(t, "List missing", err, storage.ErrNotFound)
	write(t, ctx, b, "f", "x")
	_, err = b.List(ctx, "f")
	wantErr(t, "List a file", err, storage.ErrNotDir)
}

func removeFileAndFolder(t *testing.T, ctx context.Context, b storage.Backend) {
	write(t, ctx, b, "f", "x")
	if err := b.Remove(ctx, "f"); err != nil {
		t.Fatal(err)
	}
	if exists(ctx, b, "f") {
		t.Fatal("file still there after Remove")
	}
	mkdir(t, ctx, b, "tree/sub/empty")
	write(t, ctx, b, "tree/a", "1")
	write(t, ctx, b, "tree/sub/b", "2")
	write(t, ctx, b, "treeish", "keep me") // shares the prefix "tree"
	if err := b.Remove(ctx, "tree"); err != nil {
		t.Fatal(err)
	}
	if exists(ctx, b, "tree") || exists(ctx, b, "tree/sub/b") {
		t.Fatal("folder still there after Remove")
	}
	if got := read(t, ctx, b, "treeish", 0, -1); got != "keep me" {
		t.Fatalf("a neighbour with the same prefix was hit: %q", got)
	}
}

func removeMissingAndRoot(t *testing.T, ctx context.Context, b storage.Backend) {
	wantErr(t, "Remove missing", b.Remove(ctx, "ghost"), storage.ErrNotFound)
	wantErr(t, "Remove root", b.Remove(ctx, ""), storage.ErrInvalidPath)
}

func renameFile(t *testing.T, ctx context.Context, b storage.Backend) {
	write(t, ctx, b, "old.txt", "content")
	mkdir(t, ctx, b, "to")
	if err := b.Rename(ctx, "old.txt", "to/new.txt"); err != nil {
		t.Fatal(err)
	}
	if exists(ctx, b, "old.txt") {
		t.Fatal("source still there")
	}
	if got := read(t, ctx, b, "to/new.txt", 0, -1); got != "content" {
		t.Fatalf("renamed file = %q", got)
	}
}

func renameFolder(t *testing.T, ctx context.Context, b storage.Backend) {
	mkdir(t, ctx, b, "src/inner/empty")
	write(t, ctx, b, "src/a", "A")
	write(t, ctx, b, "src/inner/b", "B")
	if err := b.Rename(ctx, "src", "dst"); err != nil {
		t.Fatal(err)
	}
	if exists(ctx, b, "src") {
		t.Fatal("source folder still there")
	}
	if got := read(t, ctx, b, "dst/inner/b", 0, -1); got != "B" {
		t.Fatalf("dst/inner/b = %q", got)
	}
	if got := names(t, ctx, b, "dst"); got != "a inner/" {
		t.Fatalf("List dst = %q", got)
	}
	if in, err := b.Stat(ctx, "dst/inner/empty"); err != nil || !in.IsDir {
		t.Fatalf("empty subfolder lost in rename: %+v, %v", in, err)
	}
}

func renameRules(t *testing.T, ctx context.Context, b storage.Backend) {
	write(t, ctx, b, "a", "1")
	write(t, ctx, b, "b", "2")
	wantErr(t, "Rename onto a file", b.Rename(ctx, "a", "b"), storage.ErrExists)
	if got := read(t, ctx, b, "b", 0, -1); got != "2" {
		t.Fatalf("target changed by a refused rename: %q", got)
	}
	wantErr(t, "Rename missing", b.Rename(ctx, "ghost", "c"), storage.ErrNotFound)
	wantErr(t, "Rename without target parent", b.Rename(ctx, "a", "no/parent"), storage.ErrNotFound)
	mkdir(t, ctx, b, "d/e")
	wantErr(t, "Rename into itself", b.Rename(ctx, "d", "d/e/d"), storage.ErrInvalidPath)
	wantErr(t, "Rename onto a folder", b.Rename(ctx, "a", "d"), storage.ErrExists)
	wantErr(t, "Rename the root", b.Rename(ctx, "", "x"), storage.ErrInvalidPath)
	wantErr(t, "Copy onto a file", b.Copy(ctx, "a", "b"), storage.ErrExists)
	wantErr(t, "Copy into itself", b.Copy(ctx, "d", "d/e/copy"), storage.ErrInvalidPath)
}

func copyFileAndFolder(t *testing.T, ctx context.Context, b storage.Backend) {
	write(t, ctx, b, "one", "1")
	if err := b.Copy(ctx, "one", "two"); err != nil {
		t.Fatal(err)
	}
	if read(t, ctx, b, "one", 0, -1) != "1" || read(t, ctx, b, "two", 0, -1) != "1" {
		t.Fatal("file copy wrong")
	}
	mkdir(t, ctx, b, "f/g/empty")
	write(t, ctx, b, "f/g/h", "H")
	if err := b.Copy(ctx, "f", "f2"); err != nil {
		t.Fatal(err)
	}
	if read(t, ctx, b, "f/g/h", 0, -1) != "H" || read(t, ctx, b, "f2/g/h", 0, -1) != "H" {
		t.Fatal("folder copy wrong")
	}
	if in, err := b.Stat(ctx, "f2/g/empty"); err != nil || !in.IsDir {
		t.Fatalf("empty subfolder not copied: %+v, %v", in, err)
	}
}

func unicodeNames(t *testing.T, ctx context.Context, b storage.Backend) {
	mkdir(t, ctx, b, "Ünïcødé folder")
	p := "Ünïcødé folder/日本語 ファイル & more (1) #?.txt"
	write(t, ctx, b, p, "ok")
	if got := read(t, ctx, b, p, 0, -1); got != "ok" {
		t.Fatalf("Read = %q", got)
	}
	list, err := b.List(ctx, "Ünïcødé folder")
	if err != nil || len(list) != 1 || list[0].Path != p {
		t.Fatalf("List = %+v, %v", list, err)
	}
	if err := b.Rename(ctx, p, "Ünïcødé folder/émoji 🔥.txt"); err != nil {
		t.Fatal(err)
	}
	if !exists(ctx, b, "Ünïcødé folder/émoji 🔥.txt") {
		t.Fatal("unicode rename lost the file")
	}
}

// largeUnknownSize: 5 MB of random bytes with no size given (S3 multipart
// streaming), then a range from the middle.
func largeUnknownSize(t *testing.T, ctx context.Context, b storage.Backend) {
	data := make([]byte, 5<<20)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	in, err := b.Write(ctx, "big.bin", io.MultiReader(bytes.NewReader(data)), -1)
	if err != nil {
		t.Fatal(err)
	}
	if in.Size != int64(len(data)) {
		t.Fatalf("Write size = %d, want %d", in.Size, len(data))
	}
	if got := read(t, ctx, b, "big.bin", 0, -1); got != string(data) {
		t.Fatal("big file content differs")
	}
	off := int64(3<<20 + 17)
	if got := read(t, ctx, b, "big.bin", off, 1000); got != string(data[off:off+1000]) {
		t.Fatal("range of big file differs")
	}
}
