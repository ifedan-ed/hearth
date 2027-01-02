package tables_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"io"
	"regexp"
	"strings"
	"testing"
	"time"

	"hearth/internal/extract"
	"hearth/internal/tables"
	"hearth/internal/tables/cols"
)

// TestExport writes a view of a table of every common kind as CSV and as
// a workbook and reads both back: CSV by encoding/csv (the header, each
// kind's text, a formula-like text kept from being one, the BOM), the
// workbook by internal/extract (the text a search indexes) and by its own
// sheet XML (numbers as numbers, dates as dates, yes/no as booleans). The
// view's filter and a chosen order of columns hold; a person who cannot
// read the table gets no file.
func TestExport(t *testing.T) {
	w := newWorld(t)
	ctx := w.ctx
	tb, err := w.svc.Create(ctx, w.ada, tables.TableEdit{Title: "Orders", Template: "tasks"})
	w.must(err)
	ada := w.svc.Open(w.ada, tb.ID)
	for _, c := range []tables.TableColumn{
		{Title: "Amount", Kind: "number"}, {Title: "Paid", Kind: "boolean"}, {Title: "Shipped", Kind: "datetime"},
	} {
		_, err := w.svc.AddColumn(ctx, ada, c)
		w.must(err)
	}
	_, err = w.svc.AddRows(ctx, ada, []map[string]any{
		{"title": "Chairs, oak", "status": "In progress", "amount": 1234.5, "paid": true, "due_date": "2026-12-01", "shipped": "2026-11-20T09:30:00Z"},
		{"title": "=HYPERLINK(\"x\")", "status": "Not started", "amount": -3.0, "paid": false},
		{"title": "Café ünïcode 東京", "status": "Completed"},
	})
	w.must(err)
	keys := []string{"title", "amount", "paid", "due_date", "shipped", "status"}
	loc, _ := time.LoadLocation("Africa/Lagos")

	e, err := w.svc.NewExport(ctx, ada, tables.Query{}, keys)
	w.must(err)
	var buf bytes.Buffer
	w.must(e.CSV(ctx, &buf, loc))
	if !bytes.HasPrefix(buf.Bytes(), []byte("\ufeff")) {
		t.Fatal("no byte order mark: Excel would read the file as ANSI")
	}
	recs, err := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(buf.Bytes(), []byte("\ufeff")))).ReadAll()
	w.must(err)
	if strings.Join(recs[0], "|") != "Title|Amount|Paid|Due date|Shipped|Status" {
		t.Fatalf("header %q", recs[0])
	}
	byTitle := map[string][]string{}
	for _, r := range recs[1:] {
		byTitle[r[0]] = r
	}
	if r := byTitle["Chairs, oak"]; strings.Join(r, "|") != "Chairs, oak|1234.5|Yes|2026-12-01|2026-11-20 10:30|In progress" {
		t.Fatalf("a row as CSV: %q", r)
	}
	if _, ok := byTitle[`'=HYPERLINK("x")`]; !ok {
		t.Fatalf("a formula-like text not guarded: %q", recs)
	}
	if _, ok := byTitle["Café ünïcode 東京"]; !ok || len(recs) != 4 {
		t.Fatalf("rows %q", recs)
	}

	// The workbook, with the view's filter: only what is in progress.
	e, err = w.svc.NewExport(ctx, ada, tables.Query{Where: &tables.Where{Match: "all", Filters: []cols.Filter{{Column: "status", Op: "eq", Value: "In progress"}}}}, keys)
	w.must(err)
	buf.Reset()
	w.must(e.XLSX(ctx, &buf, loc))
	text, err := extract.New(nil).Text(context.Background(), "Orders.xlsx", "", buf.Bytes())
	w.must(err)
	if !strings.Contains(text, "Chairs, oak") || strings.Contains(text, "HYPERLINK") {
		t.Fatalf("the workbook's text through extract: %q", text)
	}
	sheet := part(t, buf.Bytes(), "xl/worksheets/sheet1.xml")
	for _, want := range []string{
		`<c r="B2"><v>1234.5</v></c>`,           // a number as a number
		`<c r="C2" t="b"><v>1</v></c>`,          // yes as a boolean
		`<c r="D2" s="1"><v>46357</v></c>`,      // 2026-12-01 as a date
		`<c r="E2" s="2"><v>46346.4375</v></c>`, // 10:30 in Lagos as a date and time
		`<pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/>`,
	} {
		if !strings.Contains(sheet, want) {
			t.Errorf("sheet lacks %s", want)
		}
	}
	if n := len(regexp.MustCompile(`<row `).FindAllString(sheet, -1)); n != 2 {
		t.Fatalf("rows in the sheet: %d (the header and one)", n)
	}

	// People and looked-up rows by their names, one and several.
	makers, err := w.svc.Create(ctx, w.ada, tables.TableEdit{Title: "Makers"})
	w.must(err)
	oak, err := w.svc.AddRow(ctx, w.svc.Open(w.ada, makers.ID), map[string]any{"title": "Oak & Sons"})
	w.must(err)
	for _, c := range []tables.TableColumn{
		{Title: "Helpers", Kind: "person", Settings: cols.ColumnSettings{Multiple: true}},
		{Title: "Maker", Kind: "lookup", Settings: cols.ColumnSettings{LookupListID: makers.ID, LookupColumn: "title"}},
		{Title: "=1+1", Kind: "text"},
	} {
		_, err := w.svc.AddColumn(ctx, ada, c)
		w.must(err)
	}
	_, err = w.svc.AddRow(ctx, ada, map[string]any{"title": "Stool", "assigned_to": float64(w.ben.ID),
		"helpers": []any{float64(w.ada.ID), float64(w.gus.ID)}, "maker": float64(oak.ID)})
	w.must(err)
	stool := tables.Query{Where: &tables.Where{Match: "all", Filters: []cols.Filter{{Column: "title", Op: "eq", Value: "Stool"}}}}
	e, err = w.svc.NewExport(ctx, ada, stool, []string{"title", "assigned_to", "helpers", "maker", "c_1_1"})
	w.must(err)
	buf.Reset()
	w.must(e.CSV(ctx, &buf, loc))
	if !strings.Contains(buf.String(), "Maker,'=1+1\nStool,ben,\"ada, gus\",Oak & Sons,\n") {
		t.Errorf("people and looked-up rows as CSV: %q", buf.String())
	}
	buf.Reset()
	w.must(e.XLSX(ctx, &buf, loc))
	if text, err := extract.New(nil).Text(ctx, "Orders.xlsx", "", buf.Bytes()); err != nil || !strings.Contains(text, "Oak & Sons") || !strings.Contains(text, "ada, gus") {
		t.Errorf("people and looked-up rows in the workbook: %q %v", text, err)
	}

	// No file for someone the table is not shared with.
	if _, err := w.svc.NewExport(ctx, w.svc.Open(w.ben, tb.ID), tables.Query{}, nil); code(err) != "not_found" {
		t.Fatalf("ben exported ada's table: %v", err)
	}
	if _, err := w.svc.NewExport(ctx, ada, tables.Query{}, []string{"nope"}); code(err) != "export_columns" {
		t.Fatalf("an unknown column: %v", err)
	}
}

// part is one file of a zip, as text.
func part(t *testing.T, data []byte, name string) string {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	f, err := z.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(f)
	return string(b)
}
