package files

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/files/section"
	"hearth/internal/storage"
)

// The cache (fs_entries) mirrors each storage. These, the feed's
// transactions in feed.go and the recording transactions of the
// operations (hold.go) are its only writers.
//
// Invariants:
//
//   - Every one of them gives what it changed the storage's next change
//     number in the same statement or transaction (docs/sync-api.md 6.2),
//     so the sync feed can never disagree with the cache.
//   - A row is written only under a hold of its place (hold.go): the
//     methods of rows below that write are called on a hold's rows, never
//     on Service.read(). Finding the backend different from the cache (a
//     listing, a scan, a path with no row yet) is no exception: the
//     difference is looked at again under a hold of the differing names
//     and recorded only if it is still there, so the middle of somebody
//     else's write or move is never taken for a change from outside.
//   - The folders above an entry (their etag and size) are derived values
//     and are changed by whoever changes something below, inside its own
//     transaction, without holding those folders exclusively.

// ancestors are the folders above inner, nearest first ("a/b/c" -> "a/b",
// "a", "").
func ancestors(inner string) []string {
	var out []string
	for p := inner; p != ""; {
		p = storage.Parent(p)
		out = append(out, p)
	}
	return out
}

// entry reads a cached entry; nil when there is none.
func (r rows) entry(ctx context.Context, key, inner string) (*store.FsEntry, error) {
	e, err := r.q.GetEntry(ctx, store.GetEntryParams{StorageKey: key, Path: inner})
	if db.NotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

// entry reads a cached entry through the pool; nil when there is none.
func (s *Service) entry(ctx context.Context, key, inner string) (*store.FsEntry, error) {
	return s.read().entry(ctx, key, inner)
}

// mtimeOf is a backend's time, or now when it has none (an S3 folder).
func mtimeOf(info storage.Info) time.Time {
	if info.ModTime.IsZero() {
		return time.Now().UTC().Truncate(time.Microsecond)
	}
	return info.ModTime.UTC().Truncate(time.Microsecond)
}

// found records info, as the backend reports it, at inner (whose parent
// entry is parent, nil for the storage's root): a file or folder seen on
// the backend, not a write of Hearth's. A file whose size or time differs
// from its row gets a new etag and an unknown hash (its content may have
// changed behind Hearth's back); one that agrees keeps both. Under a hold
// of inner only.
func (r rows) found(ctx context.Context, key, inner string, parent *store.FsEntry, info storage.Info) (store.FsEntry, error) {
	var parentID *int64
	if parent != nil {
		parentID = &parent.ID
	}
	name := storage.Name(inner)
	var parentPath string
	if parent != nil {
		parentPath = parent.Path
	}
	e, err := r.q.UpsertEntry(ctx, store.UpsertEntryParams{
		StorageKey: key, Path: inner, ParentID: parentID, ParentPath: parentPath, Name: name, IsDir: info.IsDir, Size: info.Size,
		Mtime: mtimeOf(info), Etag: newETag(), Mime: mimeOf(name, info.IsDir),
	})
	if err == nil {
		r.s.numbered(key, e.ChangeSeq)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		// Nothing recorded: the folder is no longer where the caller saw
		// it (UpsertEntry's guard; a caller holding the place never meets
		// it).
		return e, ErrNotFound
	}
	return e, err
}

// adopt gives inner's entry, making it (and every folder above it that has
// none) from what the backend holds there. Under a hold that has inner at
// least shared: adopters do not exclude each other (the upsert by path
// gives one row whoever comes first), but a move, delete or create of the
// path excludes them.
func (r rows) adopt(ctx context.Context, key string, b storage.Backend, inner string) (store.FsEntry, error) {
	if e, err := r.entry(ctx, key, inner); err != nil || e != nil {
		if err != nil {
			return store.FsEntry{}, err
		}
		return *e, nil
	}
	info, err := b.Stat(ctx, inner)
	if err != nil {
		return store.FsEntry{}, mapStorageErr(err)
	}
	var parent *store.FsEntry
	if inner != "" {
		p, err := r.adopt(ctx, key, b, storage.Parent(inner))
		if err != nil {
			return store.FsEntry{}, err
		}
		parent = &p
	}
	return r.found(ctx, key, inner, parent, info)
}

// ensure gives inner's entry. One that has no row yet (a file put on the
// disk from outside, a storage's root on first use) is adopted under a
// shared hold of its place.
func (s *Service) ensure(ctx context.Context, key string, b storage.Backend, inner string) (store.FsEntry, error) {
	if e, err := s.entry(ctx, key, inner); err != nil || e != nil {
		if err != nil {
			return store.FsEntry{}, err
		}
		return *e, nil
	}
	if s.lookBack {
		// A copy adopts nothing: what the database did not know that night
		// is not there, but for the top of a storage nobody had opened yet.
		if inner != "" {
			return store.FsEntry{}, ErrNotFound
		}
		return store.FsEntry{StorageKey: key, IsDir: true}, nil
	}
	// Asked first without a hold: most paths that have no row are not on
	// the backend either (a Stat of a name about to be created).
	if _, err := b.Stat(ctx, inner); err != nil {
		return store.FsEntry{}, mapStorageErr(err)
	}
	var e store.FsEntry
	err := s.hold(ctx, section.Set{Shared: []section.Place{place(key, inner)}}, func(h *held) error {
		var err error
		e, err = h.adopt(ctx, key, b, inner)
		return err
	})
	return e, err
}

// propagate tells every folder above inner that something below changed:
// new etags, sizes adjusted by delta.
func (r rows) propagate(ctx context.Context, key, inner string, delta int64) error {
	if inner == "" {
		return nil
	}
	return r.q.PropagateChange(ctx, store.PropagateChangeParams{StorageKey: key, Etag: newETag(), Delta: delta, Paths: ancestors(inner)})
}

// lockAbove locks the folders above every one of places, storage by
// storage in key order and in path order within each (feed.go's order),
// before a change tells them of itself (propagate) for more than one
// place.
func (r rows) lockAbove(ctx context.Context, places ...section.Place) error {
	byKey := map[string]map[string]bool{}
	for _, p := range places {
		if byKey[p.Key] == nil {
			byKey[p.Key] = map[string]bool{}
		}
		for _, a := range ancestors(p.Path) {
			byKey[p.Key][a] = true
		}
	}
	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		paths := make([]string, 0, len(byKey[k]))
		for p := range byKey[k] {
			paths = append(paths, p)
		}
		if err := r.q.LockPaths(ctx, store.LockPathsParams{StorageKey: k, Paths: paths}); err != nil {
			return err
		}
	}
	return nil
}

// retryDeadlock runs fn again when Postgres picked it as a deadlock's
// victim: every statement locks rows before heads and folders before what
// is in them (feed.go), so this is a backstop. fn must be one statement or
// one whole transaction: a victim's work was rolled back, so running it
// again is running it for the first time. Each deadlock met is counted
// and logged once: it means two writers still lock in different orders
// somewhere, which is worth knowing.
func (s *Service) retryDeadlock(ctx context.Context, what string, fn func() error) error {
	var err error
	n := 0
	for ; ; n++ {
		if err = fn(); !isDeadlock(err) || n == 4 {
			break
		}
		time.Sleep(time.Duration(10*(n+1)) * time.Millisecond)
	}
	if n > 0 {
		s.deadlocks.Add(int64(n))
		s.log.WarnContext(ctx, "files: a database deadlock was met and the work run again", "what", what, "times", n, "failed", err != nil)
	}
	return err
}

func isDeadlock(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && (pe.Code == "40P01" || pe.Code == "40001")
}

// forget removes e (at inner) and everything below it from the cache for
// good, leaving a "deleted" marker for sync clients, and tells the folders
// above. It gives the marker's number. Under a hold of inner.
func (r rows) forget(ctx context.Context, key, inner string, e store.FsEntry) (int64, error) {
	seq, err := r.forgetRows(ctx, key, inner, e.ID)
	if err != nil {
		return 0, err
	}
	return seq, r.s.retryDeadlock(ctx, "the folders above a removal", func() error { return r.propagate(ctx, key, inner, -e.Size) })
}

// agrees reports whether a row still describes what the backend holds.
func agrees(c store.FsEntry, info storage.Info) bool {
	return c.IsDir == info.IsDir && (c.IsDir || (c.Size == info.Size && c.Mtime.Equal(mtimeOf(info))))
}

// reconcile makes the cached children of folder dir match the backend's
// listing infos, keeping the ids of what did not change, and returns the
// children. When they already agree (always, unless something changed
// behind Hearth's back) it reads the children and writes nothing. A
// difference is looked at again under a hold of the differing names
// (reconcileHeld) before anything is recorded. discover (a listing, not a
// scan) counts newly found folders in the background.
func (s *Service) reconcile(ctx context.Context, key string, b storage.Backend, dir store.FsEntry, infos []storage.Info, discover bool) ([]store.FsEntry, error) {
	q := store.New(s.pool)
	cached, err := q.ListChildren(ctx, &dir.ID)
	if err != nil {
		return nil, err
	}
	byName := make(map[string]store.FsEntry, len(cached))
	for _, c := range cached {
		byName[c.Name] = c
	}
	out := make([]store.FsEntry, 0, len(infos))
	var set section.Set
	var differing []string
	for _, info := range infos {
		c, ok := byName[info.Name]
		delete(byName, info.Name)
		switch {
		case ok && agrees(c, info):
			out = append(out, c)
			continue
		case ok:
			set.Excl = append(set.Excl, place(key, info.Path))
		default:
			// A name with no row: adopted under a shared hold, as ensure
			// does.
			set.Shared = append(set.Shared, place(key, info.Path))
		}
		differing = append(differing, info.Path)
	}
	for _, c := range byName {
		set.Excl = append(set.Excl, place(key, c.Path))
		differing = append(differing, c.Path)
	}
	// A name gone beside a name unknown may be one thing renamed on the
	// disk (renames.go): the unknown names are then held exclusively too,
	// since the gone rows may be moved there.
	if len(byName) > 0 && len(set.Shared) > 0 {
		set.Excl = append(set.Excl, set.Shared...)
		set.Shared = nil
	}
	if len(differing) == 0 {
		return out, nil
	}
	if s.lookBack {
		return cached, nil
	}
	var newDirs []string
	err = s.hold(ctx, set, func(h *held) error {
		var err error
		newDirs, err = h.reconcileHeld(ctx, key, b, dir, differing)
		return err
	})
	if err != nil {
		return nil, err
	}
	if discover && len(newDirs) > 0 {
		s.countLater(key, newDirs)
	}
	// What the children are now, of those the listing saw.
	listed := make(map[string]bool, len(infos))
	for _, info := range infos {
		listed[info.Name] = true
	}
	cached, err = q.ListChildren(ctx, &dir.ID)
	if err != nil {
		return nil, err
	}
	out = out[:0]
	for _, c := range cached {
		if listed[c.Name] {
			out = append(out, c)
		}
	}
	return out, nil
}

// reconcileHeld is reconcile's writing half, under a hold of the paths
// that differed. Each is asked about again, on the backend and in the
// cache: what an operation of Hearth's was in the middle of when the
// listing was made is by now recorded and no longer differs. What still
// does is recorded as found: adopted, renewed (hash unknown, new etag, a
// number) or removed with a "deleted" marker. It gives the folders newly
// found.
func (h *held) reconcileHeld(ctx context.Context, key string, b storage.Backend, dir store.FsEntry, paths []string) ([]string, error) {
	// The folder itself may have been moved or deleted since it was
	// listed; then there is nothing to record here.
	if cur, err := h.entry(ctx, key, dir.Path); err != nil || cur == nil || cur.ID != dir.ID {
		return nil, err
	}
	var newDirs []string
	var gone []int64
	var delta int64
	changed := false
	seen := make([]seenPath, 0, len(paths))
	for _, p := range paths {
		row, err := h.entry(ctx, key, p)
		if err != nil {
			return nil, err
		}
		info, err := b.Stat(ctx, p)
		seen = append(seen, seenPath{path: p, row: row, info: info, err: err})
	}
	// A row is about to be removed (its file is not there), or replaced
	// by another kind of thing: only while the store itself is there. A
	// disk that is not mounted has none of the files either, and must
	// never be read as everything deleted (storemark.go).
	for _, sp := range seen {
		if sp.row != nil && (errors.Is(sp.err, storage.ErrNotFound) || sp.err == nil && sp.row.IsDir != sp.info.IsDir) {
			if err := h.s.storeThere(ctx, key); err != nil {
				return nil, err
			}
			break
		}
	}
	// Renamed on the disk by hand: the rows move with their ids, so their
	// shares, versions and tags stay (renames.go).
	moved, err := h.renamedOnDisk(ctx, key, b, dir, seen)
	if err != nil {
		return nil, err
	}
	if len(moved) > 0 {
		changed = true
	}
	for _, sp := range seen {
		if moved[sp.path] {
			continue
		}
		p, row, info, err := sp.path, sp.row, sp.info, sp.err
		switch {
		case errors.Is(err, storage.ErrNotFound):
			if row != nil {
				gone = append(gone, row.ID)
				delta -= row.Size
			}
			continue
		case err != nil:
			return nil, mapStorageErr(err)
		case row != nil && agrees(*row, info):
			continue
		case row != nil && row.IsDir != info.IsDir:
			// Another kind of thing: the old entry goes, a new one comes
			// (R37).
			e, err := h.kindChanged(ctx, key, p, &dir, *row, info)
			if err != nil {
				return nil, err
			}
			changed = true
			delta += e.Size - row.Size
			if e.IsDir {
				newDirs = append(newDirs, e.Path)
			}
			continue
		}
		e, err := h.found(ctx, key, p, &dir, info)
		if err != nil {
			return nil, err
		}
		changed = true
		switch {
		case row == nil:
			delta += e.Size
			if e.IsDir {
				newDirs = append(newDirs, e.Path)
			}
		case !e.IsDir:
			delta += e.Size - row.Size
		}
	}
	if len(gone) > 0 {
		// Gone from the backend behind Hearth's back: removed for good,
		// each with a "deleted" marker.
		if err := h.vanishedRows(ctx, key, dir.ID, gone); err != nil {
			return nil, err
		}
		changed = true
	}
	if !changed {
		return nil, nil
	}
	// The folder itself and everything above it changed too.
	return newDirs, h.s.retryDeadlock(ctx, "the folders above a listing's changes", func() error {
		return h.q.PropagateChange(ctx, store.PropagateChangeParams{StorageKey: key, Etag: newETag(), Delta: delta,
			Paths: append([]string{dir.Path}, ancestors(dir.Path)...)})
	})
}

// mapStorageErr turns a backend's error into a refusal the caller can show.
func mapStorageErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, storage.ErrNotFound):
		return ErrNotFound
	case errors.Is(err, storage.ErrExists):
		return ErrExists
	case errors.Is(err, storage.ErrInvalidPath):
		return ErrInvalid
	case errors.Is(err, storage.ErrIsDir):
		return ErrIsDir
	case errors.Is(err, storage.ErrNotDir):
		return ErrNotDir
	case errors.Is(err, storage.ErrReadOnly):
		return ErrViewOnly
	}
	return err
}

// node turns an entry seen through mount m into a Node.
func node(m *mount, e store.FsEntry) Node {
	n := Node{ID: e.ID, Path: userPathOf(m, e.Path), Name: e.Name, IsDir: e.IsDir, Size: e.Size, MTime: e.Mtime,
		ETag: e.Etag, Mime: e.Mime, Perm: m.perm, Foreign: m.kind != MountHome, NotInMyFiles: m.pending}
	if m.kind != MountHome {
		n.MountKind = m.kind
	}
	if !e.IsDir {
		n.Perm &^= PermCreate
	}
	if n.Path == "/" {
		n.Name = ""
	} else {
		n.Name = n.Path[strings.LastIndexByte(n.Path, '/')+1:]
		if m.kind == MountRemote && e.Path == "" {
			// A file from another server is the whole of its storage:
			// its row there has no name to tell the type by.
			n.Mime = mimeOf(n.Name, n.IsDir)
		}
	}
	if m.point != "" && strings.Trim(n.Path, "/") == m.point {
		n.Mount = m.kind
		n.Owner = m.owner
	}
	return n
}

// countLater counts folders that appeared from outside Hearth (copied onto
// the disk) in the background, so their sizes and the quota are right
// without waiting for the periodic scan. At most two run at once; the
// rest wait for the scan.
func (s *Service) countLater(key string, dirs []string) {
	select {
	case s.counting <- struct{}{}:
	default:
		return
	}
	go func() {
		defer func() { <-s.counting }()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		b, _, err := s.backendFor(ctx, key)
		if err != nil {
			return
		}
		for _, d := range dirs {
			// Each reconcile inside adds what it finds to every folder
			// above, so the sizes add up without anything more here.
			if _, err := s.scanTree(ctx, key, b, d, 0); err != nil {
				s.log.WarnContext(ctx, "counting a new folder failed", "storage", key, "err", err)
				return
			}
		}
	}()
}

// WaitCounts waits until no background count (countLater) is running. A
// test that throws its database away between runs calls it first, so no
// count of an earlier run writes into the next one's.
func (s *Service) WaitCounts() {
	for i := 0; i < cap(s.counting); i++ {
		s.counting <- struct{}{}
	}
	for i := 0; i < cap(s.counting); i++ {
		<-s.counting
	}
}
