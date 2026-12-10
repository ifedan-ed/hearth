package main

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// query is one SQL text the previous release sends, and where it is.
type query struct {
	SQL   string
	Where string
}

// sqlMethods are the calls whose argument at the given index is a SQL
// text: pgx's pool, connection and transaction methods and a batch's Queue.
var sqlMethods = map[string]int{"Exec": 1, "Query": 1, "QueryRow": 1, "Queue": 0}

// extractQueries finds every SQL text the source tree under root sends
// that can be read without running it: sqlc's generated queries (constants
// starting "-- name:"), string literals and package constants passed to
// Exec, Query, QueryRow and a batch's Queue, and sqlc's CopyFrom calls
// (checked as the INSERT they amount to). SQL built at run time (fmt,
// concatenation) is not seen; the start-and-smoke run covers some of it.
// Test files are skipped: only what the server runs matters.
func extractQueries(root string) ([]query, error) {
	byDir := map[string][]*ast.File{}
	fset := token.NewFileSet()
	for _, top := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && (d.Name() == "testdata" || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			byDir[filepath.Dir(path)] = append(byDir[filepath.Dir(path)], f)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	seen := map[string]bool{}
	var out []query
	add := func(sql string, pos token.Pos) {
		if strings.TrimSpace(sql) == "" || seen[sql] {
			return
		}
		seen[sql] = true
		p := fset.Position(pos)
		rel, _ := filepath.Rel(root, p.Filename)
		out = append(out, query{SQL: sql, Where: fmt.Sprintf("%s:%d", rel, p.Line)})
	}
	for _, files := range byDir {
		consts := packageConsts(files)
		for _, c := range consts {
			if strings.HasPrefix(c.value, "-- name:") {
				add(c.value, c.pos)
			}
		}
		for _, f := range files {
			ast.Inspect(f, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if sel.Sel.Name == "CopyFrom" {
					if sql := copyFromInsert(call); sql != "" {
						add(sql, call.Pos())
					}
					return true
				}
				i, ok := sqlMethods[sel.Sel.Name]
				if !ok || len(call.Args) <= i {
					return true
				}
				if s, ok := stringValue(call.Args[i], consts); ok && looksLikeSQL(s) {
					add(s, call.Pos())
				}
				return true
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Where < out[j].Where })
	return out, nil
}

// constValue is a package-level string constant.
type constValue struct {
	value string
	pos   token.Pos
}

// packageConsts are a package's string constants given as one literal.
func packageConsts(files []*ast.File) map[string]constValue {
	out := map[string]constValue{}
	for _, f := range files {
		for _, decl := range f.Decls {
			g, ok := decl.(*ast.GenDecl)
			if !ok || g.Tok != token.CONST {
				continue
			}
			for _, spec := range g.Specs {
				vs := spec.(*ast.ValueSpec)
				for i, name := range vs.Names {
					if i < len(vs.Values) {
						if s, ok := literal(vs.Values[i]); ok {
							out[name.Name] = constValue{value: s, pos: vs.Pos()}
						}
					}
				}
			}
		}
	}
	return out
}

// stringValue is e's text when it is a string literal or one of the
// package's constants.
func stringValue(e ast.Expr, consts map[string]constValue) (string, bool) {
	if s, ok := literal(e); ok {
		return s, true
	}
	if id, ok := e.(*ast.Ident); ok {
		if c, ok := consts[id.Name]; ok {
			return c.value, true
		}
	}
	return "", false
}

func literal(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, err == nil
}

var sqlStart = regexp.MustCompile(`(?is)^\s*(--[^\n]*\n\s*)*(SELECT|INSERT|UPDATE|DELETE|WITH|MERGE)\b`)

// looksLikeSQL keeps only statements that can be planned: a Query of
// "LISTEN x" or a SET is not about the schema.
func looksLikeSQL(s string) bool { return sqlStart.MatchString(s) }

// copyFromInsert turns sqlc's q.db.CopyFrom(ctx, []string{"table"},
// []string{"a", "b"}, rows) into the INSERT it amounts to.
func copyFromInsert(call *ast.CallExpr) string {
	if len(call.Args) < 3 {
		return ""
	}
	table, cols := stringList(call.Args[1]), stringList(call.Args[2])
	if len(table) == 0 || len(cols) == 0 {
		return ""
	}
	params := make([]string, len(cols))
	for i := range cols {
		params[i] = "$" + strconv.Itoa(i+1)
	}
	return fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", strings.Join(table, "."), strings.Join(cols, ", "), strings.Join(params, ", "))
}

func stringList(e ast.Expr) []string {
	cl, ok := e.(*ast.CompositeLit)
	if !ok {
		return nil
	}
	var out []string
	for _, el := range cl.Elts {
		s, ok := literal(el)
		if !ok {
			return nil
		}
		out = append(out, s)
	}
	return out
}

// shape is what Postgres says of one statement on one schema: its
// parameter and result types from Describe, and whether a generic plan
// can be made for it (which also checks what planning needs: an ON
// CONFLICT's unique index, for one).
type shape struct {
	Err     string
	Params  []uint32
	Columns []string // "name:oid"
	PlanErr string
}

// describe asks conn for q's shape. Nothing is executed.
func describe(ctx context.Context, conn *pgx.Conn, sql string) shape {
	var s shape
	sd, err := conn.Prepare(ctx, "", sql)
	if err != nil {
		s.Err = pgMessage(err)
		return s
	}
	s.Params = sd.ParamOIDs
	for _, f := range sd.Fields {
		s.Columns = append(s.Columns, fmt.Sprintf("%s:%d", f.Name, f.DataTypeOID))
	}
	if _, err := conn.Exec(ctx, "EXPLAIN (GENERIC_PLAN) "+sql, pgx.QueryExecModeSimpleProtocol); err != nil {
		s.PlanErr = pgMessage(err)
	}
	return s
}

func pgMessage(err error) string {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return fmt.Sprintf("%s (SQLSTATE %s)", pe.Message, pe.Code)
	}
	return err.Error()
}

// required are a schema's columns an INSERT must name: NOT NULL with no
// default, not an identity and not generated. "table.column".
func required(ctx context.Context, conn *pgx.Conn) (map[string]bool, error) {
	rows, err := conn.Query(ctx, `SELECT c.relname || '.' || a.attname FROM pg_attribute a
		JOIN pg_class c ON c.oid = a.attrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p') AND a.attnum > 0 AND NOT a.attisdropped
		AND a.attnotnull AND NOT a.atthasdef AND a.attidentity = '' AND a.attgenerated = ''`)
	if err != nil {
		return nil, err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	out := map[string]bool{}
	for _, n := range names {
		out[n] = true
	}
	return out, err
}

var insertInto = regexp.MustCompile(`(?is)^\s*(?:--[^\n]*\n\s*)*INSERT\s+INTO\s+(?:public\.)?"?(\w+)"?\s*(?:AS\s+\w+\s*)?\(([^)]*)\)`)

// missingRequired lists the columns the new schema requires of an INSERT
// into its table that the statement leaves out and the old schema did not
// require (what the old schema required, the statement already gave).
func missingRequired(sql string, oldReq, newReq map[string]bool) []string {
	m := insertInto.FindStringSubmatch(sql)
	if m == nil {
		return nil
	}
	table := strings.ToLower(m[1])
	named := map[string]bool{}
	for _, c := range strings.Split(m[2], ",") {
		named[strings.ToLower(strings.Trim(strings.TrimSpace(c), `"`))] = true
	}
	var out []string
	for col := range newReq {
		t, c, _ := strings.Cut(col, ".")
		if t == table && !named[c] && !oldReq[col] {
			out = append(out, c)
		}
	}
	slices.Sort(out)
	return out
}

// queryBreak is one way the new schema breaks one of the previous
// release's statements.
type queryBreak struct {
	Where  string
	Reason string
	SQL    string
}

// queryReport is the query check's whole result.
type queryReport struct {
	Checked   int
	Unplanned int // statements Postgres could not describe on the old schema either
	Breaks    []queryBreak
}

// compareQueries describes every query on the old schema and the new one
// and reports what worked on the old and does not, or does differently,
// on the new. A statement that fails on the old schema too (several
// statements in one Exec, a temporary table) cannot be judged and is
// only counted.
func compareQueries(ctx context.Context, oldConn, newConn *pgx.Conn, qs []query) (queryReport, error) {
	oldReq, err := required(ctx, oldConn)
	if err != nil {
		return queryReport{}, err
	}
	newReq, err := required(ctx, newConn)
	if err != nil {
		return queryReport{}, err
	}
	var r queryReport
	for _, q := range qs {
		o := describe(ctx, oldConn, q.SQL)
		if o.Err != "" {
			r.Unplanned++
			continue
		}
		r.Checked++
		n := describe(ctx, newConn, q.SQL)
		var why string
		switch {
		case n.Err != "":
			why = "fails on the new schema: " + n.Err
		case !slices.Equal(o.Params, n.Params):
			why = fmt.Sprintf("its parameters' types change: %v -> %v", o.Params, n.Params)
		case !slices.Equal(o.Columns, n.Columns):
			why = fmt.Sprintf("its result changes: %v -> %v", o.Columns, n.Columns)
		case o.PlanErr == "" && n.PlanErr != "":
			why = "cannot be planned on the new schema: " + n.PlanErr
		default:
			if miss := missingRequired(q.SQL, oldReq, newReq); len(miss) > 0 {
				why = "leaves out columns the new schema requires: " + strings.Join(miss, ", ")
			}
		}
		if why != "" {
			r.Breaks = append(r.Breaks, queryBreak{Where: q.Where, Reason: why, SQL: firstLines(q.SQL, 3)})
		}
	}
	return r, nil
}

// firstLines shortens a statement for the report.
func firstLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = append(lines[:n], "...")
	}
	return strings.Join(lines, "\n    ")
}
