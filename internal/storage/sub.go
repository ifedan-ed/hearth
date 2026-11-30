package storage

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"
)

// Sub is a Backend confined to one folder of another: each person's files,
// each team folder, the versions and the trash are all Subs of the one
// primary store. Paths given to it are relative to the folder; paths it
// returns are too. Because it wraps the same base, a move between two Subs
// of one base can be a single native rename (Base, Prefix).
type Sub struct {
	base   Backend
	prefix string
}

// NewSub confines base to prefix (a cleaned path, not ""). The folder is
// made on first write, not here, so opening a person's files costs nothing.
func NewSub(base Backend, prefix string) *Sub { return &Sub{base: base, prefix: prefix} }

// Base and Prefix say where a Sub lives, for a native move between Subs.
func (s *Sub) Base() Backend  { return s.base }
func (s *Sub) Prefix() string { return s.prefix }

// Full is p inside the base.
func (s *Sub) Full(p string) string {
	if p == "" {
		return s.prefix
	}
	return s.prefix + "/" + p
}

func (s *Sub) strip(info Info) Info {
	info.Path = strings.TrimPrefix(strings.TrimPrefix(info.Path, s.prefix), "/")
	if info.Path == "" {
		info.Name = ""
	}
	return info
}

// ensure makes the Sub's own folder when the base does not have it yet.
func (s *Sub) ensure(ctx context.Context) error { return s.base.MakeDir(ctx, s.prefix) }

// clean checks p (CleanPath) and gives it inside the base: the Sub never
// passes on a path it has not checked itself.
func (s *Sub) clean(op, p string) (string, string, error) {
	c, err := CleanPath(p)
	if err != nil {
		return "", "", Wrap(op, p, err)
	}
	return c, s.Full(c), nil
}

func (s *Sub) Stat(ctx context.Context, p string) (Info, error) {
	c, full, err := s.clean("stat", p)
	if err != nil {
		return Info{}, err
	}
	info, err := s.base.Stat(ctx, full)
	if err != nil {
		if c == "" && isNotFound(err) {
			// A Sub never written to is an empty folder.
			return Info{IsDir: true}, nil
		}
		return Info{}, err
	}
	return s.strip(info), nil
}

func (s *Sub) List(ctx context.Context, dir string) ([]Info, error) {
	c, full, err := s.clean("list", dir)
	if err != nil {
		return nil, err
	}
	list, err := s.base.List(ctx, full)
	if err != nil {
		if c == "" && isNotFound(err) {
			return []Info{}, nil
		}
		return nil, err
	}
	for i := range list {
		list[i] = s.strip(list[i])
	}
	return list, nil
}

func (s *Sub) Read(ctx context.Context, p string, offset, length int64) (io.ReadCloser, error) {
	_, full, err := s.clean("read", p)
	if err != nil {
		return nil, err
	}
	return s.base.Read(ctx, full, offset, length)
}

func (s *Sub) Write(ctx context.Context, p string, r io.Reader, size int64) (Info, error) {
	c, full, err := s.clean("write", p)
	if err != nil {
		return Info{}, err
	}
	if c == "" {
		return Info{}, Wrap("write", p, ErrInvalidPath)
	}
	if Parent(c) == "" {
		if err := s.ensure(ctx); err != nil {
			return Info{}, err
		}
	}
	info, err := s.base.Write(ctx, full, r, size)
	return s.strip(info), err
}

func (s *Sub) MakeDir(ctx context.Context, p string) error {
	_, full, err := s.clean("mkdir", p)
	if err != nil {
		return err
	}
	return s.base.MakeDir(ctx, full)
}

func (s *Sub) Remove(ctx context.Context, p string) error {
	c, full, err := s.clean("remove", p)
	if err != nil {
		return err
	}
	if c == "" {
		return Wrap("remove", p, ErrInvalidPath)
	}
	return s.base.Remove(ctx, full)
}

// twoPaths cleans a source and target and makes the Sub's folder when the
// target is at its top.
func (s *Sub) twoPaths(ctx context.Context, op, from, to string) (string, string, error) {
	cf, ff, err := s.clean(op, from)
	if err != nil {
		return "", "", err
	}
	ct, ft, err := s.clean(op, to)
	if err != nil {
		return "", "", err
	}
	if cf == "" || ct == "" {
		return "", "", Wrap(op, from, ErrInvalidPath)
	}
	if Parent(ct) == "" {
		if err := s.ensure(ctx); err != nil {
			return "", "", err
		}
	}
	return ff, ft, nil
}

func (s *Sub) Rename(ctx context.Context, from, to string) error {
	ff, ft, err := s.twoPaths(ctx, "rename", from, to)
	if err != nil {
		return err
	}
	return s.base.Rename(ctx, ff, ft)
}

func (s *Sub) Copy(ctx context.Context, from, to string) error {
	ff, ft, err := s.twoPaths(ctx, "copy", from, to)
	if err != nil {
		return err
	}
	return s.base.Copy(ctx, ff, ft)
}

func (s *Sub) Capabilities() Caps { return s.base.Capabilities() }

func isNotFound(err error) bool { return errors.Is(err, ErrNotFound) }

// ModTimeSetter is a backend that can set a file's modification time
// (local disk can; S3 cannot).
type ModTimeSetter interface {
	SetModTime(ctx context.Context, p string, t time.Time) error
}

// SetModTime passes through to the base when it can set times.
func (s *Sub) SetModTime(ctx context.Context, p string, t time.Time) error {
	ms, ok := s.base.(ModTimeSetter)
	if !ok {
		return nil
	}
	_, full, err := s.clean("chtimes", p)
	if err != nil {
		return err
	}
	return ms.SetModTime(ctx, full, t)
}
