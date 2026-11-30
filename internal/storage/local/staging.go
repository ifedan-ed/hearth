package local

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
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
//     ever writes a file in place the bytes under it never change.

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
	if _, err := b.root.Lstat(tmp); err != nil {
		return storage.Info{}, mapErr("publish", ref, err)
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
