package files

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/storage"
)

// The sync feed's writing half (docs/sync-api.md 6, docs/sync.md 4.2).
//
// Every change a sync client must see takes the storage's next number in
// the same transaction as the change of the cache: single statements in
// cache.go (UpsertEntry numbers what it changed), and the transactions
// below for what changes several rows at once or leaves a marker (moves,
// the trash, deletes, files vanished from the backend). Inside each
// transaction the rows are changed first and the numbers taken last:
// taking a number locks the storage's head row until the commit, which is
// what makes one storage's changes commit in the order of their numbers
// (F1), and taking it last keeps that lock short and keeps every writer's
// locks in one order, so two writers never wait on each other in a
// circle.
//
// Invariant, the one lock order of every statement and transaction that
// writes fs_entries or takes a number (here, cache.go, the operations'
// recording transactions and the queries in internal/db/queries/files.sql
// and feed.sql), inside the holds of internal/files/section:
//
//  1. rows of fs_entries, a folder before what is in it (path order);
//  2. then the storages' heads (fs_feed_heads), in key order;
//  3. no row of fs_entries is locked anew once a head is held.
//
// A lock the database takes by itself counts: inserting a row, or giving
// one a new parent, locks the parent folder's row for the foreign key, so
// UpsertEntry locks the parent itself, first, and a move or restore locks
// the folder it puts the entry in before the entry's rows (lockFolder).
// TestHeadsAreTakenLast holds the statements that take a head to the
// rule. Where a statement cannot keep the row order (a delete of a tree,
// the folders above a change), a deadlock's victim is run again
// (retryDeadlock): it changed nothing.
//
// internal/changes reads the feed. This half knows nothing of mounts or
// cursors: it records what changed and the folders an entry left, and a
// marker's readers decide what it means for each person's mounts.

// Marker reasons (fs_gone.reason; docs/sync-api.md 6.3).
const (
	goneTrashed = "trashed"
	goneDeleted = "deleted"
	goneMoved   = "moved"
)

// AddFeedHook registers fn to hear, after each commit that took numbers,
// the storage and the last number taken: the general change feed of the
// file system, whoever made the change (the web app, WebDAV, sync
// clients, the scanner). internal/changes keeps its restore mark with it;
// the content index (internal/index) reads what changed since its own
// cursor. Hooks are added at start-up, before serving. Each must be quick
// and must not fail the change: it notes the storage and returns.
func (s *Service) AddFeedHook(fn func(storageKey string, seq int64)) {
	s.feedHooks = append(s.feedHooks, fn)
}

// numbered tells the hooks of a number a committed change carries.
func (s *Service) numbered(key string, seq int64) {
	if seq <= 0 {
		return
	}
	for _, fn := range s.feedHooks {
		fn(key, seq)
	}
}

// feedTx runs fn in one transaction on the rows' handle; the numbers it
// takes through t are told to the hook after the commit. On a handle that
// is itself a transaction (an operation's recording transaction) it is a
// savepoint, and the caller tells the hook when the whole commits.
func (r rows) feedTx(ctx context.Context, fn func(q *store.Queries, t *numbers) error) error {
	t := &numbers{last: map[string]int64{}}
	if err := pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error { return fn(store.New(tx), t) }); err != nil {
		return err
	}
	for key, seq := range t.last {
		r.s.numbered(key, seq)
	}
	return nil
}

// feedTx is rows.feedTx on the pool, for the changes that number an entry
// without changing its place or content (a folder's encryption turned on
// or off, encryption.go): they hold nothing.
func (s *Service) feedTx(ctx context.Context, fn func(q *store.Queries, t *numbers) error) error {
	return s.read().feedTx(ctx, fn)
}

// numbers takes numbers inside one feedTx and remembers the last of each
// storage.
type numbers struct {
	last map[string]int64
}

// take reserves n numbers of a storage and gives the first.
func (t *numbers) take(ctx context.Context, q *store.Queries, key string, n int64) (int64, error) {
	last, err := q.TakeSeqs(ctx, store.TakeSeqsParams{StorageKey: key, N: n})
	if err != nil {
		return 0, err
	}
	t.last[key] = last
	return last - n + 1, nil
}

// takeEach takes n[key] numbers of several storages in key order (the one
// order every writer locks heads in) and gives each storage's first.
func (t *numbers) takeEach(ctx context.Context, q *store.Queries, n map[string]int64) (map[string]int64, error) {
	keys := make([]string, 0, len(n))
	for k := range n {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	first := make(map[string]int64, len(n))
	for _, k := range keys {
		f, err := t.take(ctx, q, k, n[k])
		if err != nil {
			return nil, err
		}
		first[k] = f
	}
	return first, nil
}

// entry gives one entry its storage's next number, for a change sync
// clients see outside the cache's own columns: a folder's encryption
// turned on or off, an end-to-end folder's new metadata (docs/sync-api.md
// 6.2, section 15). Called after the change's own statements, so its head
// lock is taken last. Nothing in the trash takes a number.
func (t *numbers) entry(ctx context.Context, q *store.Queries, id int64) error {
	r, err := q.NumberEntry(ctx, id)
	if db.NotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if r.Seq > t.last[r.StorageKey] {
		t.last[r.StorageKey] = r.Seq
	}
	return nil
}

// inTrash: the storage key of something in the trash ("trash:<item id>"),
// whose rows take no numbers: nobody syncs the trash.
func inTrash(key string) bool { return strings.HasPrefix(key, "trash:") }

// moveIn moves an entry's rows (and everything below it) from one place
// to another of the primary store and gives it its new parent and name,
// with a new etag. Inside one storage it takes one number, also for the
// marker when it changed folders (a share it left sees it go; a rename
// leaves no marker). To another storage (home to a team folder) it is one
// transaction for both halves (F4): the marker in the old storage and
// every moved row numbered anew in the new one, because numbers are per
// storage and a row must never carry a number of another storage's count.
func moveIn(ctx context.Context, q *store.Queries, t *numbers, fromKey, fromPath, toKey, toPath string, e store.FsEntry, parentID int64, name, etag string) error {
	// The folder it goes into, before its own rows (lockFolder).
	if err := lockFolder(ctx, q, parentID, toKey, storage.Parent(toPath)); err != nil {
		return err
	}
	renamed := fromKey == toKey && e.ParentID != nil && *e.ParentID == parentID
	var before []int64
	if !renamed {
		// A rename leaves no folder and so no marker: its chain is not
		// needed (a rename is the common move; it costs four round
		// trips, a move to another folder six).
		var err error
		if before, err = q.EntryChain(ctx, e.ID); err != nil {
			return err
		}
	}
	ids, err := q.MoveEntryTree(ctx, store.MoveEntryTreeParams{FromKey: fromKey, ToKey: toKey, FromPath: fromPath, ToPath: toPath})
	if err != nil {
		return err
	}
	if err := carryRevision(ctx, q, fromKey, toKey, e, etag); err != nil {
		return err
	}
	if fromKey == toKey {
		seq, err := q.PlaceEntry(ctx, store.PlaceEntryParams{StorageKey: toKey, ParentID: parentID, Name: name, Etag: etag, ID: e.ID})
		if err != nil {
			return err
		}
		t.last[toKey] = seq
		if renamed {
			return nil
		}
		after, err := q.EntryChain(ctx, e.ID)
		if err != nil {
			return err
		}
		return q.AddGone(ctx, store.AddGoneParams{StorageKey: fromKey, Seq: seq, EntryID: e.ID, Reason: goneMoved,
			BeforeChain: before, AfterChain: after})
	}
	pid := parentID
	if err := q.SetEntryPlace(ctx, store.SetEntryPlaceParams{ID: e.ID, ParentID: &pid, Name: name, Mtime: e.Mtime, Etag: etag}); err != nil {
		return err
	}
	first, err := t.takeEach(ctx, q, map[string]int64{fromKey: 1, toKey: int64(len(ids))})
	if err != nil {
		return err
	}
	if err := q.AddGone(ctx, store.AddGoneParams{StorageKey: fromKey, Seq: first[fromKey], EntryID: e.ID, Reason: goneMoved,
		BeforeChain: before, AfterChain: []int64{}}); err != nil {
		return err
	}
	if err := q.RenumberEntries(ctx, store.RenumberEntriesParams{First: first[toKey], Ids: ids}); err != nil {
		return err
	}
	// The moved entry's own number, among the renumbered (in id order),
	// is also where it was placed.
	sorted := append([]int64(nil), ids...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	own := first[toKey] + int64(sort.Search(len(sorted), func(i int) bool { return sorted[i] >= e.ID }))
	return q.StampEntry(ctx, store.StampEntryParams{ID: e.ID, Seq: own, Placed: true})
}

// carryRevision takes what a space library keeps of file e by its etag to
// the new one, when e is moved in, into or out of a library: its content
// is the same (spaces.sql, CarryFileRevision). What is inside a moved
// folder keeps its etags.
func carryRevision(ctx context.Context, q *store.Queries, fromKey, toKey string, e store.FsEntry, etag string) error {
	if e.IsDir || !isLibraryKey(fromKey) && !isLibraryKey(toKey) {
		return nil
	}
	return q.CarryFileRevision(ctx, store.CarryFileRevisionParams{FileID: e.ID, Was: e.Etag, Etag: etag})
}

// trashIn takes an entry's rows into the trash item's own storage key
// and leaves a "trashed" marker where it was.
func trashIn(ctx context.Context, q *store.Queries, t *numbers, key, inner string, e store.FsEntry, itemID int64) error {
	before, err := q.EntryChain(ctx, e.ID)
	if err != nil {
		return err
	}
	if _, err := q.MoveEntryTree(ctx, store.MoveEntryTreeParams{FromKey: key, ToKey: trashKey(itemID), FromPath: inner, ToPath: ""}); err != nil {
		return err
	}
	if err := q.DetachEntry(ctx, e.ID); err != nil {
		return err
	}
	seq, err := t.take(ctx, q, key, 1)
	if err != nil {
		return err
	}
	return q.AddGone(ctx, store.AddGoneParams{StorageKey: key, Seq: seq, EntryID: e.ID, Reason: goneTrashed,
		BeforeChain: before, AfterChain: []int64{}})
}

// restoreIn brings a trash item's rows back to target (in folder
// parentID) with their ids, ends the trash item and numbers the restored
// entry as placed: a client that does not hold it lists it; what is
// inside keeps its numbers.
func restoreIn(ctx context.Context, q *store.Queries, t *numbers, itemID int64, key, target string, parentID int64, etag string) error {
	if err := lockFolder(ctx, q, parentID, key, storage.Parent(target)); err != nil {
		return err
	}
	if _, err := q.MoveEntryTree(ctx, store.MoveEntryTreeParams{FromKey: trashKey(itemID), ToKey: key, FromPath: "", ToPath: target}); err != nil {
		return err
	}
	e, err := q.GetEntry(ctx, store.GetEntryParams{StorageKey: key, Path: target})
	if err != nil {
		return err
	}
	if err := carryRevision(ctx, q, key, key, e, etag); err != nil {
		return err
	}
	pid := parentID
	if err := q.SetEntryPlace(ctx, store.SetEntryPlaceParams{ID: e.ID, ParentID: &pid, Name: storage.Name(target), Mtime: e.Mtime, Etag: etag}); err != nil {
		return err
	}
	if err := q.DeleteTrash(ctx, itemID); err != nil {
		return err
	}
	seq, err := t.take(ctx, q, key, 1)
	if err != nil {
		return err
	}
	return q.StampEntry(ctx, store.StampEntryParams{ID: e.ID, Seq: seq, Placed: true})
}

// lockFolder locks folder id, which must still be at path in storage key,
// before an entry is put in it (LockFolder): giving the entry its new
// parent would otherwise lock the folder for the foreign key after the
// entry's own rows. Under the hold the folder cannot have moved; a folder
// that is not there is "not found".
func lockFolder(ctx context.Context, q *store.Queries, id int64, key, path string) error {
	_, err := q.LockFolder(ctx, store.LockFolderParams{ID: id, StorageKey: key, Path: path})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// forgetRows removes an entry and everything below it from the cache for
// good (no trash: external storage, a move to another store) with a
// "deleted" marker, whose number it gives.
func (r rows) forgetRows(ctx context.Context, key, inner string, id int64) (int64, error) {
	var seq int64
	err := r.feedTx(ctx, func(q *store.Queries, t *numbers) error {
		before, err := q.EntryChain(ctx, id)
		if err != nil {
			return err
		}
		if err := q.DeleteEntryTree(ctx, store.DeleteEntryTreeParams{StorageKey: key, Path: inner}); err != nil {
			return err
		}
		if inTrash(key) || len(before) == 0 {
			return nil
		}
		if seq, err = t.take(ctx, q, key, 1); err != nil {
			return err
		}
		return q.AddGone(ctx, store.AddGoneParams{StorageKey: key, Seq: seq, EntryID: id, Reason: goneDeleted,
			BeforeChain: before, AfterChain: []int64{}})
	})
	return seq, err
}

// kindChanged records that the backend holds another kind of thing at
// inner than row says (a folder where a file was, or the reverse), found
// by a listing under the hold of inner: the old entry, with everything
// below it, is removed with a "deleted" marker and the new one is made with
// a new id, the marker's number first and the entry's next, in one
// transaction (docs/sync-api.md 6.10, R37). An id never changes its type,
// so a client never applies one kind's change to the other.
//
// The lock order (the top of this file): the old rows are removed and the
// new row inserted (locking its folder's row) before the head is taken;
// the new row is then given its number, an update of a row this
// transaction made.
func (r rows) kindChanged(ctx context.Context, key, inner string, parent *store.FsEntry, row store.FsEntry, info storage.Info) (store.FsEntry, error) {
	var e store.FsEntry
	err := r.feedTx(ctx, func(q *store.Queries, t *numbers) error {
		before, err := q.EntryChain(ctx, row.ID)
		if err != nil {
			return err
		}
		if err := q.DeleteEntryTree(ctx, store.DeleteEntryTreeParams{StorageKey: key, Path: inner}); err != nil {
			return err
		}
		name := storage.Name(inner)
		e, err = q.InsertFoundEntry(ctx, store.InsertFoundEntryParams{StorageKey: key, Path: inner, ParentID: &parent.ID, Name: name,
			IsDir: info.IsDir, Size: sizeIfFile(info), Mtime: mtimeOf(info), Etag: newETag(), Mime: mimeOf(name, info.IsDir)})
		if err != nil || inTrash(key) {
			return err
		}
		first, err := t.take(ctx, q, key, 2)
		if err != nil {
			return err
		}
		if err := q.AddGone(ctx, store.AddGoneParams{StorageKey: key, Seq: first, EntryID: row.ID, Reason: goneDeleted,
			BeforeChain: before, AfterChain: []int64{}}); err != nil {
			return err
		}
		e, err = q.SetChangeSeq(ctx, store.SetChangeSeqParams{ID: e.ID, Seq: first + 1})
		return err
	})
	return e, err
}

// sizeIfFile is the size a row records: a file's, 0 for a folder (whose
// size the folders' sums keep).
func sizeIfFile(info storage.Info) int64 {
	if info.IsDir {
		return 0
	}
	return info.Size
}

// vanishedRows removes children of folder dirID that are gone from the
// backend (deleted behind Hearth's back), each with a "deleted" marker.
func (r rows) vanishedRows(ctx context.Context, key string, dirID int64, ids []int64) error {
	return r.feedTx(ctx, func(q *store.Queries, t *numbers) error {
		above, err := q.EntryChain(ctx, dirID)
		if err != nil {
			return err
		}
		if err := q.DeleteEntries(ctx, ids); err != nil {
			return err
		}
		if inTrash(key) {
			return nil
		}
		first, err := t.take(ctx, q, key, int64(len(ids)))
		if err != nil {
			return err
		}
		for i, id := range ids {
			chain := append([]int64{id}, above...)
			if err := q.AddGone(ctx, store.AddGoneParams{StorageKey: key, Seq: first + int64(i), EntryID: id, Reason: goneDeleted,
				BeforeChain: chain, AfterChain: []int64{}}); err != nil {
				return err
			}
		}
		return nil
	})
}
