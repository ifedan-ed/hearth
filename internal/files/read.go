package files

import (
	"bufio"
	"context"
	"errors"
	"io"
	"strings"

	"hearth/internal/db/store"
	"hearth/internal/files/section"
	"hearth/internal/storage"
)

// Reading a file's bytes together with its row (docs/sync-api.md section
// 7; docs/sync-server.md section 6).
//
// Invariant (S11): the bytes openHeld returns are, to their last byte,
// the bytes of the row it returns. The row is read and the bytes are
// opened while the file's place is held shared, so no write, move or
// delete of the file is between its two steps at that moment; and once
// opened, the bytes no longer follow the name: an open file on local disk
// keeps its content when a rename replaces the name, and one GET of an
// S3 object returns one version of it. (S3's client opens lazily, at the
// first read: the first bytes are therefore read while holding.)
//
// The other read doors (Read, ReadVersion, Zip, previews; ReadHeld does)
// do not take the
// hold: they always get a whole file (every write publishes in one step)
// but make no promise that the row they describe it by is of the same
// instant.

// heldFile is a file opened under the hold: its bytes, already begun.
type heldFile struct {
	*bufio.Reader
	io.Closer
}

// openHeld opens the file at l from offset (length -1: to the end) with
// its row. id, when not 0, is the entry the caller means (errElsewhere
// when another is at the place); ifMatch, when not empty, the etag the
// caller means to read.
func (s *Service) openHeld(ctx context.Context, l loc, id int64, ifMatch string, offset, length int64) (io.ReadCloser, store.FsEntry, error) {
	if !l.m.perm.Has(PermRead) {
		return nil, store.FsEntry{}, ErrForbidden
	}
	r, e, err := s.openPlace(ctx, l.m.key, l.m.backend, l.inner, id, offset, length, func(e *store.FsEntry) error {
		if ifMatch != "" && strings.Trim(ifMatch, `"`) != e.Etag {
			return failed(FailedIfMatch, e)
		}
		return nil
	})
	return r, e, err
}

// openEntry opens the whole file with this id at a place of a storage,
// with its row (the hash job, which reads as the server, not as a
// person).
func (s *Service) openEntry(ctx context.Context, key string, b storage.Backend, inner string, id int64) (io.ReadCloser, store.FsEntry, error) {
	return s.openPlace(ctx, key, b, inner, id, 0, -1, func(*store.FsEntry) error { return nil })
}

// openPlace is the one place bytes are opened under a hold: the row read,
// judged by check, and the bytes begun, with the place held shared.
func (s *Service) openPlace(ctx context.Context, key string, b storage.Backend, inner string, id, offset, length int64, check func(e *store.FsEntry) error) (io.ReadCloser, store.FsEntry, error) {
	var out io.ReadCloser
	var e store.FsEntry
	err := s.hold(ctx, section.Set{Shared: []section.Place{place(key, inner)}}, func(h *held) error {
		var err error
		if e, err = h.adopt(ctx, key, b, inner); err != nil {
			if id != 0 && errors.Is(err, ErrNotFound) {
				return errElsewhere
			}
			return err
		}
		if id != 0 && e.ID != id {
			return errElsewhere
		}
		if e.IsDir {
			return ErrIsDir.With(Refused{Entry: &e})
		}
		if err := check(&e); err != nil {
			return err
		}
		r, err := b.Read(ctx, inner, offset, length)
		if err != nil {
			return mapStorageErr(err)
		}
		br := bufio.NewReaderSize(r, 32<<10)
		if _, err := br.Peek(1); err != nil && !errors.Is(err, io.EOF) {
			r.Close()
			return mapStorageErr(err)
		}
		out = heldFile{Reader: br, Closer: r}
		return nil
	})
	return out, e, err
}

// ReadHeld is Read with the openHeld promise: the node it returns is, to
// its last byte, the file opened. A download says the node's size as its
// length, which the unheld Read could get wrong while the file was being
// replaced (a PDF undo: the length of the version before, the bytes of
// the one after, and the client waited for bytes that never came).
func (s *Service) ReadHeld(ctx context.Context, u User, p string, offset, length int64) (io.ReadCloser, Node, error) {
	l, err := s.resolve(ctx, u, p)
	if err != nil {
		return nil, Node{}, err
	}
	r, e, err := s.openHeld(ctx, l, 0, "", offset, length)
	if err != nil {
		return nil, Node{}, err
	}
	return r, node(l.m, e), nil
}

// ReadEntry opens the file with this id from offset (length -1: to the
// end), with its row as it was when the bytes were opened. ifMatch, when
// not empty, must be its etag (ErrPrecondition carrying the row).
func (s *Service) ReadEntry(ctx context.Context, u User, id int64, ifMatch string, offset, length int64) (io.ReadCloser, Done, error) {
	var out io.ReadCloser
	var done Done
	err := s.ByID(ctx, u, id, func(p string) error {
		l, err := s.resolve(ctx, u, p)
		if err != nil {
			return err
		}
		r, e, err := s.openHeld(ctx, l, id, ifMatch, offset, length)
		if err != nil {
			return err
		}
		out, done = r, Done{Node: node(l.m, e), Row: e}
		return nil
	})
	return out, done, err
}
