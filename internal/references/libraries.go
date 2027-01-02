package references

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/lookback"
)

// Library is a library as the person sees it.
type Library struct {
	ID int64 `json:"id"`
	// Name: "My library", or the team's name.
	Name string `json:"name"`
	// Team is the team's id; 0 for the person's own.
	Team int64 `json:"team,omitempty"`
	// Can: read, edit or delete (the person's right there).
	Can   string `json:"can" enum:"read,edit,delete"`
	Items int64  `json:"items"`
}

func needName(n Need) string {
	switch n {
	case NeedDelete:
		return "delete"
	case NeedEdit:
		return "edit"
	}
	return "read"
}

// Libraries lists the person's libraries: their own first (made on first
// use), then each of their teams' (made when first seen), by name.
func (s *Service) Libraries(ctx context.Context, a Actor) ([]Library, error) {
	// (A copy for looking back shows the libraries there were.)
	if _, err := s.q.RefPersonalLibrary(ctx, store.RefPersonalLibraryParams{OwnerID: &a.ID, Uid: newUID()}); err != nil && !lookback.Refused(err) {
		return nil, err
	}
	if err := s.q.RefEnsureTeamLibraries(ctx, a.ID); err != nil && !lookback.Refused(err) {
		return nil, err
	}
	rows, err := s.q.RefLibrariesOf(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	out := make([]Library, 0, len(rows))
	for _, r := range rows {
		l := Library{ID: r.ID, Name: r.TeamName, Items: r.Items, Can: needName(rights(r.Role, a.Guest))}
		if r.TeamID != nil {
			l.Team = *r.TeamID
		} else {
			l.Name = "My library"
		}
		out = append(out, l)
	}
	return out, nil
}

// libraryIDs is every library the person can read.
func (s *Service) libraryIDs(ctx context.Context, a Actor) ([]int64, error) {
	libs, err := s.Libraries(ctx, a)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(libs))
	for i, l := range libs {
		ids[i] = l.ID
	}
	return ids, nil
}

// Collection is a collection of a library, with its parent and how many
// records are in it (not those under it).
type Collection struct {
	ID     int64  `json:"id"`
	Parent int64  `json:"parent,omitempty"`
	Name   string `json:"name"`
	Items  int64  `json:"items"`
}

// Collections lists a library's collections by name (the screen builds
// the tree from Parent).
func (s *Service) Collections(ctx context.Context, g Grant) ([]Collection, error) {
	groups, err := s.collections(ctx, []int64{g.Library})
	return groups[g.Library], err
}

// TreeLibrary is a library with its collections, as shown in a document.
type TreeLibrary struct {
	Library
	Collections []Collection `json:"collections"`
}

// Tree reads the picker in two batches, independent of how many
// team libraries the person can see. Tags are only used by the full
// library screen.
func (s *Service) Tree(ctx context.Context, a Actor) ([]TreeLibrary, error) {
	libs, err := s.Libraries(ctx, a)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(libs))
	for i, l := range libs {
		ids[i] = l.ID
	}
	groups, err := s.collections(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]TreeLibrary, len(libs))
	for i, l := range libs {
		out[i] = TreeLibrary{Library: l, Collections: groups[l.ID]}
	}
	return out, nil
}

// collections groups one ordered result by readable library. A library
// with no collections still has an empty list in the response.
func (s *Service) collections(ctx context.Context, ids []int64) (map[int64][]Collection, error) {
	rows, err := s.q.RefCollections(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[int64][]Collection, len(ids))
	for _, id := range ids {
		out[id] = []Collection{}
	}
	for _, r := range rows {
		c := Collection{ID: r.ID, Name: r.Name, Items: r.Items}
		if r.ParentID != nil {
			c.Parent = *r.ParentID
		}
		out[r.LibraryID] = append(out[r.LibraryID], c)
	}
	return out, nil
}

// CollectionEdit makes or changes a collection.
type CollectionEdit struct {
	Name string `json:"name" minLength:"1" maxLength:"200"`
	// Parent: the collection it goes under (0: the top).
	Parent int64 `json:"parent,omitempty"`
}

// checkCollection refuses a collection that is not the library's (0, no
// collection, passes). Every way of putting records into a collection
// asks it first: the statement that adds them checks the records'
// library, not the collection's.
func (s *Service) checkCollection(ctx context.Context, g Grant, c int64) error {
	if c == 0 {
		return nil
	}
	if lib, err := s.q.RefCollectionLibrary(ctx, c); err != nil || lib != g.Library {
		return fault.Invalid("references_collection", "The collection is not in this library")
	}
	return nil
}

// checkParent refuses a parent that is not the library's, or is self or
// under it. To move one (self), q holds the library's lock.
func (s *Service) checkParent(ctx context.Context, q *store.Queries, g Grant, self, parent int64) error {
	if parent == 0 {
		return nil
	}
	lib, err := q.RefCollectionLibrary(ctx, parent)
	if err != nil || lib != g.Library {
		return fault.Invalid("references_collection", "The collection is not in this library")
	}
	if self == 0 {
		return nil
	}
	up, err := q.RefCollectionAncestors(ctx, parent)
	if err != nil {
		return err
	}
	if slices.Contains(up, self) {
		return fault.Invalid("references_cycle", "A collection cannot go inside itself")
	}
	return nil
}

func cleanName(n string) (string, error) {
	n = strings.Join(strings.Fields(n), " ")
	if n == "" || len([]rune(n)) > 200 {
		return "", fault.Invalid("references_name", "Use 1 to 200 characters")
	}
	return n, nil
}

// CreateCollection makes a collection.
func (s *Service) CreateCollection(ctx context.Context, g Grant, in CollectionEdit) (Collection, error) {
	name, err := cleanName(in.Name)
	if err != nil {
		return Collection{}, err
	}
	if err := s.checkParent(ctx, s.q, g, 0, in.Parent); err != nil {
		return Collection{}, err
	}
	p := store.RefCreateCollectionParams{LibraryID: g.Library, Name: name}
	if in.Parent > 0 {
		p.ParentID = &in.Parent
	}
	id, err := s.q.RefCreateCollection(ctx, p)
	return Collection{ID: id, Parent: in.Parent, Name: name}, err
}

// UpdateCollection renames or moves a collection. Moves in one library go
// one after another: two at once could each put the other's collection
// under its own, and neither would be in the tree any more.
func (s *Service) UpdateCollection(ctx context.Context, g Grant, id int64, in CollectionEdit) error {
	name, err := cleanName(in.Name)
	if err != nil {
		return err
	}
	p := store.RefUpdateCollectionParams{ID: id, Name: name}
	if in.Parent > 0 {
		p.ParentID = &in.Parent
	}
	return s.addTx(ctx, g.Library, func(q *store.Queries) error {
		if err := s.checkParent(ctx, q, g, id, in.Parent); err != nil {
			return err
		}
		return q.RefUpdateCollection(ctx, p)
	})
}

// DeleteCollection deletes a collection and those under it; their
// records stay in the library.
func (s *Service) DeleteCollection(ctx context.Context, id int64) error {
	return s.q.RefDeleteCollection(ctx, id)
}

// collectionPath finds or makes the collection at a path of names (an
// import's collections), returning the last one's id.
func (s *Service) collectionPath(ctx context.Context, q *store.Queries, lib int64, path []string) (int64, error) {
	var parent *int64
	var id int64
	for _, name := range path {
		name, err := cleanName(name)
		if err != nil {
			continue
		}
		got, err := q.RefCollectionByName(ctx, store.RefCollectionByNameParams{LibraryID: lib, ParentID: parent, Name: name})
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			if got, err = q.RefCreateCollection(ctx, store.RefCreateCollectionParams{LibraryID: lib, ParentID: parent, Name: name}); err != nil {
				return 0, err
			}
		case err != nil:
			return 0, err
		}
		id = got
		parent = &got
	}
	return id, nil
}
