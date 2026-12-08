package tables

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"hearth/internal/acl"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/tables/cols"
)

// Columns a table's home keeps in step with something of its own: a
// form's questions (internal/forms), each of which is a column of the
// form's answers table. The home says what it wants; the engine makes,
// renames and reorders, inside the home's own transaction, so the form
// and its columns are saved together or not at all.

// ColumnSpec is one column a home wants. ID names the column made for
// it before (0: none yet).
type ColumnSpec struct {
	ID       int64
	Title    string
	Kind     string
	Settings cols.ColumnSettings
}

// KeepColumns makes the table's columns match specs, in q's transaction,
// with full control through open: a spec whose column is still there
// with the same kind has its title, settings and place set; one whose
// column is gone gets a new column. One whose column is of another kind
// (a question changed from text to a number) has the column's kind
// changed in place while no row holds a value in it, else gets a new
// column, the old one staying with its values. (Before, a new column was
// made every time: a question added with Forms' default kind, named, then
// changed to Short answer left an empty column with the question's name
// and the answers under "First Name (2)".) Columns no spec names are left
// as they are: answers to a question taken out of a form are kept. The
// exception is retire: columns the home made before and no longer wants
// (a question taken out, a choice question's "Other" turned off) are
// removed while no row holds a value in them, so taking a question out
// and putting it back, or turning "Other" off and on, never leaves an
// empty column behind and the new one under "(2)".
// Titles are made unique with a number ("Comments (2)"), as a table's
// columns must be.
//
// It returns the columns in the order of specs, and what to call once
// the transaction has committed (the table's hooks: the content index).
func (s *Service) KeepColumns(ctx context.Context, q *store.Queries, open Open, specs []ColumnSpec, retire []int64) ([]cols.Column, func(), error) {
	t, a, err := open(ctx, q)
	if err != nil {
		return nil, nil, err
	}
	if err := acl.Need(a.Level, acl.Full); err != nil {
		return nil, nil, err
	}
	// A kind changed in place is decided on "no value in the column":
	// no row may be written between that look and the change.
	if err := lockForColumns(ctx, q, t.ID); err != nil {
		return nil, nil, err
	}
	have, err := Columns(ctx, q, t.ID)
	if err != nil {
		return nil, nil, err
	}
	if have, err = dropEmpty(ctx, q, t.ID, have, specs, retire); err != nil {
		return nil, nil, err
	}
	byID := make(map[int64]cols.Column, len(have))
	for _, c := range have {
		byID[c.ID] = c
	}
	// Which existing column each spec keeps (0: a new one), and the
	// titles taken by the columns no spec keeps.
	keep := make([]int64, len(specs))
	kept := map[int64]bool{}
	for i, sp := range specs {
		if !slices.Contains(cols.Kinds, sp.Kind) || sp.Kind == "calculated" || sp.Kind == "lookup" {
			return nil, nil, fault.Invalid("column_kind", "Unknown kind")
		}
		c, ok := byID[sp.ID]
		if !ok || kept[c.ID] || c.Key == "title" {
			continue
		}
		if c.Kind != sp.Kind {
			full, err := q.TableColumnHasValues(ctx, store.TableColumnHasValuesParams{TableID: t.ID, Key: c.Key})
			if err != nil {
				return nil, nil, err
			}
			if full {
				continue
			}
			if err := q.SetTableColumnKind(ctx, store.SetTableColumnKindParams{ID: c.ID, Kind: sp.Kind}); err != nil {
				return nil, nil, err
			}
			c.Kind = sp.Kind
			byID[c.ID] = c
			for j := range have {
				if have[j].ID == c.ID {
					have[j].Kind = sp.Kind
				}
			}
		}
		keep[i] = c.ID
		kept[c.ID] = true
	}
	taken := map[string]bool{}
	pos := 0
	for _, c := range have {
		if !kept[c.ID] {
			taken[strings.ToLower(c.Title)] = true
		}
		if c.Key == "title" {
			pos = c.Position
		}
	}
	out := make([]cols.Column, len(specs))
	for i, sp := range specs {
		title := uniqueTitle(sp.Title, taken)
		set, err := cols.CheckSettings(sp.Kind, sp.Settings, have, keep[i], nil)
		if err != nil {
			return nil, nil, err
		}
		raw, _ := json.Marshal(set)
		pos++
		if id := keep[i]; id != 0 {
			if err := q.UpdateTableColumn(ctx, store.UpdateTableColumnParams{ID: id, Title: title, Settings: raw, Position: int32(pos)}); err != nil {
				return nil, nil, err
			}
			r, err := q.GetTableColumn(ctx, id)
			if err != nil {
				return nil, nil, err
			}
			out[i] = columnOut(r)
			continue
		}
		key, err := freeKey(ctx, q, t.ID, cols.KeyOf(title))
		if err != nil {
			return nil, nil, err
		}
		r, err := q.CreateTableColumn(ctx, store.CreateTableColumnParams{TableID: t.ID, Key: key, Title: title, Kind: sp.Kind, Settings: raw})
		if err != nil {
			return nil, nil, err
		}
		if err := q.UpdateTableColumn(ctx, store.UpdateTableColumnParams{ID: r.ID, Title: title, Settings: raw, Position: int32(pos)}); err != nil {
			return nil, nil, err
		}
		if err := q.AddColumnToDefaultTableView(ctx, store.AddColumnToDefaultTableViewParams{TableID: t.ID, Key: key, Builtins: builtinKeys}); err != nil {
			return nil, nil, err
		}
		r.Position = int32(pos)
		out[i] = columnOut(r)
	}
	// The table's other columns (a question taken out, a column added in
	// Tables) follow the form's, in their order.
	for _, c := range have {
		if kept[c.ID] || c.Key == "title" {
			continue
		}
		pos++
		if c.Position != pos {
			raw, _ := json.Marshal(c.Settings)
			if err := q.UpdateTableColumn(ctx, store.UpdateTableColumnParams{ID: c.ID, Title: c.Title, Required: c.Required, Settings: raw,
				Position: int32(pos)}); err != nil {
				return nil, nil, err
			}
		}
	}
	if err := q.TouchTable(ctx, store.TouchTableParams{ID: t.ID, Delta: 0}); err != nil {
		return nil, nil, err
	}
	table := t.ID
	return out, func() { s.changed(ctx, Change{Table: table}) }, nil
}

// dropEmpty removes the columns in retire that no spec names, that are
// not the Title column and that no row holds a value in (its data or a
// change waiting for approval), and answers have without them. A column
// with values stays: its answers are kept.
func dropEmpty(ctx context.Context, q *store.Queries, table int64, have []cols.Column, specs []ColumnSpec, retire []int64) ([]cols.Column, error) {
	if len(retire) == 0 {
		return have, nil
	}
	named := make(map[int64]bool, len(specs))
	for _, sp := range specs {
		named[sp.ID] = true
	}
	out := have[:0:0]
	for _, c := range have {
		if !slices.Contains(retire, c.ID) || named[c.ID] || c.Key == "title" {
			out = append(out, c)
			continue
		}
		full, err := q.TableColumnHasValues(ctx, store.TableColumnHasValuesParams{TableID: table, Key: c.Key})
		if err != nil {
			return nil, err
		}
		if full {
			out = append(out, c)
			continue
		}
		if err := dropFromViews(ctx, q, table, c.Key); err != nil {
			return nil, err
		}
		if err := q.DeleteTableColumn(ctx, c.ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// uniqueTitle is title cut to a column's 100 characters and, when another
// column has it (in any case), numbered: "Comments (2)". It takes the
// title it gives.
func uniqueTitle(title string, taken map[string]bool) string {
	base := strings.TrimSpace(title)
	if base == "" {
		base = "Question"
	}
	cut := func(s string, n int) string {
		r := []rune(s)
		if len(r) > n {
			return strings.TrimSpace(string(r[:n]))
		}
		return s
	}
	out := cut(base, 100)
	for i := 2; taken[strings.ToLower(out)]; i++ {
		suffix := " (" + strconv.Itoa(i) + ")"
		out = cut(base, 100-len(suffix)) + suffix
	}
	taken[strings.ToLower(out)] = true
	return out
}
