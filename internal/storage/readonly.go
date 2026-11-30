package storage

import (
	"context"
	"errors"
	"io"
)

// ErrReadOnly: the mount is read-only; nothing in it may change.
var ErrReadOnly = errors.New("storage: read-only")

// ReadOnly wraps b so that every change is refused with ErrReadOnly: an
// admin's server folder shown to people who may look but not touch, or any
// external mount marked read-only.
func ReadOnly(b Backend) Backend { return readOnly{b} }

type readOnly struct{ Backend }

func (r readOnly) Write(_ context.Context, p string, _ io.Reader, _ int64) (Info, error) {
	return Info{}, Wrap("write", p, ErrReadOnly)
}
func (r readOnly) MakeDir(_ context.Context, p string) error   { return Wrap("mkdir", p, ErrReadOnly) }
func (r readOnly) Remove(_ context.Context, p string) error    { return Wrap("remove", p, ErrReadOnly) }
func (r readOnly) Rename(_ context.Context, p, _ string) error { return Wrap("rename", p, ErrReadOnly) }
func (r readOnly) Copy(_ context.Context, p, _ string) error   { return Wrap("copy", p, ErrReadOnly) }
