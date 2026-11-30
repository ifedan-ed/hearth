package s3

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"

	"hearth/internal/storage"
)

// S3's form of storage.Stager, Linker and Replacer.
//
// Invariants (those of storage/staging.go, and how they are kept here):
//
//   - Staged bytes are objects under storage.StagingDir at the store's
//     root, which List leaves out.
//   - S3 makes an object visible only when its put or copy is complete,
//     and one GET returns one version of an object to its last byte. So
//     Publish, a server-side copy onto the target's key, is one visible
//     step; the staged object is removed after it.
//   - A process that dies between the copy and the removal leaves the
//     staged object: Publish asked again copies the same bytes again and
//     removes it. That is why a caller that finds the reference gone may
//     conclude the copy was made.
//   - S3 keeps its own modification times: the mtime given to Publish is
//     not kept (docs/sync-server.md, section 9).
//   - Link is a server-side copy: an object of its own, so later changes
//     of the source never reach it.
//   - RenameOver is a copy onto the target's key, then the source's
//     removal: the target shows the old object or the moved one at every
//     instant; the source may be seen a moment longer.

// stagedKey checks a reference and gives its object key.
func (b *Backend) stagedKey(ref string) (string, error) {
	if err := storage.CheckStagedRef(ref); err != nil {
		return "", err
	}
	return b.key(ref), nil
}

// Stage puts r as a new object under the staging prefix.
func (b *Backend) Stage(ctx context.Context, rawTarget string, r io.Reader, size int64) (storage.Staged, error) {
	target, err := storage.CleanPath(rawTarget)
	if err != nil {
		return storage.Staged{}, err
	}
	if target == "" {
		return storage.Staged{}, storage.Wrap("stage", target, storage.ErrInvalidPath)
	}
	ref := storage.NewStagedRef()
	up, err := b.c.PutObject(ctx, b.bucket, b.key(ref), r, size, minio.PutObjectOptions{PartSize: partSize})
	if err != nil {
		return storage.Staged{}, fmt.Errorf("stage %q: %w", target, err)
	}
	if size >= 0 && up.Size != size {
		_ = b.c.RemoveObject(context.WithoutCancel(ctx), b.bucket, b.key(ref), minio.RemoveObjectOptions{})
		return storage.Staged{}, fmt.Errorf("stage %q: got %d bytes, expected %d", target, up.Size, size)
	}
	return storage.Staged{Ref: ref, Size: up.Size}, nil
}

// Publish copies the staged object onto the target's key and removes the
// staged one.
func (b *Backend) Publish(ctx context.Context, ref, rawTarget string, _ time.Time) (storage.Info, error) {
	key, err := b.stagedKey(ref)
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
	staged, err := b.c.StatObject(ctx, b.bucket, key, minio.StatObjectOptions{})
	if err != nil {
		if notFound(err) {
			return storage.Info{}, storage.Wrap("publish", ref, storage.ErrNotFound)
		}
		return storage.Info{}, fmt.Errorf("publish %q: %w", target, err)
	}
	if err := b.dirOf(ctx, "publish", storage.Parent(target)); err != nil {
		return storage.Info{}, err
	}
	if in, err := b.stat(ctx, target); err == nil && in.IsDir {
		return storage.Info{}, storage.Wrap("publish", target, storage.ErrIsDir)
	} else if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return storage.Info{}, err
	}
	if err := b.copyObject(ctx, key, b.key(target), staged.Size); err != nil {
		return storage.Info{}, partial(err)
	}
	// The bytes are published. A staged object that cannot be removed now
	// is only garbage (SweepStaged takes it later), not a failure.
	_ = b.c.RemoveObject(context.WithoutCancel(ctx), b.bucket, key, minio.RemoveObjectOptions{})
	in, err := b.stat(ctx, target)
	if err != nil {
		return storage.Info{}, fmt.Errorf("publish %q: %w: %w", target, storage.ErrPartial, err)
	}
	return in, nil
}

// partial reports a failed copy that may have been made as
// storage.ErrPartial: the target may show it already, so the caller must
// finish the operation, never undo it.
func partial(err error) error {
	if errors.Is(err, errCopyUncertain) {
		return fmt.Errorf("%w: %w", storage.ErrPartial, err)
	}
	return err
}

// Unstage removes a staged object (S3 reports no error for one that is
// not there).
func (b *Backend) Unstage(ctx context.Context, ref string) error {
	key, err := b.stagedKey(ref)
	if err != nil {
		return err
	}
	if err := b.c.RemoveObject(ctx, b.bucket, key, minio.RemoveObjectOptions{}); err != nil && !notFound(err) {
		return fmt.Errorf("unstage %q: %w", ref, err)
	}
	return nil
}

// StagedInfo describes a staged object.
func (b *Backend) StagedInfo(ctx context.Context, ref string) (storage.Info, error) {
	key, err := b.stagedKey(ref)
	if err != nil {
		return storage.Info{}, err
	}
	oi, err := b.c.StatObject(ctx, b.bucket, key, minio.StatObjectOptions{})
	if err != nil {
		if notFound(err) {
			return storage.Info{}, storage.Wrap("staged", ref, storage.ErrNotFound)
		}
		return storage.Info{}, fmt.Errorf("staged %q: %w", ref, err)
	}
	return storage.Info{Path: ref, Name: storage.Name(ref), Size: oi.Size, ModTime: oi.LastModified, ETag: oi.ETag}, nil
}

// ReadStaged opens a staged object.
func (b *Backend) ReadStaged(ctx context.Context, ref string) (io.ReadCloser, error) {
	key, err := b.stagedKey(ref)
	if err != nil {
		return nil, err
	}
	// GetObject asks nothing until the first read; the stat makes a
	// missing reference an error here, as on local disk.
	if _, err := b.StagedInfo(ctx, ref); err != nil {
		return nil, err
	}
	obj, err := b.c.GetObject(ctx, b.bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, fmt.Errorf("staged %q: %w", ref, err)
	}
	return obj, nil
}

// SweepStaged removes staged objects older than age that keep does not
// claim.
func (b *Backend) SweepStaged(ctx context.Context, age time.Duration, keep func(ref string) bool) (int, error) {
	n := 0
	prefix := b.key(storage.StagingDir + "/")
	for obj := range b.c.ListObjects(ctx, b.bucket, minio.ListObjectsOptions{Prefix: prefix}) {
		if obj.Err != nil {
			return n, fmt.Errorf("sweep: %w", obj.Err)
		}
		ref := storage.StagingDir + "/" + strings.TrimPrefix(obj.Key, prefix)
		if time.Since(obj.LastModified) <= age || keep(ref) {
			continue
		}
		if b.c.RemoveObject(ctx, b.bucket, obj.Key, minio.RemoveObjectOptions{}) == nil {
			n++
		}
	}
	return n, nil
}

// twoFiles cleans the two paths of a Link or RenameOver and describes the
// source, which must be a file.
func (b *Backend) twoFiles(ctx context.Context, op, rawFrom, rawTo string) (from, to string, src storage.Info, err error) {
	if from, err = storage.CleanPath(rawFrom); err != nil {
		return
	}
	if to, err = storage.CleanPath(rawTo); err != nil {
		return
	}
	if from == "" || to == "" || from == to {
		err = storage.Wrap(op, to, storage.ErrInvalidPath)
		return
	}
	if src, err = b.stat(ctx, from); err != nil {
		return
	}
	if src.IsDir {
		err = storage.Wrap(op, from, storage.ErrIsDir)
	}
	return
}

// Link copies file from to the new name to, server side.
func (b *Backend) Link(ctx context.Context, rawFrom, rawTo string) error {
	from, to, src, err := b.twoFiles(ctx, "link", rawFrom, rawTo)
	if err != nil {
		return err
	}
	if _, err := b.stat(ctx, to); err == nil {
		return storage.Wrap("link", to, storage.ErrExists)
	} else if !errors.Is(err, storage.ErrNotFound) {
		return err
	}
	if err := b.dirOf(ctx, "link", storage.Parent(to)); err != nil {
		return err
	}
	return b.copyObject(ctx, b.key(from), b.key(to), src.Size)
}

// RenameOver copies file from onto file to's key and removes from.
func (b *Backend) RenameOver(ctx context.Context, rawFrom, rawTo string) error {
	from, to, src, err := b.twoFiles(ctx, "rename", rawFrom, rawTo)
	if err != nil {
		return err
	}
	dst, err := b.stat(ctx, to)
	if err != nil {
		return err
	}
	if dst.IsDir {
		return storage.Wrap("rename", to, storage.ErrIsDir)
	}
	if err := b.copyObject(ctx, b.key(from), b.key(to), src.Size); err != nil {
		return partial(err)
	}
	if err := b.c.RemoveObject(ctx, b.bucket, b.key(from), minio.RemoveObjectOptions{}); err != nil {
		return fmt.Errorf("rename %q: removing the source: %w: %w", from, storage.ErrPartial, err)
	}
	return nil
}

// Move copies every object of from to its place under to, overwriting
// what an earlier Move that was cut short left there, then removes the
// sources. Once the first object is copied, a failure is ErrPartial.
func (b *Backend) Move(ctx context.Context, rawFrom, rawTo string) error {
	keys, err := b.copyTree(ctx, "move", rawFrom, rawTo, true)
	if err == nil {
		err = b.removeKeys(ctx, keys)
	} else if len(keys) == 0 {
		// Nothing copied for certain; a copy that may have been made
		// still counts as begun.
		return partial(err)
	}
	if err != nil {
		return fmt.Errorf("%w: %w", storage.ErrPartial, err)
	}
	return nil
}

var (
	_ storage.Mover    = (*Backend)(nil)
	_ storage.Stager   = (*Backend)(nil)
	_ storage.Linker   = (*Backend)(nil)
	_ storage.Replacer = (*Backend)(nil)
)
