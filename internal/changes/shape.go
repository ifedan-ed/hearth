package changes

import (
	"context"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/files"
)

// What the sync API's writes need of the feed's view of a person's
// mounts: the shape of an entry a write just recorded, and the number a
// cursor stands for.
//
// Invariant: an entry is shaped from the row its own change recorded
// (never read again: another change may have followed, and a write's
// answer must carry the state and the number that write made, F8), and
// only for a person who can see it through one of their mounts.

// Shape is row as the person sees it: the entry, and the mount whose root
// is nearest above it. ok is false when none of the person's mounts holds
// it (then nothing about it is said).
func (f *Feed) Shape(ctx context.Context, u files.User, row store.FsEntry) (Located, bool, error) {
	var out Located
	var ok bool
	err := f.settled(ctx, u, false, func(v *view, q *store.Queries) error {
		var best *mountView
		for _, m := range v.byID {
			if m.key == row.StorageKey && m.holds(row.Path) && (best == nil || len(m.rootPath) > len(best.rootPath)) {
				best = m
			}
		}
		if best == nil {
			return nil
		}
		crypt, err := cryptOf(ctx, q, []store.FsEntry{row})
		if err != nil {
			return err
		}
		out, ok = Located{Mount: best.api.ID, Entry: entryOf(row, best.rootID, false, crypt)}, true
		return nil
	})
	return out, ok, err
}

// CursorSeq is the number a cursor stands for, for the condition of a
// folder's delete (docs/sync-api.md 9.7): the cursor must be one this
// server made for the mount that holds the entry row, and still be good
// (the storage's epoch unchanged, not ahead of it, not behind what was
// pruned). ok false for any other cursor: the delete then simply does not
// happen (412), it is never a 410.
func (f *Feed) CursorSeq(ctx context.Context, u files.User, row store.FsEntry, cursorText string) (int64, bool, error) {
	loc, ok, err := f.Shape(ctx, u, row)
	if err != nil || !ok {
		return 0, false, err
	}
	c, ok := f.openCursor(cursorText, loc.Mount)
	if !ok || c.Storage != row.StorageKey {
		return 0, false, nil
	}
	h, err := store.New(f.d.Pool).GetHead(ctx, row.StorageKey)
	if db.NotFound(err) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	if checkCursor(c, h) != nil {
		return 0, false, nil
	}
	return c.Seq, true, nil
}
