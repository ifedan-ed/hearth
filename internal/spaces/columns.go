package spaces

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"hearth/internal/acl"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/tables"
	"hearth/internal/tables/cols"
)

// Columns and views of document libraries: a file's values are kept by
// Spaces (space_doc_meta) under columns of the same kinds as a table's
// (internal/tables/cols), checked by the engine's own checker. A list's
// columns and views are the engine's; the shared routes
// (/spaces/{id}/columns, /spaces/{id}/views) send those there, finding
// which is which by id (one id sequence each for both: migration 00078).

// NewColumn is a column to make in a list or a library.
type NewColumn struct {
	ListID    int64               `json:"listId,omitempty"`
	LibraryID int64               `json:"libraryId,omitempty"`
	Title     string              `json:"title" maxLength:"100"`
	Kind      string              `json:"kind" enum:"text,note,number,currency,boolean,date,datetime,choice,multichoice,person,lookup,url,email,phone,rating,calculated"`
	Required  bool                `json:"required,omitempty"`
	Settings  cols.ColumnSettings `json:"settings,omitempty"`
}

// ColumnEdit changes a column; its kind stays.
type ColumnEdit = tables.ColumnEdit

// library loads a library of the space one has access to.
func library(ctx context.Context, q *store.Queries, a access, id int64) (store.SpaceLibrary, error) {
	l, err := q.GetLibrary(ctx, store.GetLibraryParams{ID: id, SpaceID: a.space.ID})
	if db.NotFound(err) {
		return l, fault.NotFound
	}
	return l, err
}

// libColumns are a library's columns in their order.
func libColumns(ctx context.Context, q *store.Queries, lib int64) ([]cols.Column, error) {
	rows, err := q.ListColumns(ctx, lib)
	if err != nil {
		return nil, err
	}
	out := make([]cols.Column, len(rows))
	for i, r := range rows {
		out[i] = cols.New(r.ID, r.Key, r.Title, r.Kind, r.Required, r.Settings, r.Position)
	}
	return out, nil
}

// spaceLookups: a library's lookup column shows a list of the same space
// that the person can read. now is the column's setting so far, which
// stays as it is whoever changes the rest.
func spaceLookups(ctx context.Context, q *store.Queries, a access, now cols.ColumnSettings) cols.LookupCheck {
	return func(id int64, column string) error {
		if id == now.LookupListID && column == now.LookupColumn {
			return nil
		}
		t, err := q.GetSpaceTable(ctx, store.GetSpaceTableParams{ID: id, SpaceID: &a.space.ID})
		if err != nil || a.at(t.ScopeID) < acl.Read {
			return fault.Invalid("column_lookup", "Pick a list of this space")
		}
		if column == "title" {
			return nil
		}
		have, err := tables.Columns(ctx, q, t.ID)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(have, func(c cols.Column) bool { return c.Key == column && c.Kind != "calculated" }) {
			return fault.Invalid("column_lookup", "Pick a column of that list")
		}
		return nil
	}
}

// CreateColumn adds a column to a list or library (full control).
func (s *Service) CreateColumn(ctx context.Context, actor Actor, spaceID int64, n NewColumn) (cols.Column, error) {
	switch {
	case n.ListID != 0 && n.LibraryID == 0:
		return s.tables.AddColumn(ctx, s.openList(actor, spaceID, n.ListID),
			tables.TableColumn{Title: n.Title, Kind: n.Kind, Required: n.Required, Settings: n.Settings})
	case n.LibraryID == 0 || n.ListID != 0:
		return cols.Column{}, fault.Invalid("column_owner", "Name a list or a library")
	}
	var out cols.Column
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		a, err := s.open(ctx, q, actor, spaceID)
		if err != nil {
			return err
		}
		lib, err := library(ctx, q, a, n.LibraryID)
		if err != nil {
			return err
		}
		if err := acl.Need(a.at(lib.ScopeID), acl.Full); err != nil {
			return err
		}
		if !slices.Contains(cols.Kinds, n.Kind) {
			return fault.Invalid("column_kind", "Unknown kind")
		}
		title, err := cols.Title("column_title", n.Title)
		if err != nil {
			return err
		}
		have, err := libColumns(ctx, q, lib.ID)
		if err != nil {
			return err
		}
		if err := libTitleFree(have, title, 0); err != nil {
			return err
		}
		set, err := cols.CheckSettings(n.Kind, n.Settings, have, 0, spaceLookups(ctx, q, a, cols.ColumnSettings{}))
		if err != nil {
			return err
		}
		key, err := freeLibKey(ctx, q, lib.ID, cols.KeyOf(title))
		if err != nil {
			return err
		}
		raw, _ := json.Marshal(set)
		r, err := q.CreateColumn(ctx, store.CreateColumnParams{LibraryID: lib.ID, Key: key, Title: title, Kind: n.Kind,
			Required: n.Required && n.Kind != "calculated", Settings: raw})
		if err != nil {
			return err
		}
		if err := q.AddColumnToDefaultView(ctx, store.AddColumnToDefaultViewParams{LibraryID: lib.ID, Key: key}); err != nil {
			return err
		}
		out = cols.New(r.ID, r.Key, r.Title, r.Kind, r.Required, r.Settings, r.Position)
		return nil
	})
	return out, err
}

func libTitleFree(have []cols.Column, title string, self int64) error {
	for _, x := range have {
		if x.ID != self && strings.EqualFold(x.Title, title) {
			return fault.Conflict("column_taken", "A column with this name exists")
		}
	}
	return nil
}

func freeLibKey(ctx context.Context, q *store.Queries, lib int64, base string) (string, error) {
	for i := 1; ; i++ {
		key := base
		if i > 1 {
			key = base + "_" + strconv.Itoa(i)
		}
		if cols.Reserved[key] {
			continue
		}
		taken, err := q.ColumnKeyTaken(ctx, store.ColumnKeyTakenParams{LibraryID: lib, Key: key})
		if err != nil || !taken {
			return key, err
		}
	}
}

// UpdateColumn changes a column (full control on its list or library).
func (s *Service) UpdateColumn(ctx context.Context, actor Actor, spaceID, id int64, e ColumnEdit) (cols.Column, error) {
	if t, ok, err := tables.HasColumn(ctx, store.New(s.pool), id); err != nil || ok {
		if err != nil {
			return cols.Column{}, err
		}
		return s.tables.ChangeColumn(ctx, s.openList(actor, spaceID, t), id, e)
	}
	var out cols.Column
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		a, lib, col, err := s.libColumn(ctx, q, actor, spaceID, id)
		if err != nil {
			return err
		}
		if err := acl.Need(a.at(lib.ScopeID), acl.Full); err != nil {
			return err
		}
		title, err := cols.Title("column_title", e.Title)
		if err != nil {
			return err
		}
		have, err := libColumns(ctx, q, lib.ID)
		if err != nil {
			return err
		}
		if err := libTitleFree(have, title, id); err != nil {
			return err
		}
		set, err := cols.CheckSettings(col.Kind, e.Settings, have, id, spaceLookups(ctx, q, a, col.Settings))
		if err != nil {
			return err
		}
		raw, _ := json.Marshal(set)
		if err := q.UpdateColumn(ctx, store.UpdateColumnParams{ID: id, Title: title, Required: e.Required && col.Kind != "calculated",
			Settings: raw, Position: int32(e.Position)}); err != nil {
			return err
		}
		r, err := q.GetColumn(ctx, id)
		out = cols.New(r.ID, r.Key, r.Title, r.Kind, r.Required, r.Settings, r.Position)
		return err
	})
	return out, err
}

// DeleteColumn removes a column and its values (full control).
func (s *Service) DeleteColumn(ctx context.Context, actor Actor, spaceID, id int64) error {
	if t, ok, err := tables.HasColumn(ctx, store.New(s.pool), id); err != nil || ok {
		if err != nil {
			return err
		}
		return s.tables.DeleteColumn(ctx, s.openList(actor, spaceID, t), id)
	}
	return db.InTx(ctx, s.pool, func(q *store.Queries) error {
		a, lib, col, err := s.libColumn(ctx, q, actor, spaceID, id)
		if err != nil {
			return err
		}
		if err := acl.Need(a.at(lib.ScopeID), acl.Full); err != nil {
			return err
		}
		if err := q.DropDocValue(ctx, store.DropDocValueParams{LibraryID: lib.ID, Key: col.Key}); err != nil {
			return err
		}
		if err := q.RemoveColumnFromViews(ctx, store.RemoveColumnFromViewsParams{LibraryID: lib.ID, Key: col.Key}); err != nil {
			return err
		}
		return q.DeleteColumn(ctx, id)
	})
}

func (s *Service) libColumn(ctx context.Context, q *store.Queries, actor Actor, spaceID, id int64) (access, store.SpaceLibrary, cols.Column, error) {
	a, err := s.open(ctx, q, actor, spaceID)
	if err != nil {
		return access{}, store.SpaceLibrary{}, cols.Column{}, err
	}
	r, err := q.GetColumn(ctx, id)
	if db.NotFound(err) {
		return access{}, store.SpaceLibrary{}, cols.Column{}, fault.NotFound
	}
	if err != nil {
		return access{}, store.SpaceLibrary{}, cols.Column{}, err
	}
	lib, err := library(ctx, q, a, r.LibraryID)
	return a, lib, cols.New(r.ID, r.Key, r.Title, r.Kind, r.Required, r.Settings, r.Position), err
}

// ------------------------------------------------------------------ views --

// SpaceView is a saved way of showing a library, or (through the shared
// routes) a list whose view matches every filter.
type SpaceView struct {
	ID        int64         `json:"id"`
	Title     string        `json:"title"`
	Columns   []string      `json:"columns"`
	Filters   []cols.Filter `json:"filters"`
	Sort      []cols.Sort   `json:"sort"`
	GroupBy   string        `json:"groupBy"`
	IsDefault bool          `json:"isDefault"`
}

func viewOut(r store.SpaceView) SpaceView {
	v := SpaceView{ID: r.ID, Title: r.Title, Columns: r.Columns, GroupBy: r.GroupBy, IsDefault: r.IsDefault, Filters: []cols.Filter{}, Sort: []cols.Sort{}}
	_ = json.Unmarshal(r.Filters, &v.Filters)
	_ = json.Unmarshal(r.Sort, &v.Sort)
	if v.Columns == nil {
		v.Columns = []string{}
	}
	return v
}

// fromTableView is a table's view in the shared routes' shape: its
// top-level filters (a list's views made there all match every one).
func fromTableView(v tables.TableView) SpaceView {
	return SpaceView{ID: v.ID, Title: v.Title, Columns: v.Columns, Filters: v.Where.Filters, Sort: v.Sort, GroupBy: v.GroupBy, IsDefault: v.IsDefault}
}

// ViewEdit is a view to make or change in a list or library.
type ViewEdit struct {
	ListID    int64         `json:"listId,omitempty"`
	LibraryID int64         `json:"libraryId,omitempty"`
	Title     string        `json:"title" maxLength:"100"`
	Columns   []string      `json:"columns,omitempty" maxItems:"60"`
	Filters   []cols.Filter `json:"filters,omitempty" maxItems:"20"`
	Sort      []cols.Sort   `json:"sort,omitempty" maxItems:"5"`
	GroupBy   string        `json:"groupBy,omitempty" maxLength:"41"`
	IsDefault bool          `json:"isDefault,omitempty"`
}

func (e ViewEdit) table() tables.TableViewEdit {
	filters := e.Filters
	if filters == nil {
		filters = []cols.Filter{}
	}
	return tables.TableViewEdit{Title: e.Title, Columns: e.Columns, Where: tables.Where{Match: "all", Filters: filters}, Sort: e.Sort,
		GroupBy: e.GroupBy, IsDefault: e.IsDefault}
}

// checkView keeps only columns that exist, and refuses filters, sorts and
// grouping on calculated columns (computed after the query).
func checkView(e *ViewEdit, have []cols.Column) error {
	kinds := cols.KindsOf(cols.LibraryBuiltIns, have)
	var err error
	if e.Title, err = cols.Title("view_title", e.Title); err != nil {
		return err
	}
	e.Columns = cols.Shown(kinds, e.Columns)
	if err := cols.CheckQuery(kinds, e.Filters, e.Sort, e.GroupBy); err != nil {
		return err
	}
	if e.Filters == nil {
		e.Filters = []cols.Filter{}
	}
	if e.Sort == nil {
		e.Sort = []cols.Sort{}
	}
	return nil
}

// SaveView makes a view (id 0) or changes one (full control).
func (s *Service) SaveView(ctx context.Context, actor Actor, spaceID, id int64, e ViewEdit) (SpaceView, error) {
	listID := e.ListID
	if id != 0 {
		t, ok, err := tables.HasView(ctx, store.New(s.pool), id)
		if err != nil {
			return SpaceView{}, err
		}
		listID = 0
		if ok {
			listID = t
		}
	}
	if listID != 0 {
		v, err := s.tables.SaveView(ctx, s.openList(actor, spaceID, listID), id, e.table())
		return fromTableView(v), err
	}
	var out SpaceView
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		a, err := s.open(ctx, q, actor, spaceID)
		if err != nil {
			return err
		}
		libID := e.LibraryID
		if id != 0 {
			r, err := q.GetView(ctx, id)
			if db.NotFound(err) {
				return fault.NotFound
			}
			if err != nil {
				return err
			}
			libID = r.LibraryID
		}
		if libID == 0 {
			return fault.Invalid("column_owner", "Name a list or a library")
		}
		lib, err := library(ctx, q, a, libID)
		if err != nil {
			return err
		}
		if err := acl.Need(a.at(lib.ScopeID), acl.Full); err != nil {
			return err
		}
		have, err := libColumns(ctx, q, lib.ID)
		if err != nil {
			return err
		}
		if err := checkView(&e, have); err != nil {
			return err
		}
		filters, _ := json.Marshal(e.Filters)
		sort, _ := json.Marshal(e.Sort)
		if id == 0 {
			r, err := q.CreateView(ctx, store.CreateViewParams{LibraryID: lib.ID, Title: e.Title, Columns: e.Columns,
				Filters: filters, Sort: sort, GroupBy: e.GroupBy, IsDefault: e.IsDefault})
			if err != nil {
				return err
			}
			id = r.ID
		} else if err := q.UpdateView(ctx, store.UpdateViewParams{ID: id, Title: e.Title, Columns: e.Columns, Filters: filters, Sort: sort,
			GroupBy: e.GroupBy, IsDefault: e.IsDefault}); err != nil {
			return err
		}
		if e.IsDefault {
			if err := q.ClearDefaultView(ctx, store.ClearDefaultViewParams{ID: id, LibraryID: lib.ID}); err != nil {
				return err
			}
		}
		r, err := q.GetView(ctx, id)
		out = viewOut(r)
		return err
	})
	return out, err
}

// DeleteView removes a view (full control).
func (s *Service) DeleteView(ctx context.Context, actor Actor, spaceID, id int64) error {
	if t, ok, err := tables.HasView(ctx, store.New(s.pool), id); err != nil || ok {
		if err != nil {
			return err
		}
		return s.tables.DeleteView(ctx, s.openList(actor, spaceID, t), id)
	}
	return db.InTx(ctx, s.pool, func(q *store.Queries) error {
		a, err := s.open(ctx, q, actor, spaceID)
		if err != nil {
			return err
		}
		r, err := q.GetView(ctx, id)
		if db.NotFound(err) {
			return fault.NotFound
		}
		if err != nil {
			return err
		}
		lib, err := library(ctx, q, a, r.LibraryID)
		if err != nil {
			return err
		}
		if err := acl.Need(a.at(lib.ScopeID), acl.Full); err != nil {
			return err
		}
		return q.DeleteView(ctx, id)
	})
}

func libViews(ctx context.Context, q *store.Queries, lib int64) ([]SpaceView, error) {
	rows, err := q.ListViews(ctx, lib)
	if err != nil {
		return nil, err
	}
	out := make([]SpaceView, len(rows))
	for i, r := range rows {
		out[i] = viewOut(r)
	}
	return out, nil
}

// pickView is the view asked for, else the default, else the first.
func pickView(views []SpaceView, id int64) *SpaceView {
	for i := range views {
		if views[i].ID == id {
			return &views[i]
		}
	}
	for i := range views {
		if views[i].IsDefault {
			return &views[i]
		}
	}
	if len(views) > 0 {
		return &views[0]
	}
	return nil
}
