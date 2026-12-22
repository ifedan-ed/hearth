package files

import (
	"context"
	"errors"
	"path"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/storage"
)

// The sync API names entries by id, never by path (docs/sync-api.md 1.4,
// 4.4 of docs/sync.md: a path can change between a client's decision and
// the server's action; an id with a condition cannot). These find where
// an id is in one person's tree, through the same mount table every other
// operation resolves paths with, so an id is answered exactly when the
// person could reach the entry by its path.

// PathOfID is where entry id appears in the person's tree: through the
// mount whose root is nearest above it (an entry inside a share placed in
// one's own folder is the share's). An id that does not exist, is in the
// trash, or that the person cannot reach is ErrNotFound alike, so nothing
// is learnt about other people's entries.
func (s *Service) PathOfID(ctx context.Context, u User, id int64) (string, store.FsEntry, error) {
	m, e, err := s.reachOfID(ctx, u, id)
	if err != nil {
		return "", store.FsEntry{}, err
	}
	return userPathOf(m, e.Path), e, nil
}

// RightsOf is what the person may do with entry id as things are now,
// through the mount that holds it for them; ErrNotFound when they cannot
// reach it (PathOfID's rule). What someone shared on is measured against
// it: a link or reshare never outlives, or exceeds, its maker's own
// access (internal/shares).
func (s *Service) RightsOf(ctx context.Context, u User, id int64) (Perm, error) {
	m, e, err := s.reachOfID(ctx, u, id)
	if err != nil {
		return 0, err
	}
	return node(m, e).Perm, nil
}

// reachOfID is the mount through which the person reaches entry id, and
// the entry; ErrNotFound when there is none they may read through.
func (s *Service) reachOfID(ctx context.Context, u User, id int64) (*mount, store.FsEntry, error) {
	e, err := store.New(s.pool).GetEntryByID(ctx, id)
	if db.NotFound(err) {
		return nil, store.FsEntry{}, ErrNotFound
	}
	if err != nil {
		return nil, store.FsEntry{}, err
	}
	best, err := s.mountOfEntry(ctx, u, e)
	if err != nil {
		return nil, store.FsEntry{}, err
	}
	if best != nil && best.kind == MountShare {
		// The mount table is cached (per process, for seconds), and a share
		// sits where its entry was when the table was built. If the shared
		// entry has moved since, another entry may now have that old path:
		// the table is built again before anything is answered by it.
		if root, err := store.New(s.pool).GetEntryByID(ctx, best.itemID); err != nil || root.StorageKey != best.key || root.Path != best.root {
			s.Invalidate(u.ID)
			if best, err = s.mountOfEntry(ctx, u, e); err != nil {
				return nil, store.FsEntry{}, err
			}
		}
	}
	if best == nil {
		// Not in their Files, but theirs through the space it is in.
		if best, err = s.reached(ctx, u, e.StorageKey); err != nil && !errors.Is(err, ErrNotFound) {
			return nil, store.FsEntry{}, err
		}
	}
	// What is kept from this user (Hiding) is not found either; said only
	// of an entry they could otherwise read, so nothing more is learnt.
	if best == nil || !best.perm.Has(PermRead) || u.refused(e.StorageKey, e.Path) {
		return nil, store.FsEntry{}, ErrNotFound
	}
	return best, e, nil
}

// mountOfEntry is the mount of the person's table whose root is nearest
// above entry e; nil when none holds it.
func (s *Service) mountOfEntry(ctx context.Context, u User, e store.FsEntry) (*mount, error) {
	ms, err := s.mountsOf(ctx, u)
	if err != nil {
		return nil, err
	}
	var best *mount
	for _, m := range ms {
		if m.key != e.StorageKey || !storage.Within(e.Path, m.root) {
			continue
		}
		if best == nil || len(m.root) > len(best.root) {
			best = m
		}
	}
	return best, nil
}

// byIDTries bounds how often ByID resolves an id again.
const byIDTries = 4

// ByID runs fn with the path at which entry id is in the person's tree
// right now. The operations fn calls take the entry's id as a condition
// (WriteOptions.EntryID, Cond.ID): when the entry was moved between the
// lookup and the operation's hold they change nothing and say so, and fn
// is run again with the entry's new path. So an operation by id acts on
// that entry or on nothing, wherever a concurrent move put it. An entry
// that keeps moving away is answered ErrUnavailable: the caller tries
// again later.
func (s *Service) ByID(ctx context.Context, u User, id int64, fn func(path string) error) error {
	for i := 0; i < byIDTries; i++ {
		p, _, err := s.PathOfID(ctx, u, id)
		if err != nil {
			return err
		}
		if err = fn(p); !errors.Is(err, errElsewhere) {
			return s.downAt(ctx, u, p, err)
		}
	}
	return ErrUnavailable
}

// The operations by id (docs/sync-api.md section 9): each resolves the
// ids it was given to paths, runs the operation by path with the ids as
// conditions, and does so again when an id turned out to be elsewhere.

// SetMetaOf changes the time or execute bit of the file with this id.
func (s *Service) SetMetaOf(ctx context.Context, u User, id int64, opt MetaOptions) (Done, error) {
	opt.Cond.ID = id
	var done Done
	err := s.ByID(ctx, u, id, func(p string) error {
		var err error
		done, err = s.SetMeta(ctx, u, p, opt)
		return err
	})
	return done, err
}

// MoveTo moves the entry with this id into the folder with id parent,
// under name.
func (s *Service) MoveTo(ctx context.Context, u User, id, parent int64, name string, opt MoveOptions) (Done, error) {
	opt.Cond.ID, opt.ToParent, opt.SamePrimary = id, parent, true
	var done Done
	err := s.ByID(ctx, u, id, func(p string) error {
		pp, _, err := s.PathOfID(ctx, u, parent)
		if err != nil {
			return err
		}
		done, err = s.MoveEntry(ctx, u, p, path.Join(pp, name), opt)
		return err
	})
	return done, err
}

// CopyTo copies the file with this id into the folder with id parent,
// under name.
func (s *Service) CopyTo(ctx context.Context, u User, id, parent int64, name string, opt CopyOptions) (Done, error) {
	opt.EntryID, opt.ToParent, opt.SamePrimary = id, parent, true
	var done Done
	err := s.ByID(ctx, u, id, func(p string) error {
		pp, _, err := s.PathOfID(ctx, u, parent)
		if err != nil {
			return err
		}
		done, err = s.CopyEntry(ctx, u, p, path.Join(pp, name), opt)
		return err
	})
	return done, err
}

// DeleteOf deletes the entry with this id.
func (s *Service) DeleteOf(ctx context.Context, u User, id int64, opt DeleteOptions) (Gone, error) {
	opt.Cond.ID = id
	var gone Gone
	err := s.ByID(ctx, u, id, func(p string) error {
		var err error
		gone, err = s.DeleteEntry(ctx, u, p, opt)
		return err
	})
	return gone, err
}

// downAt is downIn for the mount that path p is in: an operation by id
// that failed on a far side answers 503 naming that mount (R31).
func (s *Service) downAt(ctx context.Context, u User, p string, err error) error {
	if err == nil {
		return nil
	}
	m, _, _, merr := s.mountAt(ctx, u, p)
	if merr != nil {
		return err
	}
	return s.downIn(ctx, m, err)
}
