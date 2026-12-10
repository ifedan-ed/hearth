package tables

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/tables/cols"
)

// What the content index (internal/index/spacesrc) hears and reads of
// rows without being a person. The rules stay here: the hook says only
// that rows changed; IndexedRow is a row as a reader sees it, read as the
// server for indexing; RowsShown keeps the rows a person may read now,
// by Readable, for a search's hits.

// Change is what a Hook hears.
type Change struct {
	// Rows are the rows added, changed or (Gone) deleted, of Table. Empty:
	// the whole of Table: its columns changed (every row's text names
	// them), or (Gone) it was deleted.
	Rows  []int64
	Table int64
	Gone  bool
}

// Hook runs after a change is committed, in the writer's goroutine: it
// must only take a note.
//
// A new write that changes a row's values, a table's columns, or removes
// rows or a table calls changed after its transaction, never inside it.
// Who may read a row is not such a write: it is asked at every search
// (RowsShown).
type Hook interface {
	RowsChanged(ctx context.Context, c Change)
}

// AddHook adds a hook run after every such change. Call at start-up.
func (s *Service) AddHook(h Hook) { s.hooks = append(s.hooks, h) }

// changed tells the hooks, and the tabs showing the table (live.go).
// Never called inside a transaction.
func (s *Service) changed(ctx context.Context, c Change) {
	for _, h := range s.hooks {
		h.RowsChanged(ctx, c)
	}
	s.tellWatchers(ctx, c)
}

// RowChanged tells the hooks of a row changed by its table's home outside
// the engine's own writes (Spaces' content approval settles a row). Call
// after the commit.
func (s *Service) RowChanged(ctx context.Context, table, row int64) {
	s.changed(ctx, Change{Table: table, Rows: []int64{row}})
}

// readerValues are a row's values as a reader of its table sees them
// (rowOut and Readable, for someone who neither edits nor made the row):
// the approved values while a change waits or was rejected, nothing for a
// row whose first version was never approved.
func readerValues(t store.TblTable, r store.TblRow) ([]byte, bool) {
	switch {
	case r.Approval == nil || *r.Approval == "approved":
		return r.Data, true
	case r.ApprovedValues != nil:
		return r.ApprovedValues, true
	case !t.ContentApproval:
		return r.Data, true
	}
	return nil, false
}

// IndexedRow is a row as readers see it, with where it is.
type IndexedRow struct {
	ID, TableID int64
	// SpaceID, SpaceSlug and SpaceTitle: a space's list; zero for a person's
	// table.
	SpaceID               int64
	SpaceSlug, SpaceTitle string
	TableTitle            string
	// Title is the row's title column, or "#<id>" without one.
	Title string
	// Text is the row as lines of "Column: value", people and looked-up
	// rows by name (IndexedRow only; RowsShown leaves it empty).
	Text       string
	ModifiedAt time.Time
	// Etag changes when the text can have: the row's version, its
	// approval, its table's columns (IndexStaleRows computes the same).
	Etag string
}

// Link is where the row opens in the web app: in its space's list, or its
// table in Tables (which has no address for one row).
func (r IndexedRow) Link() string {
	if r.SpaceID != 0 {
		return "/spaces/" + r.SpaceSlug + "/lists/" + strconv.FormatInt(r.TableID, 10) + "?item=" + strconv.FormatInt(r.ID, 10)
	}
	return "/tables/" + strconv.FormatInt(r.TableID, 10)
}

// rowTitle is a row's title from its values.
func rowTitle(vals map[string]any, id int64) string {
	if t, ok := vals["title"].(string); ok && strings.TrimSpace(t) != "" {
		return t
	}
	return "#" + strconv.FormatInt(id, 10)
}

// IndexedRow reads a row as the server, for indexing: what a reader of
// its table sees. fault.NotFound: gone, or nothing of it is readers' yet.
func (s *Service) IndexedRow(ctx context.Context, id int64) (IndexedRow, error) {
	q := store.New(s.pool)
	x, err := q.IndexRow(ctx, id)
	if db.NotFound(err) {
		return IndexedRow{}, fault.NotFound
	}
	if err != nil {
		return IndexedRow{}, err
	}
	raw, ok := readerValues(x.TblTable, x.TblRow)
	if !ok {
		return IndexedRow{}, fault.NotFound
	}
	have, err := Columns(ctx, q, x.TblTable.ID)
	if err != nil {
		return IndexedRow{}, err
	}
	r := x.TblRow
	vals := map[string]any{}
	_ = json.Unmarshal(raw, &vals)
	cols.Calculate(have, vals, map[string]any{"id": float64(r.ID), "created": r.CreatedAt.Format(time.RFC3339),
		"modified": r.ModifiedAt.Format(time.RFC3339)})
	people, lookups := map[string]string{}, map[string]map[string]string{}
	if err := names(ctx, q, have, []Row{{Data: vals}}, people, lookups); err != nil {
		return IndexedRow{}, err
	}
	out := IndexedRow{ID: r.ID, TableID: r.TableID, SpaceSlug: x.SpaceSlug, SpaceTitle: x.SpaceTitle, TableTitle: x.TblTable.Title,
		Title: rowTitle(vals, r.ID), ModifiedAt: r.ModifiedAt, Text: rowText(have, vals, people, lookups)}
	if x.TblTable.SpaceID != nil {
		out.SpaceID = *x.TblTable.SpaceID
	}
	approval := ""
	if r.Approval != nil {
		approval = *r.Approval
	}
	out.Etag = strconv.Itoa(int(r.Version)) + "." + approval + "." + x.ColsSig
	return out, nil
}

// rowText is a row's values as text, a line a column in the columns'
// order: "Status: In progress". Empty values have no line.
func rowText(have []cols.Column, vals map[string]any, people map[string]string, lookups map[string]map[string]string) string {
	var b strings.Builder
	for _, c := range have {
		v, ok := vals[c.Key]
		if !ok || v == nil {
			continue
		}
		var text string
		switch c.Kind {
		case "person":
			text = namesOf(cols.JSONIDs(v), people)
		case "lookup":
			text = namesOf(cols.JSONIDs(v), lookups[c.Key])
		default:
			text = valueText(v)
		}
		if text != "" {
			b.WriteString(c.Title + ": " + text + "\n")
		}
	}
	return b.String()
}

// namesOf are ids as the names they stand for (an id with no name, a
// person or row since deleted, is left out).
func namesOf(ids []int64, names map[string]string) string {
	var out []string
	for _, id := range ids {
		if n := names[strconv.FormatInt(id, 10)]; n != "" {
			out = append(out, n)
		}
	}
	return strings.Join(out, ", ")
}

// valueText is a stored value as words.
func valueText(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case bool:
		if x {
			return "Yes"
		}
		return "No"
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case []any:
		var out []string
		for _, e := range x {
			if t := valueText(e); t != "" {
				out = append(out, t)
			}
		}
		return strings.Join(out, ", ")
	}
	return fmt.Sprint(v)
}

// RowsShown keeps the rows a person may read now, each judged as every
// read of a row is (Open for its table, then Readable: the level on the
// row, "own rows only", content approval). One statement for the rows,
// then one Open per table among them, whatever the number of rows.
//
// It describes the row as the index holds it (the readers' values), also
// to someone who would see a waiting change in the table itself.
func (s *Service) RowsShown(ctx context.Context, actor Actor, ids []int64) ([]IndexedRow, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	q := store.New(s.pool)
	rows, err := q.RowsByID(ctx, ids)
	if err != nil {
		return nil, err
	}
	type opened struct {
		t  store.TblTable
		a  Access
		ok bool
	}
	tables := map[int64]opened{}
	var out []IndexedRow
	for _, x := range rows {
		r := x.TblRow
		o, seen := tables[r.TableID]
		if !seen {
			t, a, err := s.Open(actor, r.TableID)(ctx, q)
			switch {
			case err == nil:
				o = opened{t: t, a: a, ok: true}
			case err != fault.NotFound && err != fault.Forbidden:
				return nil, err
			}
			tables[r.TableID] = o
		}
		if !o.ok || !Readable(o.t, o.a, r) {
			continue
		}
		raw, ok := readerValues(o.t, r)
		if !ok {
			continue
		}
		vals := map[string]any{}
		_ = json.Unmarshal(raw, &vals)
		row := IndexedRow{ID: r.ID, TableID: r.TableID, SpaceSlug: x.SpaceSlug, SpaceTitle: x.SpaceTitle, TableTitle: o.t.Title,
			Title: rowTitle(vals, r.ID), ModifiedAt: r.ModifiedAt}
		if o.t.SpaceID != nil {
			row.SpaceID = *o.t.SpaceID
		}
		out = append(out, row)
	}
	return out, nil
}

// ReadableTables are the ids of the tables of no space a person reaches:
// where their search may look. One statement.
func (s *Service) ReadableTables(ctx context.Context, actor Actor) ([]int64, error) {
	return store.New(s.pool).ReadableTableIDs(ctx, store.ReadableTableIDsParams{UserID: actor.ID, Guest: actor.Guest})
}
