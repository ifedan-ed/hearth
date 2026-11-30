package references

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
)

// Need is what an operation does to a library.
type Need int

// The rights, each including the ones before it.
const (
	// NeedRead: see the library, its records, collections and notes;
	// export; cite.
	NeedRead Need = iota + 1
	// NeedEdit: add and change records, collections, tags and notes; link
	// files; import.
	NeedEdit
	// NeedDelete: move records to the trash, delete collections, empty
	// the trash.
	NeedDelete
)

// rights is what each standing in a library allows. A person's own
// library: everything. A team's: its owner and admins delete as well as
// edit (as they manage the team itself), members add and edit, and a
// guest in the team reads and cites but changes nothing (a guest is let
// in to see what is shared, not to keep the team's library).
func rights(role string, guest bool) Need {
	switch {
	case role == "owner" || role == "admin":
		return NeedDelete
	case role == "member" && !guest:
		return NeedEdit
	case role == "member":
		return NeedRead
	}
	return 0
}

// Kind is what an operation's path names; each belongs to one library.
type Kind string

// The things access is decided on.
const (
	OnLibrary    Kind = "library"
	OnItem       Kind = "item"
	OnCollection Kind = "collection"
	OnNote       Kind = "note"
	OnFile       Kind = "file"
)

// Target is what an operation acts on.
type Target struct {
	Kind Kind
	ID   int64
}

// Grant is the outcome of Authorize: the library and what the person may
// do in it.
type Grant struct {
	Library int64
	UID     string
	// Team is the library's team, 0 for a person's own.
	Team  int64
	Right Need
}

// Can says whether the grant allows need.
func (g Grant) Can(need Need) bool { return g.Right >= need }

// Authorize decides whether actor may act on target with need. Someone
// with no standing in the library is told it does not exist (ids reveal
// nothing); someone who may read but not do this is refused. A record in
// the trash can be named only to read it (and restore it, which needs
// edit on the library itself).
func (s *Service) Authorize(ctx context.Context, a Actor, t Target, need Need) (Grant, error) {
	lib, err := s.libraryOf(ctx, t)
	if errors.Is(err, pgx.ErrNoRows) {
		return Grant{}, ErrNotFound
	}
	if err != nil {
		return Grant{}, err
	}
	row, err := s.q.RefLibraryAccess(ctx, store.RefLibraryAccessParams{UserID: a.ID, LibraryID: lib})
	if errors.Is(err, pgx.ErrNoRows) {
		return Grant{}, ErrNotFound
	}
	if err != nil {
		return Grant{}, err
	}
	g := Grant{Library: row.ID, UID: row.Uid, Right: rights(row.Role, a.Guest)}
	if row.TeamID != nil {
		g.Team = *row.TeamID
	}
	if g.Right == 0 {
		return Grant{}, ErrNotFound
	}
	if !g.Can(need) {
		return Grant{}, ErrForbidden
	}
	return g, nil
}

// libraryOf is the library a target belongs to.
func (s *Service) libraryOf(ctx context.Context, t Target) (int64, error) {
	switch t.Kind {
	case OnLibrary:
		return t.ID, nil
	case OnItem:
		r, err := s.q.RefItemLibrary(ctx, t.ID)
		return r.LibraryID, err
	case OnCollection:
		return s.q.RefCollectionLibrary(ctx, t.ID)
	case OnNote:
		return s.q.RefNoteLibrary(ctx, t.ID)
	case OnFile:
		return s.q.RefFileLibrary(ctx, t.ID)
	}
	return 0, pgx.ErrNoRows
}
