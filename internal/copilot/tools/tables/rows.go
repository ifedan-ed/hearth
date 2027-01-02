package tables

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/copilot/tool"
	tablessvc "hearth/internal/tables"
	"hearth/internal/tables/cols"
)

// The Tables tools: read_table, make_table, add_rows and change_rows.

var tableAccess = tool.Access{Area: "tables", Check: "tablessvc.Service through its Open as the person: the table's acl scope (or the space's rules for a space's list); rows they may add or edit only"}

// setKinds are the column kinds the Copilot makes and writes; a person,
// a lookup or a formula is set in Tables itself.
var setKinds = []string{"text", "note", "number", "currency", "boolean", "date", "datetime", "choice", "multichoice", "url", "email", "phone", "rating"}

func (m module) readTable() *tool.Tool {
	return &tool.Tool{
		Name:        "read_table",
		Areas:       tool.Areas{tool.AreaFiles: tool.Whole},
		Title:       "Read a table",
		Description: "Without table: list the person's tables. With table (number or title): its columns and rows, 50 at a time from offset; search filters rows.",
		Params:      `{"type":"object","properties":{"table":{"type":"string"},"search":{"type":"string"},"offset":{"type":"integer","minimum":0}}}`,
		Access:      tableAccess, Parallel: true, Needs: m.tablesOn,
		Timeout: 30 * time.Second, MaxResult: 16000,
		Label: func(a tool.Args) string {
			if t := a.Str("table"); t != "" {
				return "Reading the table " + t
			}
			return "Listing tables"
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			if c.Args.Str("table") == "" {
				return m.listTables(ctx, c)
			}
			t, open, err := m.table(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			off := max(int(c.Args.Num("offset")), 0)
			page, err := m.Tables.Rows(ctx, open, tablessvc.Query{Q: c.Args.Str("search"), Offset: off, Limit: pageRows})
			if err != nil {
				return tool.Result{}, err
			}
			var b strings.Builder
			fmt.Fprintf(&b, "Table %d, %s (%s rows; you may %s). Columns: %s\n", t.ID, t.Title, strconv.FormatInt(t.Rows, 10), t.Level, columnsLine(page.Columns))
			for _, r := range page.Rows {
				b.WriteString(rowLine(r, page.Columns) + "\n")
			}
			shown := fmt.Sprintf("rows %d to %d", off+1, off+len(page.Rows))
			if len(page.Rows) == 0 {
				shown = "no rows"
			}
			if page.Counted {
				shown += fmt.Sprintf(" of %d", page.Total)
			}
			b.WriteString(shown)
			if page.Next != "" || len(page.Rows) == pageRows {
				fmt.Fprintf(&b, "; offset %d reads on", off+len(page.Rows))
			}
			return tool.Result{Text: b.String(), Note: tool.Count(len(page.Rows), "row"), Link: tableLink(t.ID)}, nil
		},
	}
}

// listTables is read_table with no table: the person's tables.
func (m module) listTables(ctx context.Context, c *tool.Call) (tool.Result, error) {
	mine, err := m.Tables.Mine(ctx, actor(c.Person))
	if err != nil {
		return tool.Result{}, err
	}
	if len(mine) == 0 {
		return tool.Result{Text: "They have no tables.", Note: "none"}, nil
	}
	var lines []string
	for i, t := range mine {
		if i == 100 {
			lines = append(lines, fmt.Sprintf("... and %d more", len(mine)-100))
			break
		}
		lines = append(lines, fmt.Sprintf("Table %d, %s: %d rows, changed %s", t.ID, t.Title, t.Rows, when(c, t.ModifiedAt)))
	}
	return tool.Result{Text: strings.Join(lines, "\n"), Note: tool.Count(len(mine), "table"), Link: "/tables"}, nil
}

// columnsLine names the columns, their kinds and a choice column's choices.
func columnsLine(cs []cols.Column) string {
	parts := make([]string, 0, len(cs))
	for _, c := range cs {
		p := c.Title + " (" + c.Kind
		if len(c.Settings.Choices) > 0 {
			p += ": " + strings.Join(c.Settings.Choices, ", ")
		}
		parts = append(parts, p+")")
	}
	return strings.Join(parts, "; ")
}

// rowLine is a row as one line: its number and its values by column.
func rowLine(r tablessvc.Row, cs []cols.Column) string {
	var parts []string
	for _, c := range cs {
		if v := valueText(r.Data[c.Key]); v != "" {
			parts = append(parts, c.Title+": "+v)
		}
	}
	return fmt.Sprintf("row %d: %s", r.ID, strings.Join(parts, "; "))
}

// values maps a row's values given by column title (or key) to the
// table's keys, refusing a column that is not there or not set here.
func values(given map[string]any, cs []cols.Column) (map[string]any, error) {
	out := make(map[string]any, len(given))
	for _, name := range sorted(given) {
		i := -1
		for j, c := range cs {
			if c.Key == name || strings.EqualFold(c.Title, strings.TrimSpace(name)) {
				i = j
				break
			}
		}
		if i < 0 {
			return nil, tool.Refuse("no column " + strconv.Quote(name) + "; the columns are " + columnsLine(cs))
		}
		if !slices.Contains(setKinds, cs[i].Kind) {
			return nil, tool.Refuse(cs[i].Title + " is a " + cs[i].Kind + " column, set in Tables itself")
		}
		out[cs[i].Key] = given[name]
	}
	if len(out) == 0 {
		return nil, tool.Refuse("a row needs at least one value")
	}
	return out, nil
}

// shownValues is a row's values for the card, by column title.
func shownValues(data map[string]any, cs []cols.Column) string {
	var parts []string
	for _, c := range cs {
		if v, ok := data[c.Key]; ok {
			parts = append(parts, c.Title+": "+valueText(v))
		}
	}
	return strings.Join(parts, "; ")
}

// newColumn is a column make_table makes.
type newColumn struct {
	Title   string   `json:"title"`
	Kind    string   `json:"kind"`
	Choices []string `json:"choices"`
}

func (m module) makeTable() *tool.Tool {
	return &tool.Tool{
		Name:        "make_table",
		Areas:       tool.Areas{tool.AreaFiles: tool.Whole},
		Title:       "Make a table",
		Kind:        tool.Action,
		Description: "Make a new table in Tables with its columns. The first text column holds each row's title. kind: " + strings.Join(setKinds, ", ") + "; choices for choice and multichoice.",
		Params: `{"type":"object","properties":{"title":{"type":"string"},"columns":{"type":"array","maxItems":` + strconv.Itoa(maxColumns) + `,"items":{"type":"object","properties":{` +
			`"title":{"type":"string"},"kind":{"type":"string"},"choices":{"type":"array","items":{"type":"string"}}},"required":["title","kind"]}}},"required":["title","columns"]}`,
		Access: tool.Access{Area: "tables", Check: "tablessvc.Service.Create as the person (members only, not guests): a new table of theirs, its maker with full control"},
		Needs:  m.tablesOn, Timeout: 30 * time.Second, MaxResult: 1000,
		Label: func(a tool.Args) string { return "Making the table " + a.Str("title") },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			title, cs, err := planTable(c)
			if err != nil {
				return tool.Proposal{}, err
			}
			var lines []string
			for _, col := range cs {
				l := col.Title + ": " + col.Kind
				if len(col.Choices) > 0 {
					l += " (" + strings.Join(col.Choices, ", ") + ")"
				}
				lines = append(lines, l)
			}
			return tool.Proposal{Summary: "Make the table " + title, Fields: []tool.ActionField{{Label: "Title", Value: title}, {Label: "Columns", Value: strings.Join(lines, "\n")}}}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			title, cs, err := planTable(c)
			if err != nil {
				return tool.Result{}, err
			}
			a := actor(c.Person)
			t, err := m.Tables.Create(ctx, a, tablessvc.TableEdit{Title: title, Template: "custom"})
			if err != nil {
				return tool.Result{}, err
			}
			open := m.Tables.Open(a, t.ID)
			if err := m.addColumns(ctx, open, cs); err != nil {
				return tool.Result{}, tool.Partly(fmt.Sprintf("table %d is made, but not all its columns", t.ID), err)
			}
			return tool.Result{Text: fmt.Sprintf("Done: made table %d, %s, with %s.", t.ID, t.Title, tool.Count(len(cs), "column")), Note: "made " + t.Title, Link: tableLink(t.ID)}, nil
		},
	}
}

// planTable checks make_table's title and columns.
func planTable(c *tool.Call) (string, []newColumn, error) {
	title := strings.TrimSpace(c.Args.Str("title"))
	if title == "" {
		return "", nil, tool.Refuse("the table needs a title")
	}
	var cs []newColumn
	if err := decode(c.Args, "columns", "a list of {title, kind, choices}", &cs); err != nil {
		return "", nil, err
	}
	if len(cs) == 0 || len(cs) > maxColumns {
		return "", nil, tool.Refuse(fmt.Sprintf("give 1 to %d columns", maxColumns))
	}
	seen := map[string]bool{}
	for i := range cs {
		col := &cs[i]
		col.Title, col.Kind = strings.TrimSpace(col.Title), strings.ToLower(strings.TrimSpace(col.Kind))
		if col.Title == "" || seen[strings.ToLower(col.Title)] {
			return "", nil, tool.Refuse("each column needs a title of its own")
		}
		seen[strings.ToLower(col.Title)] = true
		if !slices.Contains(setKinds, col.Kind) {
			return "", nil, tool.Refuse(col.Title + ": kind is one of " + strings.Join(setKinds, ", "))
		}
		choice := col.Kind == "choice" || col.Kind == "multichoice"
		if choice && len(col.Choices) == 0 {
			return "", nil, tool.Refuse(col.Title + " needs its choices")
		}
		if !choice {
			col.Choices = nil
		}
	}
	return title, cs, nil
}

// addColumns gives a new table its columns: the first text column
// becomes the table's own title column (renamed), the rest are added.
func (m module) addColumns(ctx context.Context, open tablessvc.Open, cs []newColumn) error {
	page, err := m.Tables.Rows(ctx, open, tablessvc.Query{Limit: 1})
	if err != nil {
		return err
	}
	for i, col := range cs {
		if i == 0 && col.Kind == "text" {
			for _, have := range page.Columns {
				if have.Key == "title" {
					if _, err := m.Tables.ChangeColumn(ctx, open, have.ID, tablessvc.ColumnEdit{Title: col.Title, Required: have.Required, Settings: have.Settings, Position: have.Position}); err != nil {
						return err
					}
				}
			}
			continue
		}
		if _, err := m.Tables.AddColumn(ctx, open, tablessvc.TableColumn{Title: col.Title, Kind: col.Kind, Settings: cols.ColumnSettings{Choices: col.Choices}}); err != nil {
			return err
		}
	}
	return nil
}

func (m module) addRows() *tool.Tool {
	return &tool.Tool{
		Name:        "add_rows",
		Areas:       tool.Areas{tool.AreaFiles: tool.Whole},
		Title:       "Add rows",
		Kind:        tool.Action,
		Description: "Add rows to a table: each row an object of values by column title.",
		Params: `{"type":"object","properties":{"table":{"type":"string"},"rows":{"type":"array","maxItems":` + strconv.Itoa(maxChange) + `,"items":{"type":"object"}}},` +
			`"required":["table","rows"]}`,
		Access: tableAccess, Needs: m.tablesOn, Timeout: 30 * time.Second, MaxResult: 1000,
		Label: func(a tool.Args) string { return "Adding rows to " + a.Str("table") },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			t, _, data, cs, err := m.planRows(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			lines := make([]string, len(data))
			for i, d := range data {
				lines[i] = shownValues(d, cs)
			}
			return tool.Proposal{Summary: "Add " + tool.Count(len(data), "row") + " to " + t.Title, Fields: []tool.ActionField{
				{Label: "Table", Value: t.Title}, {Label: tool.Count(len(data), "row"), Value: strings.Join(lines, "\n")}}}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			t, open, data, _, err := m.planRows(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			rows, err := m.Tables.AddRows(ctx, open, data)
			if err != nil {
				return tool.Result{}, err
			}
			ids := make([]string, len(rows))
			for i, r := range rows {
				ids[i] = strconv.FormatInt(r.ID, 10)
			}
			return tool.Result{Text: fmt.Sprintf("Done: added %s to %s (rows %s).", tool.Count(len(rows), "row"), t.Title, strings.Join(ids, ", ")),
				Note: tool.Count(len(rows), "row"), Link: tableLink(t.ID)}, nil
		},
	}
}

// planRows checks add_rows: a table the person may add to, and each
// row's values by the table's keys.
func (m module) planRows(ctx context.Context, c *tool.Call) (tablessvc.Table, tablessvc.Open, []map[string]any, []cols.Column, error) {
	t, open, err := m.table(ctx, c)
	if err != nil {
		return t, nil, nil, nil, err
	}
	var given []map[string]any
	if err := decode(c.Args, "rows", "a list of objects of values by column title", &given); err != nil {
		return t, nil, nil, nil, err
	}
	if len(given) == 0 || len(given) > maxChange {
		return t, nil, nil, nil, tool.Refuse(fmt.Sprintf("add 1 to %d rows at once", maxChange))
	}
	page, err := m.Tables.Rows(ctx, open, tablessvc.Query{Limit: 1})
	if err != nil {
		return t, nil, nil, nil, err
	}
	if !page.CanAdd {
		return t, nil, nil, nil, tool.Refuse("you may not add rows to " + t.Title)
	}
	data := make([]map[string]any, len(given))
	for i, g := range given {
		if data[i], err = values(g, page.Columns); err != nil {
			return t, nil, nil, nil, err
		}
	}
	return t, open, data, page.Columns, nil
}

// rowEdit is one change change_rows makes.
type rowEdit struct {
	Row    int64          `json:"row"`
	Values map[string]any `json:"values"`
}

func (m module) changeRows() *tool.Tool {
	return &tool.Tool{
		Name:        "change_rows",
		Areas:       tool.Areas{tool.AreaFiles: tool.Whole},
		Title:       "Change rows",
		Kind:        tool.Action,
		Description: "Change values of rows of a table (row numbers from read_table): only the values given change.",
		Params: `{"type":"object","properties":{"table":{"type":"string"},"changes":{"type":"array","maxItems":` + strconv.Itoa(maxChange) + `,"items":{"type":"object","properties":{` +
			`"row":{"type":"integer"},"values":{"type":"object"}},"required":["row","values"]}}},"required":["table","changes"]}`,
		Access: tableAccess, Needs: m.tablesOn, Timeout: 30 * time.Second, MaxResult: 1000,
		Label: func(a tool.Args) string { return "Changing rows of " + a.Str("table") },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			t, _, changes, lines, err := m.planChanges(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			return tool.Proposal{Summary: "Change " + tool.Count(len(changes), "row") + " of " + t.Title, Fields: []tool.ActionField{
				{Label: "Table", Value: t.Title}, {Label: "Changes", Value: strings.Join(lines, "\n")}}}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			t, open, changes, _, err := m.planChanges(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			if _, err := m.Tables.ChangeRows(ctx, open, changes); err != nil {
				return tool.Result{}, err
			}
			return tool.Result{Text: fmt.Sprintf("Done: changed %s of %s.", tool.Count(len(changes), "row"), t.Title), Note: tool.Count(len(changes), "row"), Link: tableLink(t.ID)}, nil
		},
	}
}

// planChanges checks change_rows: each row there and editable by the
// person, its values by the table's keys, and the card's lines (each
// value before and after). The rows' versions are recorded at the first
// proposal and the change is written over those only, so a row someone
// changed meanwhile is refused rather than changed over their change.
func (m module) planChanges(ctx context.Context, c *tool.Call) (tablessvc.Table, tablessvc.Open, []tablessvc.RowChange, []string, error) {
	t, open, err := m.table(ctx, c)
	if err != nil {
		return t, nil, nil, nil, err
	}
	var edits []rowEdit
	if err := decode(c.Args, "changes", "a list of {row, values}", &edits); err != nil {
		return t, nil, nil, nil, err
	}
	if len(edits) == 0 || len(edits) > maxChange {
		return t, nil, nil, nil, tool.Refuse(fmt.Sprintf("change 1 to %d rows at once", maxChange))
	}
	page, err := m.Tables.Rows(ctx, open, tablessvc.Query{Limit: 1})
	if err != nil {
		return t, nil, nil, nil, err
	}
	seen, _ := c.Args["versions"].(map[string]any)
	versions := map[string]any{}
	var changes []tablessvc.RowChange
	var lines []string
	for _, e := range edits {
		r, err := m.Tables.Row(ctx, open, e.Row)
		if err != nil {
			return t, nil, nil, nil, tool.Refuse(fmt.Sprintf("there is no row %d in %s", e.Row, t.Title))
		}
		if !r.CanEdit {
			return t, nil, nil, nil, tool.Refuse(fmt.Sprintf("you may not change row %d of %s", e.Row, t.Title))
		}
		key := strconv.FormatInt(r.ID, 10)
		if v, ok := seen[key].(float64); ok && int32(v) != r.Version {
			return t, nil, nil, nil, tool.Refuse(fmt.Sprintf("row %d changed after this was proposed; read it again", r.ID))
		}
		versions[key] = float64(r.Version)
		data, err := values(e.Values, page.Columns)
		if err != nil {
			return t, nil, nil, nil, err
		}
		changes = append(changes, tablessvc.RowChange{ID: r.ID, Version: r.Version, Data: data})
		var parts []string
		for _, col := range page.Columns {
			if v, ok := data[col.Key]; ok {
				parts = append(parts, col.Title+": "+orNone(valueText(r.Data[col.Key]))+" → "+orNone(valueText(v)))
			}
		}
		lines = append(lines, fmt.Sprintf("row %d: %s", r.ID, strings.Join(parts, "; ")))
	}
	c.Args["versions"] = versions
	return t, open, changes, lines, nil
}

// orNone shows an empty value as such.
func orNone(s string) string {
	if s == "" {
		return "(empty)"
	}
	return s
}
