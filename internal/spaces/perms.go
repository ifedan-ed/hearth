package spaces

import (
	"context"

	"hearth/internal/acl"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Permissions as SharePoint's, kept small (docs/spaces.md, "Permissions"),
// on Hearth's one rights model (internal/acl):
// a space has a scope of grants; a library, list, page or list item uses its
// parent's scope until an owner breaks inheritance, which copies the
// parent's grants into a scope of its own that is then changed alone.

// Object names something whose permissions are read or set.
type Object struct {
	Kind string `json:"kind" enum:"space,library,list,page,item"`
	ID   int64  `json:"id"`
	// ListID is an item's list.
	ListID int64 `json:"listId,omitempty"`
}

// Permissions of one object as its owners see them.
type Permissions struct {
	Object   Object      `json:"object"`
	Inherits bool        `json:"inherits"`
	Grants   []acl.Grant `json:"grants"`
}

// target is an object's own scope (nil: inherits) and its parents' (an
// item's list), and how to set its own.
type target struct {
	own     *int64
	parents []*int64
	set     func(scope *int64) error
}

func (t target) level(a access) acl.Level { return a.at(append([]*int64{t.own}, t.parents...)...) }

// effective is the scope that decides now: its own, else the first
// parent's that is set, else the space's.
func (t target) effective(a access) int64 {
	for _, sc := range append([]*int64{t.own}, t.parents...) {
		if sc != nil {
			return *sc
		}
	}
	return a.space.ScopeID
}

func (s *Service) target(ctx context.Context, q *store.Queries, a access, o Object) (target, error) {
	space := a.space.ID
	notFound := func(err error) error {
		if db.NotFound(err) {
			return fault.NotFound
		}
		return err
	}
	switch o.Kind {
	case "space":
		if o.ID != space {
			return target{}, fault.NotFound
		}
		sc := a.space.ScopeID
		return target{own: &sc}, nil
	case "library":
		l, err := q.GetLibrary(ctx, store.GetLibraryParams{ID: o.ID, SpaceID: space})
		if err != nil {
			return target{}, notFound(err)
		}
		return target{own: l.ScopeID, set: func(sc *int64) error {
			return q.SetLibraryScope(ctx, store.SetLibraryScopeParams{ID: o.ID, SpaceID: space, ScopeID: sc})
		}}, nil
	case "list":
		l, err := q.GetSpaceTable(ctx, store.GetSpaceTableParams{ID: o.ID, SpaceID: &space})
		if err != nil {
			return target{}, notFound(err)
		}
		return target{own: l.ScopeID, set: func(sc *int64) error {
			return q.SetTableScope(ctx, store.SetTableScopeParams{ID: l.ID, ScopeID: sc})
		}}, nil
	case "page":
		p, err := q.GetPage(ctx, store.GetPageParams{ID: o.ID, SpaceID: space})
		if err != nil {
			return target{}, notFound(err)
		}
		return target{own: p.ScopeID, set: func(sc *int64) error {
			return q.SetPageScope(ctx, store.SetPageScopeParams{ID: o.ID, SpaceID: space, ScopeID: sc})
		}}, nil
	case "item":
		l, err := q.GetSpaceTable(ctx, store.GetSpaceTableParams{ID: o.ListID, SpaceID: &space})
		if err != nil {
			return target{}, notFound(err)
		}
		it, err := q.GetRow(ctx, store.GetRowParams{ID: o.ID, TableID: l.ID})
		if err != nil {
			return target{}, notFound(err)
		}
		return target{own: it.ScopeID, parents: []*int64{l.ScopeID}, set: func(sc *int64) error {
			return q.SetRowScope(ctx, store.SetRowScopeParams{ID: o.ID, TableID: l.ID, ScopeID: sc})
		}}, nil
	}
	return target{}, fault.Invalid("object_kind", "Unknown kind")
}

// Permissions reads an object's grants (full control on it).
func (s *Service) Permissions(ctx context.Context, actor Actor, spaceID int64, o Object) (Permissions, error) {
	q := store.New(s.pool)
	a, err := s.open(ctx, q, actor, spaceID)
	if err != nil {
		return Permissions{}, err
	}
	t, err := s.target(ctx, q, a, o)
	if err != nil {
		return Permissions{}, err
	}
	if err := acl.Need(t.level(a), acl.Full); err != nil {
		return Permissions{}, err
	}
	return s.permissionsOf(ctx, q, a, o, t)
}

func (s *Service) permissionsOf(ctx context.Context, q *store.Queries, a access, o Object, t target) (Permissions, error) {
	grants, err := acl.Grants(ctx, q, t.effective(a))
	if err != nil {
		return Permissions{}, err
	}
	return Permissions{Object: o, Inherits: o.Kind != "space" && t.own == nil, Grants: grants}, nil
}

// SetPermissions changes an object's permissions (full control on it):
// inherit again (its own scope is removed), or keep exactly these grants
// in its own scope (made from the parent's when inheritance breaks). Some
// grant must keep full control, so nobody locks the owners out. before is
// the list the manager was shown (nil: not said): what others changed in
// the object's own scope since stays (acl.Merged).
func (s *Service) SetPermissions(ctx context.Context, actor Actor, spaceID int64, o Object, inherit bool, before, grants []acl.Grant) (Permissions, error) {
	var out Permissions
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		a, err := s.open(ctx, q, actor, spaceID)
		if err != nil {
			return err
		}
		t, err := s.target(ctx, q, a, o)
		if err != nil {
			return err
		}
		if err := acl.Need(t.level(a), acl.Full); err != nil {
			return err
		}
		if inherit {
			if o.Kind == "space" {
				return fault.Invalid("inherit", "A space has nothing to inherit from")
			}
			if t.own != nil {
				if err := t.set(nil); err != nil {
					return err
				}
				if err := acl.DeleteScope(ctx, q, *t.own, &spaceID); err != nil {
					return err
				}
				t.own = nil
			}
			out, err = s.permissionsOf(ctx, q, a, o, t)
			return err
		}
		scope := t.own
		if scope == nil {
			id, err := acl.NewScope(ctx, q, &spaceID)
			if err != nil {
				return err
			}
			scope = &id
			if err := t.set(scope); err != nil {
				return err
			}
			t.own = scope
		} else if grants, err = acl.Merged(ctx, q, *scope, before, grants); err != nil {
			return err
		}
		if err := acl.SetGrants(ctx, q, *scope, grants); err != nil {
			return err
		}
		out, err = s.permissionsOf(ctx, q, a, o, t)
		return err
	})
	if err == nil {
		// Libraries in Files follow permissions.
		s.files.Invalidate()
	}
	return out, err
}
