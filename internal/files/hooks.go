package files

import (
	"context"
	"strconv"
	"strings"

	"hearth/internal/db/store"
	"hearth/internal/storage"
)

// Hooks let a module that keeps its own storages in the files system (Spaces'
// document libraries, storage key "lib:<id>") add its rules to every change,
// whoever makes it: the web app, WebDAV, the sync apps or a public
// link. The files code stays the one place changes happen; the module only
// says yes or no first (a Guard) and hears of the change after (an
// Observer). Hooks are keyed by the storage key's kind ("lib"), so storages
// without hooks pay nothing.

// MountLibrary is the kind of a space library's mount in someone's tree.
const MountLibrary = "library"

// Op is what a change does to the item a Guard is asked about.
type Op string

const (
	// OpWrite creates or replaces a file (an upload, a move or copy onto
	// it, a version restored).
	OpWrite Op = "write"
	// OpDelete deletes a file or folder (to the trash).
	OpDelete Op = "delete"
	// OpMoveOut moves or renames a file or folder away from where it is.
	OpMoveOut Op = "move"
)

// Guard may refuse a change in one kind of storage. key is the storage key
// ("lib:3"), inner the path inside it ("" is its root); entryID is the
// file's id when Hearth knows it (0 for a file not there yet). It returns
// an error (a fault, ErrLocked) to refuse.
type Guard interface {
	CheckChange(ctx context.Context, u User, key, inner string, entryID int64, op Op) error
}

// Observer hears of a change in one kind of storage after it is made
// (action as the activity feed names it: created, changed, deleted, moved,
// copied, restored_version). It must not fail the change; it logs.
type Observer interface {
	Changed(ctx context.Context, u User, key, inner, action string, e *store.FsEntry)
}

// LibraryMount is a storage another module shows in someone's tree, at the
// top, with what they may do there (spaces' libraries in Files). Limit is
// the storage's quota in bytes (-1: none); writes there count against the
// storage itself.
// Space and SpaceSlug name the space the library belongs to and its
// address, for the refusal to delete the mount's top (delete.go).
type LibraryMount struct {
	Name      string
	Key       string
	Perm      Perm
	Limit     int64
	Space     string
	SpaceSlug string
}

// MountSource lists the extra mounts of a person (nil: none).
type MountSource func(ctx context.Context, u User) ([]LibraryMount, error)

// SetHooks registers the guard, observer and mount source for storages of
// one kind ("lib"). Set once at start-up (internal/app), before serving.
func (s *Service) SetHooks(kind string, g Guard, o Observer, m MountSource) {
	if s.guards == nil {
		s.guards, s.observers = map[string]Guard{}, map[string]Observer{}
	}
	if g != nil {
		s.guards[kind] = g
	}
	if o != nil {
		s.observers[kind] = o
	}
	if m != nil {
		s.mountSources = append(s.mountSources, m)
	}
}

func keyKind(key string) string {
	kind, _, _ := strings.Cut(key, ":")
	return kind
}

// guard asks the storage's guard, if it has one, about a change at l.
func (s *Service) guard(ctx context.Context, u User, l loc, entryID int64, op Op) error {
	g := s.guards[keyKind(l.m.key)]
	if g == nil {
		return nil
	}
	return g.CheckChange(ctx, u, l.m.key, l.inner, entryID, op)
}

// observe tells the storage's observer, if it has one, and every
// watcher (index.go) of a change.
func (s *Service) observe(ctx context.Context, u User, l loc, action string, e *store.FsEntry) {
	if o := s.observers[keyKind(l.m.key)]; o != nil {
		o.Changed(ctx, u, l.m.key, l.inner, action, e)
	}
	for _, w := range s.watchers {
		w.Changed(ctx, u, l.m.key, l.inner, action, e)
	}
}

// LibraryKey is the storage key of a space library.
func LibraryKey(id int64) string { return "lib:" + strconv.FormatInt(id, 10) }

func libraryPrefix(id int64) string { return "sites/libraries/" + strconv.FormatInt(id, 10) + "/files" }

// StorageUser is u seeing only one storage of the primary store, at "/",
// with perm: how Spaces works on a library through the ordinary file
// operations (list, upload, move, versions...) with the permissions the
// space gives, whatever u's own tree holds. (A storage never written to is
// an empty folder: nothing to make first.)
func (s *Service) StorageUser(ctx context.Context, u User, key string, perm Perm) (User, error) {
	b, versioned, err := s.backendFor(ctx, key)
	if err != nil {
		return User{}, err
	}
	u.scope = &mount{point: "", key: key, backend: b, perm: perm, kind: MountLibrary, versioned: versioned, limit: -1, quotaKey: key, ownerKey: key}
	if perm.Has(PermCreate) || perm.Has(PermUpdate) {
		// The library's quota holds here as it does in Files.
		u.scope.limit = s.read().limitOf(ctx, key)
	}
	return u, nil
}

// EntryAt is the cached entry of a storage path, if Hearth knows it.
func (s *Service) EntryAt(ctx context.Context, key, inner string) (*store.FsEntry, error) {
	return s.entry(ctx, key, inner)
}

// PurgeStorage removes a storage of the primary store for good: its
// files, their versions and previews, its trash and its cache rows. For a
// library whose space is gone.
func (s *Service) PurgeStorage(ctx context.Context, key string) error {
	b, versioned, err := s.backendFor(ctx, key)
	if err != nil || !versioned {
		return err
	}
	q := store.New(s.pool)
	items, err := q.ListTrash(ctx, []string{key})
	if err != nil {
		return err
	}
	for _, it := range items {
		if err := s.purge(ctx, it); err != nil {
			return err
		}
	}
	ids, err := q.EntryIDsOfStorage(ctx, key)
	if err != nil {
		return err
	}
	for _, id := range ids {
		for _, dir := range []string{"versions/", "previews/"} {
			if err := s.primary.Remove(ctx, dir+strconv.FormatInt(id, 10)); err != nil && mapStorageErr(err) != ErrNotFound {
				return err
			}
		}
	}
	if err := s.primary.Remove(ctx, strings.TrimSuffix(b.(*storage.Sub).Full(""), "/")); err != nil && mapStorageErr(err) != ErrNotFound {
		return err
	}
	return q.DeleteStorageEntries(ctx, key)
}

// LibraryPoints is where each library mount sits in a person's tree, by
// storage key ("lib:3" -> "Crew"): the mount table's own names, so a
// space's library opens where Files shows it, " (2)" and all.
func (s *Service) LibraryPoints(ctx context.Context, u User) (map[string]string, error) {
	ms, err := s.mountsOf(ctx, u)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, m := range ms {
		if m.kind == MountLibrary {
			out[m.key] = "/" + m.point
		}
	}
	return out, nil
}
