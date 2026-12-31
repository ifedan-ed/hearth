package tables

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"encoding/json"

	"hearth/internal/acl"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/tables/cols"
)

// A table's columns: made, changed and removed with full control on the
// table, each under the table's lock for columns (lock.go). A column's
// kind never changes (its values would no longer fit); a form's question
// may change its own empty column's kind (KeepColumns).

func columnOut(r store.TblColumn) cols.Column {
	return cols.New(r.ID, r.Key, r.Title, r.Kind, r.Required, r.Settings, r.Position)
}

// Columns are a table's columns in their order.
func Columns(ctx context.Context, q *store.Queries, table int64) ([]cols.Column, error) {
	rows, err := q.TableColumns(ctx, table)
	if err != nil {
		return nil, err
	}
	out := make([]cols.Column, len(rows))
	for i, r := range rows {
		out[i] = columnOut(r)
	}
	return out, nil
}

// TableColumn is a column to make in a table.
type TableColumn struct {
	Title    string              `json:"title" maxLength:"100"`
	Kind     string              `json:"kind" enum:"text,note,number,currency,boolean,date,datetime,choice,multichoice,person,lookup,url,email,phone,rating,calculated"`
	Required bool                `json:"required,omitempty"`
	Settings cols.ColumnSettings `json:"settings,omitempty"`
}

// ColumnEdit changes a column; its kind stays.
type ColumnEdit struct {
	Title    string              `json:"title" maxLength:"100"`
	Required bool                `json:"required,omitempty"`
	Settings cols.ColumnSettings `json:"settings,omitempty"`
	Position int                 `json:"position,omitempty"`
}

// builtinKeys are the values every row has, as a view names them.
var builtinKeys = func() []string {
	out := make([]string, 0, len(cols.RowBuiltIns))
	for k := range cols.RowBuiltIns {
		out = append(out, k)
	}
	return out
}()

// AddColumn adds a column (full control); it shows in the default view.
func (s *Service) AddColumn(ctx context.Context, open Open, n TableColumn) (cols.Column, error) {
	var out cols.Column
	var table int64
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		t, a, err := open(ctx, q)
		if err != nil {
			return err
		}
		table = t.ID
		if err := acl.Need(a.Level, acl.Full); err != nil {
			return err
		}
		if err := lockForColumns(ctx, q, t.ID); err != nil {
			return err
		}
		have, err := Columns(ctx, q, t.ID)
		if err != nil {
			return err
		}
		out, err = s.addColumn(ctx, q, t, a, have, n)
		return err
	})
	if err == nil {
		s.changed(ctx, Change{Table: table})
	}
	return out, err
}

// addColumn adds a column to t, which has the columns have, in q's
// transaction (full control checked by the caller).
func (s *Service) addColumn(ctx context.Context, q *store.Queries, t store.TblTable, a Access, have []cols.Column, n TableColumn) (cols.Column, error) {
	if !slices.Contains(cols.Kinds, n.Kind) {
		return cols.Column{}, fault.Invalid("column_kind", "Unknown kind")
	}
	title, err := cols.Title("column_title", n.Title)
	if err != nil {
		return cols.Column{}, err
	}
	if err := titleFree(have, title, 0); err != nil {
		return cols.Column{}, err
	}
	set, err := cols.CheckSettings(n.Kind, n.Settings, have, 0, s.lookups(ctx, q, t, a, cols.ColumnSettings{}))
	if err != nil {
		return cols.Column{}, err
	}
	key, err := freeKey(ctx, q, t.ID, cols.KeyOf(title))
	if err != nil {
		return cols.Column{}, err
	}
	raw, _ := json.Marshal(set)
	r, err := q.CreateTableColumn(ctx, store.CreateTableColumnParams{TableID: t.ID, Key: key, Title: title, Kind: n.Kind,
		Required: n.Required && n.Kind != "calculated", Settings: raw})
	if err != nil {
		return cols.Column{}, err
	}
	if err := q.AddColumnToDefaultTableView(ctx, store.AddColumnToDefaultTableViewParams{TableID: t.ID, Key: key, Builtins: builtinKeys}); err != nil {
		return cols.Column{}, err
	}
	return columnOut(r), nil
}

func titleFree(have []cols.Column, title string, self int64) error {
	for _, x := range have {
		if x.ID != self && strings.EqualFold(x.Title, title) {
			return fault.Conflict("column_taken", "A column with this name exists")
		}
	}
	return nil
}

// freeKey is the first key from base that is neither reserved nor taken
// in the table: "status", "status_2"...
func freeKey(ctx context.Context, q *store.Queries, table int64, base string) (string, error) {
	for i := 1; ; i++ {
		key := base
		if i > 1 {
			key = base + "_" + strconv.Itoa(i)
		}
		if cols.Reserved[key] {
			continue
		}
		taken, err := q.TableColumnKeyTaken(ctx, store.TableColumnKeyTakenParams{TableID: table, Key: key})
		if err != nil || !taken {
			return key, err
		}
	}
}

// lookups is which tables a lookup column of t may show: a list of the
// same space, or a table of the same owner, that the person can read, and
// a column of it that is not calculated. Its titles are shown to everyone
// who reads t, so it never reaches further than t's own home. now is the
// column's setting so far: it stays as it is whoever changes the rest.
func (s *Service) lookups(ctx context.Context, q *store.Queries, t store.TblTable, a Access, now cols.ColumnSettings) cols.LookupCheck {
	return func(id int64, column string) error {
		if id == now.LookupListID && column == now.LookupColumn {
			return nil
		}
		bad := fault.Invalid("column_lookup", "Pick a table of the same place")
		other, oa, err := s.Open(a.Actor, id)(ctx, q)
		if _, refused := fault.As(err); refused || (err == nil && oa.Level < acl.Read) {
			return bad
		}
		if err != nil {
			return err
		}
		switch {
		case t.SpaceID != nil:
			if other.SpaceID == nil || *other.SpaceID != *t.SpaceID {
				return bad
			}
		case t.OwnerID != nil:
			if other.OwnerID == nil || *other.OwnerID != *t.OwnerID || other.ScopeID == nil {
				return bad
			}
		}
		if column == "title" {
			return nil
		}
		have, err := Columns(ctx, q, other.ID)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(have, func(c cols.Column) bool { return c.Key == column && c.Kind != "calculated" }) {
			return fault.Invalid("column_lookup", "Pick a column of that table")
		}
		return nil
	}
}

// column loads a column of the table open finds (404 for another's).
func column(ctx context.Context, q *store.Queries, open Open, id int64) (store.TblTable, Access, cols.Column, error) {
	t, a, err := open(ctx, q)
	if err != nil {
		return t, a, cols.Column{}, err
	}
	r, err := q.GetTableColumn(ctx, id)
	if db.NotFound(err) || (err == nil && r.TableID != t.ID) {
		return t, a, cols.Column{}, fault.NotFound
	}
	if err != nil {
		return t, a, cols.Column{}, err
	}
	return t, a, columnOut(r), nil
}

// ChangeColumn changes a column (full control).
func (s *Service) ChangeColumn(ctx context.Context, open Open, id int64, e ColumnEdit) (cols.Column, error) {
	var out cols.Column
	var table int64
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		t, a, col, err := column(ctx, q, open, id)
		if err != nil {
			return err
		}
		table = t.ID
		if err := acl.Need(a.Level, acl.Full); err != nil {
			return err
		}
		if err := lockForColumns(ctx, q, t.ID); err != nil {
			return err
		}
		title, err := cols.Title("column_title", e.Title)
		if err != nil {
			return err
		}
		have, err := Columns(ctx, q, t.ID)
		if err != nil {
			return err
		}
		if err := titleFree(have, title, id); err != nil {
			return err
		}
		set, err := cols.CheckSettings(col.Kind, e.Settings, have, id, s.lookups(ctx, q, t, a, col.Settings))
		if err != nil {
			return err
		}
		raw, _ := json.Marshal(set)
		if err := q.UpdateTableColumn(ctx, store.UpdateTableColumnParams{ID: id, Title: title, Required: e.Required && col.Kind != "calculated",
			Settings: raw, Position: int32(e.Position)}); err != nil {
			return err
		}
		r, err := q.GetTableColumn(ctx, id)
		out = columnOut(r)
		return err
	})
	if err == nil {
		s.changed(ctx, Change{Table: table})
	}
	return out, err
}

// DeleteColumn removes a column and its values (full control), and takes
// it out of every view; the Title column stays.
func (s *Service) DeleteColumn(ctx context.Context, open Open, id int64) error {
	var table int64
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		t, a, col, err := column(ctx, q, open, id)
		if err != nil {
			return err
		}
		table = t.ID
		if err := acl.Need(a.Level, acl.Full); err != nil {
			return err
		}
		if err := lockForColumns(ctx, q, t.ID); err != nil {
			return err
		}
		if col.Key == "title" {
			return fault.Conflict("title_column", "Every table keeps its Title column")
		}
		if err := q.DropRowValue(ctx, store.DropRowValueParams{TableID: t.ID, Key: col.Key}); err != nil {
			return err
		}
		if err := dropFromViews(ctx, q, t.ID, col.Key); err != nil {
			return err
		}
		return q.DeleteTableColumn(ctx, id)
	})
	if err == nil {
		s.changed(ctx, Change{Table: table})
	}
	return err
}

// HasColumn reports whether a column id is one of a table's (Spaces' shared
// column routes ask, to send it to the engine or to a library).
func HasColumn(ctx context.Context, q *store.Queries, id int64) (table int64, ok bool, err error) {
	r, err := q.GetTableColumn(ctx, id)
	if db.NotFound(err) {
		return 0, false, nil
	}
	return r.TableID, err == nil, err
}
