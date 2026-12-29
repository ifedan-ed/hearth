// Package tables is the Copilot's Forms and Tables tools, one group
// offered on demand (module forms_tables): a plain question carries none
// of them, and a question about a form, a survey's responses or one's
// tables loads them by its words (Hints) or through load_tools.
//
//   - read_table: one's tables, or one table's columns and rows (a
//     window at a time, searched);
//   - make_table, add_rows, change_rows: a new table with its columns,
//     new rows, changed values;
//   - read_form: one's forms, or one form's questions, state and the
//     summary of its answers (each answer is a row of its table, which
//     read_table reads);
//   - make_form, add_questions: a new form with its questions, more
//     questions on a form.
//
// The changes are confirmed actions: each shows the person what will be
// made or changed, value by value, and nothing is written before their
// yes. Every call goes through the apps' own services as the person
// (tablessvc.Service with its Open, formsvc.Service), so their rights are
// exactly the apps': a table or form they cannot reach is not found, and
// one they may only read refuses a change.
package tables

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/copilot/tool"
	formsvc "hearth/internal/forms"
	tablessvc "hearth/internal/tables"
)

// Deps are the apps' services; nil leaves the group's tools of that app
// out.
type Deps struct {
	Tables *tablessvc.Service
	Forms  *formsvc.Service
}

type module struct{ Deps }

// Module is the Forms and Tables group.
func Module(d Deps) tool.Module {
	m := module{d}
	return tool.Module{Name: "forms_tables",
		Tools: []*tool.Tool{m.readTable(), m.makeTable(), m.addRows(), m.changeRows(), m.readForm(), m.makeForm(), m.addQuestions()},
		OnDemand: &tool.OnDemand{Summary: "Hearth Forms and Tables: read, make, add questions or rows, change rows",
			Hints: []string{"form", "forms", "survey", "responses", "tables"}}}
}

func (m module) tablesOn() bool { return m.Tables != nil }
func (m module) formsOn() bool  { return m.Forms != nil && m.Tables != nil }

// actor is the person as the apps know them.
func actor(p tool.Person) tablessvc.Actor {
	return tablessvc.Actor{ID: p.ID, Name: p.Name, Guest: p.Files.Guest}
}

// Links where a table and a form open in the web app.
func tableLink(id int64) string { return "/tables/" + strconv.FormatInt(id, 10) }
func formLink(id int64) string  { return "/forms/" + strconv.FormatInt(id, 10) }

// Limits: rows shown by one read, rows in one change, columns of a new
// table, questions given at once.
const (
	pageRows     = 50
	maxChange    = 200
	maxColumns   = 30
	maxQuestions = 50
)

// table is the table the call's "table" names, as the person reaches it:
// its number, or its title among their tables (one only).
func (m module) table(ctx context.Context, c *tool.Call) (tablessvc.Table, tablessvc.Open, error) {
	a := actor(c.Person)
	want := c.Args.Str("table")
	if want == "" {
		return tablessvc.Table{}, nil, tool.Refuse("name the table (its number or title)")
	}
	id, err := strconv.ParseInt(want, 10, 64)
	if err != nil {
		mine, err := m.Tables.Mine(ctx, a)
		if err != nil {
			return tablessvc.Table{}, nil, err
		}
		var hits []tablessvc.Table
		for _, t := range mine {
			if strings.EqualFold(t.Title, want) {
				hits = append(hits, t)
			}
		}
		switch len(hits) {
		case 0:
			return tablessvc.Table{}, nil, tool.Refuse("no table called " + strconv.Quote(want) + "; read_table with no table lists them")
		case 1:
			id = hits[0].ID
		default:
			return tablessvc.Table{}, nil, tool.Refuse(fmt.Sprintf("%d tables are called %q; name one by its number", len(hits), want))
		}
	}
	open := m.Tables.Open(a, id)
	t, err := m.Tables.Get(ctx, open)
	if err != nil {
		return t, nil, err
	}
	c.Args["table"] = strconv.FormatInt(t.ID, 10)
	return t, open, nil
}

// decode reads an argument made of objects (rows, columns, questions)
// into out, refusing with how it should look.
func decode(a tool.Args, key, shape string, out any) error {
	raw, err := json.Marshal(a[key])
	if err == nil {
		err = json.Unmarshal(raw, out)
	}
	if err != nil {
		return tool.Refuse(key + " is " + shape)
	}
	return nil
}

// valueText is a value as one line of text.
func valueText(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return tool.OneLine(x, 200)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		if x {
			return "yes"
		}
		return "no"
	case []any:
		parts := make([]string, 0, len(x))
		for _, e := range x {
			parts = append(parts, valueText(e))
		}
		return strings.Join(parts, ", ")
	}
	raw, _ := json.Marshal(v)
	return tool.OneLine(string(raw), 200)
}

// when is a time for the model, in the person's zone.
func when(c *tool.Call, t time.Time) string {
	return t.In(c.Person.Location()).Format("2006-01-02 15:04")
}

// sorted is a map's keys in order, for lines that read the same each time.
func sorted[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
