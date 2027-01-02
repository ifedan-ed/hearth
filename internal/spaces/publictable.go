package spaces

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"hearth/internal/fault"
	"hearth/internal/tables"
	"hearth/internal/tables/cols"
)

// A shown table as its own public page (internal/spaces/site, "Tables"
// in the published space's navigation): the rows of the table's default
// view as a plain table, read as PublicList reads a list block's rows
// (openTable: a reader's rights, never a row with permissions of its
// own).
//
// A visitor is a stranger, so columns that name people or how to reach
// them are left out whatever the view shows: person, email and phone
// columns, a lookup (its titles are another table's, which the link may
// not show) and a calculated column (its formula may read any of
// those).

// publicColumns are the kinds of column a public table shows.
var publicColumns = map[string]bool{"text": true, "note": true, "number": true, "currency": true, "boolean": true, "date": true,
	"datetime": true, "choice": true, "multichoice": true, "url": true, "rating": true}

// publicTableRows is the most rows a public table's page lists.
const publicTableRows = 500

// PubColumn is a column of a public table; Num: numbers, set at the right.
type PubColumn struct {
	Title string
	Num   bool
}

// PubTable is a shown table as a visitor reads it: its columns and each
// row's values as text, in the columns' order. More: the table holds
// more rows than are listed.
type PubTable struct {
	ID          int64
	Title       string
	Description string
	Columns     []PubColumn
	Rows        [][]string
	More        bool
}

// PublicTable is a table the link shows, through its default view.
func (s *Service) PublicTable(ctx context.Context, p *Publication, id int64) (PubTable, error) {
	if !p.ListShown(id) {
		return PubTable{}, fault.NotFound
	}
	page, err := s.tables.Rows(ctx, p.openTable(id), tables.Query{Limit: publicTableRows})
	if err != nil {
		return PubTable{}, err
	}
	out := PubTable{ID: id, Title: page.Table.Title, Description: page.Table.Description, Rows: [][]string{}, More: page.Next != ""}
	// The view's columns in its order; a view that names none shows all.
	shown := page.Columns
	if i := slices.IndexFunc(page.Views, func(v tables.TableView) bool { return v.ID == page.ViewID }); i >= 0 && len(page.Views[i].Columns) > 0 {
		shown = nil
		for _, key := range page.Views[i].Columns {
			if j := slices.IndexFunc(page.Columns, func(c cols.Column) bool { return c.Key == key }); j >= 0 {
				shown = append(shown, page.Columns[j])
			}
		}
	}
	shown = slices.DeleteFunc(slices.Clone(shown), func(c cols.Column) bool { return !publicColumns[c.Kind] })
	for _, c := range shown {
		out.Columns = append(out.Columns, PubColumn{Title: c.Title, Num: c.Kind == "number" || c.Kind == "currency" || c.Kind == "rating"})
	}
	for _, r := range page.Rows {
		row := make([]string, len(shown))
		for i, c := range shown {
			row[i] = publicValue(c, r.Data[c.Key])
		}
		out.Rows = append(out.Rows, row)
	}
	return out, nil
}

// publicValue is a cell as text: dates as a page's dates, times in UTC and
// saying so (the site has no script to turn them), numbers with
// the column's places (a currency after its code), yes or no, several
// choices joined by commas.
func publicValue(c cols.Column, v any) string {
	switch x := v.(type) {
	case string:
		if c.Kind == "date" || c.Kind == "datetime" {
			if t, ok := parseWhen(x); ok {
				if c.Kind == "datetime" {
					return t.Format("2 Jan 2006, 15:04 MST")
				}
				return t.Format("2 Jan 2006")
			}
		}
		return x
	case float64:
		places := -1
		if c.Settings.Decimals != nil {
			places = *c.Settings.Decimals
		} else if c.Kind == "currency" {
			places = 2
		}
		n := strconv.FormatFloat(x, 'f', places, 64)
		if c.Kind == "currency" && c.Settings.Currency != "" {
			return c.Settings.Currency + " " + n
		}
		return n
	case bool:
		if x {
			return "Yes"
		}
		return "No"
	case []any:
		parts := make([]string, 0, len(x))
		for _, e := range x {
			if s, ok := e.(string); ok {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ", ")
	}
	return ""
}
