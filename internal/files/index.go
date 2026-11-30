package files

import (
	"context"
	"strings"

	"hearth/internal/db"
	"hearth/internal/db/store"
)

// What indexers need from the file system (Photos now; the Copilot's
// indexer can use the same): to hear of every change in every storage, to
// find where a person's folder lives in storage terms, and to read a file
// by id as the server itself.
//
// An indexer follows storages, not people's trees: a team folder or a
// shared folder is one storage seen by many people, and its files are
// read once. Who may see what the indexer learns is the indexer's rule,
// checked against Files' own (ByIDs) when it answers a person.

// AddWatcher registers an observer of every change in every storage
// (beside the per-kind hooks of SetHooks). Set at start-up, before
// serving. A watcher must be quick and must not fail the change: it
// queues its work.
func (s *Service) AddWatcher(o Observer) { s.watchers = append(s.watchers, o) }

// Where is the storage a person's path lives in and the path inside it,
// with what the person may do there.
func (s *Service) Where(ctx context.Context, u User, p string) (key, inner string, perm Perm, err error) {
	l, err := s.resolve(ctx, u, p)
	if err != nil {
		return "", "", 0, err
	}
	return l.m.key, l.inner, l.m.perm, nil
}

// OpenEntry opens a file by id for the server's own reading (an
// indexer's): no person's permission is involved, so callers must only
// show what they learn to people who may see the file. The bytes are the
// plain contents (at-rest encryption is opened below this layer).
func (s *Service) OpenEntry(ctx context.Context, id int64) (PreviewSource, store.FsEntry, error) {
	e, err := store.New(s.pool).GetEntryByID(ctx, id)
	if db.NotFound(err) {
		return nil, store.FsEntry{}, ErrNotFound
	}
	if err != nil {
		return nil, store.FsEntry{}, err
	}
	if e.IsDir {
		return nil, e, ErrIsDir
	}
	b, _, err := s.backendFor(ctx, e.StorageKey)
	if err != nil {
		return nil, e, err
	}
	return &backendSource{b: b, path: e.Path, size: e.Size}, e, nil
}

// InEndToEnd reports whether a storage path is an end-to-end encrypted
// folder or inside one: bytes the server cannot read and must never
// index.
func (s *Service) InEndToEnd(ctx context.Context, key, inner string) bool {
	if !strings.HasPrefix(key, "home:") && !strings.HasPrefix(key, "tf:") {
		return false
	}
	ms, err := markersOf(ctx, store.New(s.pool), key)
	if err != nil {
		// Unknown is treated as encrypted: never index what may be sealed.
		return true
	}
	return nearest(ms, inner, CryptE2EE, false) != nil
}

// Area is a part of a person's tree as an indexer's filter sees it: a
// whole storage (RootID 0), a folder of one (the folder's id), or one
// file (File set, RootID the file's id).
type Area struct {
	Key    string
	RootID int64
	File   bool
}

// Areas are the places a person may read whose contents an indexer
// holds: their home, team folders, spaces' libraries and what is shared
// with them. External storages and other servers' shares are left out:
// Hearth knows only the parts of them that were browsed, so they are not
// indexed (docs/copilot-v2.md C1). Built from the same mount table as
// every listing, so a share withdrawn is gone from the next call.
func (s *Service) Areas(ctx context.Context, u User) ([]Area, error) {
	ms, err := s.mountsOf(ctx, u)
	if err != nil {
		return nil, err
	}
	var out []Area
	for _, m := range ms {
		switch m.kind {
		case MountHome, MountLibrary, MountShare:
		default:
			continue
		}
		if m.root == "" {
			out = append(out, Area{Key: m.key})
			continue
		}
		e, err := s.entry(ctx, m.key, m.root)
		if err != nil {
			return nil, err
		}
		if e == nil {
			continue // a share whose item Hearth has not seen: nothing indexed there
		}
		out = append(out, Area{Key: m.key, RootID: e.ID, File: !e.IsDir})
	}
	return out, nil
}
