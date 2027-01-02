package files

import (
	"context"
	"errors"
	"path"

	"hearth/internal/db/store"
	"hearth/internal/files/section"
	"hearth/internal/storage"
)

// Making a folder (docs/sync-api.md 9.4; docs/sync-server.md 5.3).
//
// Invariants:
//
//   - The name is held exclusively while it is checked and taken: of two
//     requests making one folder, one makes it and the other is told it
//     exists, with the folder (S6).
//   - No intent: the folder is made on the backend, then its row. A kill
//     between the two leaves a folder without a row, which the server
//     adopts on first sight as any folder made from outside; nothing had
//     been promised about it.

// Mkdir makes a folder (its parent must exist).
func (s *Service) Mkdir(ctx context.Context, u User, p string) (Node, error) {
	d, err := s.MkdirEntry(ctx, u, p)
	return d.Node, err
}

// MkdirEntry is Mkdir that also answers the folder's row as recorded. A
// name that is taken is ErrExists carrying the entry that has it.
func (s *Service) MkdirEntry(ctx context.Context, u User, p string) (Done, error) {
	return s.mkdir(ctx, u, p, 0)
}

// MkdirIn makes the folder name in the folder with id parent (the sync
// API): in that folder wherever it is now, or nowhere.
func (s *Service) MkdirIn(ctx context.Context, u User, parent int64, name string) (Done, error) {
	var done Done
	err := s.ByID(ctx, u, parent, func(p string) error {
		var err error
		done, err = s.mkdir(ctx, u, path.Join(p, name), parent)
		return err
	})
	return done, err
}

// mkdir makes the folder at p; parentID, when not 0, is the entry the
// folder above must be.
func (s *Service) mkdir(ctx context.Context, u User, p string, parentID int64) (Done, error) {
	return s.mkdirOpt(ctx, u, p, parentID, mkdirOpt{})
}

// mkdirOpt is mkdir as asked by opt: a person's request is held to the
// encryption policy, and an end-to-end folder is marked in the hold that
// makes it (folderpolicy.go).
func (s *Service) mkdirOpt(ctx context.Context, u User, p string, parentID int64, opt mkdirOpt) (Done, error) {
	l, err := s.resolve(ctx, u, p)
	if err != nil {
		return Done{}, err
	}
	if l.isMountRoot() {
		// The name is a mount's (placement.go): its top, never judged in
		// the folder the request named.
		return Done{}, s.mountTaken(ctx, l.m)
	}
	if l.inner == "" || !ValidName(storage.Name(l.user)) {
		return Done{}, ErrExists
	}
	if !l.m.perm.Has(PermCreate) {
		return Done{}, noPerm("create")
	}
	if _, err := s.checkE2EEName(ctx, l); err != nil {
		return Done{}, err
	}
	if err := s.checkFolderRule(ctx, u, l, opt); err != nil {
		return Done{}, err
	}
	if opt.e2ee {
		if err := s.checkBornE2EE(ctx, u, l); err != nil {
			return Done{}, err
		}
	}
	var e store.FsEntry
	err = s.holdChange(ctx, section.Set{Excl: []section.Place{place(l.m.key, l.inner)}}, func(h *held) error {
		// The folder above first: a request that names it by id must not
		// be judged against whatever now has its old path.
		pe, err := h.adopt(ctx, l.m.key, l.m.backend, storage.Parent(l.inner))
		if parentID != 0 && (errors.Is(err, ErrNotFound) || err == nil && pe.ID != parentID) {
			return errElsewhere
		}
		if err != nil {
			return err
		}
		if !pe.IsDir {
			return ErrNotDir.With(Refused{Entry: &pe})
		}
		if err := s.locks.Check(ctx, l.m.key, l.inner, opt.tokens); err != nil {
			return err
		}
		// Taken, in the cache or only on the backend (then adopted, so the
		// refusal can say what is there).
		switch have, err := h.adopt(ctx, l.m.key, l.m.backend, l.inner); {
		case err == nil:
			return ErrExists.With(Refused{Entry: &have})
		case !errors.Is(err, ErrNotFound):
			return err
		}
		// Nor a mount's name (placement.go).
		if err := h.mountNamed(ctx, l.m.key, l.inner); err != nil {
			return err
		}
		if err := l.m.backend.MakeDir(ctx, l.inner); err != nil {
			return mapStorageErr(err)
		}
		info, err := l.m.backend.Stat(ctx, l.inner)
		if err != nil {
			return mapStorageErr(err)
		}
		if e, err = h.found(ctx, l.m.key, l.inner, &pe, info); err != nil {
			return err
		}
		if opt.e2ee {
			// End to end from birth: marked before the hold ends, so the
			// folder is never plain; its "crypt" is numbered with it.
			uid := u.ID
			if err := s.feedTx(ctx, func(q *store.Queries, t *numbers) error {
				if err := q.SetCryptFolder(ctx, store.SetCryptFolderParams{EntryID: e.ID, Mode: CryptE2EE, State: cryptOn, SetBy: &uid}); err != nil {
					return err
				}
				return t.entry(ctx, q, e.ID)
			}); err != nil {
				return err
			}
		}
		return h.s.retryDeadlock(ctx, "the folders above a new folder", func() error { return h.propagate(ctx, l.m.key, l.inner, 0) })
	})
	if err != nil {
		return Done{}, err
	}
	// Marked as a folder, so counts of files added can leave it out.
	s.activity(ctx, u, l, "created", &e, map[string]any{"folder": true})
	return Done{Node: node(l.m, e), Row: e, Created: true}, nil
}
