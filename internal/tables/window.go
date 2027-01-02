package tables

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"hearth/internal/acl"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/tables/cols"
)

// A view as SQL: the rows one may read (by the table's level, rows'
// scopes, "own rows only" and content approval), the view's filters and
// sort, a search over every value and one window of rows. Values are
// always arguments, never SQL text. The plans, and why each piece is
// shaped as it is, are in docs/performance.md, "Tables at scale".

// sqlArgs collects a statement's arguments and names them $1, $2...
type sqlArgs []any

func (a *sqlArgs) add(v any) string {
	*a = append(*a, v)
	return "$" + strconv.Itoa(len(*a))
}

// window is one window of a view's rows, with the total when it was
// counted and where the next window starts.
type window struct {
	rows    []store.TblRow
	total   int64
	counted bool
	next    string
}

// spec is what a window is cut from: the view's filters and order, a
// search, and where it starts.
type spec struct {
	where  Where
	sorts  []cols.Sort
	q      string
	offset int
	after  string
	limit  int
}

// conditions are the WHERE of a view's rows, before any window: what one
// may read, the filters and the search. ok is false when one may read no
// row at all.
func conditions(args *sqlArgs, t store.TblTable, a Access, byKey map[string]cols.Column, sp spec) (where []string, ok bool, err error) {
	where = []string{"table_id = " + args.add(t.ID)}
	// Rows with their own scope are readable where that scope says so;
	// the others where the table does.
	readable := a.Level >= acl.Read
	switch {
	case readable && len(a.RowScopes) > 0:
		where = append(where, "(scope_id IS NULL OR scope_id = ANY("+args.add(a.RowScopes)+"::bigint[]))")
	case readable && a.RowLevel != nil:
		where = append(where, "scope_id IS NULL")
	case readable:
		// A table whose rows have no scopes of their own.
	case len(a.RowScopes) > 0:
		where = append(where, "scope_id = ANY("+args.add(a.RowScopes)+"::bigint[])")
	default:
		return nil, false, nil
	}
	if t.ItemRead == "own" && a.Level < acl.Full {
		where = append(where, "created_by = "+args.add(a.Actor.ID))
	}
	if t.ContentApproval {
		// Readers see approved rows, earlier approved values of changed
		// ones, and their own.
		if readers := readersRows(args, a); readers != "" {
			where = append(where, "(approval IS NULL OR approval = 'approved' OR approved_values IS NOT NULL OR created_by = "+args.add(a.Actor.ID)+
				" OR NOT "+readers+")")
		}
	}
	cond, err := whereSQL(args, sp.where, byKey, a.Actor.ID)
	if err != nil {
		return nil, false, err
	}
	if cond != "" {
		where = append(where, cond)
	}
	if q := strings.TrimSpace(sp.q); q != "" {
		// search_text: the values in lower case, with a trigram index.
		where = append(where, "search_text LIKE '%' || "+args.add(strings.ToLower(likeEscape(q)))+" || '%'")
	}
	return where, true, nil
}

// readersRows are the rows one may read and not edit, as a condition: ""
// for none of them, "true" for all. A row's own scope may say otherwise
// than the table (Access.row).
func readersRows(args *sqlArgs, a Access) string {
	edits := []int64{}
	for _, sc := range a.RowScopes {
		if a.row(&sc) >= acl.Edit {
			edits = append(edits, sc)
		}
	}
	switch {
	case a.Level >= acl.Edit && len(edits) == len(a.RowScopes):
		return ""
	case a.Level < acl.Edit && len(edits) == 0:
		return "true"
	}
	return "(CASE WHEN scope_id IS NULL THEN " + strconv.FormatBool(a.Level < acl.Edit) + " ELSE scope_id <> ALL(" + args.add(edits) + "::bigint[]) END)"
}

// rowsFrom is what a view reads from: the rows, or, for someone who sees
// the approved values of a row whose change waits (showsApprovedValues),
// the rows with those values in their place. So the order, the filters,
// the search, the sums and a window's Next say nothing of a change the
// rows themselves do not show. Only then: the values' indexes serve
// everyone else.
func rowsFrom(args *sqlArgs, t store.TblTable, a Access) string {
	if !t.ContentApproval {
		return "tbl_rows"
	}
	readers := readersRows(args, a)
	if readers == "" {
		return "tbl_rows"
	}
	waits := "approval <> 'approved' AND approved_values IS NOT NULL AND created_by IS DISTINCT FROM " + args.add(a.Actor.ID) + " AND " + readers
	return "(SELECT id, table_id, CASE WHEN " + waits + " THEN approved_values ELSE data END AS data, scope_id, version, approval, " +
		"approved_values, created_by, created_at, modified_by, modified_at, " +
		// As the stored column is made (migration 00078).
		"CASE WHEN " + waits + " THEN lower(jsonb_path_query_array(approved_values, 'strict $.*')::text) ELSE search_text END AS search_text " +
		"FROM tbl_rows) tbl_rows"
}

// whereSQL is a Where as one condition ("" when it has no filters).
func whereSQL(args *sqlArgs, w Where, byKey map[string]cols.Column, me int64) (string, error) {
	join := func(match string, parts []string) string {
		if len(parts) == 0 {
			return ""
		}
		if len(parts) == 1 {
			return parts[0]
		}
		op := " AND "
		if match == "any" {
			op = " OR "
		}
		return "(" + strings.Join(parts, op) + ")"
	}
	var parts []string
	for _, f := range w.Filters {
		c, err := filterSQL(args, f, byKey, me)
		if err != nil {
			return "", err
		}
		parts = append(parts, c)
	}
	for _, g := range w.Groups {
		var inner []string
		for _, f := range g.Filters {
			c, err := filterSQL(args, f, byKey, me)
			if err != nil {
				return "", err
			}
			inner = append(inner, c)
		}
		if c := join(g.Match, inner); c != "" {
			parts = append(parts, c)
		}
	}
	return join(w.Match, parts), nil
}

// queryRows runs a view as SQL and cuts one window of rows. A window
// starts after a row (sp.after: the last row's sort values and id, so the
// database walks on from there) or at a position (sp.offset, a jump). The
// total is a statement of its own, run beside the first window only:
// counted inside the window (count(*) OVER ()) it kept every matching
// row's values before answering 200 (decisions.md, "Tables: the engine's
// fixes at 50,000 rows").
func (s *Service) queryRows(ctx context.Context, t store.TblTable, a Access, have []cols.Column, sp spec) (window, error) {
	var args sqlArgs
	byKey := make(map[string]cols.Column, len(have))
	for _, c := range have {
		byKey[c.Key] = c
	}
	where, ok, err := conditions(&args, t, a, byKey, sp)
	if err != nil {
		return window{}, err
	}
	if !ok {
		return window{rows: []store.TblRow{}, counted: true}, nil
	}
	from := rowsFrom(&args, t, a)
	// The count needs only the conditions so far.
	countArgs := append(sqlArgs{}, args...)
	countSQL := "SELECT count(*) FROM " + from + " WHERE " + strings.Join(where, " AND ")

	var keys []sortKey
	for _, so := range sp.sorts {
		if expr, typ, ok := sortSQL(&args, so.Column, byKey); ok {
			keys = append(keys, sortKey{expr: expr, typ: typ, desc: so.Desc})
		}
	}
	keys = append(keys, sortKey{expr: "id", typ: "bigint"})
	if sp.after != "" {
		cond, err := afterSQL(&args, keys, sp.after)
		if err != nil {
			return window{}, err
		}
		where = append(where, cond)
	}
	order := make([]string, len(keys))
	pick := make([]string, len(keys))
	for i, k := range keys {
		order[i] = k.expr + k.dir()
		pick[i] = "(" + k.expr + ")::text"
	}
	sql := "SELECT id, table_id, data, scope_id, version, approval, approved_values, created_by, created_at, modified_by, modified_at, " +
		"ARRAY[" + strings.Join(pick, ", ") + "] FROM " + from + " WHERE " + strings.Join(where, " AND ") +
		// LIMIT and OFFSET are written as numbers, never parameters: with
		// a parameter, pgx's prepared statement turns into a generic
		// plan after five runs, which cannot know the window is small
		// and sorted every matching row first (120 ms a window at
		// 50,000 rows against 2 ms).
		" ORDER BY " + strings.Join(order, ", ") + " LIMIT " + strconv.Itoa(sp.limit+1)
	if sp.after == "" && sp.offset > 0 {
		sql += " OFFSET " + strconv.Itoa(sp.offset)
	}

	out := window{rows: make([]store.TblRow, 0, sp.limit)}
	var g errgroup.Group
	if sp.after == "" && sp.offset == 0 {
		out.counted = true
		g.Go(func() error { return s.pool.QueryRow(ctx, countSQL, countArgs...).Scan(&out.total) })
	}
	g.Go(func() error {
		rows, err := s.pool.Query(ctx, sql, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		var last []*string
		for rows.Next() {
			var r store.TblRow
			var vals []*string
			if err := rows.Scan(&r.ID, &r.TableID, &r.Data, &r.ScopeID, &r.Version, &r.Approval, &r.ApprovedValues, &r.CreatedBy,
				&r.CreatedAt, &r.ModifiedBy, &r.ModifiedAt, &vals); err != nil {
				return err
			}
			if len(out.rows) == sp.limit {
				// One row more than asked for: there is a next window.
				out.next = cursor(last)
				break
			}
			out.rows = append(out.rows, r)
			last = vals
		}
		return rows.Err()
	})
	return out, g.Wait()
}

// sortKey is one key of a view's order: its SQL, the type its values are
// compared as, and its direction. Empty values sort last either way.
type sortKey struct {
	expr, typ string
	desc      bool
}

func (k sortKey) dir() string {
	if k.desc {
		return " DESC NULLS LAST"
	}
	return " ASC NULLS LAST"
}

// cursor is a row's sort values as a window's Next: plain JSON (a list of
// texts, null for an empty value), base64 for the address.
func cursor(vals []*string) string {
	b, _ := json.Marshal(vals)
	return base64.RawURLEncoding.EncodeToString(b)
}

// afterSQL is "comes after this row" in the view's order: equal on the
// first keys and after on the next, for each key in turn. Empty values
// sort last, so after an empty value only rows with the same empty value
// and a later next key follow.
func afterSQL(args *sqlArgs, keys []sortKey, after string) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(after)
	var vals []*string
	if err == nil {
		err = json.Unmarshal(raw, &vals)
	}
	if err != nil || len(vals) != len(keys) || vals[len(vals)-1] == nil {
		return "", fault.Invalid("items_after", "Not a window's next")
	}
	var any []string
	for i, k := range keys {
		var all []string
		for j := 0; j < i; j++ {
			if vals[j] == nil {
				all = append(all, keys[j].expr+" IS NULL")
			} else {
				all = append(all, keys[j].expr+" = "+args.add(*vals[j])+"::text::"+keys[j].typ)
			}
		}
		if vals[i] == nil {
			continue // nothing comes after an empty value on this key
		}
		v := args.add(*vals[i]) + "::text::" + k.typ
		op := " > "
		if k.desc {
			op = " < "
		}
		cond := k.expr + op + v
		if k.expr != "id" {
			cond = "(" + cond + " OR " + k.expr + " IS NULL)"
		}
		any = append(any, "("+strings.Join(append(all, cond), " AND ")+")")
	}
	if len(any) == 0 {
		return "false", nil
	}
	return "(" + strings.Join(any, " OR ") + ")", nil
}

func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// columnExpr is a column's value in SQL, typed for comparing: the row's
// own columns for built-ins, else the JSON value cast by kind.
func columnExpr(args *sqlArgs, key string, byKey map[string]cols.Column) (string, string, bool) {
	switch key {
	case "id":
		return "id", "number", true
	case "created":
		return "created_at", "datetime", true
	case "modified":
		return "modified_at", "datetime", true
	case "created_by":
		return "created_by", "builtin_person", true
	case "modified_by":
		return "modified_by", "builtin_person", true
	}
	c, ok := byKey[key]
	kind := c.Kind
	if !ok || kind == "calculated" {
		return "", "", false
	}
	k := args.add(key)
	switch kind {
	case "number", "currency", "rating", "lookup":
		return "(data->>" + k + ")::numeric", kind, true
	case "boolean":
		return "(data->>" + k + ")::boolean", kind, true
	case "multichoice", "person":
		return "(data->" + k + ")", kind, true
	}
	return "(data->>" + k + ")", kind, true
}

// sortSQL is a column's value to sort by, and the SQL type its values
// compare as (a window's Next carries them as text: afterSQL).
func sortSQL(args *sqlArgs, key string, byKey map[string]cols.Column) (string, string, bool) {
	expr, kind, ok := columnExpr(args, key, byKey)
	if !ok {
		return "", "", false
	}
	switch kind {
	case "multichoice", "person":
		// The first choice or person, as text.
		return "(" + expr + "->>0)", "text", true
	case "text", "note", "choice", "url", "email", "phone":
		return "lower(" + expr + ")", "text", true
	case "number", "currency", "rating", "lookup":
		return expr, "numeric", true
	case "boolean":
		return expr, "boolean", true
	case "builtin_person":
		return expr, "bigint", true
	case "datetime":
		if expr == "created_at" || expr == "modified_at" {
			return expr, "timestamptz", true
		}
	}
	return expr, "text", true
}

// holds is "the row's value under key is v" as containment, which the
// rows' GIN index answers (tbl_rows_values, jsonb_path_ops): 26 against
// 106 ms for two such filters at 200,000 rows (decisions.md, "Tables: the
// engine's fixes at 50,000 rows").
func holds(args *sqlArgs, key string, v any) string {
	b, _ := json.Marshal(map[string]any{key: v})
	return "data @> " + args.add(string(b)) + "::jsonb"
}

// filterSQL is one filter as a condition.
func filterSQL(args *sqlArgs, f cols.Filter, byKey map[string]cols.Column, me int64) (string, error) {
	// holds below does not use expr: it takes back the argument expr
	// added (Postgres refuses a parameter that nothing uses).
	mark := len(*args)
	expr, kind, ok := columnExpr(args, f.Column, byKey)
	cut := false
	holds := func(args *sqlArgs, key string, v any) string {
		if !cut {
			*args, cut = (*args)[:mark], true
		}
		return holds(args, key, v)
	}
	if !ok {
		return "", fault.Invalid("view_filter", "Cannot filter on "+f.Column)
	}
	val := f.Value
	switch strings.ToLower(val) {
	case "[me]":
		val = strconv.FormatInt(me, 10)
	case "[today]":
		val = time.Now().Format("2006-01-02")
	}
	switch f.Op {
	case "empty", "notempty":
		cond := expr + " IS NULL"
		if strings.HasPrefix(expr, "(data->") {
			cond = "(" + expr + " IS NULL OR " + expr + "::text IN ('\"\"', '[]', ''))"
		}
		if f.Op == "notempty" {
			cond = "NOT " + cond
		}
		return cond, nil
	case "contains":
		return "lower(" + expr + "::text) LIKE '%' || " + args.add(strings.ToLower(likeEscape(val))) + " || '%'", nil
	}
	ops := map[string]string{"eq": "=", "ne": "IS DISTINCT FROM", "lt": "<", "gt": ">", "le": "<=", "ge": ">="}
	op, ok := ops[f.Op]
	if !ok {
		return "", fault.Invalid("view_filter", "Unknown operator")
	}
	switch kind {
	case "number", "currency", "rating", "lookup":
		n, err := strconv.ParseFloat(val, 64)
		if err != nil {
			return "", fault.Invalid("view_filter", "Not a number: "+val)
		}
		// A row's number is its own column, not one of its values.
		if f.Op == "eq" && f.Column != "id" {
			return holds(args, f.Column, n), nil
		}
		return expr + " " + op + " " + args.add(val) + "::numeric", nil
	case "boolean":
		b := val == "true" || val == "yes" || val == "1"
		if f.Op == "eq" && b {
			return holds(args, f.Column, true), nil
		}
		return "COALESCE(" + expr + ", false) " + op + " " + args.add(b), nil
	case "builtin_person":
		id, err := strconv.ParseInt(val, 10, 64)
		if err != nil {
			return "", fault.Invalid("view_filter", "Not a person")
		}
		return expr + " " + op + " " + args.add(id), nil
	case "person", "multichoice":
		// Holds the person or choice (as a single value or in a list).
		var elem any = val
		if kind == "person" {
			id, err := strconv.ParseInt(val, 10, 64)
			if err != nil {
				return "", fault.Invalid("view_filter", "Not a person")
			}
			elem = id
		}
		// As containment, so the GIN index answers either shape.
		has := "(" + holds(args, f.Column, elem) + " OR " + holds(args, f.Column, []any{elem}) + ")"
		switch f.Op {
		case "eq":
			return has, nil
		case "ne":
			return "NOT COALESCE(" + has + ", false)", nil
		}
		return "", fault.Invalid("view_filter", "Use equals or not equals here")
	case "datetime":
		// A day is the whole of it: from its start to the next one's. A
		// column's values are texts that sort as their times do.
		at := func(t time.Time) string {
			if strings.HasPrefix(expr, "(data->>") {
				return args.add(t.Format(time.DateOnly))
			}
			return args.add(t)
		}
		if day, err := time.Parse(time.DateOnly, val); err == nil {
			next := day.AddDate(0, 0, 1)
			switch f.Op {
			case "eq":
				return "(" + expr + " >= " + at(day) + " AND " + expr + " < " + at(next) + ")", nil
			case "ne":
				return "(" + expr + " IS NULL OR " + expr + " < " + at(day) + " OR " + expr + " >= " + at(next) + ")", nil
			case "le":
				return expr + " < " + at(next), nil
			case "gt":
				return expr + " >= " + at(next), nil
			}
			return expr + " " + op + " " + at(day), nil
		}
		if strings.HasPrefix(expr, "(data->>") {
			return expr + " " + op + " " + args.add(val), nil
		}
		t, err := time.Parse(time.RFC3339, val)
		if err != nil {
			return "", fault.Invalid("view_filter", "Not a date")
		}
		return expr + " " + op + " " + args.add(t), nil
	}
	if kind == "choice" && f.Op == "eq" {
		// A choice is stored as written in the column's settings, so
		// equality with one of them is containment; any other text
		// stays case-insensitive.
		for _, ch := range byKey[f.Column].Settings.Choices {
			if strings.EqualFold(ch, val) {
				return holds(args, f.Column, ch), nil
			}
		}
	}
	return "lower(" + expr + ") " + op + " lower(" + args.add(val) + ")", nil
}
