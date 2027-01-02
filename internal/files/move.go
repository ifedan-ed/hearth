package files

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files/intent"
	"hearth/internal/files/section"
	"hearth/internal/storage"
)

// Moving and renaming, with or without replacing what has the target's
// name (docs/sync-api.md 9.5, 18.4; docs/sync-server.md 5.4).
//
// Invariants:
//
//   - Source and target are held exclusively together, so neither can be
//     written, moved or deleted, nor anything below a moved folder
//     changed, between the conditions' judgment and the record (S6).
//   - Inside the primary store the entry keeps its id and everything hung
//     on it; the rows move in the recording transaction, with the marker
//     where it left a folder.
//   - A file that replaces a file does so in one step: the occupant's
//     bytes get a second name in the trash, then the source is renamed
//     over the name, so a reader of the name finds the occupant or the
//     moved file at every instant (S7, S8). If a step before the rename
//     fails, the second name is removed and both entries are as they
//     were: no trash item, no number.
//   - The occupant's "trashed" marker and the moved entry take
//     consecutive numbers, the marker first, in the one transaction.
//   - Where a folder is on either side of a replace (WebDAV's Overwrite
//     only: the sync API refuses it) the occupant is renamed into the
//     trash first and the name shows nothing for a moment; both steps are
//     still under one intent and one hold.
//   - To or from storage outside the primary store nothing can be renamed:
//     the entry is copied, the source removed and its rows forgotten (new
//     ids on the other side), under the same hold but without an intent.
//     A folder that holds something its listing leaves out stays where it
//     is (ErrLeavesOut).
//     The sync API refuses such a move (the client does both halves).

// MoveOptions refine a move.
type MoveOptions struct {
	// Overwrite replaces whatever has the target's name, file or folder
	// (WebDAV's Overwrite: T); it goes to the trash.
	Overwrite bool
	// Cond is judged on the entry moved.
	Cond Cond
	// Replace, when set, takes the place of exactly this file (the sync
	// API's replace): the occupant must be the file ID and Cond must hold
	// for it. A folder on either side is refused.
	Replace *Replace
	// SamePrimary refuses a move to or from storage outside the primary
	// store (ErrCrossStorage) instead of copying.
	SamePrimary bool
	// ToParent, when not 0: the folder moved into must be this entry (the
	// doors that name it by id).
	ToParent   int64
	LockTokens []string
	// quiet: the caller tells of the change itself.
	quiet bool
}

// Replace names the file a move may take the place of.
type Replace struct {
	ID   int64
	Cond Cond
}

// ErrCrossStorage refuses a move or copy the server will not make across
// storages (docs/sync-api.md 9.5, 9.6).
var ErrCrossStorage = fault.Conflict("cross_storage", "That cannot go to another storage in one step")

// ErrLeavesOut refuses what would take away a folder of outside storage
// that holds something its listing leaves out, where nobody has been told
// of it: a move to another storage (it would not be copied), a folder
// that takes its place, and a delete by a device (DeleteOptions
// KeepUnlisted). To a device it is a folder Hearth keeps: it brings the
// folder back (docs/sync-api.md 14.2, kept_folder).
var ErrLeavesOut = fault.New(403, ErrKeptFolder.Code,
	"This folder holds something Hearth cannot show or copy, such as a Google document or a second file with the same name. It was left where it is.")

// leavesOut says whether the folder at l holds something its listing
// leaves out and would take along when it is removed.
func leavesOut(ctx context.Context, l loc) (bool, error) {
	lo, ok := l.m.backend.(storage.LeavesOut)
	if !ok {
		return false, nil
	}
	out, err := lo.LeavesOut(ctx, l.inner)
	return out, mapStorageErr(err)
}

// ErrIntoItself refuses moving a folder into itself or below itself.
var ErrIntoItself = fault.Conflict("into_itself", "A folder cannot be moved into itself")

// ErrOntoParent refuses a move or copy whose target is a folder the
// source is in. Taking that folder's place (WebDAV's Overwrite, which is
// the default there) would first remove it with everything in it, the
// source included: on storage without a trash, for good.
var ErrOntoParent = fault.Conflict("onto_parent", "Something cannot take the place of a folder it is in")

// under says whether user path p is dir or inside it. "/" holds
// everything: a test by prefix alone misses it ("/x/" does not start
// with "//").
func under(p, dir string) bool {
	return dir == "/" || p == dir || strings.HasPrefix(p, dir+"/")
}

// Under is under for the doors that take a target apart themselves
// (WebDAV's COPY of a folder without its contents); both paths cleaned.
func Under(p, dir string) bool { return under(p, dir) }

// samePlace refuses a move or copy of a thing onto itself, into itself or
// over a folder it is in, judged where the two are kept: a person can reach
// one folder by two ways (a share of it, and of a folder it is in), and
// then their own two paths do not show it.
func samePlace(src, dst loc, overwrite bool) error {
	from, to := "/"+src.inner, "/"+dst.inner
	switch {
	case src.m.key != dst.m.key:
		return nil
	case from == to:
		return ErrForbidden
	case under(to, from):
		return ErrIntoItself
	case overwrite && under(from, to):
		return ErrOntoParent
	}
	return nil
}

// Move moves or renames. overwrite replaces what is at the target (WebDAV
// Overwrite: T), which then goes to the trash. The bool answers whether
// the target's name was free.
func (s *Service) Move(ctx context.Context, u User, from, to string, overwrite bool, lockTokens []string) (Node, bool, error) {
	d, err := s.MoveEntry(ctx, u, from, to, MoveOptions{Overwrite: overwrite, LockTokens: lockTokens})
	return d.Node, d.Created, err
}

// MoveEntry is Move with conditions, answering the moved entry's row as
// recorded. Done.Created says the target's name was free.
func (s *Service) MoveEntry(ctx context.Context, u User, from, to string, opt MoveOptions) (Done, error) {
	src, err := s.resolve(ctx, u, from)
	if err != nil {
		return Done{}, err
	}
	dst, err := s.resolve(ctx, u, to)
	if err != nil {
		return Done{}, err
	}
	if !ValidName(storage.Name(dst.user)) || dst.user == "/" {
		return Done{}, ErrInvalid
	}
	if src.user == dst.user {
		if opt.Cond.ID == 0 {
			return Done{}, ErrForbidden
		}
		// Already there under that name: the entry as it is, whatever the
		// conditions say, which is what makes a repeat safe (9.5).
		e, err := s.entry(ctx, src.m.key, src.inner)
		if err != nil {
			return Done{}, err
		}
		if e == nil || e.ID != opt.Cond.ID {
			return Done{}, errElsewhere
		}
		return Done{Node: node(src.m, *e), Row: *e, Unchanged: true}, nil
	}
	if under(dst.user, src.user) {
		// Also the whole tree ("/"): one's own, or the shared folder a
		// link's visitor sees as its root.
		return Done{}, ErrIntoItself
	}
	if opt.Overwrite && under(src.user, dst.user) {
		// Without Overwrite the taken name is refused as ever (exists).
		return Done{}, ErrOntoParent
	}
	// Moving the top of a share: it is the recipient's own placement.
	if src.isMountRoot() {
		if opt.Cond.ID != 0 {
			return Done{}, ErrMountRoot
		}
		if src.m.kind != MountShare || storage.Parent(strings.Trim(dst.user, "/")) != "" && !s.isOwnFolder(ctx, u, storage.Parent(dst.user)) {
			return Done{}, ErrForbidden
		}
		// The new name must be free of mounts and of one's own entries,
		// judged and recorded under a hold of it (placement.go): a move
		// asks for this name, so a taken one is refused, never numbered.
		ms, err := s.mountsOf(ctx, u)
		if err != nil {
			return Done{}, err
		}
		to := strings.Trim(dst.user, "/")
		shareID := src.m.shareID
		if _, err := s.placeMount(ctx, u, storage.Parent(to), storage.Name(to), false, takenPoints(ms, src.m),
			func(ctx context.Context, q *store.Queries, point string) error {
				return q.SetShareMount(ctx, store.SetShareMountParams{ShareID: shareID, UserID: u.ID, Path: point})
			}); err != nil {
			return Done{}, err
		}
		s.Invalidate(u.ID)
		n, err := s.Stat(ctx, u, dst.user)
		return Done{Node: n, Created: true}, err
	}
	if dst.isMountRoot() {
		switch {
		case opt.Replace != nil:
			// Taking a mount's top's place by its id (5.2).
			return Done{}, ErrMountRoot
		case opt.Overwrite:
			// WebDAV's Overwrite: T would replace the mount itself.
			return Done{}, ErrForbidden
		}
		// The name is the mount's (placement.go).
		return Done{}, s.mountTaken(ctx, dst.m)
	}
	if !src.m.perm.Has(PermRead) || !src.m.perm.Has(PermDelete) {
		return Done{}, noPerm("delete")
	}
	if err := samePlace(src, dst, opt.Overwrite); err != nil {
		return Done{}, err
	}
	// A kept folder neither leaves its place nor has its place taken
	// (kept.go): asked before the hold, as the keeper reads the files.
	if err := s.checkKept(ctx, u, src); err != nil {
		return Done{}, err
	}
	if opt.Overwrite || opt.Replace != nil {
		if err := s.checkKept(ctx, u, dst); err != nil {
			return Done{}, err
		}
	}
	if err := s.checkE2EEMove(ctx, src, dst, false); err != nil {
		return Done{}, err
	}
	subA, okA := src.m.backend.(*storage.Sub)
	subB, okB := dst.m.backend.(*storage.Sub)
	samePrimary := okA && okB && subA.Base() == subB.Base() && src.m.versioned && dst.m.versioned
	if !samePrimary && src.m.key != dst.m.key && opt.SamePrimary {
		return Done{}, ErrCrossStorage
	}

	var done Done
	var replaced, crossed bool
	// What the store holds at the source and at the occupant's place
	// when the move is judged (marked in its intent).
	var srcWas, occWas *mark
	var known []store.ScansUnderRow
	a, b := place(src.m.key, src.inner), place(dst.m.key, dst.inner)
	err = s.holdChange(ctx, section.Set{Excl: []section.Place{a, b}}, func(h *held) error {
		se, err := h.adopt(ctx, src.m.key, src.m.backend, src.inner)
		if err != nil {
			if opt.Cond.ID != 0 && errors.Is(err, ErrNotFound) {
				return errElsewhere
			}
			return err
		}
		if err := opt.Cond.judgeFile(&se); err != nil {
			return err
		}
		if err := h.judgeNumber(ctx, opt.Cond, &se); err != nil {
			return err
		}
		// The folder moved into, before the name in it is judged: a request
		// that names it by id must not be judged against whatever now has
		// its old path.
		pe, err := h.adopt(ctx, dst.m.key, dst.m.backend, storage.Parent(dst.inner))
		if opt.ToParent != 0 && (errors.Is(err, ErrNotFound) || err == nil && pe.ID != opt.ToParent) {
			return errElsewhere
		}
		if err != nil {
			return err
		}
		if !pe.IsDir {
			return ErrNotDir.With(Refused{Entry: &pe})
		}
		occupant, err := h.adopt(ctx, dst.m.key, dst.m.backend, dst.inner)
		switch {
		case errors.Is(err, ErrNotFound):
			if opt.Replace != nil {
				// The file to replace is not there (any more): the caller
				// plans again.
				return failed(FailedReplaceID, nil)
			}
			if !dst.m.perm.Has(PermCreate) {
				return noPerm("create")
			}
			// A free name, but not a mount's (placement.go).
			if err := h.mountNamed(ctx, dst.m.key, dst.inner); err != nil {
				return err
			}
		case err != nil:
			return err
		default:
			replaced = true
			if err := judgeOccupant(opt, se, occupant); err != nil {
				return err
			}
			if !dst.m.perm.Has(PermDelete) {
				return noPerm("delete")
			}
			if err := s.guard(ctx, u, dst, occupant.ID, OpDelete); err != nil {
				return err
			}
		}
		for _, c := range []struct {
			l   loc
			dir bool
		}{{dst, replaced && occupant.IsDir}, {src, se.IsDir}} {
			check := s.locks.Check
			if c.dir {
				check = s.locks.CheckTree
			}
			if err := check(ctx, c.l.m.key, c.l.inner, opt.LockTokens); err != nil {
				return lockedBy(err, &se)
			}
		}
		if err := s.guard(ctx, u, src, se.ID, OpMoveOut); err != nil {
			return err
		}
		if !se.IsDir {
			var occupantID int64
			if replaced {
				occupantID = occupant.ID
			}
			if err := s.guard(ctx, u, dst, occupantID, OpWrite); err != nil {
				return err
			}
		}
		if dst.m.quotaKey != src.m.quotaKey {
			if err := h.checkQuota(ctx, dst.m, se.Size); err != nil {
				return err
			}
		}
		if !samePrimary && src.m.key != dst.m.key {
			crossed = true
			if known, err = store.New(s.pool).ScansUnder(ctx, store.ScansUnderParams{StorageKey: src.m.key, Path: src.inner}); err != nil {
				return err
			}
			e, err := h.moveAcross(ctx, u, src, dst, se, replaced, occupant)
			done = Done{Node: node(dst.m, e), Row: e, Created: !replaced}
			return err
		}
		if samePrimary {
			// What went behind Hearth's back is recorded as gone, never
			// moved or put in the trash (R37): the source answers 404, an
			// occupant is no longer there to replace.
			if srcWas, err = h.look(ctx, fullOf(src)); err != nil {
				return mapStorageErr(err)
			} else if srcWas == nil {
				// Gone, unless it is the store that is gone (storemark.go).
				if err := s.storeThere(ctx, src.m.key); err != nil {
					return err
				}
				if _, err := h.forget(ctx, src.m.key, src.inner, se); err != nil {
					return err
				}
				return ErrNotFound
			}
			if replaced {
				if occWas, err = h.look(ctx, fullOf(dst)); err != nil {
					return mapStorageErr(err)
				} else if occWas == nil {
					if err := s.storeThere(ctx, dst.m.key); err != nil {
						return err
					}
					if _, err := h.forget(ctx, dst.m.key, dst.inner, occupant); err != nil {
						return err
					}
					if opt.Replace != nil {
						return failed(FailedReplaceID, nil)
					}
					replaced = false
				}
			}
		}
		op := &moveOp{From: fullOf(src), To: fullOf(dst), FileID: se.ID, Size: se.Size, ETag: newETag(), Was: srcWas}
		if replaced && dst.m.versioned {
			if op.Occupant, err = h.newTrashOp(ctx, op.To, occupant, u.ID, occWas); err != nil {
				return err
			}
			op.OneStep = !se.IsDir && !occupant.IsDir
		}
		if samePrimary {
			if err := h.begin(ctx, intent.Move, a, &b, op); err != nil {
				return err
			}
		} else {
			rename := func() error { return mapStorageErr(src.m.backend.Rename(ctx, src.inner, dst.inner)) }
			if replaced {
				err = h.instead(ctx, dst, occupant, rename)
			} else {
				err = rename()
			}
			if err != nil {
				return err
			}
			op.a, op.b = a, b
			if err := h.recordNow(ctx, op); err != nil {
				return err
			}
		}
		done = Done{Node: node(dst.m, op.row), Row: op.row, Created: !replaced}
		return nil
	})
	if err != nil {
		return Done{}, err
	}
	if crossed {
		// What arrived whole from another storage is counted, and what
		// the scan knew of the contents goes with them to the new files.
		if done.Row.IsDir {
			_ = s.recount(ctx, dst.m.key, dst.m.backend, dst.inner)
		}
		s.carryScans(ctx, dst, known)
	}
	s.locksGone(ctx, src)
	s.afterTransfer(ctx, src, dst)
	// A share of what moved (or of something inside it) is mounted by its
	// path: recipients' cached mount tables would point at the old one
	// until they expire (a renamed shared notebook went blank for its
	// readers for up to mountTTL).
	s.Invalidate()
	if !opt.quiet {
		s.activity(ctx, u, dst, "moved", &done.Row, map[string]any{"from": src.user})
	}
	return done, nil
}

// fullOf is a place of the primary store as the store names it; for
// other storage, the path inside it.
func fullOf(l loc) string {
	if sub, ok := l.m.backend.(*storage.Sub); ok && l.m.versioned {
		return sub.Full(l.inner)
	}
	return l.inner
}

// judgeOccupant decides whether the entry that has the target's name may
// be replaced by se.
func judgeOccupant(opt MoveOptions, se, occupant store.FsEntry) error {
	switch {
	case opt.Replace != nil:
		if se.IsDir || occupant.IsDir {
			// Folders merge, they do not overwrite (9.5).
			return ErrIsDir.With(Refused{Entry: &occupant})
		}
		if occupant.ID != opt.Replace.ID {
			return failed(FailedReplaceID, &occupant)
		}
		// 8.4 names the occupant's condition by the form it was given in
		// (R38): an etag that moved is not a content that differs.
		return opt.Replace.Cond.judge(&occupant, FailedReplaceIfMatch, FailedReplaceIfHash)
	case opt.Overwrite:
		return nil
	}
	return ErrExists.With(Refused{Entry: &occupant})
}

// isOwnFolder reports whether p is a folder of one's own files.
func (s *Service) isOwnFolder(ctx context.Context, u User, p string) bool {
	l, err := s.resolve(ctx, u, p)
	return err == nil && l.m.kind == MountHome
}

// moveOp is the intent of a move inside the primary store (intent.Move).
type moveOp struct {
	// From and To are the two places in the primary store.
	From string `json:"from"`
	To   string `json:"to"`
	// FileID is the entry moved, Size its size, ETag its new etag.
	FileID int64  `json:"fileId"`
	Size   int64  `json:"size"`
	ETag   string `json:"etag"`
	// Occupant, when set, is what has the target's name and goes to the
	// trash. OneStep: both are files, and the source is renamed over the
	// occupant in one step.
	Occupant *trashOp `json:"occupant,omitempty"`
	OneStep  bool     `json:"oneStep,omitempty"`
	// Was marks what was at From when the move was judged.
	Was *mark `json:"was"`

	a, b section.Place
	row  store.FsEntry
}

func (o *moveOp) load(it intent.Intent) error {
	if it.B == nil {
		return errors.New("a move without a target")
	}
	o.a, o.b = it.A, *it.B
	if err := json.Unmarshal(it.Body, o); err != nil {
		return err
	}
	if o.Occupant != nil {
		o.Occupant.at = o.b
	}
	return nil
}

// steps: the occupant's second name (or, with a folder, its rename away),
// then the move. A source that is gone was moved by an earlier run: only
// this operation, holding it, could have taken it away.
func (o *moveOp) steps(ctx context.Context, h *held) (bool, error) {
	st := h.s.store
	// The source first: gone means an earlier run made the move; not what
	// was judged means something was put there since, which is left for
	// a person (stepSource).
	if src, err := st.Stat(ctx, o.From); errors.Is(err, storage.ErrNotFound) {
		return true, nil
	} else if err != nil {
		return false, err
	} else if !o.Was.is(src) {
		return false, errUnjudged
	}
	shown := false
	if o.Occupant != nil {
		away := trashPath(o.Occupant.Item)
		kept, err := exists(ctx, st, away)
		if err != nil {
			return false, err
		}
		if !kept {
			// The occupant must still be what was judged: its bytes are
			// what goes to the trash.
			if occ, err := st.Stat(ctx, o.To); err != nil {
				return false, err
			} else if !o.Occupant.Was.is(occ) {
				return false, errUnjudged
			}
			if err := st.MakeDir(ctx, "trash"); err != nil {
				return false, err
			}
			if o.OneStep {
				err = st.Link(ctx, o.To, away)
			} else {
				err = st.Move(ctx, o.To, away)
			}
			if err != nil {
				return false, err
			}
		}
		// Renamed away, the name shows nothing: from here the operation
		// can only be finished.
		shown = !o.OneStep
		h.s.crash("move:kept")
		occ, err := st.Stat(ctx, o.To)
		switch {
		case errors.Is(err, storage.ErrNotFound):
		case err != nil:
			return shown, err
		case o.OneStep && !o.Occupant.Was.is(occ) && (storage.RenamesWhole(st) || !o.Was.copied(occ)):
			// Something put at the name after the occupant was linked away,
			// neither the occupant nor the source's copy (what an S3 rename
			// over it cut short after its copy leaves): the rename over it
			// would lose it.
			return shown, errUnjudged
		case !o.OneStep:
			// The occupant was renamed away and the name holds something
			// again: on local disk a rename is whole, so this is a hand's
			// work; on S3 it may be the rest of a move cut short, of the
			// occupant or of the source, which cannot be told apart.
			// Left for a person (docs/sync-server.md section 12).
			return shown, errUnjudged
		}
	}
	if _, err := stepSource(ctx, st, o.From, o.To, o.Was, o.OneStep); err != nil {
		return shown, err
	}
	if storage.Parent(o.b.Path) == "" {
		// A storage's own folder is made on its first write.
		if err := st.MakeDir(ctx, storage.Parent(o.To)); err != nil {
			return shown, err
		}
	}
	var err error
	if o.OneStep {
		err = st.RenameOver(ctx, o.From, o.To)
	} else {
		err = st.Move(ctx, o.From, o.To)
	}
	if err != nil {
		return shown, err
	}
	return true, nil
}

// undo removes the occupant's second name: both entries are then as they
// were. (It is called only before anything showed, so never after a
// folder occupant was renamed away.)
func (o *moveOp) undo(ctx context.Context, h *held) {
	if o.Occupant == nil {
		return
	}
	if err := h.s.store.Remove(ctx, trashPath(o.Occupant.Item)); err != nil && !errors.Is(err, storage.ErrNotFound) {
		h.s.log.WarnContext(ctx, "files: an undone move left the occupant's second name", "item", o.Occupant.Item, "err", err)
	}
}

func (o *moveOp) record(ctx context.Context, h *held, tx rows, t *numbers, intentID int64) error {
	b, _, err := h.s.backendFor(ctx, o.b.Key)
	if err != nil {
		return err
	}
	se, err := tx.entry(ctx, o.a.Key, o.a.Path)
	if err != nil {
		return err
	}
	if se == nil || se.ID != o.FileID {
		// The entry's row is no longer at the source (the scanner removed
		// it, finding the bytes moved, before this operation was
		// finished): what is at the target is found as new.
		if intentID != 0 {
			_, err = intent.Delete(ctx, tx.db, intentID)
		}
		return err
	}
	pe, err := tx.adopt(ctx, o.b.Key, b, storage.Parent(o.b.Path))
	if err != nil {
		return err
	}
	grow := o.Size
	if o.Occupant != nil {
		grow -= o.Occupant.Size
	}
	// The folders above both places, locked together in one order first
	// (by storage key, then path), then told of the change.
	if err := tx.lockAbove(ctx, o.a, o.b); err != nil {
		return err
	}
	if err := tx.propagate(ctx, o.a.Key, o.a.Path, -o.Size); err != nil {
		return err
	}
	if err := tx.propagate(ctx, o.b.Key, o.b.Path, grow); err != nil {
		return err
	}
	if intentID != 0 {
		if _, err := intent.Delete(ctx, tx.db, intentID); err != nil {
			return err
		}
	}
	// The numbers, last: the occupant's marker, then the move.
	if o.Occupant != nil {
		if err := o.Occupant.rows(ctx, tx, t); err != nil {
			return err
		}
	}
	if err := moveIn(ctx, tx.q, t, o.a.Key, o.a.Path, o.b.Key, o.b.Path, *se, pe.ID, storage.Name(o.b.Path), o.ETag); err != nil {
		return err
	}
	o.row, err = tx.q.GetEntryByID(ctx, o.FileID)
	return err
}

// displace takes the occupant of dst away before something from another
// storage is copied there: into the trash on the primary store (one
// operation with its intent), removed where there is no trash. An occupant
// whose bytes went behind Hearth's back is only forgotten: there is
// nothing to keep (R37).
func (h *held) displace(ctx context.Context, u User, dst loc, occupant store.FsEntry) error {
	sub := dst.m.backend.(*storage.Sub) // only the primary store keeps versions
	was, err := h.look(ctx, sub.Full(dst.inner))
	if err != nil {
		return mapStorageErr(err)
	} else if was == nil {
		_, err := h.forget(ctx, dst.m.key, dst.inner, occupant)
		return err
	}
	op, err := h.newTrashOp(ctx, sub.Full(dst.inner), occupant, u.ID, was)
	if err != nil {
		return err
	}
	return h.begin(ctx, intent.Trash, place(dst.m.key, dst.inner), nil, op)
}

// instead has put place something where dst's occupant is, on storage
// that has no trash. The old one is set aside under a name beside it
// first and removed once the new one is there, or put back when put
// fails: a replace that fails loses nothing.
func (h *held) instead(ctx context.Context, dst loc, occupant store.FsEntry, put func() error) error {
	if occupant.IsDir {
		if out, err := leavesOut(ctx, dst); err != nil {
			return err
		} else if out {
			return ErrLeavesOut
		}
	}
	b := dst.m.backend
	// A name that shows: should neither step after it succeed, a person
	// finds it there.
	aside := besideName(dst.inner)
	if err := b.Rename(ctx, dst.inner, aside); err != nil {
		return mapStorageErr(err)
	}
	if err := put(); err != nil {
		if berr := b.Rename(context.WithoutCancel(ctx), aside, dst.inner); berr != nil {
			h.s.log.ErrorContext(ctx, "files: what was to be replaced was not put back; it is beside its place", "storage", dst.m.key, "path", dst.inner, "now", aside, "err", berr)
		}
		return err
	}
	ctx = context.WithoutCancel(ctx)
	if err := b.Remove(ctx, aside); err != nil {
		h.s.log.WarnContext(ctx, "files: what was replaced was not removed; it is beside its place", "storage", dst.m.key, "path", dst.inner, "now", aside, "err", err)
	}
	_, err := h.forget(ctx, dst.m.key, dst.inner, occupant)
	return err
}

// besideName is a free name in the folder of inner.
func besideName(inner string) string {
	return joinPath(storage.Parent(inner), ".replacing-"+rand.Text())
}

// moveAcross moves between two storages that share no store: copy, then
// remove the source and forget its rows; the target's rows are new.
func (h *held) moveAcross(ctx context.Context, u User, src, dst loc, se store.FsEntry, replaced bool, occupant store.FsEntry) (store.FsEntry, error) {
	if se.IsDir {
		if out, err := leavesOut(ctx, src); err != nil {
			return store.FsEntry{}, err
		} else if out {
			return store.FsEntry{}, ErrLeavesOut
		}
	}
	// A file over a file where there is no trash: the copy itself takes the
	// file's place, whole, so a copy that fails leaves it as it was.
	over := replaced && !dst.m.versioned && !se.IsDir && !occupant.IsDir
	put := func() error {
		err := copyTree(ctx, src.m.backend, src.inner, dst.m.backend, dst.inner)
		if err != nil && !over {
			h.s.dropPart(ctx, dst, err)
		}
		return mapStorageErr(err)
	}
	var err error
	switch {
	case !replaced || over:
		err = put()
	case dst.m.versioned:
		if err = h.displace(ctx, u, dst, occupant); err == nil {
			err = put()
		}
	default:
		err = h.instead(ctx, dst, occupant, put)
	}
	if err != nil {
		return store.FsEntry{}, err
	}
	if over {
		if _, err := h.forget(ctx, dst.m.key, dst.inner, occupant); err != nil {
			return store.FsEntry{}, err
		}
	}
	if err := src.m.backend.Remove(ctx, src.inner); err != nil {
		return store.FsEntry{}, mapStorageErr(err)
	}
	if _, err := h.forget(ctx, src.m.key, src.inner, se); err != nil {
		return store.FsEntry{}, err
	}
	e, err := h.adopt(ctx, dst.m.key, dst.m.backend, dst.inner)
	if err != nil {
		return store.FsEntry{}, err
	}
	return e, h.s.retryDeadlock(ctx, "the folders above a move from another storage", func() error { return h.propagate(ctx, dst.m.key, dst.inner, se.Size) })
}
