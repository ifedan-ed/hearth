package files

import (
	"context"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/files/section"
)

// SetFolderTime gives a folder the time t, as an importer copying it from
// another server keeps the folder's own time (internal/ncimport). A
// folder's time is its row's alone: the backend's is never compared
// (agrees), and every change inside moves it on again (PropagateChange),
// so an importer sets it after the folder's contents are written. The
// same time changes nothing; another takes the storage's next change
// number, under an exclusive hold of the folder's place, as every write
// of the cache does (cache.go).
func (s *Service) SetFolderTime(ctx context.Context, u User, p string, t time.Time) error {
	l, err := s.resolve(ctx, u, p)
	if err != nil {
		return err
	}
	if !l.m.perm.Has(PermUpdate) {
		return noPerm("update")
	}
	t = t.UTC().Truncate(time.Microsecond)
	return s.holdChange(ctx, section.Set{Excl: []section.Place{place(l.m.key, l.inner)}}, func(h *held) error {
		e, err := h.adopt(ctx, l.m.key, l.m.backend, l.inner)
		if err != nil {
			return err
		}
		if !e.IsDir {
			return ErrNotDir
		}
		if e.Mtime.Equal(t) {
			return nil
		}
		row, err := h.q.SetDirTime(ctx, store.SetDirTimeParams{ID: e.ID, Mtime: t})
		if err != nil {
			return err
		}
		s.numbered(l.m.key, row.ChangeSeq)
		return nil
	})
}
