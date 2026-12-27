package files

import (
	"context"

	"hearth/internal/db/store"
)

// A share of something that is not its maker's own (a file shared with
// them, a space's library) is worth no more than the maker's own access at
// the moment it is used: whoever may share on lends what they have, and
// what they no longer have, nobody has from them. Nothing is stored about
// it and no share is changed, so when the maker has access again the share
// works again. Every read of the shares that reach a person comes through
// SharesFor, and links, other servers' shares and the lists of who has
// access through Standing: one judgement for all. A share of one's own
// files rests on nothing and costs nothing here.

// RestsOn says whether a share of something in storage key rests on its
// maker's access: it is not in the maker's own files.
func RestsOn(key string, makerID int64) bool { return key != homeKey(makerID) }

// Reaching is an item shared with a person: the share it is held by, with
// the rights all its shares give together, and the others (the same item
// also shared with a group of theirs, say).
type Reaching struct {
	store.SharesForUserRow
	Others []store.SharesForUserRow
}

// SharesFor are the items shared with a person, each once, with the rights
// it gives now; one that gives none is left out. q may read in a snapshot
// (the sync feed's).
func (s *Service) SharesFor(ctx context.Context, q *store.Queries, userID int64) ([]Reaching, error) {
	rows, err := q.SharesForUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	if rows, err = s.standing(ctx, q, rows); err != nil {
		return nil, err
	}
	return oncePerItem(rows), nil
}

// oncePerItem puts the shares of one item together. The item is held by
// the oldest share that has a place in the person's files, else the oldest
// (the rows come by id), so another share of it moves nothing. A share the
// person left counts only when they left them all.
func oncePerItem(rows []store.SharesForUserRow) []Reaching {
	out := make([]Reaching, 0, len(rows))
	at := make(map[int64]int, len(rows)) // the item's place in out
	rank := func(r store.SharesForUserRow) int {
		switch {
		case r.Hidden:
			return 0
		case r.MountPath == nil || *r.MountPath == "":
			return 1
		}
		return 2
	}
	for _, r := range rows {
		i, ok := at[r.FileID]
		if !ok {
			at[r.FileID] = len(out)
			out = append(out, Reaching{SharesForUserRow: r})
			continue
		}
		held, perm := &out[i], r.Permissions
		if r.Hidden == held.Hidden {
			perm |= held.Permissions
		} else if r.Hidden {
			perm = held.Permissions
		}
		if rank(r) > rank(held.SharesForUserRow) {
			held.SharesForUserRow, r = r, held.SharesForUserRow
		}
		held.Permissions = perm
		held.Others = append(held.Others, r)
	}
	return out
}

// standing gives each share the rights it gives now, and leaves out those
// that give none.
func (s *Service) standing(ctx context.Context, q *store.Queries, rows []store.SharesForUserRow) ([]store.SharesForUserRow, error) {
	var on []int64
	for _, r := range rows {
		if RestsOn(r.StorageKey, r.OwnerID) {
			on = append(on, r.ID)
		}
	}
	if len(on) == 0 {
		return rows, nil
	}
	now, err := s.Standing(ctx, q, on)
	if err != nil {
		return nil, err
	}
	out := rows[:0]
	for _, r := range rows {
		if RestsOn(r.StorageKey, r.OwnerID) {
			p := now[r.ID]
			if !p.Has(PermRead) {
				continue
			}
			r.Permissions = int32(p)
		}
		out = append(out, r)
	}
	return out, nil
}

// Standing is what each of these shares gives now: its own rights, within
// what its maker holds and may share on. One that gives nothing is not in
// the answer. One statement, and one more when any is of a library.
func (s *Service) Standing(ctx context.Context, q *store.Queries, shareIDs []int64) (map[int64]Perm, error) {
	out := make(map[int64]Perm, len(shareIDs))
	if len(shareIDs) == 0 {
		return out, nil
	}
	rows, err := q.ShareSources(ctx, shareIDs)
	if err != nil {
		return nil, err
	}
	var libs []LibraryOf
	for _, r := range rows {
		if isLibraryKey(r.StorageKey) {
			libs = append(libs, LibraryOf{Key: r.StorageKey, UserID: r.Maker})
		}
	}
	var in map[LibraryOf]Perm
	if len(libs) > 0 && s.libraryRights != nil {
		if in, err = s.libraryRights(ctx, q, libs); err != nil {
			return nil, err
		}
	}
	for _, r := range rows {
		held := PermAll // their own files
		if isLibraryKey(r.StorageKey) {
			held = in[LibraryOf{Key: r.StorageKey, UserID: r.Maker}]
		}
		if p := Perm(r.Permissions) & held; p != 0 && held.Has(PermShare) {
			out[r.ShareID] |= p
		}
	}
	return out, nil
}

// ShareRights is Standing for one share; 0 when it gives nothing. A copy
// for looking back shares nothing out.
func (s *Service) ShareRights(ctx context.Context, shareID int64) (Perm, error) {
	if s.lookBack {
		return 0, nil
	}
	now, err := s.Standing(ctx, store.New(s.pool), []int64{shareID})
	return now[shareID], err
}

// LibraryOf is a person in the storage of a space's library.
type LibraryOf struct {
	Key    string
	UserID int64
}

// LibraryRights answers what each of these people may do in each library;
// who may do nothing is not in the answer.
type LibraryRights func(ctx context.Context, q *store.Queries, who []LibraryOf) (map[LibraryOf]Perm, error)

// SetLibraryRights registers who answers for libraries. Set once at
// start-up, with SetReach.
func (s *Service) SetLibraryRights(fn LibraryRights) { s.libraryRights = fn }
