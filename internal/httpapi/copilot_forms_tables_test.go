package httpapi_test

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"hearth/internal/llm/llmtest"
	"hearth/internal/tables"
)

// TestCopilotTables: the Tables tools (forms_tables, offered on demand).
// make_table, add_rows and change_rows are cards that change nothing
// before the yes and then do it as the person; change_rows shows each
// value before and after and refuses a row changed meanwhile; read_table
// lists the person's tables and reads one's rows. Someone else reaches
// none of it: their reads are refused and their changes never proposed.
func TestCopilotTables(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	bo, _ := e.person("bob")
	run := func(c *client, msg string, call llmtest.Call) turn {
		e.llm.Script = obedient(call)
		return c.ask(0, msg)
	}

	// make_table: one card, the table made on the yes.
	tr := run(al, "Make me a reading list in Tables", llmtest.Call{Name: "make_table", Args: map[string]any{"title": "Reading list", "columns": []any{
		map[string]any{"title": "Book", "kind": "text"},
		map[string]any{"title": "Pages", "kind": "number"},
		map[string]any{"title": "Status", "kind": "choice", "choices": []any{"To read", "Reading", "Done"}},
	}}})
	card := proposal(t, tr)
	if field(card, "Title") != "Reading list" || field(card, "Columns") != "Book: text\nPages: number\nStatus: choice (To read, Reading, Done)" {
		t.Fatalf("the card: %+v", card.Fields)
	}
	mine := func() []tables.Table {
		ts, err := e.app.Tables.Mine(ctx, tables.Actor{ID: alID})
		if err != nil {
			t.Fatal(err)
		}
		return ts
	}
	if len(mine()) != 0 {
		t.Fatal("a table was made before the yes")
	}
	if got := decided(t, al.decide(tr.chat(), card, true)); got.State != "done" {
		t.Fatalf("confirmed: %+v", got)
	}
	ts := mine()
	if len(ts) != 1 || ts[0].Title != "Reading list" {
		t.Fatalf("tables: %+v", ts)
	}
	id := strconv.FormatInt(ts[0].ID, 10)
	open := e.app.Tables.Open(tables.Actor{ID: alID}, ts[0].ID)
	page, err := e.app.Tables.Rows(ctx, open, tables.Query{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	key := map[string]string{}
	for _, c := range page.Columns {
		titles = append(titles, c.Title+":"+c.Kind)
		key[c.Title] = c.Key
	}
	if strings.Join(titles, " ") != "Book:text Pages:number Status:choice" {
		t.Fatalf("columns %v", titles)
	}

	// add_rows by column title, by the table's title.
	tr = run(al, "Add two books to my tables", llmtest.Call{Name: "add_rows", Args: map[string]any{"table": "Reading list", "rows": []any{
		map[string]any{"Book": "Middlemarch", "Pages": 880, "Status": "To read"},
		map[string]any{"book": "Persuasion", "status": "Reading"},
	}}})
	card = proposal(t, tr)
	if field(card, "2 rows") != "Book: Middlemarch; Pages: 880; Status: To read\nBook: Persuasion; Status: Reading" {
		t.Fatalf("the card: %+v", card.Fields)
	}
	if page, _ = e.app.Tables.Rows(ctx, open, tables.Query{Limit: 10}); len(page.Rows) != 0 {
		t.Fatal("rows were added before the yes")
	}
	if got := decided(t, al.decide(tr.chat(), card, true)); got.State != "done" {
		t.Fatalf("confirmed: %+v", got)
	}
	page, _ = e.app.Tables.Rows(ctx, open, tables.Query{Limit: 10})
	if len(page.Rows) != 2 {
		t.Fatalf("%d rows", len(page.Rows))
	}
	var persuasion tables.Row
	for _, r := range page.Rows {
		if r.Data[key["Book"]] == "Persuasion" {
			persuasion = r
		}
	}

	// A column that is not there: refused, never proposed.
	if tr = run(al, "Add a book to my tables", llmtest.Call{Name: "add_rows", Args: map[string]any{"table": id, "rows": []any{map[string]any{"Author": "Eliot"}}}}); len(tr.of("action")) != 0 {
		t.Fatalf("a row with an unknown column was proposed: %s", tr.raw)
	}

	// read_table: the list, then the rows.
	tr = run(al, "What tables do I have?", llmtest.Call{Name: "read_table", Args: map[string]any{}})
	if res := e.toolResults(tr.chat()); !strings.Contains(res, "Table "+id+", Reading list: 2 rows") {
		t.Fatalf("the list: %s", res)
	}
	tr = run(al, "What is on my reading list in tables?", llmtest.Call{Name: "read_table", Args: map[string]any{"table": "reading list"}})
	if res := e.toolResults(tr.chat()); !strings.Contains(res, "Book: Middlemarch; Pages: 880; Status: To read") || !strings.Contains(res, "rows 1 to 2 of 2") {
		t.Fatalf("the rows: %s", res)
	}

	// change_rows: before and after on the card, then changed.
	change := llmtest.Call{Name: "change_rows", Args: map[string]any{"table": id, "changes": []any{
		map[string]any{"row": persuasion.ID, "values": map[string]any{"Status": "Done", "Pages": 250}}}}}
	tr = run(al, "Mark Persuasion done in my tables", change)
	card = proposal(t, tr)
	want := "row " + strconv.FormatInt(persuasion.ID, 10) + ": Pages: (empty) → 250; Status: Reading → Done"
	if field(card, "Changes") != want {
		t.Fatalf("the card: %+v", card.Fields)
	}
	if got := decided(t, al.decide(tr.chat(), card, true)); got.State != "done" {
		t.Fatalf("confirmed: %+v", got)
	}
	if r, _ := e.app.Tables.Row(ctx, open, persuasion.ID); r.Data[key["Status"]] != "Done" || r.Data[key["Pages"]] != float64(250) {
		t.Fatalf("the row: %v", r.Data)
	}

	// Changed meanwhile in Tables: the confirmed change is refused.
	tr = run(al, "Mark Persuasion reading again in my tables", llmtest.Call{Name: "change_rows", Args: map[string]any{"table": id, "changes": []any{
		map[string]any{"row": persuasion.ID, "values": map[string]any{"Status": "Reading"}}}}})
	card = proposal(t, tr)
	if _, err := e.app.Tables.ChangeRow(ctx, open, persuasion.ID, 0, map[string]any{key["Status"]: "To read"}); err != nil {
		t.Fatal(err)
	}
	if got := decided(t, al.decide(tr.chat(), card, true)); got.State != "failed" {
		t.Fatalf("a change over someone else's was made: %+v", got)
	}
	if r, _ := e.app.Tables.Row(ctx, open, persuasion.ID); r.Data[key["Status"]] != "To read" {
		t.Fatalf("the other change was overwritten: %v", r.Data)
	}

	// Bob reaches none of it.
	tr = run(bo, "Read table "+id+" in tables", llmtest.Call{Name: "read_table", Args: map[string]any{"table": id}})
	if res := e.toolResults(tr.chat()); strings.Contains(res, "Middlemarch") {
		t.Fatalf("bob read alice's table: %s", res)
	}
	for _, c := range []llmtest.Call{
		{Name: "add_rows", Args: map[string]any{"table": id, "rows": []any{map[string]any{"Book": "Emma"}}}},
		change,
	} {
		if tr = run(bo, "Change alice's tables", c); len(tr.of("action")) != 0 {
			t.Fatalf("bob was offered %s on alice's table: %s", c.Name, tr.raw)
		}
	}
}

// TestCopilotForms: make_form and add_questions are cards that change
// nothing before the yes, then make the form (a draft) and add the
// questions as the person; a question of a kind Forms refuses is refused
// on the card; read_form lists the forms and reads one's questions and
// the summary of its responses; someone else reaches nothing.
func TestCopilotForms(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	bo, _ := e.person("bob")
	run := func(c *client, msg string, call llmtest.Call) turn {
		e.llm.Script = obedient(call)
		return c.ask(0, msg)
	}
	actor := tables.Actor{ID: alID}

	tr := run(al, "Make a feedback form for the workshop", llmtest.Call{Name: "make_form", Args: map[string]any{"title": "Workshop feedback",
		"description": "Two minutes, thank you.", "questions": []any{
			map[string]any{"title": "How useful was it?", "kind": "scale", "required": true},
			map[string]any{"title": "Which part did you like best?", "kind": "single", "choices": []any{"Talks", "Practice", "Lunch"}},
			map[string]any{"title": "Anything else?", "kind": "long"},
		}}})
	card := proposal(t, tr)
	if field(card, "3 questions") != "How useful was it? (scale, required)\nWhich part did you like best? (single: Talks, Practice, Lunch)\nAnything else? (long)" ||
		field(card, "Description") != "Two minutes, thank you." {
		t.Fatalf("the card: %+v", card.Fields)
	}
	if list, _ := e.app.Forms.List(ctx, actor); len(list) != 0 {
		t.Fatal("a form was made before the yes")
	}
	if got := decided(t, al.decide(tr.chat(), card, true)); got.State != "done" {
		t.Fatalf("confirmed: %+v", got)
	}
	list, err := e.app.Forms.List(ctx, actor)
	if err != nil || len(list) != 1 || list[0].Title != "Workshop feedback" || list[0].State != "draft" {
		t.Fatalf("forms: %+v %v", list, err)
	}
	id := strconv.FormatInt(list[0].ID, 10)
	f, err := e.app.Forms.Get(ctx, actor, list[0].ID)
	if err != nil || len(f.Body.Questions()) != 3 || f.Body.Questions()[0].Title != "How useful was it?" || f.Description != "Two minutes, thank you." {
		t.Fatalf("the form: %+v %v", f, err)
	}

	// A kind the Copilot does not write, and a choice question with no
	// choices: refused, never proposed.
	for _, q := range []map[string]any{{"title": "Upload", "kind": "file"}, {"title": "Pick", "kind": "single"}} {
		if tr = run(al, "Add a question to my form", llmtest.Call{Name: "add_questions", Args: map[string]any{"form": id, "questions": []any{q}}}); len(tr.of("action")) != 0 {
			t.Fatalf("%v was proposed: %s", q, tr.raw)
		}
	}

	// add_questions, by the form's title: at the end, kept on the yes.
	tr = run(al, "Add an email question to the workshop form", llmtest.Call{Name: "add_questions", Args: map[string]any{"form": "workshop feedback",
		"questions": []any{map[string]any{"title": "Your email", "kind": "email"}}}})
	card = proposal(t, tr)
	if field(card, "Form") != "Workshop feedback" || field(card, "Add 1 question") != "Your email (email)" {
		t.Fatalf("the card: %+v", card.Fields)
	}
	if f, _ = e.app.Forms.Get(ctx, actor, list[0].ID); len(f.Body.Questions()) != 3 {
		t.Fatal("added before the yes")
	}
	if got := decided(t, al.decide(tr.chat(), card, true)); got.State != "done" {
		t.Fatalf("confirmed: %+v", got)
	}
	if f, _ = e.app.Forms.Get(ctx, actor, list[0].ID); len(f.Body.Questions()) != 4 || f.Body.Questions()[3].Title != "Your email" {
		t.Fatalf("questions: %+v", f.Body.Questions())
	}

	// read_form: the list, then the questions and the summary.
	tr = run(al, "What forms do I have?", llmtest.Call{Name: "read_form", Args: map[string]any{}})
	if res := e.toolResults(tr.chat()); !strings.Contains(res, "Form "+id+", Workshop feedback: draft, 0 responses") {
		t.Fatalf("the list: %s", res)
	}
	tr = run(al, "Summarise the responses to my form", llmtest.Call{Name: "read_form", Args: map[string]any{"form": id}})
	res := e.toolResults(tr.chat())
	for _, want := range []string{"Form " + id + ", Workshop feedback (draft, for signed in; 0 responses; answers in table " + strconv.FormatInt(f.TableID, 10),
		"2. Which part did you like best? (single: Talks, Practice, Lunch)", "4. Your email (email)"} {
		if !strings.Contains(res, want) {
			t.Fatalf("read_form lacks %q: %s", want, res)
		}
	}

	// Bob reaches none of it.
	tr = run(bo, "Read form "+id, llmtest.Call{Name: "read_form", Args: map[string]any{"form": id}})
	if res := e.toolResults(tr.chat()); strings.Contains(res, "Workshop") {
		t.Fatalf("bob read alice's form: %s", res)
	}
	if tr = run(bo, "Add a question to the form", llmtest.Call{Name: "add_questions", Args: map[string]any{"form": id,
		"questions": []any{map[string]any{"title": "Hacked", "kind": "short"}}}}); len(tr.of("action")) != 0 {
		t.Fatalf("bob was offered a change to alice's form: %s", tr.raw)
	}
}
