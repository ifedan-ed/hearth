package tables

import (
	"context"

	"hearth/internal/acl"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// The Tables app's own side: a person's tables (no space), each with an
// acl scope where its maker has full control and whoever they share it
// with has what they gave. A space's lists are reached here too, by id,
// through Spaces' rules (SpaceAccess), so one grid serves both.

// Open is the engine's Open for any table by id, as actor: a person's
// table through its scope, a space's list through Spaces. Someone who
// reaches nothing of it does not learn it exists.
func (s *Service) Open(actor Actor, id int64) Open {
	return func(ctx context.Context, q *store.Queries) (store.TblTable, Access, error) {
		t, err := q.GetTable(ctx, id)
		if db.NotFound(err) {
			return t, Access{}, fault.NotFound
		}
		if err != nil {
			return t, Access{}, err
		}
		if t.SpaceID != nil {
			if s.spaces == nil {
				return t, Access{}, fault.NotFound
			}
			a, err := s.spaces.TableAccess(ctx, q, actor, t)
			return t, a, err
		}
		a := Access{Actor: actor}
		if t.ScopeID != nil {
			lv, err := acl.Levels(ctx, q, acl.Subject{ID: actor.ID, Guest: actor.Guest}, []int64{*t.ScopeID})
			if err != nil {
				return t, a, err
			}
			a.Level = lv[*t.ScopeID]
		}
		if a.Level == acl.None {
			return t, a, fault.NotFound
		}
		return t, a, nil
	}
}

// Create makes a person's table from a template; its maker has full
// control. Guests make none (they only see what is shared with them).
func (s *Service) Create(ctx context.Context, actor Actor, e TableEdit) (Table, error) {
	if actor.Guest {
		return Table{}, fault.Forbidden
	}
	var out Table
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		t, err := s.createIn(ctx, q, actor, e)
		out = Out(t, acl.Full)
		return err
	})
	return out, err
}

// CreateIn makes a person's table in q's transaction, for a home that
// makes a table together with something of its own (a form and its
// answers, internal/forms). A title the person already has is numbered
// ("Survey (2)") rather than refused, so the other thing's name stays
// free.
func (s *Service) CreateIn(ctx context.Context, q *store.Queries, actor Actor, e TableEdit) (store.TblTable, error) {
	if actor.Guest {
		return store.TblTable{}, fault.Forbidden
	}
	titles, err := q.OwnTableTitles(ctx, &actor.ID)
	if err != nil {
		return store.TblTable{}, err
	}
	taken := make(map[string]bool, len(titles))
	for _, t := range titles {
		taken[t] = true
	}
	e.Title = uniqueTitle(e.Title, taken)
	return s.createIn(ctx, q, actor, e)
}

// createIn makes a person's table in q's transaction (an import makes its
// table in the transaction that fills it).
func (s *Service) createIn(ctx context.Context, q *store.Queries, actor Actor, e TableEdit) (store.TblTable, error) {
	scope, err := acl.NewScope(ctx, q, nil)
	if err != nil {
		return store.TblTable{}, err
	}
	if err := acl.Give(ctx, q, scope, "user", actor.ID, acl.Full); err != nil {
		return store.TblTable{}, err
	}
	return s.Make(ctx, q, Home{OwnerID: &actor.ID, ScopeID: &scope}, e)
}

// Get is a table as one sees it.
func (s *Service) Get(ctx context.Context, open Open) (Table, error) {
	q := store.New(s.pool)
	t, a, err := open(ctx, q)
	if err == nil {
		err = reaches(ctx, q, t, a)
	}
	if err != nil {
		return Table{}, err
	}
	return Out(t, a.Level), nil
}

// Mine are the tables of no space one reaches: one's own and those shared
// with one, newest change first.
func (s *Service) Mine(ctx context.Context, actor Actor) ([]Table, error) {
	rows, err := store.New(s.pool).ReadableTables(ctx, store.ReadableTablesParams{UserID: actor.ID, Guest: actor.Guest})
	if err != nil {
		return nil, err
	}
	out := make([]Table, len(rows))
	for i, r := range rows {
		out[i] = Out(store.TblTable{ID: r.ID, SpaceID: r.SpaceID, Title: r.Title, Description: r.Description, Template: r.Template,
			ScopeID: r.ScopeID, ItemRead: r.ItemRead, ItemEdit: r.ItemEdit, AllowSubmit: r.AllowSubmit, ContentApproval: r.ContentApproval,
			Form: r.Form, CreatedAt: r.CreatedAt, OwnerID: r.OwnerID, Icon: r.Icon, RowCount: r.RowCount, ModifiedAt: r.ModifiedAt},
			acl.Level(r.Level))
	}
	return out, nil
}

// Grants are who reaches a person's table, and how (full control on it).
// A space's list is shared through Spaces' permissions instead.
func (s *Service) Grants(ctx context.Context, open Open) ([]acl.Grant, error) {
	q := store.New(s.pool)
	t, a, err := open(ctx, q)
	if err != nil {
		return nil, err
	}
	scope, err := ownScope(t, a)
	if err != nil {
		return nil, err
	}
	return acl.Grants(ctx, q, scope)
}

// SetGrants replaces who reaches a person's table (full control; someone
// keeps full control).
func (s *Service) SetGrants(ctx context.Context, open Open, grants []acl.Grant) error {
	return s.ChangeGrants(ctx, open, nil, grants)
}

// ChangeGrants is SetGrants for a manager who was shown before: what
// others changed since stays (acl.Merged).
func (s *Service) ChangeGrants(ctx context.Context, open Open, before, grants []acl.Grant) error {
	var table int64
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		t, a, err := open(ctx, q)
		if err != nil {
			return err
		}
		table = t.ID
		scope, err := ownScope(t, a)
		if err != nil {
			return err
		}
		if grants, err = acl.Merged(ctx, q, scope, before, grants); err != nil {
			return err
		}
		return acl.SetGrants(ctx, q, scope, grants)
	})
	if err == nil {
		// Who has it open sees at once what they may still do with it.
		s.tellWatchers(ctx, Change{Table: table})
	}
	return err
}

func ownScope(t store.TblTable, a Access) (int64, error) {
	if err := acl.Need(a.Level, acl.Full); err != nil {
		return 0, err
	}
	if t.SpaceID != nil || t.ScopeID == nil {
		return 0, fault.Conflict("space_list", "A space's list is shared from the space")
	}
	return *t.ScopeID, nil
}

// ForgetUser deletes a person's own tables, with their rows and scopes,
// before their account goes (users.OnDelete). Their rows in others'
// tables stay, made by nobody.
func (s *Service) ForgetUser(ctx context.Context, userID int64) error {
	return db.InTx(ctx, s.pool, func(q *store.Queries) error {
		owned, err := q.OwnedTables(ctx, &userID)
		if err != nil {
			return err
		}
		for _, t := range owned {
			if err := q.DeleteTable(ctx, t.ID); err != nil {
				return err
			}
			if t.ScopeID != nil {
				if err := acl.DeleteScope(ctx, q, *t.ScopeID, nil); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
