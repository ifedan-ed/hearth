package files

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files/intent"
	"hearth/internal/files/section"
	"hearth/internal/storage"
)

// Deleting a file or folder: into the trash on the primary store, for
// good elsewhere (docs/sync-api.md 9.7; docs/sync-server.md 5.5).
//
// Invariants:
//
//   - The conditions are judged under an exclusive hold of the place,
//     which also excludes every change below a folder: "nothing below
//     changed since the cursor" stays true until the delete is recorded
//     (S6).
//   - On the primary store the entry is renamed into the trash under an
//     intent; its rows (ids, versions and everything hung on them) follow
//     in the recording transaction with the trash item and the "trashed"
//     marker. A kill between the rename and the rows is finished by
//     recovery; the bytes are in the trash either way (S8).
//   - Elsewhere nothing is kept: the bytes are removed, then the rows
//     with a "deleted" marker. A kill between the two is found by the
//     scanner as a file gone from the backend, and recorded the same way.

// DeleteOptions are the conditions of a delete.
type DeleteOptions struct {
	Cond       Cond
	LockTokens []string
	// KeepUnlisted refuses (ErrLeavesOut) deleting a folder of outside
	// storage that holds something its listing leaves out: for the doors
	// of devices, which delete a folder after moving what they saw of it.
	KeepUnlisted bool
}

// Gone is what a delete answers (docs/sync-api.md 9.7).
type Gone struct {
	ID  int64
	Seq int64
	// Trashed: the entry went to the trash; false: it was removed for
	// good (storage without a trash).
	Trashed bool
	// Left: the entry was the top of a share, which was taken out of the
	// person's own tree instead (no entry was deleted).
	Left bool
	// Unlisted: the folder held something its listing leaves out, which
	// went with it.
	Unlisted bool
}

// Delete moves a file or folder to the trash (on the primary store) or
// removes it (external storage). On the top of a share it takes the share
// out of one's own tree instead.
func (s *Service) Delete(ctx context.Context, u User, p string, lockTokens []string) error {
	_, err := s.DeleteEntry(ctx, u, p, DeleteOptions{LockTokens: lockTokens})
	return err
}

// DeleteEntry is Delete with conditions, answering what went.
func (s *Service) DeleteEntry(ctx context.Context, u User, p string, opt DeleteOptions) (Gone, error) {
	l, err := s.resolve(ctx, u, p)
	if err != nil {
		return Gone{}, err
	}
	if l.user == "/" {
		// The whole tree: one's own files, or the one item a link's
		// visitor sees (whose place in its storage is not "", so a test
		// of that alone let a visitor delete the shared folder itself).
		return Gone{}, ErrForbidden
	}
	if l.isMountRoot() {
		if opt.Cond.ID != 0 {
			return Gone{}, ErrMountRoot
		}
		if l.m.kind == MountShare {
			return Gone{Left: true}, s.leaveShare(ctx, u, l.m)
		}
		if l.m.kind == MountRemote && s.leaveRemote != nil {
			return Gone{Left: true}, s.leaveRemote(ctx, u, l.m.remoteID)
		}
		return Gone{}, mountRootRefusal(l.m)
	}
	if !l.m.perm.Has(PermDelete) {
		return Gone{}, noPerm("delete")
	}
	if err := s.checkKept(ctx, u, l); err != nil {
		return Gone{}, err
	}
	return s.remove(ctx, u, l, opt, true)
}

// remove deletes the entry at l once the person's rights are known: to the
// trash where the storage keeps one, else for good. checked says whether
// the WebDAV locks and the guards of space libraries apply; an
// administrator's removal of an infected file (DeleteFinding) passes
// false, as it acts on a file they may not see, without a person's tree.
// The conditions in opt are judged under the hold either way.
func (s *Service) remove(ctx context.Context, u User, l loc, opt DeleteOptions, checked bool) (Gone, error) {
	var gone Gone
	var e store.FsEntry
	err := s.holdChange(ctx, section.Set{Excl: []section.Place{place(l.m.key, l.inner)}}, func(h *held) error {
		var err error
		if e, err = h.adopt(ctx, l.m.key, l.m.backend, l.inner); err != nil {
			if opt.Cond.ID != 0 && errors.Is(err, ErrNotFound) {
				return errElsewhere
			}
			return err
		}
		if err := opt.Cond.judgeFile(&e); err != nil {
			return err
		}
		if opt.Cond.UnchangedSince != nil {
			if opt.Cond.UnchangedIn != l.m.key {
				return failed(FailedUnchangedSince, &e)
			}
			changed, err := h.q.ChangedSince(ctx, store.ChangedSinceParams{StorageKey: l.m.key, Path: l.inner, Seq: *opt.Cond.UnchangedSince})
			if err != nil {
				return err
			}
			if changed {
				return failed(FailedUnchangedSince, &e)
			}
		}
		if checked {
			check := s.locks.Check
			if e.IsDir {
				check = s.locks.CheckTree
			}
			if err := check(ctx, l.m.key, l.inner, opt.LockTokens); err != nil {
				return lockedBy(err, &e)
			}
			if err := s.guard(ctx, u, l, e.ID, OpDelete); err != nil {
				return err
			}
		}
		gone.ID = e.ID
		sub, primary := l.m.backend.(*storage.Sub)
		if primary && l.m.versioned {
			// Gone behind Hearth's back: nothing to put in the trash. It is
			// recorded as the scanner would, removed for good ("deleted"),
			// never as trashed (R37).
			was, err := h.look(ctx, sub.Full(l.inner))
			if err != nil {
				return mapStorageErr(err)
			} else if was == nil {
				// Unless it is the store that is gone (storemark.go).
				if err := s.storeThere(ctx, l.m.key); err != nil {
					return err
				}
				gone.Seq, err = h.forget(ctx, l.m.key, l.inner, e)
				return err
			}
			op, err := h.newTrashOp(ctx, sub.Full(l.inner), e, u.ID, was)
			if err != nil {
				return err
			}
			if err := h.begin(ctx, intent.Trash, place(l.m.key, l.inner), nil, op); err != nil {
				return err
			}
			gone.Seq, gone.Trashed = op.seq, true
			return nil
		}
		if e.IsDir {
			if gone.Unlisted, err = leavesOut(ctx, l); err != nil {
				return err
			} else if gone.Unlisted && opt.KeepUnlisted {
				return ErrLeavesOut
			}
		}
		if err := l.m.backend.Remove(ctx, l.inner); err != nil {
			return mapStorageErr(err)
		}
		gone.Seq, err = h.forget(ctx, l.m.key, l.inner, e)
		return err
	})
	if err != nil {
		return Gone{}, err
	}
	s.locksGone(ctx, l)
	s.activity(ctx, u, l, "deleted", &e, nil)
	return gone, nil
}

// locksGone drops the locks on what was just deleted or moved away from l.
// It is done, whatever Valkey answers: a lock left behind ends by itself.
func (s *Service) locksGone(ctx context.Context, l loc) {
	if err := s.locks.Gone(context.WithoutCancel(ctx), l.m.key, l.inner); err != nil {
		s.log.WarnContext(ctx, "files: the locks of something deleted or moved were left", "err", err)
	}
}

// leaveShare hides an item shared with one from one's own tree, however
// many shares it came by (it stays for others).
func (s *Service) leaveShare(ctx context.Context, u User, m *mount) error {
	// A share not added has no place of its own to remember.
	point := m.point
	if m.pending {
		point = ""
	}
	// All of them or none: left half way, it would still be there by the
	// shares not reached.
	if err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		if err := q.SetShareMount(ctx, store.SetShareMountParams{ShareID: m.shareID, UserID: u.ID, Path: point, Hidden: true}); err != nil {
			return err
		}
		for _, id := range m.otherShares {
			if err := q.SetShareMount(ctx, store.SetShareMountParams{ShareID: id, UserID: u.ID, Hidden: true}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	s.Invalidate(u.ID)
	return nil
}

// trashOp is the intent of a delete into the trash (intent.Trash), and
// the part of a replacing move that puts the occupant there.
type trashOp struct {
	// Full is the entry's place in the primary store.
	Full string `json:"full"`
	// Item is the trash item's id, reserved before the item exists: the
	// bytes go to trash/<Item>.
	Item int64 `json:"item"`
	// FileID, Name, IsDir and Size describe the entry for the item's row;
	// Actor is who deleted it.
	FileID int64  `json:"fileId"`
	Name   string `json:"name"`
	IsDir  bool   `json:"isDir"`
	Size   int64  `json:"size"`
	Actor  int64  `json:"actor"`
	// Was marks what was at Full when the delete was judged.
	Was *mark `json:"was"`

	at  section.Place
	seq int64 // the marker's number, once recorded
}

// newTrashOp reserves a trash item for e, which is at full, where was
// marks what the store holds.
func (h *held) newTrashOp(ctx context.Context, full string, e store.FsEntry, actor int64, was *mark) (*trashOp, error) {
	item, err := h.q.ReserveTrashID(ctx)
	if err != nil {
		return nil, err
	}
	return &trashOp{Full: full, Item: item, FileID: e.ID, Name: e.Name, IsDir: e.IsDir, Size: e.Size, Actor: actor, Was: was}, nil
}

func (o *trashOp) load(it intent.Intent) error {
	o.at = it.A
	return json.Unmarshal(it.Body, o)
}

// steps: the rename into the trash, unless an earlier run made it (the
// place then has nothing: only this operation, holding it, could have
// taken the entry away). Something at the place that is not what was
// judged, or a trash place holding other bytes, is left for a person
// (stepSource).
func (o *trashOp) steps(ctx context.Context, h *held) (bool, error) {
	st := h.s.store
	todo, err := stepSource(ctx, st, o.Full, trashPath(o.Item), o.Was, false)
	if err != nil || !todo {
		return err == nil, err
	}
	if err := st.MakeDir(ctx, "trash"); err != nil {
		return false, err
	}
	if err := st.Move(ctx, o.Full, trashPath(o.Item)); err != nil {
		return false, err
	}
	return true, nil
}

func (o *trashOp) undo(context.Context, *held) {}

func (o *trashOp) record(ctx context.Context, h *held, tx rows, t *numbers, intentID int64) error {
	if _, err := intent.Delete(ctx, tx.db, intentID); err != nil {
		return err
	}
	// The folders above shrink only if the entry's row is still there to
	// be moved into the trash (rows says when it is not).
	if e, err := tx.entry(ctx, o.at.Key, o.at.Path); err != nil {
		return err
	} else if e == nil || e.ID != o.FileID {
		return nil
	}
	if err := tx.propagate(ctx, o.at.Key, o.at.Path, -o.Size); err != nil {
		return err
	}
	return o.rows(ctx, tx, t)
}

// rows moves the entry's rows into the trash item, made here, with the
// "trashed" marker and its number. Nothing happens when the entry's row
// is no longer at the place (the scanner removed it, finding the bytes
// gone, before this operation was finished).
func (o *trashOp) rows(ctx context.Context, tx rows, t *numbers) error {
	e, err := tx.entry(ctx, o.at.Key, o.at.Path)
	if err != nil || e == nil || e.ID != o.FileID {
		return err
	}
	var by *int64
	if o.Actor != 0 {
		by = &o.Actor
	}
	if _, err := tx.q.AddTrashAs(ctx, store.AddTrashAsParams{ID: o.Item, OwnerKey: o.at.Key, OriginalPath: o.at.Path, Name: o.Name,
		IsDir: o.IsDir, Size: o.Size, DeletedBy: by}); err != nil {
		return err
	}
	if err := trashIn(ctx, tx.q, t, o.at.Key, o.at.Path, *e, o.Item); err != nil {
		return err
	}
	o.seq = t.last[o.at.Key]
	return nil
}

// mountRootRefusal is the refusal to delete the top of a mount that is
// not a share (a share's top is left instead): still 403 no_permission,
// as ever, but saying what the folder is and what to do instead. A
// space's library carries the space's address in details.space, so the
// web app can link to it.
func mountRootRefusal(m *mount) error {
	name := path.Base(m.point)
	need := map[string]string{"need": "delete"}
	switch m.kind {
	case MountLibrary:
		if m.space != "" {
			return fault.New(403, ErrForbidden.Code, fmt.Sprintf("This is the %s space's library. Delete or leave the space instead.", m.space)).
				With(map[string]string{"need": "delete", "space": m.spaceSlug, "spaceName": m.space})
		}
		return fault.New(403, ErrForbidden.Code, fmt.Sprintf("%s is a space's library. Delete or leave the space instead.", name)).With(need)
	case MountExternal:
		return fault.New(403, ErrForbidden.Code, fmt.Sprintf("%s is external storage added by an administrator. Only an administrator can remove it.", name)).With(need)
	case MountRemote:
		return fault.New(403, ErrForbidden.Code, fmt.Sprintf("%s is shared with you from another server by %s. Ask them to stop sharing it.", name, m.owner)).With(need)
	}
	return ErrForbidden
}
