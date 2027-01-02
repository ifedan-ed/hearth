package files

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/files/intent"
	"hearth/internal/files/section"
	"hearth/internal/storage"
)

// Bringing things back: an item from the trash, a version of a file
// (docs/sync-server.md 5.7).
//
// Invariants:
//
//   - A version's restore is a write whose body is the version's bytes
//     (write.go): the present content becomes a version in the same step,
//     and every guarantee of a write holds.
//   - A trash item's restore is a move from the trash to a free name,
//     under an intent, holding that name exclusively: its rows come back
//     with their ids in the recording transaction, which also ends the
//     trash item, so an item is in the trash or in the tree, never both
//     or neither.

// RestoreVersion makes a kept content the current one (the current one
// becomes a version itself).
func (s *Service) RestoreVersion(ctx context.Context, u User, p string, vid int64) (Node, error) {
	_, v, r, err := s.ReadVersion(ctx, u, p, vid)
	if err != nil {
		return Node{}, err
	}
	defer r.Close()
	l, err := s.resolve(ctx, u, p)
	if err != nil {
		return Node{}, err
	}
	d, err := s.writeAs(ctx, u, l, r, v.Size, WriteOptions{MTime: v.MTime}, false)
	if err != nil {
		return Node{}, err
	}
	s.activity(ctx, u, l, "restored_version", &d.Row, nil)
	return d.Node, nil
}

// RestoreTrash puts a deleted item back where it was, or under its
// restored name "<stem> (restored YYYY-MM-DD HH.MM)<ext>" (the minute in
// UTC) when the place is taken; the folder above made again if it went.
// A restored name that is taken too, or a folder above that would come
// back under a mount's name, is refused ErrExists, the latter carrying
// the mount's root.
func (s *Service) RestoreTrash(ctx context.Context, u User, id int64) (Node, error) {
	it, m, err := s.trashItem(ctx, u, id)
	if err != nil {
		return Node{}, err
	}
	sub, ok := m.backend.(*storage.Sub)
	if !ok {
		return Node{}, ErrNotFound
	}
	// The two names it may take, both held: its own, and one that says it
	// was restored for when its own is taken meanwhile.
	ext := ""
	if !it.IsDir {
		if i := strings.LastIndexByte(it.Name, '.'); i > 0 {
			ext = it.Name[i:]
		}
	}
	// The minute is in UTC, never the process's zone (docs/sync-api.md
	// section 4, changelog (s)): a client or a person comparing it with a
	// UTC time reads the same minute whatever TZ the container was given.
	other := joinPath(storage.Parent(it.OriginalPath), strings.TrimSuffix(it.Name, ext)+" (restored "+s.now().UTC().Format("2006-01-02 15.04")+")"+ext)
	var e store.FsEntry
	var target string
	set := section.Set{Excl: []section.Place{place(m.key, it.OriginalPath), place(m.key, other), place(trashKey(it.ID), "")}}
	err = s.holdChange(ctx, set, func(h *held) error {
		// Still in the trash (two restores of one item: one wins).
		if _, err := h.q.GetTrash(ctx, it.ID); err != nil {
			return ErrNotFound
		}
		// Its bytes went behind Hearth's back: there is nothing to bring
		// back, and the item goes (R37).
		was, err := h.look(ctx, trashPath(it.ID))
		if err != nil {
			return mapStorageErr(err)
		} else if was == nil {
			if err := h.purgeHeld(ctx, it.ID); err != nil {
				return err
			}
			return ErrNotFound
		}
		// Its own name, unless an entry or a mount (placement.go) has it;
		// then the "restored" one, which must be free of both too.
		target = it.OriginalPath
		switch free, err := h.nameFree(ctx, m, target); {
		case err != nil:
			return err
		case !free:
			target = other
			if free, err := h.nameFree(ctx, m, target); err != nil {
				return err
			} else if !free {
				return ErrExists
			}
		}
		// The folders above that went are made again: none may come back
		// under a mount's name either.
		for dir := storage.Parent(target); dir != ""; dir = storage.Parent(dir) {
			if e, err := h.entry(ctx, m.key, dir); err != nil || e != nil {
				if err != nil {
					return err
				}
				break
			}
			if err := h.mountNamed(ctx, m.key, dir); err != nil {
				return err
			}
		}
		if err := h.checkUntrash(ctx, m.key, target, it); err != nil {
			return err
		}
		if err := h.checkQuota(ctx, m, it.Size); err != nil {
			return err
		}
		op := &untrashOp{Item: it.ID, To: sub.Full(target), Size: it.Size, ETag: newETag(), Was: was}
		b := place(m.key, target)
		if err := h.begin(ctx, intent.Untrash, place(trashKey(it.ID), ""), &b, op); err != nil {
			return err
		}
		e = op.row
		return nil
	})
	if err != nil {
		return Node{}, err
	}
	// Anything the cache lacks below it is found again now that the hold
	// is over.
	if e.IsDir {
		if err := s.recount(ctx, m.key, m.backend, target); err != nil {
			return Node{}, err
		}
	}
	l := loc{m: m, inner: target, user: userPathOf(m, target)}
	// Its folder's encryption may have been turned on or off meanwhile.
	s.afterTransfer(ctx, l, l)
	s.activity(ctx, u, l, "restored", &e, nil)
	return node(m, e), nil
}

// nameFree says whether inner of mount m's storage is free for a restore:
// no entry there and no mount placed there.
func (h *held) nameFree(ctx context.Context, m *mount, inner string) (bool, error) {
	switch _, err := h.adopt(ctx, m.key, m.backend, inner); {
	case err == nil:
		return false, nil
	case !errors.Is(err, ErrNotFound):
		return false, err
	}
	if err := h.mountNamed(ctx, m.key, inner); errors.Is(err, ErrExists) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return true, nil
}

// untrashOp is the intent of a restore from the trash (intent.Untrash):
// its first place is the trash item's own storage, its second where the
// item goes.
type untrashOp struct {
	// Item is the trash item; To the place in the primary store it goes
	// to; Size its size; ETag its new etag.
	Item int64  `json:"item"`
	To   string `json:"to"`
	Size int64  `json:"size"`
	ETag string `json:"etag"`
	// Was marks what was in the trash when the restore was judged.
	Was *mark `json:"was"`

	b   section.Place
	row store.FsEntry
}

func (o *untrashOp) load(it intent.Intent) error {
	if it.B == nil {
		return errors.New("a restore without a target")
	}
	o.b = *it.B
	return json.Unmarshal(it.Body, o)
}

// steps: the folder it goes back into, made again if it went, then the
// rename out of the trash, unless an earlier run made it.
func (o *untrashOp) steps(ctx context.Context, h *held) (bool, error) {
	st := h.s.store
	todo, err := stepSource(ctx, st, trashPath(o.Item), o.To, o.Was, false)
	if err != nil || !todo {
		return err == nil, err
	}
	if err := st.MakeDir(ctx, storage.Parent(o.To)); err != nil {
		return false, err
	}
	if err := st.Move(ctx, trashPath(o.Item), o.To); err != nil {
		return false, err
	}
	return true, nil
}

func (o *untrashOp) undo(context.Context, *held) {}

func (o *untrashOp) record(ctx context.Context, h *held, tx rows, t *numbers, intentID int64) error {
	b, _, err := h.s.backendFor(ctx, o.b.Key)
	if err != nil {
		return err
	}
	// The folder it goes back into, known to the cache before the rows
	// are linked to it.
	parent, err := tx.adopt(ctx, o.b.Key, b, storage.Parent(o.b.Path))
	if err != nil {
		return err
	}
	// The item's rows are gone (only a purge without this operation's
	// hold could have taken them, which purge no longer does): what is at
	// the target, if anything, is recorded as found, and the intent ends.
	if _, err := tx.q.GetTrash(ctx, o.Item); db.NotFound(err) {
		if _, err := intent.Delete(ctx, tx.db, intentID); err != nil {
			return err
		}
		if e, err := tx.adopt(ctx, o.b.Key, b, o.b.Path); err == nil {
			o.row = e
			t.last[o.b.Key] = max(t.last[o.b.Key], e.ChangeSeq)
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
		return nil
	} else if err != nil {
		return err
	}
	if err := tx.propagate(ctx, o.b.Key, o.b.Path, o.Size); err != nil {
		return err
	}
	if _, err := intent.Delete(ctx, tx.db, intentID); err != nil {
		return err
	}
	if err := restoreIn(ctx, tx.q, t, o.Item, o.b.Key, o.b.Path, parent.ID, o.ETag); err != nil {
		return err
	}
	o.row, err = tx.q.GetEntry(ctx, store.GetEntryParams{StorageKey: o.b.Key, Path: o.b.Path})
	return err
}
