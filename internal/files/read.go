package files

import (
	"bufio"
	"context"
	"errors"
	"hearth/internal/etag"
	"io"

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
	return s.openPlace(ctx, l.m.key, l.m.backend, l.inner, id, func(e *store.FsEntry) (int64, int64, error) {
		if ifMatch != "" && etag.Bare(ifMatch) != e.Etag {
			return 0, 0, failed(FailedIfMatch, e)
		}
		return offset, length, nil
	})
}

// openEntry opens the whole file with this id at a place of a storage,
// with its row (the hash job, which reads as the server, not as a
// person).
func (s *Service) openEntry(ctx context.Context, key string, b storage.Backend, inner string, id int64) (io.ReadCloser, store.FsEntry, error) {
	return s.openPlace(ctx, key, b, inner, id, func(*store.FsEntry) (int64, int64, error) { return 0, -1, nil })
}

// openPlace holds the place shared for the row lookup, the choice of
// which bytes to return and the first read, even on a lazy backend.
func (s *Service) openPlace(ctx context.Context, key string, b storage.Backend, inner string, id int64, pick func(*store.FsEntry) (offset, length int64, err error)) (io.ReadCloser, store.FsEntry, error) {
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
		offset, length, err := pick(&e)
		if err != nil {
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

// ReadHeld chooses the bytes from the same row it opens. The choice can
// depend on the current size (the last few bytes of a PDF, for example).
// pick runs under the shared hold, so it must only inspect the node.
func (s *Service) ReadHeld(ctx context.Context, u User, p string, pick func(Node) (offset, length int64, err error)) (io.ReadCloser, Node, error) {
	l, err := s.resolve(ctx, u, p)
	if err != nil {
		return nil, Node{}, err
	}
	if !l.m.perm.Has(PermRead) {
		return nil, Node{}, ErrForbidden
	}
	var n Node
	r, _, err := s.openPlace(ctx, l.m.key, l.m.backend, l.inner, 0, func(e *store.FsEntry) (int64, int64, error) {
		n = node(l.m, *e)
		return pick(n)
	})
	if err != nil {
		return nil, Node{}, err
	}
	return r, n, nil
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
