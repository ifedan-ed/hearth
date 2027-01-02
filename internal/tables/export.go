package tables

import (
	"bufio"
	"context"
	"encoding/csv"
	"io"
	"strconv"
	"strings"
	"time"

	"hearth/internal/fault"
	"hearth/internal/sheets"
	"hearth/internal/tables/cols"
)

// Export is a view's rows on their way out as a file (step T3): the
// first window read when it is made (so a refusal or a bad filter is an
// answer, not a broken download), the rest window by window by key as
// the file is written. Only the columns asked for go out, in their order:
// the view's shown columns, or the person's unsaved choice of them.
type Export struct {
	s     *Service
	open  Open
	rq    Query
	first RowsPage
	shown []exportCol
	// Title is the table's, for the file's name.
	Title string
}

// exportCol is one column of the file: a made column, or a row's built-in
// value (id, created, modified and by whom).
type exportCol struct {
	key, title, kind string
	col              cols.Column
}

// builtinTitles are the built-in values' titles, as the grid shows them
// (web/src/screens/tables/tapi.ts rowBuiltIns).
var builtinTitles = map[string]string{"id": "ID", "created": "Created", "modified": "Modified", "created_by": "Created by", "modified_by": "Modified by"}

// exportWindow is how many rows each read takes: the engine's largest.
const exportWindow = 500

// NewExport reads the first window of the view (rq; its Offset and After
// are ignored) and settles the columns: keys, or the view's own when
// keys is empty.
func (s *Service) NewExport(ctx context.Context, open Open, rq Query, keys []string) (*Export, error) {
	rq.Offset, rq.After, rq.Limit = 0, "", exportWindow
	p, err := s.Rows(ctx, open, rq)
	if err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		for _, v := range p.Views {
			if v.ID == p.ViewID {
				keys = v.Columns
			}
		}
	}
	byKey := map[string]cols.Column{}
	for _, c := range p.Columns {
		byKey[c.Key] = c
	}
	e := &Export{s: s, open: open, rq: rq, first: p, Title: p.Table.Title}
	for _, k := range keys {
		if c, ok := byKey[k]; ok {
			e.shown = append(e.shown, exportCol{key: k, title: c.Title, kind: c.Kind, col: c})
		} else if t, ok := builtinTitles[k]; ok {
			e.shown = append(e.shown, exportCol{key: k, title: t, kind: "builtin"})
		} else {
			return nil, fault.Invalid("export_columns", "No such column: "+k)
		}
	}
	if len(e.shown) == 0 {
		// A view with no columns chosen shows all of them.
		for _, c := range p.Columns {
			e.shown = append(e.shown, exportCol{key: c.Key, title: c.Title, kind: c.Kind, col: c})
		}
	}
	return e, nil
}

// each calls fn for every row of the view, with the names its window
// mentions, window by window.
func (e *Export) each(ctx context.Context, fn func(r Row, p *RowsPage) error) error {
	p := e.first
	for {
		for _, r := range p.Rows {
			if err := fn(r, &p); err != nil {
				return err
			}
		}
		if p.Next == "" || ctx.Err() != nil {
			return ctx.Err()
		}
		rq := e.rq
		rq.After = p.Next
		var err error
		if p, err = e.s.Rows(ctx, e.open, rq); err != nil {
			return err
		}
	}
}

// CSV writes the rows as comma-separated text in UTF-8 with the mark
// that makes Excel read it as UTF-8; times in loc.
func (e *Export) CSV(ctx context.Context, out io.Writer, loc *time.Location) error {
	bw := bufio.NewWriterSize(out, 64<<10)
	bw.WriteString("\ufeff")
	w := csv.NewWriter(bw)
	head := make([]string, len(e.shown))
	for i, c := range e.shown {
		head[i] = cellText(sheets.Cell{Text: c.title})
	}
	if err := w.Write(head); err != nil {
		return err
	}
	line := make([]string, len(e.shown))
	err := e.each(ctx, func(r Row, p *RowsPage) error {
		for i, c := range e.shown {
			line[i] = cellText(e.cell(c, r, p, loc))
		}
		return w.Write(line)
	})
	if err != nil {
		return err
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return err
	}
	return bw.Flush()
}

// XLSX writes the rows as a workbook of one sheet, each cell of its
// column's kind (numbers as numbers, dates as dates); times in loc.
func (e *Export) XLSX(ctx context.Context, out io.Writer, loc *time.Location) error {
	head := make([]string, len(e.shown))
	widths := make([]int, len(e.shown))
	for i, c := range e.shown {
		head[i] = c.title
		widths[i] = 14
		if c.kind == "text" || c.kind == "note" {
			widths[i] = 30
		}
		widths[i] = max(widths[i], len([]rune(c.title))+2)
	}
	x, err := sheets.NewXLSX(out, e.Title, widths)
	if err != nil {
		return err
	}
	if err := x.Header(head); err != nil {
		return err
	}
	line := make([]sheets.Cell, len(e.shown))
	err = e.each(ctx, func(r Row, p *RowsPage) error {
		for i, c := range e.shown {
			line[i] = e.cell(c, r, p, loc)
		}
		return x.Row(line)
	})
	if err != nil {
		return err
	}
	return x.Close()
}

// cell is one value of a row as a typed cell.
func (e *Export) cell(c exportCol, r Row, p *RowsPage, loc *time.Location) sheets.Cell {
	if c.kind == "builtin" {
		switch c.key {
		case "id":
			return sheets.Cell{Kind: sheets.Number, Num: float64(r.ID)}
		case "created":
			return sheets.Cell{Kind: sheets.DateTime, Time: r.CreatedAt.In(loc)}
		case "modified":
			return sheets.Cell{Kind: sheets.DateTime, Time: r.ModifiedAt.In(loc)}
		case "created_by":
			if r.CreatedBy == 0 {
				return sheets.Cell{Text: r.CreatedByName}
			}
			return sheets.Cell{Text: p.People[strconv.FormatInt(r.CreatedBy, 10)]}
		case "modified_by":
			return sheets.Cell{Text: p.People[strconv.FormatInt(r.ModifiedBy, 10)]}
		}
	}
	return valueCell(c.col, c.kind, r.Data[c.key], p, loc)
}

// valueCell is a column's value as a cell: kind is the column's, or a
// calculated column's result kind.
func valueCell(col cols.Column, kind string, v any, p *RowsPage, loc *time.Location) sheets.Cell {
	if v == nil {
		return sheets.Cell{}
	}
	switch kind {
	case "number", "currency", "rating":
		if f, ok := v.(float64); ok {
			return sheets.Cell{Kind: sheets.Number, Num: f}
		}
	case "boolean":
		if b, ok := v.(bool); ok {
			return sheets.Cell{Kind: sheets.Bool, Bool: b}
		}
	case "date":
		if s, ok := v.(string); ok {
			if t, err := time.Parse("2006-01-02", s); err == nil {
				return sheets.Cell{Kind: sheets.Date, Time: t}
			}
		}
	case "datetime":
		if s, ok := v.(string); ok {
			if t, err := time.Parse(time.RFC3339, s); err == nil {
				return sheets.Cell{Kind: sheets.DateTime, Time: t.In(loc)}
			}
		}
	case "multichoice":
		if xs, ok := v.([]any); ok {
			parts := make([]string, 0, len(xs))
			for _, x := range xs {
				if s, ok := x.(string); ok {
					parts = append(parts, s)
				}
			}
			return sheets.Cell{Text: strings.Join(parts, ", ")}
		}
	case "person":
		ids := cols.JSONIDs(v)
		names := make([]string, 0, len(ids))
		for _, id := range ids {
			names = append(names, p.People[strconv.FormatInt(id, 10)])
		}
		return sheets.Cell{Text: strings.Join(names, ", ")}
	case "lookup":
		ids := cols.JSONIDs(v)
		titles := make([]string, 0, len(ids))
		for _, id := range ids {
			titles = append(titles, p.Lookups[col.Key][strconv.FormatInt(id, 10)])
		}
		return sheets.Cell{Text: strings.Join(titles, ", ")}
	case "calculated":
		// Its result's kind; text when it has none.
		return valueCell(col, col.Settings.ResultKind, v, p, loc)
	}
	switch x := v.(type) {
	case string:
		return sheets.Cell{Text: x}
	case float64:
		return sheets.Cell{Kind: sheets.Number, Num: x}
	case bool:
		return sheets.Cell{Kind: sheets.Bool, Bool: x}
	}
	return sheets.Cell{}
}

// cellText is a cell as CSV text: numbers as written, yes/no, ISO dates,
// times to the minute (to the second when they have seconds, so an import
// of the file gives them back). A text starting with = + - @ (or a tab or a return)
// is kept from being read as a formula by a spreadsheet opening the file
// (CSV injection): a ' goes before it, as spreadsheets themselves do.
func cellText(c sheets.Cell) string {
	switch c.Kind {
	case sheets.Number:
		return strconv.FormatFloat(c.Num, 'f', -1, 64)
	case sheets.Bool:
		if c.Bool {
			return "Yes"
		}
		return "No"
	case sheets.Date:
		return c.Time.Format("2006-01-02")
	case sheets.DateTime:
		return clockText(c.Time)
	}
	if c.Text != "" && strings.ContainsRune("=+-@\t\r", rune(c.Text[0])) {
		return "'" + c.Text
	}
	return c.Text
}
