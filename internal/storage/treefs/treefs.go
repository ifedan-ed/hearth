// Package treefs turns a remote file system's few native operations (stat,
// list, read, create, mkdir, remove, rename) into a full storage.Backend.
//
// SMB, SFTP, FTP, WebDAV and the cloud drives all have real folders, so
// they differ only in how they talk, not in the rules: a path is cleaned
// before anything else, a write appears only when complete, a rename never
// replaces a target, a folder cannot move into itself, a missing parent is
// ErrNotFound. Those rules live here once; each backend implements Ops and
// gets them all, the same way, tested by the one contract suite
// (storagetest).
package treefs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"

	"hearth/internal/storage"
)

// Ops is what a backend does natively. Every path it is given is already
// cleaned and relative to its root ("" is the root). Its errors must map
// missing things to storage.ErrNotFound; anything else passes through.
type Ops interface {
	// Stat describes p. Path and Name are filled in by the caller; ETag may
	// be empty (one is made from size and time).
	Stat(ctx context.Context, p string) (storage.Info, error)
	// List gives the entries of folder dir in any order (Name, Size,
	// ModTime, IsDir and, if known, ETag).
	List(ctx context.Context, dir string) ([]storage.Info, error)
	// Open reads file p from offset to its end.
	Open(ctx context.Context, p string, offset int64) (io.ReadCloser, error)
	// Create writes r to p, replacing a file there. The caller writes to a
	// temporary name first unless the backend is Atomic.
	Create(ctx context.Context, p string, r io.Reader, size int64) error
	// Mkdir creates one folder whose parent exists.
	Mkdir(ctx context.Context, p string) error
	// RemoveFile deletes one file; RemoveDir one empty folder.
	RemoveFile(ctx context.Context, p string) error
	RemoveDir(ctx context.Context, p string) error
	// Rename moves from to to. With replace, a file at to is replaced (the
	// last step of a write); without, the caller has checked to is free.
	Rename(ctx context.Context, from, to string, replace bool) error
}

// Atomic is implemented by backends whose Create already appears only when
// complete and leaves the old file on failure (a cloud drive's upload), so
// no temporary name and rename are needed.
type Atomic interface {
	AtomicCreate()
}

// RecursiveRemover is implemented by backends that delete a whole folder
// in one call (WebDAV DELETE, the cloud drives), saving a walk.
type RecursiveRemover interface {
	RemoveAll(ctx context.Context, p string) error
}

// LinkRemover is implemented by backends whose Stat may show a link to a
// folder as that folder: RemoveLink takes p away when p is itself a link,
// never what it points at, and says whether it did.
type LinkRemover interface {
	RemoveLink(ctx context.Context, p string) (bool, error)
}

// Omitter is implemented by backends whose List itself leaves entries of
// a folder out (Google Drive: documents without bytes, a second item of
// one name).
type Omitter interface {
	// Omits says whether folder dir itself holds such an entry.
	Omits(ctx context.Context, dir string) (bool, error)
}

// NativeCopier is implemented by backends that copy on the server side.
// The caller has checked every rule; to does not exist.
type NativeCopier interface {
	CopyNative(ctx context.Context, from, to string) error
}

// Backend is a storage.Backend over Ops.
type Backend struct {
	ops  Ops
	caps storage.Caps
}

// New wraps ops; caps says what the protocol does natively.
func New(ops Ops, caps storage.Caps) *Backend { return &Backend{ops: ops, caps: caps} }

// Capabilities implements storage.Backend.
func (b *Backend) Capabilities() storage.Caps { return b.caps }

// tempPrefix starts the name of a file being written, so a crash leaves a
// recognisable leftover beside the real files.
const tempPrefix = ".hearth-upload-"

// IsTemp reports whether name is an unfinished write's temporary file;
// listings leave them out.
func IsTemp(name string) bool { return strings.HasPrefix(name, tempPrefix) }

// tempName is a new name that IsTemp knows.
func tempName() string {
	var buf [8]byte
	_, _ = rand.Read(buf[:])
	return tempPrefix + hex.EncodeToString(buf[:])
}

func clean(op, p string) (string, error) {
	c, err := storage.CleanPath(p)
	if err != nil {
		return "", storage.Wrap(op, p, err)
	}
	return c, nil
}

// fill completes an Info from the backend with its path, name and an ETag.
func fill(in storage.Info, p string) storage.Info {
	in.Path, in.Name = p, storage.Name(p)
	if in.IsDir {
		in.Size = 0
	}
	if in.ETag == "" {
		in.ETag = strconv.FormatInt(in.ModTime.UnixNano(), 36) + "-" + strconv.FormatInt(in.Size, 36)
		if in.IsDir {
			in.ETag = "d" + in.ETag
		}
	}
	return in
}

func (b *Backend) stat(ctx context.Context, p string) (storage.Info, error) {
	if p == "" {
		in, err := b.ops.Stat(ctx, "")
		if err != nil {
			return storage.Info{}, err
		}
		in.IsDir = true
		return fill(in, ""), nil
	}
	in, err := b.ops.Stat(ctx, p)
	if err != nil {
		return storage.Info{}, err
	}
	return fill(in, p), nil
}

// Stat implements storage.Backend.
func (b *Backend) Stat(ctx context.Context, p string) (storage.Info, error) {
	p, err := clean("stat", p)
	if err != nil {
		return storage.Info{}, err
	}
	in, err := b.stat(ctx, p)
	if err != nil {
		return storage.Info{}, storage.Wrap("stat", p, err)
	}
	return in, nil
}

// List implements storage.Backend.
func (b *Backend) List(ctx context.Context, dir string) ([]storage.Info, error) {
	dir, err := clean("list", dir)
	if err != nil {
		return nil, err
	}
	in, err := b.stat(ctx, dir)
	if err != nil {
		return nil, storage.Wrap("list", dir, err)
	}
	if !in.IsDir {
		return nil, storage.Wrap("list", dir, storage.ErrNotDir)
	}
	raw, err := b.ops.List(ctx, dir)
	if err != nil {
		return nil, storage.Wrap("list", dir, err)
	}
	out := make([]storage.Info, 0, len(raw))
	for _, e := range raw {
		// The names are the other side's: only those that are one
		// entry of this folder are joined onto its path.
		if !storage.ValidName(e.Name) || IsTemp(e.Name) {
			continue
		}
		out = append(out, fill(e, path.Join(dir, e.Name)))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Read implements storage.Backend.
func (b *Backend) Read(ctx context.Context, p string, offset, length int64) (io.ReadCloser, error) {
	p, err := clean("read", p)
	if err != nil {
		return nil, err
	}
	if offset < 0 || length < -1 {
		return nil, storage.Wrap("read", p, storage.ErrInvalidRange)
	}
	in, err := b.stat(ctx, p)
	if err != nil {
		return nil, storage.Wrap("read", p, err)
	}
	if in.IsDir {
		return nil, storage.Wrap("read", p, storage.ErrIsDir)
	}
	if offset >= in.Size || length == 0 {
		return io.NopCloser(strings.NewReader("")), nil
	}
	rc, err := b.ops.Open(ctx, p, offset)
	if err != nil {
		return nil, storage.Wrap("read", p, err)
	}
	if length < 0 {
		return rc, nil
	}
	return limited{Reader: io.LimitReader(rc, length), Closer: rc}, nil
}

type limited struct {
	io.Reader
	io.Closer
}

// parentDir checks that p's parent is an existing folder.
func (b *Backend) parentDir(ctx context.Context, p string) error {
	in, err := b.stat(ctx, storage.Parent(p))
	if err != nil {
		return err
	}
	if !in.IsDir {
		return storage.ErrNotDir
	}
	return nil
}

// counter counts the bytes a writer took, so a body shorter than promised
// is caught even by a protocol that would store it. Atomic: an HTTP
// client's transport may still be reading the body in its own goroutine
// when the request returns.
type counter struct {
	r io.Reader
	n atomic.Int64
}

func (c *counter) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
}

var errShort = errors.New("body shorter or longer than its size")

// Write implements storage.Backend.
func (b *Backend) Write(ctx context.Context, p string, r io.Reader, size int64) (storage.Info, error) {
	p, err := clean("write", p)
	if err != nil {
		return storage.Info{}, err
	}
	if p == "" {
		return storage.Info{}, storage.Wrap("write", p, storage.ErrInvalidPath)
	}
	if err := b.parentDir(ctx, p); err != nil {
		return storage.Info{}, storage.Wrap("write", p, err)
	}
	if in, err := b.stat(ctx, p); err == nil && in.IsDir {
		return storage.Info{}, storage.Wrap("write", p, storage.ErrIsDir)
	} else if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return storage.Info{}, storage.Wrap("write", p, err)
	}
	if err := b.create(ctx, p, r, size); err != nil {
		return storage.Info{}, storage.Wrap("write", p, err)
	}
	in, err := b.stat(ctx, p)
	if err != nil {
		return storage.Info{}, storage.Wrap("write", p, err)
	}
	return in, nil
}

// create stores r at p: straight there on an Atomic backend, else at a
// temporary name beside it, renamed over p only once the body is complete.
func (b *Backend) create(ctx context.Context, p string, r io.Reader, size int64) error {
	c := &counter{r: r}
	if _, ok := b.ops.(Atomic); ok {
		if err := b.ops.Create(ctx, p, c, size); err != nil {
			return err
		}
		if size >= 0 && c.n.Load() != size {
			// Too late to keep the old file on such a backend only if it
			// accepted a short body; Atomic backends send the size and
			// refuse that themselves, so this is a last check.
			return errShort
		}
		return nil
	}
	tmp := path.Join(storage.Parent(p), tempName())
	err := b.ops.Create(ctx, tmp, c, size)
	if err == nil && size >= 0 && c.n.Load() != size {
		err = fmt.Errorf("%w: got %d of %d bytes", errShort, c.n.Load(), size)
	}
	if err == nil {
		err = b.ops.Rename(ctx, tmp, p, true)
	}
	if err != nil {
		// Best effort: the leftover is hidden from listings anyway.
		_ = b.ops.RemoveFile(context.WithoutCancel(ctx), tmp)
		return err
	}
	return nil
}

// MakeDir implements storage.Backend.
func (b *Backend) MakeDir(ctx context.Context, p string) error {
	p, err := clean("mkdir", p)
	if err != nil {
		return err
	}
	if p == "" {
		return nil
	}
	parts := strings.Split(p, "/")
	for i := range parts {
		cur := strings.Join(parts[:i+1], "/")
		in, err := b.stat(ctx, cur)
		switch {
		case err == nil && in.IsDir:
			continue
		case err == nil:
			return storage.Wrap("mkdir", cur, storage.ErrNotDir)
		case !errors.Is(err, storage.ErrNotFound):
			return storage.Wrap("mkdir", cur, err)
		}
		if err := b.ops.Mkdir(ctx, cur); err != nil {
			return storage.Wrap("mkdir", cur, err)
		}
	}
	return nil
}

// Remove implements storage.Backend.
func (b *Backend) Remove(ctx context.Context, p string) error {
	p, err := clean("remove", p)
	if err != nil {
		return err
	}
	if p == "" {
		return storage.Wrap("remove", p, storage.ErrInvalidPath)
	}
	in, err := b.stat(ctx, p)
	if err != nil {
		return storage.Wrap("remove", p, err)
	}
	if err := b.remove(ctx, in); err != nil {
		return storage.Wrap("remove", p, err)
	}
	return nil
}

func (b *Backend) remove(ctx context.Context, in storage.Info) error {
	if !in.IsDir {
		return b.ops.RemoveFile(ctx, in.Path)
	}
	if lr, ok := b.ops.(LinkRemover); ok {
		if gone, err := lr.RemoveLink(ctx, in.Path); gone || err != nil {
			return err
		}
	}
	if rr, ok := b.ops.(RecursiveRemover); ok {
		return rr.RemoveAll(ctx, in.Path)
	}
	children, err := b.ops.List(ctx, in.Path)
	if err != nil {
		return err
	}
	for _, c := range children {
		// Never ".." or a name with a slash: joined, it would remove
		// something outside this folder.
		if !storage.ValidName(c.Name) {
			continue
		}
		if err := b.remove(ctx, fill(c, path.Join(in.Path, c.Name))); err != nil {
			return err
		}
	}
	return b.ops.RemoveDir(ctx, in.Path)
}

// LeavesOut implements storage.LeavesOut. Only a backend that removes a
// folder in one call can take away what was not listed: the walk of the
// others removes what it lists and then refuses a folder that is not
// empty. The leftovers of an unfinished write do not count.
func (b *Backend) LeavesOut(ctx context.Context, dir string) (bool, error) {
	dir, err := clean("list", dir)
	if err != nil {
		return false, err
	}
	if _, ok := b.ops.(RecursiveRemover); !ok {
		return false, nil
	}
	if o, ok := b.ops.(Omitter); ok {
		if out, err := o.Omits(ctx, dir); out || err != nil {
			return out, err
		}
	}
	list, err := b.ops.List(ctx, dir)
	if err != nil {
		return false, storage.Wrap("list", dir, err)
	}
	for _, e := range list {
		if !storage.ValidName(e.Name) {
			return true, nil
		}
		if e.IsDir {
			if out, err := b.LeavesOut(ctx, path.Join(dir, e.Name)); out || err != nil {
				return out, err
			}
		}
	}
	return false, nil
}

// checkMove applies the rules Rename and Copy share and returns the source.
func (b *Backend) checkMove(ctx context.Context, op, from, to string) (storage.Info, string, string, error) {
	from, err := clean(op, from)
	if err != nil {
		return storage.Info{}, "", "", err
	}
	to, err = clean(op, to)
	if err != nil {
		return storage.Info{}, "", "", err
	}
	if from == "" || to == "" || storage.Within(to, from) {
		return storage.Info{}, "", "", storage.Wrap(op, from, storage.ErrInvalidPath)
	}
	src, err := b.stat(ctx, from)
	if err != nil {
		return storage.Info{}, "", "", storage.Wrap(op, from, err)
	}
	if _, err := b.stat(ctx, to); err == nil {
		return storage.Info{}, "", "", storage.Wrap(op, to, storage.ErrExists)
	} else if !errors.Is(err, storage.ErrNotFound) {
		return storage.Info{}, "", "", storage.Wrap(op, to, err)
	}
	if err := b.parentDir(ctx, to); err != nil {
		return storage.Info{}, "", "", storage.Wrap(op, to, err)
	}
	return src, from, to, nil
}

// Rename implements storage.Backend.
func (b *Backend) Rename(ctx context.Context, from, to string) error {
	_, from, to, err := b.checkMove(ctx, "rename", from, to)
	if err != nil {
		return err
	}
	if err := b.ops.Rename(ctx, from, to, false); err != nil {
		return storage.Wrap("rename", from, err)
	}
	return nil
}

// Copy implements storage.Backend.
func (b *Backend) Copy(ctx context.Context, from, to string) error {
	src, from, to, err := b.checkMove(ctx, "copy", from, to)
	if err != nil {
		return err
	}
	if nc, ok := b.ops.(NativeCopier); ok {
		if err := nc.CopyNative(ctx, from, to); err != nil {
			return storage.Wrap("copy", from, err)
		}
		return nil
	}
	if err := b.copy(ctx, src, to); err != nil {
		return storage.Wrap("copy", from, err)
	}
	return nil
}

func (b *Backend) copy(ctx context.Context, src storage.Info, to string) error {
	if !src.IsDir {
		r, err := b.ops.Open(ctx, src.Path, 0)
		if err != nil {
			return err
		}
		defer r.Close()
		return b.create(ctx, to, r, src.Size)
	}
	if err := b.ops.Mkdir(ctx, to); err != nil {
		return err
	}
	children, err := b.ops.List(ctx, src.Path)
	if err != nil {
		return err
	}
	for _, c := range children {
		if !storage.ValidName(c.Name) || IsTemp(c.Name) {
			continue
		}
		if err := b.copy(ctx, fill(c, path.Join(src.Path, c.Name)), path.Join(to, c.Name)); err != nil {
			return err
		}
	}
	return nil
}
