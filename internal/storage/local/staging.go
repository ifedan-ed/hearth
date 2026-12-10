package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"sync"
	"syscall"
	"time"

	"hearth/internal/storage"
)

// The local disk's form of storage.Stager, Linker and Replacer.
//
// Invariants (those of storage/staging.go, and how they are kept here):
//
//   - Staged bytes are files in storage.StagingDir at the root, whose name
//     begins with tempPrefix, so List never shows the folder. They are
//     staged at the root rather than beside their target, so a folder
//     renamed while an upload arrives takes no half-made file with it.
//   - A staged file is written, fsynced and closed before its reference is
//     returned.
//   - Publish is rename(2) on one file system: atomic for readers and
//     across a crash, and durable once the target's folder is fsynced. An
//     open descriptor of the replaced file keeps the old bytes.
//   - Link is link(2): the second name shares the bytes, and since nothing
//     ever writes a named file in place the bytes under it never change.
//   - A staged file put together from parts (StageParts) is the one file
//     written in place, and only until it is sealed. Every writer holds a
//     shared flock(2) on the file while it writes; SealParts takes the
//     exclusive one, so it has waited out every writer, of every process
//     that has the disk, and then takes the file's write permission bits
//     away. That is the seal: it is on the file itself, so it survives a
//     restart and follows the file through Publish, which gives the bits
//     back only after the rename. A writer checks, under its lock, that
//     the file is still writable and still the one the reference names:
//     a descriptor opened before the seal or the rename is refused all
//     the same, whoever the process runs as.

// stagedFile checks a reference and gives the file it names.
func stagedFile(ref string) (string, error) {
	if err := storage.CheckStagedRef(ref); err != nil {
		return "", err
	}
	return ref, nil
}

// Stage writes r to a new file in the staging folder and flushes it.
func (b *Backend) Stage(_ context.Context, rawTarget string, r io.Reader, size int64) (storage.Staged, error) {
	target, err := storage.CleanPath(rawTarget)
	if err != nil {
		return storage.Staged{}, err
	}
	if target == "" {
		return storage.Staged{}, storage.Wrap("stage", target, storage.ErrInvalidPath)
	}
	if err := b.root.MkdirAll(storage.StagingDir, dirMode); err != nil {
		return storage.Staged{}, mapErr("stage", target, err)
	}
	ref := storage.NewStagedRef()
	f, err := b.root.OpenFile(ref, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fileMode)
	if err != nil {
		return storage.Staged{}, mapErr("stage", target, err)
	}
	n, err := io.Copy(f, r)
	if err == nil && size >= 0 && n != size {
		err = fmt.Errorf("got %d bytes, expected %d", n, size)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		b.root.Remove(ref)
		return storage.Staged{}, fmt.Errorf("stage %q: %w", target, err)
	}
	// The new name itself must survive a crash: a reference handed out
	// must still name the file afterwards.
	b.syncDir(storage.StagingDir)
	return storage.Staged{Ref: ref, Size: n}, nil
}

// partBuffer is the size of the buffer one part is copied through: large
// enough that a 48 MiB chunk is a few hundred writes, small enough that
// the requests under way hold little (one buffer each).
const partBuffer = 256 << 10

var partBuffers = sync.Pool{New: func() any { b := make([]byte, partBuffer); return &b }}

// StageParts makes an empty staged file of size bytes (no blocks until
// they are written: PartsHeld counts them) and flushes it and its name.
func (b *Backend) StageParts(_ context.Context, rawTarget string, size int64) (storage.Staged, bool, error) {
	target, err := storage.CleanPath(rawTarget)
	if err != nil {
		return storage.Staged{}, false, err
	}
	if target == "" {
		return storage.Staged{}, false, storage.Wrap("stage", target, storage.ErrInvalidPath)
	}
	if size < 0 {
		return storage.Staged{}, false, storage.Wrap("stage", target, storage.ErrInvalidRange)
	}
	if err := b.root.MkdirAll(storage.StagingDir, dirMode); err != nil {
		return storage.Staged{}, false, mapErr("stage", target, err)
	}
	ref := storage.NewStagedRef()
	f, err := b.root.OpenFile(ref, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fileMode)
	if err != nil {
		return storage.Staged{}, false, mapErr("stage", target, err)
	}
	err = f.Truncate(size)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		b.root.Remove(ref)
		return storage.Staged{}, false, fmt.Errorf("stage %q: %w", target, err)
	}
	b.syncDir(storage.StagingDir)
	return storage.Staged{Ref: ref, Size: size}, true, nil
}

// writeBits are the permission bits whose absence seals a staged file.
const writeBits = 0o222

// sealPoll is how often SealParts asks again for its lock while a part is
// still being written (flock cannot wait and listen to ctx at once).
const sealPoll = 20 * time.Millisecond

// flock takes a lock on f, asking again when a signal interrupts the
// call.
func flock(f *os.File, how int) error {
	for {
		err := syscall.Flock(int(f.Fd()), how)
		if err != syscall.EINTR {
			return err
		}
	}
}

// named reports whether f is still the file the reference tmp names: not
// one unstaged, or renamed to its place, since f was opened.
func (b *Backend) named(tmp string, fi fs.FileInfo) bool {
	cur, err := b.root.Lstat(tmp)
	return err == nil && os.SameFile(fi, cur)
}

// WritePart writes r's n bytes at off of the staged file and flushes
// them. Each part has its own descriptor, so parts written at once never
// share a file position. The part holds the file's shared lock from
// before its first byte to after its flush, and writes only into a file
// it found unsealed and still named under that lock: SealParts, which
// needs the exclusive lock, cannot return while this runs, and nothing
// starts here once it has.
func (b *Backend) WritePart(_ context.Context, ref string, off int64, r io.Reader, n int64) error {
	tmp, err := stagedFile(ref)
	if err != nil {
		return err
	}
	f, err := b.root.OpenFile(tmp, os.O_WRONLY, 0)
	if errors.Is(err, fs.ErrPermission) {
		// A sealed file, to a process the permission bits bind.
		return storage.Wrap("part", ref, storage.ErrSealed)
	}
	if err != nil {
		return mapErr("part", ref, err)
	}
	defer f.Close()
	return b.writePart(f, tmp, ref, off, r, n)
}

// writePart is WritePart on the descriptor it opened. Everything that
// keeps a sealed or published file from being written is here, after the
// lock: the descriptor may be older than the seal.
func (b *Backend) writePart(f *os.File, tmp, ref string, off int64, r io.Reader, n int64) error {
	// The exclusive lock is held only for a listing (SealParts), so this
	// wait is short.
	if err := flock(f, syscall.LOCK_SH); err != nil {
		return mapErr("part", ref, err)
	}
	defer flock(f, syscall.LOCK_UN)
	fi, err := f.Stat()
	if err != nil {
		return mapErr("part", ref, err)
	}
	if fi.Mode().Perm()&writeBits == 0 {
		return storage.Wrap("part", ref, storage.ErrSealed)
	}
	if !b.named(tmp, fi) {
		return storage.Wrap("part", ref, storage.ErrNotFound)
	}
	if off < 0 || n < 0 || off > fi.Size()-n {
		return storage.Wrap("part", ref, storage.ErrInvalidRange)
	}
	buf := partBuffers.Get().(*[]byte)
	defer partBuffers.Put(buf)
	// Never past the part's end, whatever the reader gives; one byte more
	// is then asked for, to refuse a reader that has more.
	got, err := io.CopyBuffer(io.NewOffsetWriter(f, off), io.LimitReader(r, n), *buf)
	if err != nil {
		return fmt.Errorf("part %q: %w", ref, err)
	}
	if got == n {
		if extra, _ := io.ReadFull(r, (*buf)[:1]); extra > 0 {
			got++
		}
	}
	if got != n {
		return fmt.Errorf("part %q: got %d bytes, expected %d", ref, got, n)
	}
	if err := f.Sync(); err != nil {
		return mapErr("part", ref, err)
	}
	return nil
}

// SealParts takes the staged file's exclusive lock, which it has only
// when no part is being written by anyone, asks whole, and seals: the
// write permission bits go, flushed, before the lock is given back.
func (b *Backend) SealParts(ctx context.Context, ref string, whole func() error) error {
	tmp, err := stagedFile(ref)
	if err != nil {
		return err
	}
	f, err := b.root.Open(tmp)
	if err != nil {
		return mapErr("seal", ref, err)
	}
	defer f.Close()
	for {
		err := flock(f, syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if err != syscall.EWOULDBLOCK {
			return mapErr("seal", ref, err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("seal %q: parts are still being written: %w", ref, ctx.Err())
		case <-time.After(sealPoll):
		}
	}
	fi, err := f.Stat()
	if err != nil {
		return mapErr("seal", ref, err)
	}
	if !b.named(tmp, fi) {
		return storage.Wrap("seal", ref, storage.ErrNotFound)
	}
	if err := whole(); err != nil {
		return err
	}
	if fi.Mode().Perm()&writeBits == 0 {
		return nil
	}
	if err := f.Chmod(fi.Mode().Perm() &^ writeBits); err != nil {
		return mapErr("seal", ref, err)
	}
	// The seal must outlive a crash as the bytes do: an intent that
	// recorded their hash is finished after a restart.
	return mapErr("seal", ref, f.Sync())
}

// PartsHeld is the room the staged file's written blocks take: a file
// made by StageParts has none until parts are written, and a part cut
// short keeps what it wrote.
func (b *Backend) PartsHeld(_ context.Context, ref string) (int64, error) {
	tmp, err := stagedFile(ref)
	if err != nil {
		return 0, err
	}
	fi, err := b.root.Lstat(tmp)
	if err != nil {
		return 0, mapErr("staged", ref, err)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fi.Size(), nil
	}
	// st_blocks counts 512-byte units whatever the file system's block.
	return min(st.Blocks*512, fi.Size()), nil
}

// PartsFit: the local disk stores every place's bytes as they are.
func (b *Backend) PartsFit(context.Context, string) (bool, error) { return true, nil }

// Publish sets the staged file's time, renames it over the target and
// flushes the target's folder.
func (b *Backend) Publish(ctx context.Context, ref, rawTarget string, mtime time.Time) (storage.Info, error) {
	tmp, err := stagedFile(ref)
	if err != nil {
		return storage.Info{}, err
	}
	target, err := storage.CleanPath(rawTarget)
	if err != nil {
		return storage.Info{}, err
	}
	if target == "" {
		return storage.Info{}, storage.Wrap("publish", target, storage.ErrInvalidPath)
	}
	fi, err := b.root.Lstat(tmp)
	if err != nil {
		return storage.Info{}, mapErr("publish", ref, err)
	}
	// A sealed file (SealParts) gets its write bits back, as every file
	// of the tree has them, but only once it no longer has its staged
	// name: by this descriptor, so it is this file whatever the target
	// names a moment later.
	var sealed *os.File
	if fi.Mode().Perm()&writeBits == 0 {
		if sealed, err = b.root.Open(tmp); err != nil {
			return storage.Info{}, mapErr("publish", ref, err)
		}
		defer sealed.Close()
	}
	parent := storage.Parent(target)
	if err := b.dirOf("publish", parent); err != nil {
		return storage.Info{}, err
	}
	if fi, err := b.root.Stat(target); err == nil && fi.IsDir() {
		return storage.Info{}, storage.Wrap("publish", target, storage.ErrIsDir)
	}
	if !mtime.IsZero() {
		if err := b.root.Chtimes(tmp, mtime, mtime); err != nil {
			return storage.Info{}, mapErr("publish", target, err)
		}
	}
	if err := b.root.Rename(tmp, target); err != nil {
		return storage.Info{}, mapErr("publish", target, err)
	}
	if sealed != nil {
		if err := sealed.Chmod(fileMode); err != nil {
			return storage.Info{}, fmt.Errorf("publish %q: %w: %w", target, storage.ErrPartial, err)
		}
	}
	b.syncDir(parent)
	// From the rename on the bytes show: a failure to describe them is
	// storage.ErrPartial, so the caller finishes the write, never undoes it.
	in, err := b.Stat(ctx, target)
	if err != nil {
		return storage.Info{}, fmt.Errorf("publish %q: %w: %w", target, storage.ErrPartial, err)
	}
	return in, nil
}

// Unstage removes a staged file.
func (b *Backend) Unstage(_ context.Context, ref string) error {
	tmp, err := stagedFile(ref)
	if err != nil {
		return err
	}
	if err := b.root.Remove(tmp); err != nil && !os.IsNotExist(err) {
		return mapErr("unstage", ref, err)
	}
	return nil
}

// StagedInfo describes a staged file.
func (b *Backend) StagedInfo(_ context.Context, ref string) (storage.Info, error) {
	tmp, err := stagedFile(ref)
	if err != nil {
		return storage.Info{}, err
	}
	fi, err := b.root.Lstat(tmp)
	if err != nil {
		return storage.Info{}, mapErr("staged", ref, err)
	}
	return info(tmp, fi), nil
}

// ReadStaged opens a staged file.
func (b *Backend) ReadStaged(_ context.Context, ref string) (io.ReadCloser, error) {
	tmp, err := stagedFile(ref)
	if err != nil {
		return nil, err
	}
	f, err := b.root.Open(tmp)
	if err != nil {
		return nil, mapErr("staged", ref, err)
	}
	return f, nil
}

// SweepStaged removes staged files older than age that keep does not
// claim.
func (b *Backend) SweepStaged(_ context.Context, age time.Duration, keep func(ref string) bool) (int, error) {
	d, err := b.root.Open(storage.StagingDir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, mapErr("sweep", storage.StagingDir, err)
	}
	names, err := d.Readdirnames(-1)
	d.Close()
	if err != nil {
		return 0, mapErr("sweep", storage.StagingDir, err)
	}
	n := 0
	for _, name := range names {
		ref := path.Join(storage.StagingDir, name)
		fi, err := b.root.Lstat(ref)
		if err != nil || time.Since(fi.ModTime()) <= age || keep(ref) {
			continue
		}
		if b.root.Remove(ref) == nil {
			n++
		}
	}
	return n, nil
}

// twoFiles cleans the two paths of a Link or RenameOver.
func twoFiles(op, rawFrom, rawTo string) (from, to string, err error) {
	if from, err = storage.CleanPath(rawFrom); err != nil {
		return
	}
	if to, err = storage.CleanPath(rawTo); err != nil {
		return
	}
	if from == "" || to == "" || from == to {
		err = storage.Wrap(op, to, storage.ErrInvalidPath)
	}
	return
}

// file checks that p exists and is not a folder.
func (b *Backend) file(op, p string) (fs.FileInfo, error) {
	fi, err := b.root.Lstat(p)
	if err != nil {
		return nil, mapErr(op, p, err)
	}
	if fi.IsDir() {
		return nil, storage.Wrap(op, p, storage.ErrIsDir)
	}
	return fi, nil
}

// Link makes to a hard link of file from.
func (b *Backend) Link(_ context.Context, rawFrom, rawTo string) error {
	from, to, err := twoFiles("link", rawFrom, rawTo)
	if err != nil {
		return err
	}
	if _, err := b.file("link", from); err != nil {
		return err
	}
	if err := b.dirOf("link", storage.Parent(to)); err != nil {
		return err
	}
	// link(2) itself refuses a name that exists, so two callers cannot
	// both make it.
	if err := b.root.Link(from, to); err != nil {
		return mapErr("link", to, err)
	}
	b.syncDir(storage.Parent(to))
	return nil
}

// RenameOver renames file from over file to in one system call.
func (b *Backend) RenameOver(_ context.Context, rawFrom, rawTo string) error {
	from, to, err := twoFiles("rename", rawFrom, rawTo)
	if err != nil {
		return err
	}
	for _, p := range []string{from, to} {
		if _, err := b.file("rename", p); err != nil {
			return err
		}
	}
	if err := b.root.Rename(from, to); err != nil {
		return mapErr("rename", from, err)
	}
	b.syncDir(storage.Parent(to))
	if p := storage.Parent(from); p != storage.Parent(to) {
		b.syncDir(p)
	}
	return nil
}

// Move is Rename: one system call, which either happened or did not, so
// there is never an unfinished move to complete.
func (b *Backend) Move(ctx context.Context, from, to string) error {
	return b.Rename(ctx, from, to)
}

// RenamesWhole: a rename here is rename(2), one step.
func (b *Backend) RenamesWhole() bool { return true }

var (
	_ storage.WholeRenamer = (*Backend)(nil)
	_ storage.Mover        = (*Backend)(nil)
	_ storage.Stager       = (*Backend)(nil)
	_ storage.Linker       = (*Backend)(nil)
	_ storage.Replacer     = (*Backend)(nil)
)
