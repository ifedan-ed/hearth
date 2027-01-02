package storage

import (
	"context"
	"errors"
	"io"
	"time"
)

// ErrReadOnly: the mount is read-only; nothing in it may change.
var ErrReadOnly = errors.New("storage: read-only")

// ReadOnly wraps b so that every change is refused with ErrReadOnly: an
// admin's server folder shown to people who may look but not touch, or any
// external mount marked read-only.
func ReadOnly(b Backend) Backend { return readOnly{b} }

type readOnly struct{ Backend }

// Close closes the backend under it.
func (r readOnly) Close() error { return Close(r.Backend) }

// Close drops what b keeps open (a connection, a folder), when it keeps
// anything.
func Close(b Backend) error {
	if c, ok := b.(io.Closer); ok {
		return c.Close()
	}
	return nil
}

func (r readOnly) Write(_ context.Context, p string, _ io.Reader, _ int64) (Info, error) {
	return Info{}, Wrap("write", p, ErrReadOnly)
}
func (r readOnly) MakeDir(_ context.Context, p string) error   { return Wrap("mkdir", p, ErrReadOnly) }
func (r readOnly) Remove(_ context.Context, p string) error    { return Wrap("remove", p, ErrReadOnly) }
func (r readOnly) Rename(_ context.Context, p, _ string) error { return Wrap("rename", p, ErrReadOnly) }
func (r readOnly) Copy(_ context.Context, p, _ string) error   { return Wrap("copy", p, ErrReadOnly) }

// ReadOnlyPrimary is ReadOnly for the primary store of a copy made for
// looking back (docs/look-back.md): it also has the primary store's own
// steps (staging.go), so everything built on that store runs, and refuses
// each of them.
func ReadOnlyPrimary(b Backend) Backend { return readOnlyPrimary{readOnly{b}} }

type readOnlyPrimary struct{ readOnly }

func (readOnlyPrimary) Stage(_ context.Context, target string, _ io.Reader, _ int64) (Staged, error) {
	return Staged{}, Wrap("stage", target, ErrReadOnly)
}
func (readOnlyPrimary) Publish(_ context.Context, _, target string, _ time.Time) (Info, error) {
	return Info{}, Wrap("publish", target, ErrReadOnly)
}
func (readOnlyPrimary) Unstage(_ context.Context, ref string) error {
	return Wrap("unstage", ref, ErrReadOnly)
}
func (readOnlyPrimary) StagedInfo(_ context.Context, ref string) (Info, error) {
	return Info{}, Wrap("staged", ref, ErrNotFound)
}
func (readOnlyPrimary) ReadStaged(_ context.Context, ref string) (io.ReadCloser, error) {
	return nil, Wrap("staged", ref, ErrNotFound)
}
func (readOnlyPrimary) SweepStaged(context.Context, time.Duration, func(string) bool) (int, error) {
	return 0, ErrReadOnly
}
func (readOnlyPrimary) Link(_ context.Context, _, to string) error {
	return Wrap("link", to, ErrReadOnly)
}
func (readOnlyPrimary) RenameOver(_ context.Context, _, to string) error {
	return Wrap("rename", to, ErrReadOnly)
}
func (readOnlyPrimary) Move(_ context.Context, _, to string) error {
	return Wrap("move", to, ErrReadOnly)
}
