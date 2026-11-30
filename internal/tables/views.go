package tables

import (
	"context"
	"encoding/json"
	"slices"

	"hearth/internal/acl"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/tables/cols"
)

// Views: saved ways of showing a table. Everyone's views are made and
// changed with full control; anyone who reads a table may keep views of
// their own, which nobody else sees.

// Where is a view's filters: every one must hold (match "all") or any one
// (match "any"), with groups of filters one level down, so "status is
// Open and (owner is me or owner is empty)" is one Where.
type Where struct {
	Match   string        `json:"match" enum:"all,any"`
	Filters []cols.Filter `json:"filters" maxItems:"20"`
	Groups  []WhereGroup  `json:"groups,omitempty" maxItems:"10"`
}

// WhereGroup is filters within a Where, matched together.
type WhereGroup struct {
	Match   string        `json:"match" enum:"all,any"`
	Filters []cols.Filter `json:"filters" maxItems:"20"`
}

// each visits every filter, in groups too.
func (w Where) each(f func(cols.Filter) error) error {
	for _, x := range w.Filters {
		if err := f(x); err != nil {
			return err
		}
	}
	for _, g := range w.Groups {
		for _, x := range g.Filters {
			if err := f(x); err != nil {
				return err
			}
		}
	}
	return nil
}

// ViewSettings is how a view draws: column widths in pixels, the summary
// under each column (count, sum, avg, min, max, filled), and the fields a
// phone's card shows under the title.
type ViewSettings struct {
	Widths  map[string]int    `json:"widths,omitempty"`
	Summary map[string]string `json:"summary,omitempty"`
	Cards   []string          `json:"cards,omitempty" maxItems:"3"`
}

// TableView is a saved way of showing a table.
type TableView struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
	Kind  string `json:"kind" enum:"grid,board,calendar,gallery"`
	// Mine: a view of one's own, nobody else's to see.
	Mine      bool         `json:"mine"`
	Columns   []string     `json:"columns"`
	Where     Where        `json:"where"`
	Sort      []cols.Sort  `json:"sort"`
	GroupBy   string       `json:"groupBy"`
	Settings  ViewSettings `json:"settings"`
	IsDefault bool         `json:"isDefault"`
}

func viewOut(r store.TblView) TableView {
	v := TableView{ID: r.ID, Title: r.Title, Kind: r.Kind, Mine: r.OwnerID != nil, Columns: r.Columns, GroupBy: r.GroupBy,
		IsDefault: r.IsDefault, Sort: []cols.Sort{}}
	_ = json.Unmarshal(r.Filters, &v.Where)
	_ = json.Unmarshal(r.Sort, &v.Sort)
	_ = json.Unmarshal(r.Settings, &v.Settings)
	if v.Where.Match == "" {
		v.Where.Match = "all"
	}
	if v.Where.Filters == nil {
		v.Where.Filters = []cols.Filter{}
	}
	if v.Columns == nil {
		v.Columns = []string{}
	}
	return v
}

// Views are a table's views as one person sees them: everyone's, then
// their own.
func Views(ctx context.Context, q *store.Queries, table, viewer int64) ([]TableView, error) {
	rows, err := q.TableViews(ctx, store.TableViewsParams{TableID: table, Viewer: viewer})
	if err != nil {
		return nil, err
	}
	out := make([]TableView, len(rows))
	for i, r := range rows {
		out[i] = viewOut(r)
	}
	return out, nil
}

// pickView is the view asked for, else the default, else the first.
func pickView(views []TableView, id int64) *TableView {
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

// TableViewEdit is a view to make or change.
type TableViewEdit struct {
	Title string `json:"title" maxLength:"100"`
	Kind  string `json:"kind,omitempty" enum:"grid,board,calendar,gallery,"`
	// Personal: one's own view (read is enough; nobody else sees it).
	// Fixed when the view is made.
	Personal  bool         `json:"personal,omitempty"`
	Columns   []string     `json:"columns,omitempty" maxItems:"60"`
	Where     Where        `json:"where,omitempty"`
	Sort      []cols.Sort  `json:"sort,omitempty" maxItems:"5"`
	GroupBy   string       `json:"groupBy,omitempty" maxLength:"41"`
	Settings  ViewSettings `json:"settings,omitempty"`
	IsDefault bool         `json:"isDefault,omitempty"`
}

var summaries = []string{"count", "sum", "avg", "min", "max", "filled"}

// check keeps only columns that exist and refuses what the database
// cannot filter, sort or group on (calculated columns: worked out after
// the query).
func (e *TableViewEdit) check(have []cols.Column) error {
	var err error
	if e.Title, err = cols.Title("view_title", e.Title); err != nil {
		return err
	}
	if e.Kind == "" {
		e.Kind = "grid"
	}
	kinds := cols.KindsOf(cols.RowBuiltIns, have)
	e.Columns = cols.Shown(kinds, e.Columns)
	if e.Where.Match == "" {
		e.Where.Match = "all"
	}
	if e.Where.Filters == nil {
		e.Where.Filters = []cols.Filter{}
	}
	for _, g := range e.Where.Groups {
		if g.Match != "all" && g.Match != "any" {
			return fault.Invalid("view_filter", "A group matches all or any")
		}
	}
	var all []cols.Filter
	_ = e.Where.each(func(f cols.Filter) error { all = append(all, f); return nil })
	if e.Sort == nil {
		e.Sort = []cols.Sort{}
	}
	if err := cols.CheckQuery(kinds, all, e.Sort, e.GroupBy); err != nil {
		return err
	}
	for k, fn := range e.Settings.Summary {
		if _, ok := kinds[k]; !ok || !slices.Contains(summaries, fn) {
			delete(e.Settings.Summary, k)
		}
	}
	for k, w := range e.Settings.Widths {
		if _, ok := kinds[k]; !ok || w < 40 || w > 2000 {
			delete(e.Settings.Widths, k)
		}
	}
	e.Settings.Cards = cols.Shown(kinds, e.Settings.Cards)
	if e.Personal {
		e.IsDefault = false
	}
	return nil
}

// SaveView makes a view (id 0) or changes one: everyone's with full
// control, one's own with read.
func (s *Service) SaveView(ctx context.Context, open Open, id int64, e TableViewEdit) (TableView, error) {
	var out TableView
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		t, a, err := open(ctx, q)
		if err != nil {
			return err
		}
		if id != 0 {
			r, err := ownView(ctx, q, t.ID, id, a.Actor.ID)
			if err != nil {
				return err
			}
			e.Personal = r.OwnerID != nil
		}
		need := acl.Full
		if e.Personal {
			need = acl.Read
		}
		if err := acl.Need(a.Level, need); err != nil {
			return err
		}
		have, err := Columns(ctx, q, t.ID)
		if err != nil {
			return err
		}
		if err := e.check(have); err != nil {
			return err
		}
		filters, _ := json.Marshal(e.Where)
		sort, _ := json.Marshal(e.Sort)
		settings, _ := json.Marshal(e.Settings)
		var owner *int64
		if e.Personal {
			owner = &a.Actor.ID
		}
		if id == 0 {
			r, err := q.CreateTableView(ctx, store.CreateTableViewParams{TableID: t.ID, OwnerID: owner, Kind: e.Kind, Title: e.Title,
				Columns: e.Columns, Filters: filters, Sort: sort, GroupBy: e.GroupBy, Settings: settings, IsDefault: e.IsDefault})
			if err != nil {
				return err
			}
			id = r.ID
		} else if err := q.UpdateTableView(ctx, store.UpdateTableViewParams{ID: id, Kind: e.Kind, Title: e.Title, Columns: e.Columns,
			Filters: filters, Sort: sort, GroupBy: e.GroupBy, Settings: settings, IsDefault: e.IsDefault}); err != nil {
			return err
		}
		if e.IsDefault {
			if err := q.ClearDefaultTableView(ctx, store.ClearDefaultTableViewParams{TableID: t.ID, ID: id}); err != nil {
				return err
			}
		}
		r, err := q.GetTableView(ctx, id)
		out = viewOut(r)
		return err
	})
	return out, err
}

// ownView loads a view of the table that the person may see: everyone's,
// or their own (someone else's own view does not exist for them).
func ownView(ctx context.Context, q *store.Queries, table, id, viewer int64) (store.TblView, error) {
	r, err := q.GetTableView(ctx, id)
	if db.NotFound(err) || (err == nil && (r.TableID != table || (r.OwnerID != nil && *r.OwnerID != viewer))) {
		return r, fault.NotFound
	}
	return r, err
}

// DeleteView removes a view: everyone's with full control, one's own with
// read. A table keeps at least one of everyone's views.
func (s *Service) DeleteView(ctx context.Context, open Open, id int64) error {
	return db.InTx(ctx, s.pool, func(q *store.Queries) error {
		t, a, err := open(ctx, q)
		if err != nil {
			return err
		}
		r, err := ownView(ctx, q, t.ID, id, a.Actor.ID)
		if err != nil {
			return err
		}
		need := acl.Full
		if r.OwnerID != nil {
			need = acl.Read
		}
		if err := acl.Need(a.Level, need); err != nil {
			return err
		}
		if r.OwnerID == nil {
			all, err := q.AllTableViews(ctx, t.ID)
			if err != nil {
				return err
			}
			shared := 0
			for _, v := range all {
				if v.OwnerID == nil {
					shared++
				}
			}
			if shared <= 1 {
				return fault.Conflict("last_view", "A table keeps at least one view")
			}
		}
		return q.DeleteTableView(ctx, id)
	})
}

// HasView reports whether a view id is one of a table's (Spaces' shared
// view routes ask, as HasColumn).
func HasView(ctx context.Context, q *store.Queries, id int64) (table int64, ok bool, err error) {
	r, err := q.GetTableView(ctx, id)
	if db.NotFound(err) {
		return 0, false, nil
	}
	return r.TableID, err == nil, err
}

// dropFromViews takes a deleted column out of every view of its table,
// everyone's and people's own: shown, filtered, sorted, grouped, drawn.
func dropFromViews(ctx context.Context, q *store.Queries, table int64, key string) error {
	views, err := q.AllTableViews(ctx, table)
	if err != nil {
		return err
	}
	for _, r := range views {
		v := viewOut(r)
		keep := func(fs []cols.Filter) []cols.Filter {
			return slices.DeleteFunc(fs, func(f cols.Filter) bool { return f.Column == key })
		}
		v.Columns = slices.DeleteFunc(v.Columns, func(k string) bool { return k == key })
		v.Where.Filters = keep(v.Where.Filters)
		for i := range v.Where.Groups {
			v.Where.Groups[i].Filters = keep(v.Where.Groups[i].Filters)
		}
		v.Sort = slices.DeleteFunc(v.Sort, func(s cols.Sort) bool { return s.Column == key })
		if v.GroupBy == key {
			v.GroupBy = ""
		}
		delete(v.Settings.Widths, key)
		delete(v.Settings.Summary, key)
		v.Settings.Cards = slices.DeleteFunc(v.Settings.Cards, func(k string) bool { return k == key })
		filters, _ := json.Marshal(v.Where)
		sort, _ := json.Marshal(v.Sort)
		settings, _ := json.Marshal(v.Settings)
		if err := q.UpdateTableView(ctx, store.UpdateTableViewParams{ID: r.ID, Kind: r.Kind, Title: r.Title, Columns: v.Columns,
			Filters: filters, Sort: sort, GroupBy: v.GroupBy, Settings: settings, IsDefault: r.IsDefault}); err != nil {
			return err
		}
	}
	return nil
}
