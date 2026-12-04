package files

import (
	"context"
	"errors"

	"hearth/internal/db/store"
	"hearth/internal/storage"
)

// A file or folder renamed on the disk by hand, behind Hearth's back,
// shows to a listing as a name gone and a name unknown in the same
// folder. Recorded as a removal and a new entry, the rename would drop
// the old rows with their shares, kept versions and tags (docs/todo.md,
// Sync; review finding of 2026-11-25). renamedOnDisk tells such a rename
// from a deletion beside a creation by what the thing holds, and moves
// the rows instead, as a rename made through Hearth does (moveIn): ids,
// shares, versions and tags stay, and sync clients see a rename.
//
// The match is strict, and only one-to-one: a guess that is wrong could
// share a new folder with the people the old one was shared with.
//   - A file: same size and the same modification time (a rename keeps
//     both; the disk keeps the time to the nanosecond).
//   - A folder: every child its rows know is in the new folder, of the
//     same kind and (files) size and time; an empty folder only matches an
//     empty one. Children may have been added in it since.
//
// A gone name matching two unknown names, or two gone names matching the
// same one, is not a rename that can be told: both are then recorded as
// before. Renames into another folder are not seen (each folder's listing
// sees only its half). The work is only done when a listing already found
// both halves, which never happens without a change behind Hearth's back.

// maxRenamePairs bounds the folder comparisons of one listing: each lists
// a folder on the backend.
const maxRenamePairs = 64

// seenPath is one differing name of a listing, as reconcileHeld found it
// under its hold: the row (nil: none) and the backend's answer.
type seenPath struct {
	path string
	row  *store.FsEntry
	info storage.Info
	err  error
}

// renamedOnDisk finds the renames among seen and moves their rows. It
// gives the paths, old and new, it has dealt with.
func (h *held) renamedOnDisk(ctx context.Context, key string, b storage.Backend, dir store.FsEntry, seen []seenPath) (map[string]bool, error) {
	var gone, unknown []seenPath
	for _, sp := range seen {
		switch {
		case errors.Is(sp.err, storage.ErrNotFound) && sp.row != nil:
			gone = append(gone, sp)
		case sp.err == nil && sp.row == nil:
			unknown = append(unknown, sp)
		}
	}
	if len(gone) == 0 || len(unknown) == 0 {
		return nil, nil
	}
	matches := make([][]int, len(gone)) // gone index -> unknown indexes
	hits := make([]int, len(unknown))   // unknown index -> how many gone match it
	pairs := 0
	for g, old := range gone {
		for u, now := range unknown {
			if old.row.IsDir != now.info.IsDir {
				continue
			}
			var same bool
			if old.row.IsDir {
				if pairs++; pairs > maxRenamePairs {
					return nil, nil
				}
				var err error
				if same, err = h.sameFolder(ctx, b, *old.row, now.info.Path); err != nil {
					return nil, err
				}
			} else {
				same = agrees(*old.row, now.info)
			}
			if same {
				matches[g] = append(matches[g], u)
				hits[u]++
			}
		}
	}
	done := map[string]bool{}
	for g, ms := range matches {
		if len(ms) != 1 || hits[ms[0]] != 1 {
			continue
		}
		old, now := gone[g], unknown[ms[0]]
		err := h.feedTx(ctx, func(q *store.Queries, t *numbers) error {
			return moveIn(ctx, q, t, key, old.path, key, now.path, *old.row, dir.ID, storage.Name(now.path), newETag())
		})
		if err != nil {
			return nil, err
		}
		h.s.log.InfoContext(ctx, "files: a rename made on the disk kept its rows", "storage", key, "from", old.path, "to", now.path, "entry", old.row.ID)
		done[old.path], done[now.path] = true, true
	}
	return done, nil
}

// sameFolder says whether the folder at path on the backend holds every
// child the rows of folder row know, as they know it.
func (h *held) sameFolder(ctx context.Context, b storage.Backend, row store.FsEntry, path string) (bool, error) {
	known, err := h.q.ListChildren(ctx, &row.ID)
	if err != nil {
		return false, err
	}
	infos, err := b.List(ctx, path)
	if err != nil {
		return false, mapStorageErr(err)
	}
	if len(known) == 0 {
		return len(infos) == 0, nil
	}
	byName := make(map[string]storage.Info, len(infos))
	for _, i := range infos {
		byName[i.Name] = i
	}
	for _, c := range known {
		i, ok := byName[c.Name]
		if !ok || !agrees(c, i) {
			return false, nil
		}
	}
	return true, nil
}
