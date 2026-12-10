// Package local is the storage backend on a plain folder of the server's
// disk: Hearth's default primary store. Files are ordinary files and
// folders, named as the user named them, so the data can be read, backed up
// and restored without Hearth.
//
// Every access goes through an os.Root opened on the folder: the kernel
// resolves each path relative to it and refuses any symlink or ".." that
// would lead outside, so even a symlink planted in the tree by something
// other than Hearth cannot expose the rest of the disk. CleanPath refuses
// bad paths before that; os.Root is the second wall.
package local

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
	"syscall"
	"time"

	"hearth/internal/storage"
)

// tempPrefix starts the name of a file being written. Write creates it
// beside the target and renames it into place when complete; List hides
// such names, so a half-written upload is never visible.
const tempPrefix = ".hearth-tmp-"

// File and folder modes for what Hearth creates (the process umask applies
// on top). Readable by the group so a backup user in it can read the tree.
const (
	fileMode = 0o640
	dirMode  = 0o750
)

// Backend is a folder on local disk.
type Backend struct {
	root *os.Root
	// dirs shares the flushes of folders among the writes waiting for
	// them (syncdir.go).
	dirs *dirFlushes
}

// New opens the folder dir, which must exist. Close releases it.
func New(dir string) (*Backend, error) {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("local storage %q: %w", dir, err)
	}
	return &Backend{root: r, dirs: newDirFlushes()}, nil
}

// Close releases the root folder's descriptor.
func (b *Backend) Close() error { return b.root.Close() }

// Capabilities: rename is one system call; reads seek.
func (b *Backend) Capabilities() storage.Caps {
	return storage.Caps{NativeRename: true, RangeReads: true}
}

// name turns a clean storage path into os.Root's form: "." for the root.
func name(p string) string {
	if p == "" {
		return "."
	}
	return p
}

// mapErr turns system errors into storage's sentinels. os.Root reports a
// path that would leave the root with an unexported error whose text is
// stable ("path escapes from parent"); it is matched by text because there
// is nothing else to match.
func mapErr(op, p string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, fs.ErrNotExist):
		return storage.Wrap(op, p, storage.ErrNotFound)
	case errors.Is(err, fs.ErrExist):
		return storage.Wrap(op, p, storage.ErrExists)
	case errors.Is(err, syscall.ENOTDIR):
		return storage.Wrap(op, p, storage.ErrNotDir)
	case errors.Is(err, syscall.EISDIR):
		return storage.Wrap(op, p, storage.ErrIsDir)
	case errors.Is(err, syscall.ELOOP), strings.Contains(err.Error(), "path escapes from parent"):
		return storage.Wrap(op, p, storage.ErrInvalidPath)
	}
	return fmt.Errorf("%s %q: %w", op, p, err)
}

// info describes p from its FileInfo. The ETag is size and modification
// time in nanoseconds, which needs no read of the content: it changes on
// every write Hearth makes (a new file is renamed in) and on nearly every
// outside edit. A file rewritten with the same size inside the same
// nanosecond would keep its ETag; the scanner in phase 1 also compares
// content hashes where that matters.
func info(p string, fi fs.FileInfo) storage.Info {
	in := storage.Info{Path: p, Name: storage.Name(p), ModTime: fi.ModTime(), IsDir: fi.IsDir()}
	if !in.IsDir {
		in.Size = fi.Size()
	}
	in.ETag = fmt.Sprintf("%x-%x", fi.ModTime().UnixNano(), in.Size)
	return in
}

// Stat follows symlinks inside the root; one that leaves it is refused.
func (b *Backend) Stat(_ context.Context, raw string) (storage.Info, error) {
	p, err := storage.CleanPath(raw)
	if err != nil {
		return storage.Info{}, err
	}
	fi, err := b.root.Stat(name(p))
	if err != nil {
		return storage.Info{}, mapErr("stat", p, err)
	}
	return info(p, fi), nil
}

// List reads the folder's names, then stats each through the root. The
// FileInfo that File.ReadDir offers would be looked up by a path outside
// os.Root's protection, so it is not used. Temp files, entries that cannot
// be stat'ed (a dangling or escaping symlink) and anything that is neither
// a file nor a folder (sockets, devices) are left out.
func (b *Backend) List(_ context.Context, raw string) ([]storage.Info, error) {
	dir, err := storage.CleanPath(raw)
	if err != nil {
		return nil, err
	}
	f, err := b.root.Open(name(dir))
	if err != nil {
		return nil, mapErr("list", dir, err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, mapErr("list", dir, err)
	}
	if !fi.IsDir() {
		return nil, storage.Wrap("list", dir, storage.ErrNotDir)
	}
	names, err := f.Readdirnames(-1)
	if err != nil {
		return nil, mapErr("list", dir, err)
	}
	sort.Strings(names)
	out := make([]storage.Info, 0, len(names))
	for _, n := range names {
		if strings.HasPrefix(n, tempPrefix) {
			continue
		}
		p := path.Join(dir, n)
		efi, err := b.root.Stat(p)
		if err != nil || !(efi.IsDir() || efi.Mode().IsRegular()) {
			continue
		}
		out = append(out, info(p, efi))
	}
	return out, nil
}

// Read opens a file and seeks to offset; a folder is ErrIsDir.
func (b *Backend) Read(_ context.Context, raw string, offset, length int64) (io.ReadCloser, error) {
	p, err := storage.CleanPath(raw)
	if err != nil {
		return nil, err
	}
	if offset < 0 || length < -1 {
		return nil, storage.Wrap("read", p, storage.ErrInvalidRange)
	}
	f, err := b.root.Open(name(p))
	if err != nil {
		return nil, mapErr("read", p, err)
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, mapErr("read", p, err)
	}
	if fi.IsDir() {
		f.Close()
		return nil, storage.Wrap("read", p, storage.ErrIsDir)
	}
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			f.Close()
			return nil, mapErr("read", p, err)
		}
	}
	if length < 0 {
		return f, nil
	}
	return limited{Reader: io.LimitReader(f, length), Closer: f}, nil
}

// limited is a length-limited file that still closes the file.
type limited struct {
	io.Reader
	io.Closer
}

// dirOf checks that folder p exists and is a folder, for the parent of a
// write, rename or copy.
func (b *Backend) dirOf(op, p string) error {
	fi, err := b.root.Stat(name(p))
	if err != nil {
		return mapErr(op, p, err)
	}
	if !fi.IsDir() {
		return storage.Wrap(op, p, storage.ErrNotDir)
	}
	return nil
}

// Write copies r into a temp file beside the target, flushes it to disk,
// renames it over the target and flushes the folder, so after a crash
// there is either the old file or the whole new one, never a part.
func (b *Backend) Write(_ context.Context, raw string, r io.Reader, size int64) (storage.Info, error) {
	p, err := storage.CleanPath(raw)
	if err != nil {
		return storage.Info{}, err
	}
	if p == "" {
		return storage.Info{}, storage.Wrap("write", p, storage.ErrInvalidPath)
	}
	parent := storage.Parent(p)
	if err := b.dirOf("write", parent); err != nil {
		return storage.Info{}, err
	}
	if fi, err := b.root.Stat(p); err == nil && fi.IsDir() {
		return storage.Info{}, storage.Wrap("write", p, storage.ErrIsDir)
	}
	tmp := path.Join(parent, tempPrefix+randomSuffix())
	f, err := b.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fileMode)
	if err != nil {
		return storage.Info{}, mapErr("write", p, err)
	}
	// Until the rename succeeds, any failure removes the temp file.
	ok, closed := false, false
	defer func() {
		if !closed {
			f.Close()
		}
		if !ok {
			b.root.Remove(tmp)
		}
	}()
	n, err := io.Copy(f, r)
	if err != nil {
		return storage.Info{}, fmt.Errorf("write %q: %w", p, err)
	}
	if size >= 0 && n != size {
		return storage.Info{}, fmt.Errorf("write %q: got %d bytes, expected %d", p, n, size)
	}
	if err := f.Sync(); err != nil {
		return storage.Info{}, mapErr("write", p, err)
	}
	closed = true
	if err := f.Close(); err != nil {
		return storage.Info{}, mapErr("write", p, err)
	}
	if err := b.root.Rename(tmp, p); err != nil {
		return storage.Info{}, mapErr("write", p, err)
	}
	ok = true
	b.syncDir(parent)
	return b.Stat(context.Background(), p)
}

// syncDir flushes a folder's entries, so a rename into it survives a
// crash. Best effort: some file systems refuse fsync on folders. It
// returns once a flush that began after the call has ended; writes
// waiting for the same folder share that flush (syncdir.go).
func (b *Backend) syncDir(dir string) {
	b.dirs.flush(name(dir), func() {
		if d, err := b.root.Open(name(dir)); err == nil {
			d.Sync()
			d.Close()
		}
	})
}

// randomSuffix names a temp file uniquely without coordination.
func randomSuffix() string {
	var buf [8]byte
	rand.Read(buf[:])
	return hex.EncodeToString(buf[:])
}

// MakeDir creates p and its parents; a file in the way is ErrNotDir.
func (b *Backend) MakeDir(_ context.Context, raw string) error {
	p, err := storage.CleanPath(raw)
	if err != nil {
		return err
	}
	if p == "" {
		return nil
	}
	if err := b.root.MkdirAll(p, dirMode); err != nil {
		// MkdirAll reports a file at the target as "exists"; storage
		// calls that a file in the way.
		if fi, serr := b.root.Stat(p); serr == nil && !fi.IsDir() {
			return storage.Wrap("mkdir", p, storage.ErrNotDir)
		}
		return mapErr("mkdir", p, err)
	}
	return nil
}

// Remove deletes a file or a whole folder. The root itself cannot be
// removed. A symlink is removed as a link; what it points at is untouched.
func (b *Backend) Remove(_ context.Context, raw string) error {
	p, err := storage.CleanPath(raw)
	if err != nil {
		return err
	}
	if p == "" {
		return storage.Wrap("remove", p, storage.ErrInvalidPath)
	}
	if _, err := b.root.Lstat(p); err != nil {
		return mapErr("remove", p, err)
	}
	return mapErr("remove", p, b.root.RemoveAll(p))
}

// checkMove applies the rules Rename and Copy share and returns the clean
// paths and the source's description.
func (b *Backend) checkMove(op, rawFrom, rawTo string) (from, to string, src storage.Info, err error) {
	if from, err = storage.CleanPath(rawFrom); err != nil {
		return
	}
	if to, err = storage.CleanPath(rawTo); err != nil {
		return
	}
	if from == "" || to == "" || storage.Within(to, from) {
		err = storage.Wrap(op, to, storage.ErrInvalidPath)
		return
	}
	if src, err = b.Stat(context.Background(), from); err != nil {
		return
	}
	if _, lerr := b.root.Lstat(to); lerr == nil {
		err = storage.Wrap(op, to, storage.ErrExists)
		return
	}
	err = b.dirOf(op, storage.Parent(to))
	return
}

// Rename moves within the root in one system call. The target is checked
// first and rename(2) would replace a file, so two renames racing onto the
// same new name could see the later one win; Hearth serialises changes to
// one path through its locks (phase 1), which closes that window.
func (b *Backend) Rename(_ context.Context, rawFrom, rawTo string) error {
	from, to, _, err := b.checkMove("rename", rawFrom, rawTo)
	if err != nil {
		return err
	}
	if err := b.root.Rename(from, to); err != nil {
		return mapErr("rename", from, err)
	}
	b.syncDir(storage.Parent(to))
	return nil
}

// Copy copies a file through Write (so the copy also appears only when
// complete), or a folder entry by entry.
func (b *Backend) Copy(ctx context.Context, rawFrom, rawTo string) error {
	from, to, src, err := b.checkMove("copy", rawFrom, rawTo)
	if err != nil {
		return err
	}
	return b.copyTree(ctx, src, from, to)
}

func (b *Backend) copyTree(ctx context.Context, src storage.Info, from, to string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !src.IsDir {
		r, err := b.Read(ctx, from, 0, -1)
		if err != nil {
			return err
		}
		defer r.Close()
		_, err = b.Write(ctx, to, r, src.Size)
		return err
	}
	if err := b.root.Mkdir(to, dirMode); err != nil {
		return mapErr("copy", to, err)
	}
	entries, err := b.List(ctx, from)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := b.copyTree(ctx, e, e.Path, path.Join(to, e.Name)); err != nil {
			return err
		}
	}
	return nil
}

var _ storage.Backend = (*Backend)(nil)

// SetModTime sets a file's modification time: sync clients send their own
// (X-OC-Mtime) and compare it later, so it must be kept as given.
func (b *Backend) SetModTime(_ context.Context, raw string, t time.Time) error {
	p, err := storage.CleanPath(raw)
	if err != nil {
		return storage.Wrap("chtimes", raw, err)
	}
	if err := b.root.Chtimes(name(p), t, t); err != nil {
		return mapErr("chtimes", raw, err)
	}
	return nil
}
