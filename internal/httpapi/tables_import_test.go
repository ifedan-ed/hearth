package httpapi_test

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"
)

// waitImport polls an import until its run has ended, as the dialog does
// when its event stream is away.
func waitImport(t *testing.T, c *client, id int64) map[string]any {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		st := must(t, c.do("GET", fmt.Sprintf("/api/v1/table-imports/%d", id), nil), 200).body
		switch st["state"] {
		case "done", "failed", "cancelled":
			return st
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the import did not end within a minute")
	return nil
}

// TestTableImportApp walks the import through the API with the real jobs
// runner: a CSV uploaded and previewed, run into a new table in the
// background, the report and the rows left out; a table exported as a
// workbook and imported back into it; and the refusals (an old .xls, a
// guest's new table, someone else's import).
func TestTableImportApp(t *testing.T) {
	w := newSpaceWorld(t)
	e := w.e
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = e.app.Jobs.Run(ctx) }()

	file := "Name;Price;Count;Arrived\nKettle;12,50;3;2026-11-02\nToaster;8,00;x;2026-11-03\nLamp;1.234,00;1;2026-11-04\n"
	p := must(t, w.member.do("POST", "/api/v1/table-imports?name="+url.QueryEscape("Shop.csv"), []byte(file)), 201).body
	id := int64(num(t, p, "id"))
	cols := list(resp{body: p}, "columns")
	kinds := []string{}
	for _, c := range cols {
		m := obj(c)
		kinds = append(kinds, fmt.Sprint(m["title"], ":", obj(m["guess"])["kind"]))
	}
	if strings.Join(kinds, " ") != "Name:text Price:number Count:text Arrived:date" || p["header"] != true {
		t.Fatalf("preview %v", p)
	}
	plan := map[string]any{"title": "Shop", "header": true, "tz": "Africa/Lagos", "columns": []any{
		map[string]any{"index": 0, "title": "Name", "kind": "text"}, map[string]any{"index": 1, "title": "Price", "kind": "number"},
		map[string]any{"index": 2, "title": "Count", "kind": "number"}, map[string]any{"index": 3, "title": "Arrived", "kind": "date"}}}
	must(t, w.stranger.do("POST", fmt.Sprintf("/api/v1/table-imports/%d/run", id), plan), 404)
	st := must(t, w.member.do("POST", fmt.Sprintf("/api/v1/table-imports/%d/run", id), plan), 200).body
	if st["state"] != "queued" {
		t.Fatalf("run: %v", st)
	}
	st = waitImport(t, w.member, id)
	if st["state"] != "done" || st["imported"] != 2.0 || st["skipped"] != 1.0 {
		t.Fatalf("done: %v", st)
	}
	if pr := obj(st["problems"].([]any)[0]); pr["row"] != 3.0 || pr["problem"] != "Count: expected a number" {
		t.Fatalf("problems %v", st["problems"])
	}
	table := int64(num(t, st, "tableId"))
	rows := list(must(t, w.member.do("GET", fmt.Sprintf("/api/v1/tables/%d/rows", table), nil), 200), "rows")
	if len(rows) != 2 || obj(obj(rows[1])["data"])["price"] != 1234.0 {
		t.Fatalf("rows %v", rows)
	}
	left := must(t, w.member.do("GET", fmt.Sprintf("/api/v1/table-imports/%d/left-out", id), nil), 200)
	if !strings.Contains(string(left.raw), "3,Toaster,\"8,00\",x,2026-11-03,Count: expected a number") ||
		!strings.Contains(left.header.Get("Content-Disposition"), "Shop - left out.csv") {
		t.Fatalf("left out %q %v", left.raw, left.header)
	}
	must(t, w.stranger.do("GET", fmt.Sprintf("/api/v1/table-imports/%d/left-out", id), nil), 404)

	// Export the table as a workbook, import it back into the same table.
	x := must(t, w.member.do("GET", fmt.Sprintf("/api/v1/tables/%d/export?format=xlsx&tz=Africa/Lagos", table), nil), 200)
	p = must(t, w.member.do("POST", fmt.Sprintf("/api/v1/table-imports?name=Shop.xlsx&table=%d", table), x.raw), 201).body
	id = int64(num(t, p, "id"))
	mapped := []any{}
	for _, c := range list(resp{body: p}, "columns") {
		m := obj(c)
		if m["match"] == nil {
			mapped = append(mapped, map[string]any{"index": m["index"], "skip": true})
		} else {
			mapped = append(mapped, map[string]any{"index": m["index"], "key": m["match"]})
		}
	}
	must(t, w.member.do("POST", fmt.Sprintf("/api/v1/table-imports/%d/run", id), map[string]any{"tableId": table, "header": true, "columns": mapped}), 200)
	if st := waitImport(t, w.member, id); st["imported"] != 2.0 || st["skipped"] != 0.0 {
		t.Fatalf("the workbook back in: %v", st)
	}
	if n := must(t, w.member.do("GET", fmt.Sprintf("/api/v1/tables/%d", table), nil), 200).body["rows"]; n != 4.0 {
		t.Fatalf("rows after the workbook: %v", n)
	}
	// Someone who cannot see the table stages nothing into it.
	must(t, w.stranger.do("POST", fmt.Sprintf("/api/v1/table-imports?name=Shop.xlsx&table=%d", table), x.raw), 404)

	// Cancel a finished import: nothing changes, its state is answered.
	if st := must(t, w.member.do("POST", fmt.Sprintf("/api/v1/table-imports/%d/cancel", id), nil), 200).body; st["state"] != "done" {
		t.Fatalf("cancelled after it ended: %v", st)
	}

	// An old workbook and a file of no rows are refused with their reasons.
	if r := must(t, w.member.do("POST", "/api/v1/table-imports?name=old.xls", []byte("Name\tCount\n")), 422); !strings.Contains(string(r.raw), ".xlsx") {
		t.Fatalf("an .xls: %s", r.raw)
	}
	must(t, w.member.do("POST", "/api/v1/table-imports?name=none.csv", []byte("\n\n")), 422)
	e.user("gina", false, "guest")
	gc := e.client()
	must(t, gc.signin("gina", pw), 200)
	must(t, gc.do("POST", "/api/v1/table-imports?name=a.csv", []byte(file)), 403)
}
