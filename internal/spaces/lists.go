package spaces

import (
	"context"
	"time"

	"hearth/internal/acl"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/tables"
	"hearth/internal/tables/cols"
)

// A space's lists are tables of the rows engine (internal/tables) that
// belong to the space (phase 8a, "One engine, not two"). Spaces decides who
// reaches them (the space's scopes, a list's own, an item's own until
// Spaces' step S7) and adds what is Spaces' own: content approval asked of
// the space's people, sign-offs and alerts. Every rule of rows, columns
// and views is the engine's; these are its thin callers, so the list
// routes, page blocks and the Copilot's save_list_item keep working.

// ListEdit makes or changes a list.
type ListEdit = tables.TableEdit

// The Spaces routes' shapes of the engine's answers, as they were before
// the engine moved out, so every caller of the list routes keeps working:
// a list's info (its row count as items), a page of items with Spaces'
// views (filters that all hold), a form.

// Item is one list item: a row of the engine.
type Item = tables.Row

// ItemVersion is an earlier state of an item.
type ItemVersion = tables.RowVersion

// ListInfo is a list in a space's contents.
type ListInfo struct {
	ID              int64       `json:"id"`
	Title           string      `json:"title"`
	Description     string      `json:"description"`
	Template        string      `json:"template"`
	ItemRead        string      `json:"itemRead" enum:"all,own"`
	ItemEdit        string      `json:"itemEdit" enum:"all,own"`
	AllowSubmit     bool        `json:"allowSubmit"`
	ContentApproval bool        `json:"contentApproval"`
	Form            tables.Form `json:"form"`
	Items           int64       `json:"items"`
	Unique          bool        `json:"unique"`
	Level           string      `json:"level" enum:"none,read,edit,full"`
	CreatedAt       time.Time   `json:"createdAt"`
}

func listInfo(t tables.Table) ListInfo {
	return ListInfo{ID: t.ID, Title: t.Title, Description: t.Description, Template: t.Template, ItemRead: t.ItemRead, ItemEdit: t.ItemEdit,
		AllowSubmit: t.AllowSubmit, ContentApproval: t.ContentApproval, Form: t.Form, Items: t.Rows, Unique: t.Unique, Level: t.Level,
		CreatedAt: t.CreatedAt}
}

// ListPage is a list as a view shows it: the list, its columns and views,
// one window of items and the names they mention.
type ListPage struct {
	List    ListInfo      `json:"list"`
	Columns []cols.Column `json:"columns"`
	Views   []SpaceView   `json:"views"`
	ViewID  int64         `json:"viewId,omitempty"`
	Items   []Item        `json:"items"`
	// Total is counted for the first window only (Counted).
	Total   int64 `json:"total"`
	Counted bool  `json:"counted"`
	// Next is where the window after this one starts (ItemQuery.After).
	Next    string                       `json:"next,omitempty"`
	People  map[string]string            `json:"people"`
	Lookups map[string]map[string]string `json:"lookups"`
	CanAdd  bool                         `json:"canAdd"`
}

// ItemQuery picks a window of a list's items; Filters and Sort, when
// set, replace the view's (a page block, a search).
type ItemQuery struct {
	ViewID  int64
	Q       string
	Offset  int
	After   string
	Limit   int
	Filters []cols.Filter
	Sort    []cols.Sort
}

func (iq ItemQuery) query() tables.Query {
	q := tables.Query{ViewID: iq.ViewID, Q: iq.Q, Offset: iq.Offset, After: iq.After, Limit: iq.Limit, Sort: iq.Sort}
	if iq.Filters != nil {
		q.Where = &tables.Where{Match: "all", Filters: iq.Filters}
	}
	return q
}

func listPage(p tables.RowsPage) ListPage {
	views := make([]SpaceView, len(p.Views))
	for i, v := range p.Views {
		views[i] = fromTableView(v)
	}
	return ListPage{List: listInfo(p.Table), Columns: p.Columns, Views: views, ViewID: p.ViewID, Items: p.Rows, Total: p.Total,
		Counted: p.Counted, Next: p.Next, People: p.People, Lookups: p.Lookups, CanAdd: p.CanAdd}
}

// FormView is what someone filling in a list's form sees.
type FormView struct {
	List    ListInfo                     `json:"list"`
	Columns []cols.Column                `json:"columns"`
	CanAdd  bool                         `json:"canAdd"`
	Lookups map[string]map[string]string `json:"lookups"`
}

// tableAccess is what someone with space access a may do in a space's
// table: the table's level (its own scope or the space's), the item scopes
// they may read, and Spaces' hooks on every write.
func (s *Service) tableAccess(a access, t store.TblTable) tables.Access {
	var rowScopes []int64
	for _, sc := range a.readableScopes() {
		if sc != a.space.ScopeID && (t.ScopeID == nil || sc != *t.ScopeID) {
			rowScopes = append(rowScopes, sc)
		}
	}
	return tables.Access{Actor: tables.Actor(a.actor), Level: a.at(t.ScopeID), RowScopes: rowScopes,
		RowLevel: func(scope int64) acl.Level { return a.levels[scope] }, Hooks: listHooks{s: s, a: a, hearers: map[int64]tables.Access{}}}
}

// TableAccess answers the Tables app for a space's table (tables.SpaceAccess).
func (s *Service) TableAccess(ctx context.Context, q *store.Queries, actor tables.Actor, t store.TblTable) (tables.Access, error) {
	if t.SpaceID == nil {
		return tables.Access{}, fault.NotFound
	}
	a, err := s.open(ctx, q, Actor(actor), *t.SpaceID)
	if err != nil {
		return tables.Access{}, err
	}
	return s.tableAccess(a, t), nil
}

// openList is the engine's Open for a list of a space.
func (s *Service) openList(actor Actor, spaceID, listID int64) tables.Open {
	return func(ctx context.Context, q *store.Queries) (store.TblTable, tables.Access, error) {
		a, t, err := s.list(ctx, q, actor, spaceID, listID)
		if err != nil {
			return t, tables.Access{}, err
		}
		return t, s.tableAccess(a, t), nil
	}
}

func (s *Service) list(ctx context.Context, q *store.Queries, actor Actor, spaceID, id int64) (access, store.TblTable, error) {
	a, err := s.open(ctx, q, actor, spaceID)
	if err != nil {
		return access{}, store.TblTable{}, err
	}
	t, err := q.GetSpaceTable(ctx, store.GetSpaceTableParams{ID: id, SpaceID: &spaceID})
	if db.NotFound(err) {
		return access{}, t, fault.NotFound
	}
	return a, t, err
}

// CreateList makes a list from a template (full control).
func (s *Service) CreateList(ctx context.Context, actor Actor, spaceID int64, e ListEdit) (ListInfo, error) {
	var out ListInfo
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		a, err := s.open(ctx, q, actor, spaceID)
		if err != nil {
			return err
		}
		if err := acl.Need(a.at(), acl.Full); err != nil {
			return err
		}
		t, err := s.tables.Make(ctx, q, tables.Home{SpaceID: &spaceID}, e)
		if err != nil {
			return err
		}
		out = listInfo(tables.Out(t, a.at()))
		return nil
	})
	return out, err
}

// UpdateList changes a list's settings (full control).
func (s *Service) UpdateList(ctx context.Context, actor Actor, spaceID, id int64, e ListEdit) (ListInfo, error) {
	t, err := s.tables.Change(ctx, s.openList(actor, spaceID, id), e)
	return listInfo(t), err
}

// DeleteList removes a list and its items (full control).
func (s *Service) DeleteList(ctx context.Context, actor Actor, spaceID, id int64) error {
	return s.tables.Delete(ctx, s.openList(actor, spaceID, id))
}

// Items is a window of a list's items through a view.
func (s *Service) Items(ctx context.Context, actor Actor, spaceID, listID int64, iq ItemQuery) (ListPage, error) {
	p, err := s.tables.Rows(ctx, s.openList(actor, spaceID, listID), iq.query())
	if err != nil {
		return ListPage{}, err
	}
	return listPage(p), nil
}

// Item is one item with its permissions.
func (s *Service) Item(ctx context.Context, actor Actor, spaceID, listID, id int64) (Item, error) {
	return s.tables.Row(ctx, s.openList(actor, spaceID, listID), id)
}

// CreateItem adds an item (editors; anyone who reads a list that takes
// submissions).
func (s *Service) CreateItem(ctx context.Context, actor Actor, spaceID, listID int64, data map[string]any) (Item, error) {
	return s.tables.AddRow(ctx, s.openList(actor, spaceID, listID), data)
}

// UpdateItem changes an item's values over the version read (0:
// overwrite).
func (s *Service) UpdateItem(ctx context.Context, actor Actor, spaceID, listID, id int64, version int32, data map[string]any) (Item, error) {
	return s.tables.ChangeRow(ctx, s.openList(actor, spaceID, listID), id, version, data)
}

// DeleteItem removes an item (as one who may edit it).
func (s *Service) DeleteItem(ctx context.Context, actor Actor, spaceID, listID, id int64) error {
	return s.tables.DeleteRow(ctx, s.openList(actor, spaceID, listID), id)
}

// ItemVersions lists an item's earlier versions, newest first (editors of
// it).
func (s *Service) ItemVersions(ctx context.Context, actor Actor, spaceID, listID, id int64) ([]ItemVersion, error) {
	return s.tables.RowVersions(ctx, s.openList(actor, spaceID, listID), id)
}

// Form is a list's form: the columns it asks for, in order; a lookup
// question offers the looked-up list's items one can read.
func (s *Service) Form(ctx context.Context, actor Actor, spaceID, listID int64) (FormView, error) {
	f, err := s.tables.Form(ctx, s.openList(actor, spaceID, listID), func(table int64) tables.Open { return s.openList(actor, spaceID, table) })
	return FormView{List: listInfo(f.Table), Columns: f.Columns, CanAdd: f.CanAdd, Lookups: f.Lookups}, err
}

// listHooks are Spaces' part of every write to a list: content approval
// asked of the list's owners, a pending approval withdrawn when its item
// changes again (an owner's change approves it) or goes, and a line for everyone with an alert on it who
// may see the item.
type listHooks struct {
	s *Service
	a access
	// hearers is what the people with an alert may do in the list.
	hearers map[int64]tables.Access
}

func (h listHooks) RowWritten(ctx context.Context, q *store.Queries, t store.TblTable, _ tables.Access, w tables.Write) (func(), error) {
	s, a := h.s, h.a
	var after func()
	if w.Kind != "add" && (w.Pending || w.Approved || w.Kind == "delete") {
		if err := q.CancelApprovalsFor(ctx, store.CancelApprovalsForParams{Target: "item", TargetID: w.Row.ID}); err != nil {
			return nil, err
		}
	}
	if w.Pending {
		// Asked of those who may decide: an item with permissions of its
		// own is its own owners', not the list's.
		scope := t.ScopeID
		if w.Row.ScopeID != nil {
			scope = w.Row.ScopeID
		}
		var err error
		if after, err = s.askContentApproval(ctx, q, a, "item", w.Row.ID, t.ID, scope, titleOf(w.Values, t.Title), nil); err != nil {
			return nil, err
		}
	}
	line := map[string]string{"add": "added " + titleOf(w.Values, "an item") + " to ", "change": "changed " + titleOf(w.Values, "an item") + " in ",
		"delete": "deleted " + titleOf(w.Values, "an item") + " from "}[w.Kind]
	s.alert(ctx, q, &t.ID, nil, a.actor, line+t.Title, s.itemHearers(ctx, q, t, w.Row, h.hearers))
	return after, nil
}

func titleOf(vals map[string]any, fallback string) string {
	if t, ok := vals["title"].(string); ok && t != "" {
		return t
	}
	return fallback
}
