package tables

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"time"

	"hearth/internal/acl"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/tables/cols"
)

// Row is one row as one may see it.
type Row struct {
	ID int64 `json:"id"`
	// Data: the values by column key, calculated columns filled in.
	Data      map[string]any `json:"data"`
	Version   int32          `json:"version"`
	Approval  string         `json:"approval,omitempty" enum:"pending,approved,rejected,draft,"`
	CreatedBy int64          `json:"createdBy,omitempty"`
	// CreatedByName is the maker's name as kept with the row, given only
	// when their account is gone (CreatedBy 0): a form's answer keeps
	// who answered (formerMakers).
	CreatedByName string    `json:"createdByName,omitempty"`
	CreatedAt     time.Time `json:"created"`
	ModifiedBy    int64     `json:"modifiedBy,omitempty"`
	ModifiedAt    time.Time `json:"modified"`
	CanEdit       bool      `json:"canEdit"`
	// Unique: a row with permissions of its own (Spaces' item permissions).
	Unique bool `json:"unique"`
	// earlier: Data are the values last approved, not the newest.
	earlier bool
}

// RowsPage is a table as a view shows it: the table, its columns and views,
// one window of rows, and the names of the people and looked-up rows
// they mention.
type RowsPage struct {
	Table   Table         `json:"table"`
	Columns []cols.Column `json:"columns"`
	Views   []TableView   `json:"views"`
	ViewID  int64         `json:"viewId,omitempty"`
	Rows    []Row         `json:"rows"`
	// Total is how many rows the view holds: counted for the first window
	// only (Counted); the next windows leave it 0.
	Total   int64 `json:"total"`
	Counted bool  `json:"counted"`
	// Next is where the window after this one starts (Query.After); empty
	// when this window is the last.
	Next string `json:"next,omitempty"`
	// People: user id -> name; Lookups: column key -> row id -> title.
	People  map[string]string            `json:"people"`
	Lookups map[string]map[string]string `json:"lookups"`
	// CanAdd: one may add rows (editors, or anyone reading a table that
	// takes submissions).
	CanAdd bool `json:"canAdd"`
}

// Query picks a window of a table's rows.
type Query struct {
	ViewID int64
	// Q searches every value.
	Q      string
	Offset int
	// After continues from a window's Next: by key, so the hundredth
	// window costs what the first does. It wins over Offset.
	After string
	Limit int
	// Where and Sort, when set, replace the view's (a page block, a quick
	// filter, a search).
	Where *Where
	Sort  []cols.Sort
	// Group, when set, replaces the view's grouping ("" for none).
	Group *string
}

// reaches refuses someone who may read neither the table nor a row of it
// with permissions of its own: to them it does not exist. (A space's list
// opens for anyone in the space, whatever they may do in the list.)
func reaches(ctx context.Context, q *store.Queries, t store.TblTable, a Access) error {
	if a.Level > acl.None {
		return nil
	}
	if len(a.RowScopes) > 0 {
		some, err := q.TableHasRowInScopes(ctx, store.TableHasRowInScopesParams{TableID: t.ID, Scopes: a.RowScopes})
		if err != nil || some {
			return err
		}
	}
	return fault.NotFound
}

// Rows is a window of a table's rows through a view.
func (s *Service) Rows(ctx context.Context, open Open, rq Query) (RowsPage, error) {
	q := store.New(s.pool)
	t, a, err := open(ctx, q)
	if err != nil {
		return RowsPage{}, err
	}
	if err := reaches(ctx, q, t, a); err != nil {
		return RowsPage{}, err
	}
	have, err := Columns(ctx, q, t.ID)
	if err != nil {
		return RowsPage{}, err
	}
	views, err := Views(ctx, q, t.ID, a.Actor.ID)
	if err != nil {
		return RowsPage{}, err
	}
	out := RowsPage{Table: Out(t, a.Level), Columns: have, Views: views, People: map[string]string{}, Lookups: map[string]map[string]string{}}
	out.CanAdd = a.Level >= acl.Edit || (t.AllowSubmit && a.Level >= acl.Read)
	sp := spec{q: rq.Q, offset: rq.Offset, after: rq.After, limit: rq.Limit, where: Where{Match: "all"}}
	group := ""
	if v := pickView(views, rq.ViewID); v != nil {
		out.ViewID = v.ID
		sp.where, sp.sorts, group = v.Where, v.Sort, v.GroupBy
	}
	if rq.Where != nil {
		sp.where = *rq.Where
	}
	if rq.Sort != nil {
		sp.sorts = rq.Sort
	}
	if rq.Group != nil {
		group = *rq.Group
	}
	if group != "" {
		sp.sorts = append([]cols.Sort{{Column: group}}, sp.sorts...)
	}
	if sp.limit <= 0 || sp.limit > 500 {
		sp.limit = 200
	}
	w, err := s.queryRows(ctx, t, a, have, sp)
	if err != nil {
		return RowsPage{}, err
	}
	out.Total, out.Counted, out.Next = w.total, w.counted, w.next
	out.Rows = make([]Row, 0, len(w.rows))
	for _, r := range w.rows {
		out.Rows = append(out.Rows, rowOut(a, t, have, r))
	}
	if err := withdrawn(ctx, q, t, out.Rows); err != nil {
		return RowsPage{}, err
	}
	if err := names(ctx, q, have, out.Rows, out.People, out.Lookups); err != nil {
		return RowsPage{}, err
	}
	if err := formerMakers(ctx, q, t, out.Rows); err != nil {
		return RowsPage{}, err
	}
	return out, nil
}

// formerMakers fills in CreatedByName for the rows of a form's answers
// whose maker's account is gone: the name kept with the answer when it
// was given (form_answers.respondent_name), so "Created by" and its
// export still name the person (docs/decisions.md, "Forms: a deleted
// person's answers keep their name"). One query by key, only for an
// answers table with such rows; an answer nobody signed in to give has
// no name and stays empty.
func formerMakers(ctx context.Context, q *store.Queries, t store.TblTable, rows []Row) error {
	if t.Template != "answers" {
		return nil
	}
	var ids []int64
	at := map[int64]int{}
	for i, r := range rows {
		if r.CreatedBy == 0 {
			ids = append(ids, r.ID)
			at[r.ID] = i
		}
	}
	if len(ids) == 0 {
		return nil
	}
	found, err := q.FormerRespondents(ctx, ids)
	if err != nil {
		return err
	}
	for _, f := range found {
		rows[at[f.RowID]].CreatedByName = f.Name
	}
	return nil
}

// rowOut is a row as one may see it: a reader of a table with content
// approval sees the approved values of a row whose change waits.
func rowOut(a Access, t store.TblTable, have []cols.Column, r store.TblRow) Row {
	lv := a.row(r.ScopeID)
	raw := r.Data
	mine := r.CreatedBy != nil && *r.CreatedBy == a.Actor.ID
	approved := showsApprovedValues(t, lv, mine, r)
	if approved {
		raw = r.ApprovedValues
	}
	it := Row{ID: r.ID, Data: map[string]any{}, Version: r.Version, CreatedAt: r.CreatedAt, ModifiedAt: r.ModifiedAt, Unique: r.ScopeID != nil, earlier: approved}
	_ = json.Unmarshal(raw, &it.Data)
	if r.Approval != nil {
		it.Approval = *r.Approval
		if approved && it.Approval == "rejected" {
			it.Approval = "approved" // what was rejected is not what they see
		}
	}
	if r.CreatedBy != nil {
		it.CreatedBy = *r.CreatedBy
	}
	if r.ModifiedBy != nil {
		it.ModifiedBy = *r.ModifiedBy
	}
	it.CanEdit = canEdit(lv, t, mine)
	cols.Calculate(have, it.Data, map[string]any{"id": float64(r.ID), "created": r.CreatedAt.Format(time.RFC3339),
		"modified": r.ModifiedAt.Format(time.RFC3339)})
	return it
}

// withdrawn marks the waiting rows nobody is asked to approve any more
// ("draft": not submitted). To a reader, who sees the values last approved,
// such a row is approved.
func withdrawn(ctx context.Context, q *store.Queries, t store.TblTable, rows []Row) error {
	var waiting []int64
	for _, r := range rows {
		if t.ContentApproval && r.Approval == "pending" {
			waiting = append(waiting, r.ID)
		}
	}
	if len(waiting) == 0 {
		return nil
	}
	asked, err := q.RowsAsked(ctx, store.RowsAskedParams{TableID: t.ID, Ids: waiting})
	if err != nil {
		return err
	}
	for i, r := range rows {
		switch {
		case !slices.Contains(waiting, r.ID) || slices.Contains(asked, r.ID):
		case r.earlier:
			rows[i].Approval = "approved"
		default:
			rows[i].Approval = "draft"
		}
	}
	return nil
}

// canEdit: full control, or edit where everyone's rows may be edited or
// the row is one's own.
func canEdit(lv acl.Level, t store.TblTable, mine bool) bool {
	return lv >= acl.Full || (lv >= acl.Edit && (t.ItemEdit == "all" || mine))
}

// names fills in the names of the people and looked-up rows the rows
// mention, one query each.
func names(ctx context.Context, q *store.Queries, have []cols.Column, rows []Row, people map[string]string, lookups map[string]map[string]string) error {
	var users []int64
	refs := map[string][]int64{}
	for _, it := range rows {
		users = append(users, it.CreatedBy, it.ModifiedBy)
		for _, c := range have {
			if c.Kind != "person" && c.Kind != "lookup" {
				continue
			}
			v, ok := it.Data[c.Key]
			if !ok {
				continue
			}
			ids := cols.JSONIDs(v)
			if c.Kind == "person" {
				users = append(users, ids...)
			} else {
				refs[c.Key] = append(refs[c.Key], ids...)
			}
		}
	}
	if len(users) > 0 {
		rows, err := q.UserNames(ctx, cols.Uniq(users))
		if err != nil {
			return err
		}
		for _, r := range rows {
			people[strconv.FormatInt(r.ID, 10)] = r.Name
		}
	}
	for _, c := range have {
		if c.Kind != "lookup" || len(refs[c.Key]) == 0 {
			continue
		}
		rows, err := q.RowTitles(ctx, store.RowTitlesParams{TableID: c.Settings.LookupListID, Key: c.Settings.LookupColumn, Ids: cols.Uniq(refs[c.Key])})
		if err != nil {
			return err
		}
		m := map[string]string{}
		for _, r := range rows {
			m[strconv.FormatInt(r.ID, 10)] = r.Title
		}
		lookups[c.Key] = m
	}
	return nil
}

// Names fills in the names a set of rows mentions (people and looked-up
// rows), for a caller that holds values of its own under the same columns
// (Spaces' library files).
func Names(ctx context.Context, q *store.Queries, have []cols.Column, rows []Row, people map[string]string, lookups map[string]map[string]string) error {
	return names(ctx, q, have, rows, people, lookups)
}

// ------------------------------------------------------------------- one --

// Row is one row with what one may do to it.
func (s *Service) Row(ctx context.Context, open Open, id int64) (Row, error) {
	q := store.New(s.pool)
	t, a, r, err := readRow(ctx, q, open, id)
	if err != nil {
		return Row{}, err
	}
	have, err := Columns(ctx, q, t.ID)
	if err != nil {
		return Row{}, err
	}
	out := []Row{rowOut(a, t, have, r)}
	err = withdrawn(ctx, q, t, out)
	return out[0], err
}

// readRow loads a row one may read (404 otherwise, as for every row one
// may not see).
func readRow(ctx context.Context, q *store.Queries, open Open, id int64) (store.TblTable, Access, store.TblRow, error) {
	t, a, err := open(ctx, q)
	if err != nil {
		return t, a, store.TblRow{}, err
	}
	r, err := q.GetRow(ctx, store.GetRowParams{ID: id, TableID: t.ID})
	if db.NotFound(err) {
		return t, a, r, fault.NotFound
	}
	if err != nil {
		return t, a, r, err
	}
	if !Readable(t, a, r) {
		return t, a, r, fault.NotFound
	}
	return t, a, r, nil
}

// Readable reports whether one may see a row: its level, "own rows only"
// and content approval.
func Readable(t store.TblTable, a Access, r store.TblRow) bool {
	lv := a.row(r.ScopeID)
	mine := r.CreatedBy != nil && *r.CreatedBy == a.Actor.ID
	hidden := lv < acl.Read || (t.ItemRead == "own" && lv < acl.Full && !mine) ||
		(t.ContentApproval && lv < acl.Edit && !mine && r.Approval != nil && *r.Approval != "approved" && r.ApprovedValues == nil)
	return !hidden
}

// showsApprovedValues says whether someone at level lv sees the values
// last approved, not the ones waiting. rowsFrom (window.go) is the same in
// SQL.
func showsApprovedValues(t store.TblTable, lv acl.Level, mine bool, r store.TblRow) bool {
	return t.ContentApproval && lv < acl.Edit && !mine && r.Approval != nil && *r.Approval != "approved" && r.ApprovedValues != nil
}

// CurrentReadable says whether rowOut shows this person the values a
// pending request asks them to review. Reading a previous version alone
// is sufficient only for the ordinary listing and approval history.
func CurrentReadable(t store.TblTable, a Access, r store.TblRow) bool {
	mine := r.CreatedBy != nil && *r.CreatedBy == a.Actor.ID
	return Readable(t, a, r) && !showsApprovedValues(t, a.row(r.ScopeID), mine, r)
}

// ----------------------------------------------------------------- writes --

// checker checks a row's values against the columns, asking the database
// once per row for people and once per looked-up table.
type checker struct {
	q     *store.Queries
	cols  []cols.Column
	byKey map[string]cols.Column // the columns by key, made on the first check
	// optional: required columns are not asked for (Access.Unrequired).
	optional bool
	// look opens a looked-up table as the person writing: a lookup names
	// only rows they can read, since its titles are shown back to them.
	look func(table int64) Open
}

// Check turns what was sent into what is kept, as for a row: for Spaces'
// library files, whose values Spaces keeps under the same columns. look
// opens a looked-up table as the person writing.
func Check(ctx context.Context, q *store.Queries, have []cols.Column, look func(table int64) Open, in, old map[string]any) (map[string]any, error) {
	return (&checker{q: q, cols: have, look: look}).check(ctx, in, old)
}

// check turns what was sent for a row into what is kept: each value of a
// known, settable column checked and normalised, empty values dropped,
// required ones present. Keys not sent keep their old value (old is nil
// for a new row).
func (c *checker) check(ctx context.Context, in map[string]any, old map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(in)+len(old))
	for k, v := range old {
		out[k] = v
	}
	if c.byKey == nil {
		c.byKey = make(map[string]cols.Column, len(c.cols))
		for _, col := range c.cols {
			c.byKey[col.Key] = col
		}
	}
	byKey := c.byKey
	var people []int64
	lookups := map[int64][]int64{}
	for k, v := range in {
		col, ok := byKey[k]
		if !ok || col.Kind == "calculated" {
			return nil, fault.Invalid("item_column", "No such column: "+k)
		}
		norm, err := cols.CheckValue(col, v)
		if err != nil {
			return nil, err
		}
		if norm == nil {
			delete(out, k)
			continue
		}
		out[k] = norm
		switch col.Kind {
		case "person":
			people = append(people, cols.IDsOf(norm)...)
		case "lookup":
			// Those the row names already stay, whoever changes the rest.
			had := cols.JSONIDs(old[k])
			for _, id := range cols.IDsOf(norm) {
				if !slices.Contains(had, id) {
					lookups[col.Settings.LookupListID] = append(lookups[col.Settings.LookupListID], id)
				}
			}
		}
	}
	for _, col := range c.cols {
		if col.Required && !c.optional {
			if _, ok := out[col.Key]; !ok {
				return nil, fault.Invalid("item_required", col.Title+" is required")
			}
		}
	}
	if len(people) > 0 {
		found, err := c.q.ActiveUserIDs(ctx, people)
		if err != nil {
			return nil, err
		}
		if len(cols.Uniq(found)) != len(cols.Uniq(people)) {
			return nil, fault.Invalid("item_person", "No such person")
		}
	}
	for table, ids := range lookups {
		for _, id := range cols.Uniq(ids) {
			_, _, _, err := readRow(ctx, c.q, c.look(table), id)
			if _, refused := fault.As(err); refused {
				return nil, fault.Invalid("item_lookup", "No such row in the looked-up table")
			}
			if err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// asWriter opens other tables as the person writing (checker.look).
func (s *Service) asWriter(a Access) func(table int64) Open {
	return func(table int64) Open { return s.Open(a.Actor, table) }
}

// heard runs the table's hooks for a write.
func heard(ctx context.Context, q *store.Queries, t store.TblTable, a Access, w Write) (func(), error) {
	if a.Hooks == nil {
		return nil, nil
	}
	return a.Hooks.RowWritten(ctx, q, t, a, w)
}

// MaxBatch is the most rows one write takes (a paste of 1,000 rows).
const MaxBatch = 1000

// AddRow adds a row (editors; anyone who reads a table that takes
// submissions). With content approval, a row from someone without full
// control waits for approval.
func (s *Service) AddRow(ctx context.Context, open Open, data map[string]any) (Row, error) {
	rows, err := s.AddRows(ctx, open, []map[string]any{data})
	if err != nil {
		return Row{}, err
	}
	return rows[0], nil
}

// AddRows adds rows in one transaction and one statement, all or none,
// in the order given (a paste from a spreadsheet).
func (s *Service) AddRows(ctx context.Context, open Open, data []map[string]any) ([]Row, error) {
	if len(data) == 0 || len(data) > MaxBatch {
		return nil, fault.Invalid("rows_count", "Add 1 to 1,000 rows at a time")
	}
	var out []Row
	var afters []func()
	var table int64
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		t, a, err := open(ctx, q)
		if err != nil {
			return err
		}
		table = t.ID
		if !(t.AllowSubmit && a.Level >= acl.Read) {
			if err := acl.Need(a.Level, acl.Edit); err != nil {
				return err
			}
		}
		if err := LockForRows(ctx, q, t.ID); err != nil {
			return err
		}
		have, err := Columns(ctx, q, t.ID)
		if err != nil {
			return err
		}
		check := &checker{q: q, cols: have, optional: a.Unrequired, look: s.asWriter(a)}
		vals := make([]map[string]any, len(data))
		for i, d := range data {
			if a.Values != nil {
				d = a.Values(have)
			}
			if vals[i], err = check.check(ctx, d, nil); err != nil {
				return atRow(err, i, len(data))
			}
		}
		made, after, err := insertRows(ctx, q, t, a, vals)
		if err != nil {
			return err
		}
		afters = append(afters, after...)
		if err := q.TouchTable(ctx, store.TouchTableParams{ID: t.ID, Delta: int64(len(made))}); err != nil {
			return err
		}
		out = make([]Row, len(made))
		for i, r := range made {
			out[i] = rowOut(a, t, have, r)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, f := range afters {
		f()
	}
	changed := make([]int64, len(out))
	for i, r := range out {
		changed[i] = r.ID
	}
	s.changed(ctx, Change{Table: table, Rows: changed})
	return out, nil
}

// insertRows writes checked rows into t in one statement, in their
// order, and tells its hooks (content approval waits when the person has
// less than full control); what the hooks give back is run after the
// transaction. The table's count is the caller's to touch.
func insertRows(ctx context.Context, q *store.Queries, t store.TblTable, a Access, vals []map[string]any) ([]store.TblRow, []func(), error) {
	raws, approval := rowsToWrite(t, a, vals)
	pending := approval != nil
	made, err := q.CreateRows(ctx, store.CreateRowsParams{TableID: t.ID, Data: raws, Approval: approval, CreatedBy: a.Actor.ref()})
	if err != nil {
		return nil, nil, err
	}
	slices.SortFunc(made, func(x, y store.TblRow) int { return cmp.Compare(x.ID, y.ID) })
	var afters []func()
	for i, r := range made {
		after, err := heard(ctx, q, t, a, Write{Kind: "add", Row: r, Values: vals[i], Pending: pending})
		if err != nil {
			return nil, nil, err
		}
		if after != nil {
			afters = append(afters, after)
		}
	}
	return made, afters, nil
}

// rowsToWrite are rows' values as stored, and the approval they wait for
// (content approval, when the person has less than full control).
func rowsToWrite(t store.TblTable, a Access, vals []map[string]any) ([][]byte, *string) {
	raws := make([][]byte, len(vals))
	for i, v := range vals {
		raws[i], _ = json.Marshal(v)
	}
	if t.ContentApproval && a.Level < acl.Full {
		p := "pending"
		return raws, &p
	}
	return raws, nil
}

// atRow names the row of a batch a refusal is about (of several).
func atRow(err error, i, n int) error {
	if f, ok := fault.As(err); ok && n > 1 {
		return fault.Invalid(f.Code, "Row "+strconv.Itoa(i+1)+": "+f.Message)
	}
	return err
}

// RowChange is a change to one row: the values sent (the rest stay) over
// the version read (0: overwrite).
type RowChange struct {
	ID      int64          `json:"id"`
	Version int32          `json:"version,omitempty"`
	Data    map[string]any `json:"data"`
}

// ChangeRow changes a row's values (those sent; the rest stay). version
// guards against overwriting someone else's change (0: overwrite). The old
// values are kept as a version.
func (s *Service) ChangeRow(ctx context.Context, open Open, id int64, version int32, data map[string]any) (Row, error) {
	rows, err := s.ChangeRows(ctx, open, []RowChange{{ID: id, Version: version, Data: data}})
	if err != nil {
		return Row{}, err
	}
	return rows[0], nil
}

// ChangeRows changes rows in one transaction, all or none (a paste over
// cells, a fill down).
func (s *Service) ChangeRows(ctx context.Context, open Open, changes []RowChange) ([]Row, error) {
	if len(changes) == 0 || len(changes) > MaxBatch {
		return nil, fault.Invalid("rows_count", "Change 1 to 1,000 rows at a time")
	}
	var out []Row
	var afters []func()
	var table int64
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		t, a, err := open(ctx, q)
		if err != nil {
			return err
		}
		table = t.ID
		if err := LockForRows(ctx, q, t.ID); err != nil {
			return err
		}
		have, err := Columns(ctx, q, t.ID)
		if err != nil {
			return err
		}
		check := &checker{q: q, cols: have, optional: a.Unrequired, look: s.asWriter(a)}
		out = make([]Row, len(changes))
		for i, c := range changes {
			r, err := q.GetRowForUpdate(ctx, store.GetRowForUpdateParams{ID: c.ID, TableID: t.ID})
			if db.NotFound(err) || (err == nil && !Readable(t, a, r)) {
				return fault.NotFound
			}
			if err != nil {
				return err
			}
			lv := a.row(r.ScopeID)
			if !canEdit(lv, t, r.CreatedBy != nil && *r.CreatedBy == a.Actor.ID) {
				return fault.Forbidden
			}
			if c.Version != 0 && c.Version != r.Version {
				return fault.Conflict("item_changed", "Someone changed this row meanwhile; reload it")
			}
			old := map[string]any{}
			_ = json.Unmarshal(r.Data, &old)
			if a.Values != nil {
				c.Data = a.Values(have)
			}
			vals, err := check.check(ctx, c.Data, old)
			if err != nil {
				return atRow(err, i, len(changes))
			}
			if err := q.AddRowVersion(ctx, store.AddRowVersionParams{RowID: r.ID, Version: r.Version, Data: r.Data, ModifiedBy: r.ModifiedBy,
				ModifiedAt: r.ModifiedAt}); err != nil {
				return err
			}
			raw, _ := json.Marshal(vals)
			approval, approved := r.Approval, r.ApprovedValues
			pending := t.ContentApproval && lv < acl.Full
			settled := !pending && t.ContentApproval && r.Approval != nil && *r.Approval != "approved"
			switch {
			case !t.ContentApproval:
				approval, approved = nil, nil
			case pending:
				// Readers see a row with no decision (older than the
				// setting, or its owners' own), so it counts as approved.
				if r.Approval == nil || *r.Approval == "approved" {
					approved = r.Data
				}
				p := "pending"
				approval = &p
			case settled:
				// An owner's own save, as in a library: what they leave
				// is approved.
				p := "approved"
				approval, approved = &p, nil
			}
			next, err := q.UpdateRow(ctx, store.UpdateRowParams{ID: r.ID, TableID: t.ID, Data: raw, Approval: approval, ApprovedValues: approved,
				ModifiedBy: a.Actor.ref()})
			if err != nil {
				return err
			}
			after, err := heard(ctx, q, t, a, Write{Kind: "change", Row: next, Values: vals, Pending: pending, Approved: settled})
			if err != nil {
				return err
			}
			if after != nil {
				afters = append(afters, after)
			}
			out[i] = rowOut(a, t, have, next)
		}
		return q.TouchTable(ctx, store.TouchTableParams{ID: t.ID, Delta: 0})
	})
	if err != nil {
		return nil, err
	}
	for _, f := range afters {
		f()
	}
	changed := make([]int64, len(out))
	for i, r := range out {
		changed[i] = r.ID
	}
	s.changed(ctx, Change{Table: table, Rows: changed})
	return out, nil
}

// DeleteRow removes a row (as one who may edit it), with its own scope.
func (s *Service) DeleteRow(ctx context.Context, open Open, id int64) error {
	return s.DeleteRows(ctx, open, []int64{id})
}

// DeleteRows removes rows in one transaction, all or none.
func (s *Service) DeleteRows(ctx context.Context, open Open, ids []int64) error {
	if len(ids) == 0 || len(ids) > MaxBatch {
		return fault.Invalid("rows_count", "Delete 1 to 1,000 rows at a time")
	}
	var afters []func()
	var table int64
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		t, a, err := open(ctx, q)
		if err != nil {
			return err
		}
		table = t.ID
		// The table before the rows, as a change of columns takes them.
		if err := LockForRows(ctx, q, t.ID); err != nil {
			return err
		}
		for _, id := range ids {
			r, err := q.GetRowForUpdate(ctx, store.GetRowForUpdateParams{ID: id, TableID: t.ID})
			if db.NotFound(err) || (err == nil && !Readable(t, a, r)) {
				return fault.NotFound
			}
			if err != nil {
				return err
			}
			if !canEdit(a.row(r.ScopeID), t, r.CreatedBy != nil && *r.CreatedBy == a.Actor.ID) {
				return fault.Forbidden
			}
			vals := map[string]any{}
			_ = json.Unmarshal(r.Data, &vals)
			after, err := heard(ctx, q, t, a, Write{Kind: "delete", Row: r, Values: vals})
			if err != nil {
				return err
			}
			if after != nil {
				afters = append(afters, after)
			}
			if r.ScopeID != nil {
				if err := acl.DeleteScope(ctx, q, *r.ScopeID, t.SpaceID); err != nil {
					return err
				}
			}
			if err := q.DeleteRow(ctx, store.DeleteRowParams{ID: id, TableID: t.ID}); err != nil {
				return err
			}
		}
		return q.TouchTable(ctx, store.TouchTableParams{ID: t.ID, Delta: -int64(len(ids))})
	})
	if err != nil {
		return err
	}
	for _, f := range afters {
		f()
	}
	s.changed(ctx, Change{Table: table, Rows: ids, Gone: true})
	return nil
}

// RowVersion is an earlier state of a row.
type RowVersion struct {
	Version    int32          `json:"version"`
	Data       map[string]any `json:"data"`
	ModifiedAt time.Time      `json:"modified"`
	ModifiedBy string         `json:"modifiedBy"`
}

// RowVersions lists a row's earlier versions, newest first (editors of
// it).
func (s *Service) RowVersions(ctx context.Context, open Open, id int64) ([]RowVersion, error) {
	q := store.New(s.pool)
	_, a, r, err := readRow(ctx, q, open, id)
	if err != nil {
		return nil, err
	}
	if err := acl.Need(a.row(r.ScopeID), acl.Edit); err != nil {
		return nil, err
	}
	rows, err := q.RowVersions(ctx, id)
	if err != nil {
		return nil, err
	}
	out := make([]RowVersion, len(rows))
	for i, v := range rows {
		out[i] = RowVersion{Version: v.Version, ModifiedAt: v.ModifiedAt, ModifiedBy: v.ModifiedName, Data: map[string]any{}}
		_ = json.Unmarshal(v.Data, &out[i].Data)
	}
	return out, nil
}

// ------------------------------------------------------------------- form --

// FormView is what someone filling in a table's form sees.
type FormView struct {
	Table   Table         `json:"table"`
	Columns []cols.Column `json:"columns"`
	CanAdd  bool          `json:"canAdd"`
	// Lookups name the rows a lookup question may pick: the looked-up
	// tables' rows one can read.
	Lookups map[string]map[string]string `json:"lookups"`
}

// Form is a table's form: the columns it asks for, in order. lookup opens
// a looked-up table as the same person (its rights are its own home's).
func (s *Service) Form(ctx context.Context, open Open, lookup func(table int64) Open) (FormView, error) {
	q := store.New(s.pool)
	t, a, err := open(ctx, q)
	if err != nil {
		return FormView{}, err
	}
	if err := acl.Need(a.Level, acl.Read); err != nil {
		return FormView{}, err
	}
	have, err := Columns(ctx, q, t.ID)
	if err != nil {
		return FormView{}, err
	}
	info := Out(t, a.Level)
	out := FormView{Table: info, CanAdd: a.Level >= acl.Edit || t.AllowSubmit, Columns: []cols.Column{}, Lookups: map[string]map[string]string{}}
	pick := map[string]bool{}
	for _, k := range info.Form.Columns {
		pick[k] = true
	}
	for _, c := range have {
		if c.Kind == "calculated" || (len(pick) > 0 && !pick[c.Key] && !c.Required) {
			continue
		}
		out.Columns = append(out.Columns, c)
		if c.Kind == "lookup" {
			// The rows one may pick: the first 500 one can read.
			page, err := s.Rows(ctx, lookup(c.Settings.LookupListID), Query{Limit: 500, Sort: []cols.Sort{{Column: c.Settings.LookupColumn}}})
			if err != nil {
				continue
			}
			m := map[string]string{}
			for _, it := range page.Rows {
				m[strconv.FormatInt(it.ID, 10)], _ = it.Data[c.Settings.LookupColumn].(string)
			}
			out.Lookups[c.Key] = m
		}
	}
	return out, nil
}
