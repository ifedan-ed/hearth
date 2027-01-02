package tables_test

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"

	"hearth/internal/acl"
	"hearth/internal/db/store"
	"hearth/internal/tables"
	"hearth/internal/tables/cols"
)

// A table under content approval as its readers meet it: a change that
// waits is not in the rows, nor told by their order, a filter, a search,
// the sums, a window's Next or another table's lookup; rejected, the
// approved values stay; the setting switched off or on leaves everyone
// with what they see.
func TestContentApprovalForReaders(t *testing.T) {
	w := newWorld(t)
	ctx := w.ctx
	tb, err := w.svc.Create(ctx, w.ada, tables.TableEdit{Title: "Prices", ContentApproval: true})
	w.must(err)
	ada, gus, ben := w.svc.Open(w.ada, tb.ID), w.svc.Open(w.gus, tb.ID), w.svc.Open(w.ben, tb.ID)
	share := func(open tables.Open) {
		w.must(w.svc.SetGrants(ctx, open, []acl.Grant{{Kind: "user", ID: w.ada.ID, Level: "full"}, {Kind: "user", ID: w.ben.ID, Level: "read"},
			{Kind: "user", ID: w.gus.ID, Level: "edit"}}))
	}
	share(ada)
	amount, err := w.svc.AddColumn(ctx, ada, tables.TableColumn{Title: "Amount", Kind: "number"})
	w.must(err)
	_, err = w.svc.AddRow(ctx, ada, map[string]any{"title": "Mid", "amount": 5.0})
	w.must(err)
	row, err := w.svc.AddRow(ctx, gus, map[string]any{"title": "Alpha", "amount": 1.0})
	w.must(err)
	decide := func(outcome string) {
		t.Helper()
		w.must(w.q.SetRowApproval(ctx, store.SetRowApprovalParams{ID: row.ID, TableID: tb.ID, Approval: &outcome}))
	}
	change := func(data map[string]any) {
		t.Helper()
		_, err := w.svc.ChangeRow(ctx, gus, row.ID, 0, data)
		w.must(err)
	}
	sees := func(what string, open tables.Open, want string) {
		t.Helper()
		r, err := w.svc.Row(ctx, open, row.ID)
		if got := fmt.Sprint(r.Data["title"], " ", r.Data["amount"]); err != nil || got != want {
			t.Errorf("%s: %s %v, want %s", what, got, err, want)
		}
	}
	decide("approved")
	change(map[string]any{"title": "Zulu", "amount": 99.0})
	sees("a reader, while it waits", ben, "Alpha 1")
	sees("an editor", gus, "Zulu 99")

	byTitle := []cols.Sort{{Column: "title"}}
	titles := func(open tables.Open, rq tables.Query) string {
		t.Helper()
		rq.Sort = byTitle
		p, err := w.svc.Rows(ctx, open, rq)
		w.must(err)
		var out []string
		for _, r := range p.Rows {
			out = append(out, r.Data["title"].(string))
		}
		if p.Counted && p.Next == "" && p.Total != int64(len(out)) {
			t.Errorf("counted %d of %q", p.Total, out)
		}
		return strings.Join(out, ",")
	}
	is := func(col, op, v string) tables.Query {
		return tables.Query{Where: &tables.Where{Match: "all", Filters: []cols.Filter{{Column: col, Op: op, Value: v}}}}
	}
	for _, c := range []struct {
		name          string
		rq            tables.Query
		reads, writes string
	}{
		{"the order", tables.Query{}, "Alpha,Mid", "Mid,Zulu"},
		{"equals", is("amount", "eq", "99"), "", "Zulu"},
		{"equals, as approved", is("amount", "eq", "1"), "Alpha", ""},
		{"over", is("amount", "gt", "50"), "", "Zulu"},
		{"contains", is("title", "contains", "zul"), "", "Zulu"},
		{"a search", tables.Query{Q: "zulu"}, "", "Zulu"},
		{"a search, as approved", tables.Query{Q: "alpha"}, "Alpha", ""},
	} {
		if got := titles(ben, c.rq); got != c.reads {
			t.Errorf("%s: a reader finds %q, want %q", c.name, got, c.reads)
		}
		if got := titles(gus, c.rq); got != c.writes {
			t.Errorf("%s: an editor finds %q, want %q", c.name, got, c.writes)
		}
	}
	p, err := w.svc.Rows(ctx, ben, tables.Query{Limit: 1, Sort: byTitle})
	w.must(err)
	if next, err := base64.RawURLEncoding.DecodeString(p.Next); err != nil || !strings.Contains(string(next), "alpha") {
		t.Errorf("a window's next: %s %v", next, err)
	}
	if got := titles(ben, tables.Query{Limit: 1, After: p.Next}); got != "Mid" {
		t.Errorf("the next window: %q", got)
	}
	group := "title"
	sum, err := w.svc.Summary(ctx, ben, tables.Query{Group: &group}, map[string]string{"amount": "max"})
	w.must(err)
	if sum.Values["amount"] != 5.0 || len(sum.Groups) != 2 || *sum.Groups[0].Value != "Alpha" {
		t.Errorf("the sums: %+v", sum)
	}

	// Another table that looks the row up, open to the same people.
	other, err := w.svc.Create(ctx, w.ada, tables.TableEdit{Title: "Orders"})
	w.must(err)
	orders := w.svc.Open(w.ada, other.ID)
	share(orders)
	_, err = w.svc.AddColumn(ctx, orders, tables.TableColumn{Title: "Price", Kind: "lookup", Settings: cols.ColumnSettings{LookupListID: tb.ID, LookupColumn: "title"}})
	w.must(err)
	_, err = w.svc.AddRow(ctx, orders, map[string]any{"title": "One", "price": float64(row.ID)})
	w.must(err)
	p, err = w.svc.Rows(ctx, w.svc.Open(w.ben, other.ID), tables.Query{})
	w.must(err)
	if got := p.Lookups["price"][fmt.Sprint(row.ID)]; got != "Alpha" {
		t.Errorf("looked up: %q", got)
	}

	decide("rejected")
	sees("a reader, once rejected", ben, "Alpha 1")
	if got := titles(ben, tables.Query{}); got != "Alpha,Mid" {
		t.Errorf("the rows, once rejected: %q", got)
	}
	if r, _ := w.svc.Row(ctx, ben, row.ID); r.Approval != "approved" {
		t.Errorf("a reader's values are %q", r.Approval)
	}

	// Switched off, all see the latest, after the next change too.
	change(map[string]any{"title": "Yankee"})
	_, err = w.svc.Change(ctx, ada, tables.TableEdit{Title: "Prices"})
	w.must(err)
	sees("a reader, approval off", ben, "Yankee 99")
	change(map[string]any{"title": "X-ray"})
	sees("a reader, changed while off", ben, "X-ray 99")
	if got := titles(ben, tables.Query{Q: "x-ray"}); got != "X-ray" {
		t.Errorf("a search while off: %q", got)
	}
	// Switched on, that stays until the next change is approved.
	_, err = w.svc.Change(ctx, ada, tables.TableEdit{Title: "Prices", ContentApproval: true})
	w.must(err)
	sees("a reader, approval on again", ben, "X-ray 99")
	change(map[string]any{"title": "Whisky", "amount": 7.0})
	sees("a reader, the first change since", ben, "X-ray 99")

	// A column deleted while a change waits leaves no value behind for a
	// new one of its name.
	w.must(w.svc.DeleteColumn(ctx, ada, amount.ID))
	_, err = w.svc.AddColumn(ctx, ada, tables.TableColumn{Title: "Amount", Kind: "number"})
	w.must(err)
	sees("a reader, a new column of the name", ben, "X-ray <nil>")
}
