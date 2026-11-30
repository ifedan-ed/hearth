package tables_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"hearth/internal/acl"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/tables"
	"hearth/internal/tables/cols"
	"hearth/internal/testenv"
)

// The engine on a person's tables (no space): rights through the table's
// own scope, rows and versions, the row count, views of one's own, filters
// in groups of all and any, windows by key, and how far a lookup reaches.
// Spaces' lists are held to every earlier Spaces test (internal/httpapi).

type world struct {
	t    *testing.T
	ctx  context.Context
	svc  *tables.Service
	q    *store.Queries
	ada  tables.Actor
	ben  tables.Actor
	gus  tables.Actor
	gues tables.Actor
}

func newWorld(t *testing.T) world {
	pool := testenv.Postgres(t)
	ctx := context.Background()
	user := func(name, kind string) tables.Actor {
		var id int64
		if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, webauthn_handle, kind) VALUES ($1::text, 'x', sha256(convert_to($1::text, 'UTF8')), $2) RETURNING id`,
			name, kind).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return tables.Actor{ID: id, Name: name, Guest: kind == "guest"}
	}
	return world{t: t, ctx: ctx, svc: tables.New(pool), q: store.New(pool), ada: user("ada", "user"), ben: user("ben", "user"),
		gus: user("gus", "user"), gues: user("gues", "guest")}
}

func (w world) must(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

func code(err error) string {
	if f, ok := fault.As(err); ok {
		return f.Code
	}
	if errors.Is(err, fault.NotFound) {
		return "not_found"
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

func TestPersonalTables(t *testing.T) {
	w := newWorld(t)
	ctx := w.ctx
	if _, err := w.svc.Create(ctx, w.gues, tables.TableEdit{Title: "Mine"}); !errors.Is(err, fault.Forbidden) {
		t.Fatalf("a guest made a table: %v", err)
	}
	tb, err := w.svc.Create(ctx, w.ada, tables.TableEdit{Title: "Chores", Template: "tasks"})
	w.must(err)
	if tb.Level != "full" || tb.OwnerID != w.ada.ID || tb.SpaceID != 0 {
		t.Fatalf("made: %+v", tb)
	}
	if _, err := w.svc.Create(ctx, w.ada, tables.TableEdit{Title: "chores"}); code(err) != "list_taken" {
		t.Fatalf("a second table of the same name: %v", err)
	}
	ada, ben := w.svc.Open(w.ada, tb.ID), w.svc.Open(w.ben, tb.ID)
	if _, err := w.svc.Rows(ctx, ben, tables.Query{}); !errors.Is(err, fault.NotFound) {
		t.Fatalf("ben reads ada's table unshared: %v", err)
	}
	r, err := w.svc.AddRow(ctx, ada, map[string]any{"title": "Mow", "status": "In progress"})
	w.must(err)
	if _, err := w.svc.ChangeRow(ctx, ada, r.ID, r.Version, map[string]any{"title": "Mow the lawn"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.ChangeRow(ctx, ada, r.ID, r.Version, map[string]any{"title": "Stale"}); code(err) != "item_changed" {
		t.Fatalf("a change over an old version: %v", err)
	}
	vs, err := w.svc.RowVersions(ctx, ada, r.ID)
	if err != nil || len(vs) != 1 || vs[0].Data["title"] != "Mow" {
		t.Fatalf("versions %+v %v", vs, err)
	}
	if got, _ := w.svc.Get(ctx, ada); got.Rows != 1 {
		t.Fatalf("row count %d", got.Rows)
	}

	// Shared: ben reads, gus edits; a guest is not "everyone".
	w.must(w.svc.SetGrants(ctx, ada, []acl.Grant{{Kind: "user", ID: w.ada.ID, Level: "full"}, {Kind: "user", ID: w.ben.ID, Level: "read"},
		{Kind: "user", ID: w.gus.ID, Level: "edit"}}))
	if p, err := w.svc.Rows(ctx, ben, tables.Query{}); err != nil || len(p.Rows) != 1 || p.CanAdd || p.Rows[0].CanEdit {
		t.Fatalf("ben reading: %+v %v", p, err)
	}
	if _, err := w.svc.AddRow(ctx, ben, map[string]any{"title": "x"}); !errors.Is(err, fault.Forbidden) {
		t.Fatalf("ben added a row: %v", err)
	}
	if err := w.svc.SetGrants(ctx, w.svc.Open(w.gus, tb.ID), []acl.Grant{{Kind: "user", ID: w.gus.ID, Level: "full"}}); !errors.Is(err, fault.Forbidden) {
		t.Fatalf("an editor changed the sharing: %v", err)
	}
	mine, err := w.svc.Mine(ctx, w.ben)
	if err != nil || len(mine) != 1 || mine[0].ID != tb.ID || mine[0].Level != "read" {
		t.Fatalf("ben's tables %+v %v", mine, err)
	}
	if mine, _ := w.svc.Mine(ctx, w.gues); len(mine) != 0 {
		t.Fatalf("a guest's tables: %+v", mine)
	}

	// Only their own rows: gus sees and changes his alone, ada all.
	_, err = w.svc.Change(ctx, ada, tables.TableEdit{Title: "Chores", ItemRead: "own", ItemEdit: "own"})
	w.must(err)
	gr, err := w.svc.AddRow(ctx, w.svc.Open(w.gus, tb.ID), map[string]any{"title": "Rake"})
	w.must(err)
	if p, _ := w.svc.Rows(ctx, w.svc.Open(w.gus, tb.ID), tables.Query{}); len(p.Rows) != 1 || p.Rows[0].ID != gr.ID || p.Total != 1 {
		t.Fatalf("gus's own rows: %+v", p.Rows)
	}
	if _, err := w.svc.Row(ctx, w.svc.Open(w.gus, tb.ID), r.ID); !errors.Is(err, fault.NotFound) {
		t.Fatalf("gus read ada's row: %v", err)
	}
	if p, _ := w.svc.Rows(ctx, ada, tables.Query{}); len(p.Rows) != 2 || p.Total != 2 {
		t.Fatalf("ada's rows: %d", len(p.Rows))
	}
	w.must(w.svc.DeleteRow(ctx, ada, gr.ID))
	if got, _ := w.svc.Get(ctx, ada); got.Rows != 1 {
		t.Fatalf("row count after a delete: %d", got.Rows)
	}

	// Deleting the table takes its scope: nobody reaches it.
	if err := w.svc.Delete(ctx, w.svc.Open(w.gus, tb.ID)); !errors.Is(err, fault.Forbidden) {
		t.Fatalf("an editor deleted the table: %v", err)
	}
	w.must(w.svc.Delete(ctx, ada))
	if mine, _ := w.svc.Mine(ctx, w.ben); len(mine) != 0 {
		t.Fatal("the table outlived its delete")
	}
}

func TestViewsAndWhere(t *testing.T) {
	w := newWorld(t)
	ctx := w.ctx
	tb, err := w.svc.Create(ctx, w.ada, tables.TableEdit{Title: "Jobs", Template: "tasks"})
	w.must(err)
	ada, ben := w.svc.Open(w.ada, tb.ID), w.svc.Open(w.ben, tb.ID)
	w.must(w.svc.SetGrants(ctx, ada, []acl.Grant{{Kind: "user", ID: w.ada.ID, Level: "full"}, {Kind: "user", ID: w.ben.ID, Level: "read"}}))
	n, err := w.svc.AddColumn(ctx, ada, tables.TableColumn{Title: "Hours", Kind: "number"})
	w.must(err)
	for i, st := range []string{"Not started", "In progress", "Completed", "In progress", "Not started"} {
		_, err := w.svc.AddRow(ctx, ada, map[string]any{"title": fmt.Sprintf("Job %d", i), "status": st, "hours": float64(i)})
		w.must(err)
	}
	// ben keeps a view of his own: status in progress, or more than 3
	// hours; ada never sees it.
	mine, err := w.svc.SaveView(ctx, ben, 0, tables.TableViewEdit{Title: "Busy", Personal: true, Where: tables.Where{Match: "any",
		Filters: []cols.Filter{{Column: "status", Op: "eq", Value: "In progress"}, {Column: "hours", Op: "gt", Value: "3"}}},
		Sort: []cols.Sort{{Column: "hours", Desc: true}}})
	w.must(err)
	if !mine.Mine {
		t.Fatal("not marked as one's own")
	}
	if _, err := w.svc.SaveView(ctx, ben, 0, tables.TableViewEdit{Title: "Everyone's"}); !errors.Is(err, fault.Forbidden) {
		t.Fatalf("a reader made everyone's view: %v", err)
	}
	p, err := w.svc.Rows(ctx, ben, tables.Query{ViewID: mine.ID})
	w.must(err)
	var titles []string
	for _, r := range p.Rows {
		titles = append(titles, r.Data["title"].(string))
	}
	if fmt.Sprint(titles) != "[Job 4 Job 3 Job 1]" || p.Total != 3 {
		t.Fatalf("any of: %v (total %d)", titles, p.Total)
	}
	if p, _ := w.svc.Rows(ctx, ada, tables.Query{ViewID: mine.ID}); p.ViewID == mine.ID || len(p.Views) != 1 {
		t.Fatalf("ada sees ben's view: %+v", p.Views)
	}
	if err := w.svc.DeleteView(ctx, ada, mine.ID); !errors.Is(err, fault.NotFound) {
		t.Fatalf("ada deleted ben's view: %v", err)
	}
	// All of, with a group of any: not started and (hours 0 or hours 4).
	where := tables.Where{Match: "all", Filters: []cols.Filter{{Column: "status", Op: "eq", Value: "Not started"}},
		Groups: []tables.WhereGroup{{Match: "any", Filters: []cols.Filter{{Column: "hours", Op: "eq", Value: "0"}, {Column: "hours", Op: "eq", Value: "4"}}}}}
	if p, _ := w.svc.Rows(ctx, ada, tables.Query{Where: &where}); p.Total != 2 {
		t.Fatalf("all with a group of any: %d", p.Total)
	}
	where.Groups[0].Filters[1].Value = "9"
	if p, _ := w.svc.Rows(ctx, ada, tables.Query{Where: &where}); p.Total != 1 {
		t.Fatalf("all with a group of any, narrower: %d", p.Total)
	}
	// The only view of everyone's stays; a deleted column leaves the
	// views it was in.
	if err := w.svc.DeleteView(ctx, ada, p.Views[0].ID); code(err) != "last_view" {
		t.Fatalf("the last view deleted: %v", err)
	}
	w.must(w.svc.DeleteColumn(ctx, ada, n.ID))
	p, err = w.svc.Rows(ctx, ben, tables.Query{ViewID: mine.ID})
	w.must(err)
	if v := p.Views[len(p.Views)-1]; len(v.Where.Filters) != 1 || len(v.Sort) != 0 {
		t.Fatalf("ben's view after the column went: %+v", v)
	}
}

func TestWindowsByKey(t *testing.T) {
	w := newWorld(t)
	ctx := w.ctx
	tb, err := w.svc.Create(ctx, w.ada, tables.TableEdit{Title: "Many"})
	w.must(err)
	ada := w.svc.Open(w.ada, tb.ID)
	_, err = w.svc.AddColumn(ctx, ada, tables.TableColumn{Title: "Score", Kind: "number"})
	w.must(err)
	const n = 230
	for i := 0; i < n; i++ {
		data := map[string]any{"title": fmt.Sprintf("Row %03d", i)}
		if i%7 != 0 {
			data["score"] = float64(i % 13) // ties, and some empty
		}
		_, err := w.svc.AddRow(ctx, ada, data)
		w.must(err)
	}
	sort := []cols.Sort{{Column: "score", Desc: true}}
	seen := map[int64]bool{}
	var order []any // the scores in the order the windows gave them
	after, windows := "", 0
	for {
		p, err := w.svc.Rows(ctx, ada, tables.Query{Limit: 50, After: after, Sort: sort})
		w.must(err)
		windows++
		if windows == 1 && (!p.Counted || p.Total != n) {
			t.Fatalf("first window: counted %v total %d", p.Counted, p.Total)
		}
		if windows > 1 && p.Counted {
			t.Fatal("a later window counted again")
		}
		for _, r := range p.Rows {
			if seen[r.ID] {
				t.Fatalf("row %d twice", r.ID)
			}
			seen[r.ID] = true
			order = append(order, r.Data["score"])
		}
		if p.Next == "" {
			break
		}
		after = p.Next
	}
	// Highest first, empty values last.
	for i := 1; i < len(order); i++ {
		a, aok := order[i-1].(float64)
		b, bok := order[i].(float64)
		if (!aok && bok) || (aok && bok && b > a) {
			t.Fatalf("out of order at %d: %v then %v", i, order[i-1], order[i])
		}
	}
	if len(seen) != n || windows != 5 {
		t.Fatalf("%d rows in %d windows", len(seen), windows)
	}
	if _, err := w.svc.Rows(ctx, ada, tables.Query{After: "bm90IGEgY3Vyc29y"}); code(err) != "items_after" {
		t.Fatalf("a made-up next: %v", err)
	}
	// Search over every value finds a title and a number.
	if p, _ := w.svc.Rows(ctx, ada, tables.Query{Q: "row 01"}); p.Total != 10 {
		t.Fatalf("search: %d", p.Total)
	}
}

func TestLookupReach(t *testing.T) {
	w := newWorld(t)
	ctx := w.ctx
	people, err := w.svc.Create(ctx, w.ada, tables.TableEdit{Title: "People"})
	w.must(err)
	theirs, err := w.svc.Create(ctx, w.ben, tables.TableEdit{Title: "Secrets"})
	w.must(err)
	tb, err := w.svc.Create(ctx, w.ada, tables.TableEdit{Title: "Visits"})
	w.must(err)
	ada := w.svc.Open(w.ada, tb.ID)
	if _, err := w.svc.AddColumn(ctx, ada, tables.TableColumn{Title: "Who", Kind: "lookup", Settings: cols.ColumnSettings{LookupListID: theirs.ID}}); code(err) != "column_lookup" {
		t.Fatalf("a lookup into someone else's table: %v", err)
	}
	c, err := w.svc.AddColumn(ctx, ada, tables.TableColumn{Title: "Who", Kind: "lookup", Settings: cols.ColumnSettings{LookupListID: people.ID}})
	w.must(err)
	p, err := w.svc.AddRow(ctx, w.svc.Open(w.ada, people.ID), map[string]any{"title": "Grace"})
	w.must(err)
	if _, err := w.svc.AddRow(ctx, ada, map[string]any{"title": "Tea", c.Key: float64(p.ID + 1000)}); code(err) != "item_lookup" {
		t.Fatalf("a lookup to no row: %v", err)
	}
	_, err = w.svc.AddRow(ctx, ada, map[string]any{"title": "Tea", c.Key: float64(p.ID)})
	w.must(err)
	page, err := w.svc.Rows(ctx, ada, tables.Query{})
	w.must(err)
	if page.Lookups[c.Key][fmt.Sprint(p.ID)] != "Grace" {
		t.Fatalf("lookups %+v", page.Lookups)
	}
}

// Two changes of one row over the same version, at once: one is saved,
// the other is told the row changed (the row is locked for the change;
// without the lock both read the version and the second's kept version
// collided).
func TestChangesOverOneVersion(t *testing.T) {
	w := newWorld(t)
	ctx := w.ctx
	tb, err := w.svc.Create(ctx, w.ada, tables.TableEdit{Title: "Race"})
	w.must(err)
	open := w.svc.Open(w.ada, tb.ID)
	r, err := w.svc.AddRow(ctx, open, map[string]any{"title": "A"})
	w.must(err)
	for round := 0; round < 10; round++ {
		cur, err := w.svc.Row(ctx, open, r.ID)
		w.must(err)
		errs := make(chan error, 2)
		for k := 0; k < 2; k++ {
			go func(k int) {
				_, err := w.svc.ChangeRow(ctx, open, r.ID, cur.Version, map[string]any{"title": fmt.Sprintf("%d-%d", round, k)})
				errs <- err
			}(k)
		}
		ok, changed := 0, 0
		for k := 0; k < 2; k++ {
			switch err := <-errs; code(err) {
			case "":
				ok++
			case "item_changed":
				changed++
			default:
				t.Fatalf("round %d: %v", round, err)
			}
		}
		if ok != 1 || changed != 1 {
			t.Fatalf("round %d: %d saved, %d refused", round, ok, changed)
		}
	}
}
