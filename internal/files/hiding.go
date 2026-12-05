package files

import (
	"context"
	"sync/atomic"

	"hearth/internal/db/store"
)

// Hiding: a person acting with less than they can reach.
//
// Something that works for a person may be told to stay out of a part
// of their files (the Copilot, when they switch its use of their notes
// or their files off: Settings, Copilot). Checking that in each caller
// would leave the promise to every caller's care, so the person's own
// identity carries it: a User made by Hiding reaches a hidden entry by
// no way Files answers through a path, an id or a list. To such a user
// a hidden entry is simply not there (ErrNotFound, or absent from the
// folder that holds it), as one they have no share of.
//
// What it covers: every operation that takes a path (mountAt, so Stat,
// List, Read, Write, Move, Copy, Preview and the rest) or an id
// (reachOfID, so PathOfID, ByID, ReadEntry), and every list of nodes
// (visible: ByIDs, Search, Recent, Favourites, Tagged; a folder's
// children; shares waiting under "Shared with you"). What it does not:
// Areas and StorageKeys name storages, not entries, and the trash and
// the activity list are not narrowed; nothing that acts for a person
// under a switch reads those.

// hiding is the rule a User carries (a pointer, so User stays a value
// that compares).
type hiding struct {
	hidden func(storageKey, inner string) string
	// kept is why the last path or id this user asked for by name was
	// hidden ("" when none was): Kept reads it.
	kept atomic.Pointer[string]
}

// Hiding is u unable to reach what hidden names: hidden is asked with a
// storage's key ("home:7", "lib:3") and a path inside it ("" for its
// top, "Notebooks/Work/a.md") and answers "" for an entry u may reach,
// or the reason it is kept from them (a word the caller chooses: the
// Copilot's is the switch that hides it). It must be quick and ask
// nothing (it runs for every entry of a listing). A user already hiding
// something hides both, the earlier rule first.
//
// Each call makes a user with its own record of what it was refused
// (Kept), so make one per piece of work whose refusals are to be told
// apart (the Copilot: one per tool call).
func (u User) Hiding(hidden func(storageKey, inner string) string) User {
	if hidden == nil {
		return u
	}
	if before := u.hide; before != nil {
		first := before.hidden
		u.hide = &hiding{hidden: func(k, p string) string {
			if why := first(k, p); why != "" {
				return why
			}
			return hidden(k, p)
		}}
		return u
	}
	u.hide = &hiding{hidden: hidden}
	return u
}

// hides says whether an entry is kept from u.
func (u User) hides(storageKey, inner string) bool {
	return u.hide != nil && u.hide.hidden(storageKey, inner) != ""
}

// refused is hides for an entry u asked for by its path or its id: it
// also records why, for Kept.
func (u User) refused(storageKey, inner string) bool {
	if u.hide == nil {
		return false
	}
	why := u.hide.hidden(storageKey, inner)
	if why == "" {
		return false
	}
	u.hide.kept.Store(&why)
	return true
}

// Kept is why something u asked for by its path or its id was hidden
// from them ("" when nothing was, or u hides nothing): the reason
// Hiding's rule gave, of the last such refusal. A caller that got "not
// found" asks it to tell "kept from them" from "not there" (the Copilot
// then names the switch instead of saying a file is missing). Entries
// left out of a listing or a search are not recorded: nobody asked for
// them.
func (u User) Kept() string {
	if u.hide == nil {
		return ""
	}
	if why := u.hide.kept.Load(); why != nil {
		return *why
	}
	return ""
}

// HomeKey is the key of a person's own storage, for a Hiding rule that
// tells their own files from what is shared with them.
func HomeKey(userID int64) string { return homeKey(userID) }

// Place is where an entry lies, as a Hiding rule is asked about it: the
// key of its storage and its path inside it.
type Place struct{ StorageKey, Inner string }

// PlacesOf is where the entries ids lie, for those of them u can reach
// (the rest are left out, as ByIDs leaves them out): for a Hiding rule
// that lets a few entries through by their ids. The Copilot's is the
// files attached to one chat, which stay readable in that chat while
// the person keeps it out of their files. One query and the cached
// mount table, as ByIDs.
func (s *Service) PlacesOf(ctx context.Context, u User, ids []int64) ([]Place, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := store.New(s.pool).EntriesByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	ms, err := s.mountsOf(ctx, u)
	if err != nil {
		return nil, err
	}
	out := make([]Place, 0, len(rows))
	for _, e := range rows {
		if seenThrough(ms, e) != nil && !u.hides(e.StorageKey, e.Path) {
			out = append(out, Place{StorageKey: e.StorageKey, Inner: e.Path})
		}
	}
	return out, nil
}
