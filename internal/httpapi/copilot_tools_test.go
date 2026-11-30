package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"hearth/internal/pim"
)

// The Copilot's tools as modules (internal/copilot/tools): each one run
// against real data in the test database, as the person and as someone
// else, and the deployment's limits. Mail's tools need the throwaway mail
// server and are in TestCopilotMail; the actions' confirmations are in
// TestCopilotActions.

// toolTurn runs one tool through the stand-in's "/tool NAME {json}" and
// returns the turn and what the model read from it.
func (e *copilotEnv) toolTurn(c *client, chat int64, name string, args any) (turn, string) {
	e.t.Helper()
	raw, _ := json.Marshal(args)
	tr := c.ask(chat, "/tool "+name+" "+string(raw))
	if tr.status != 200 {
		e.t.Fatalf("%s: %d %s", name, tr.status, tr.raw)
	}
	results := e.toolResults(tr.chat())
	return tr, results
}

// TestCopilotEveryTool: the read tools of Files, Contacts, Tasks, Spaces
// and Deck each answer from the person's own data with numbered sources,
// and give someone else nothing of it.
func TestCopilotEveryTool(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	bo, _ := e.person("bob")

	// Files: a folder, and a long file read in parts.
	must(t, al.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Docs"}), 201)
	long := strings.Repeat("Garden notes line. ", 700) + "MARKER-TWO " + strings.Repeat("More notes. ", 1200)
	upload(t, al, "/Docs/Long notes.txt", long)
	tr, got := e.toolTurn(al, 0, "list_folder", map[string]string{"path": "/Docs"})
	chat := tr.chat()
	if !strings.Contains(got, "/Docs:\n[1] Long notes.txt (file, /Docs/Long notes.txt") || tr.of("step")[1].Step.Note != "1 item" {
		t.Fatalf("list_folder:\n%s\n%s", got, tr.raw)
	}
	tr, got = e.toolTurn(al, chat, "read_file", map[string]any{"path": "/Docs/Long notes.txt", "part": 2})
	if !strings.Contains(got, "part 2 of 3") || !strings.Contains(got, "MARKER-TWO") || tr.of("step")[1].Step.Note != "part 2 of 3" {
		t.Fatalf("read_file part 2:\n%.400s", got)
	}
	if _, got := e.toolTurn(al, chat, "read_file", map[string]any{"path": "/Docs/Long notes.txt", "part": 9}); !strings.Contains(got, "Could not: the file has 3 parts") {
		t.Fatalf("a part past the end: %.300s", got)
	}

	// Contacts and tasks.
	apu, _ := e.app.PIM.UserByID(ctx, alID)
	books, err := e.app.PIM.Collections(ctx, apu, pim.KindAddressBook)
	if err != nil || len(books) == 0 {
		t.Fatalf("address books: %v", err)
	}
	if _, err := e.app.PIM.CreateContact(ctx, apu, books[0], pim.Contact{FN: "Zelda Quill", Emails: []pim.Typed{{Type: "work", Value: "zelda@example.com"}}}); err != nil {
		t.Fatal(err)
	}
	tr, got = e.toolTurn(al, chat, "search_contacts", map[string]string{"query": "Zelda"})
	if !strings.Contains(got, fmt.Sprintf("Zelda Quill (zelda@example.com; book %d, uri ", books[0].ID)) || len(tr.of("source")) != 1 || tr.of("source")[0].Source.Kind != "contact" {
		t.Fatalf("search_contacts:\n%s\n%s", got, tr.raw)
	}
	lists, _ := e.app.PIM.TaskLists(ctx, apu)
	title := "Pay the plumber"
	if _, err := e.app.PIM.CreateTask(ctx, apu, lists[0], pim.TaskEdit{Summary: &title}); err != nil {
		t.Fatal(err)
	}
	if _, got := e.toolTurn(al, chat, "list_tasks", map[string]any{}); !strings.Contains(got, "Pay the plumber") {
		t.Fatalf("list_tasks:\n%s", got)
	}

	// Spaces: a page found by its words, then read whole.
	space := num(t, must(t, al.do("POST", "/api/v1/spaces", map[string]any{"title": "Garden club", "template": "blank"}), 201).body, "id")
	base := fmt.Sprintf("/api/v1/spaces/%d", space)
	page := num(t, must(t, al.do("POST", base+"/pages", map[string]any{"kind": "page", "title": "Watering rota",
		"content": map[string]any{"blocks": []any{map[string]any{"id": "t1", "kind": "text", "span": 3, "text": "Water the tomatoes on Mondays."}}}}), 201).body, "id")
	must(t, al.do("POST", fmt.Sprintf("%s/pages/%d/publish", base, page), map[string]any{"comment": "go"}), 200)
	tr, got = e.toolTurn(al, chat, "search_spaces", map[string]string{"query": "tomatoes"})
	if !strings.Contains(got, fmt.Sprintf("Watering rota (page in Garden club, page; space %d, page %d)", space, page)) {
		t.Fatalf("search_spaces:\n%s", got)
	}
	tr, got = e.toolTurn(al, chat, "read_space_page", map[string]any{"space": space, "page": page})
	if !strings.Contains(got, "Water the tomatoes on Mondays.") || tr.of("step")[1].Step.State != "done" {
		t.Fatalf("read_space_page:\n%s", got)
	}

	// Deck: a board, its card found by its words, read, and a card added
	// once confirmed.
	board := num(t, must(t, al.do("POST", "/api/v1/deck/boards", map[string]any{"title": "Allotment", "color": "#31CC7C"}), 201).body, "id")
	stack := num(t, must(t, al.do("POST", fmt.Sprintf("/api/v1/deck/boards/%d/stacks", board), map[string]any{"title": "To do"}), 200).body, "id")
	card := num(t, must(t, al.do("POST", fmt.Sprintf("/api/v1/deck/stacks/%d/cards", stack), map[string]any{"title": "Order seeds"}), 201).body, "id")
	if _, got := e.toolTurn(al, chat, "search_deck", map[string]string{"query": "seeds"}); !strings.Contains(got, fmt.Sprintf("card Order seeds (id %d) on Allotment in To do", card)) {
		t.Fatalf("search_deck:\n%s", got)
	}
	if _, got := e.toolTurn(al, chat, "read_board", map[string]any{"board": board}); !strings.Contains(got, "board Allotment") || !strings.Contains(got, "Order seeds") {
		t.Fatalf("read_board:\n%s", got)
	}
	if _, got := e.toolTurn(al, chat, "read_card", map[string]any{"card": card}); !strings.Contains(got, "card Order seeds") {
		t.Fatalf("read_card:\n%s", got)
	}
	tr, _ = e.toolTurn(al, chat, "create_card", map[string]any{"board": board, "title": "Dig the beds"})
	act := tr.of("action")
	if len(act) != 1 || act[0].Action.Fields[2].Value != "To do" {
		t.Fatalf("create_card proposal: %s", tr.raw)
	}
	if done := al.stream("/api/v1/copilot/chats/"+itoa(chat)+"/actions/"+itoa(act[0].Action.ID), map[string]bool{"run": true}).of("action"); done[0].Action.State != "done" {
		t.Fatalf("create_card: %+v", done[0].Action)
	}
	if r := must(t, al.do("GET", fmt.Sprintf("/api/v1/deck/boards/%d", board), nil), 200); !strings.Contains(string(r.raw), "Dig the beds") {
		t.Fatalf("the card is not on the board: %.300s", r.raw)
	}

	// Bob, by the same calls: nothing of alice's (the words he asked for
	// may come back in "nothing matches", her data never).
	tr, _ = e.toolTurn(bo, 0, "list_folder", map[string]string{"path": "/Docs"})
	bchat := tr.chat()
	e.toolTurn(bo, bchat, "read_file", map[string]any{"path": "/Docs/Long notes.txt"})
	e.toolTurn(bo, bchat, "search_contacts", map[string]string{"query": "Zelda"})
	e.toolTurn(bo, bchat, "list_tasks", map[string]any{})
	e.toolTurn(bo, bchat, "search_spaces", map[string]string{"query": "tomatoes"})
	e.toolTurn(bo, bchat, "search_deck", map[string]string{"query": "seeds"})
	e.toolTurn(bo, bchat, "read_board", map[string]any{"board": board})
	e.toolTurn(bo, bchat, "read_card", map[string]any{"card": card})
	tr, _ = e.toolTurn(bo, bchat, "create_card", map[string]any{"board": board, "title": "Bob was here"})
	if len(tr.of("action")) != 0 {
		t.Fatalf("a card proposed on alice's board: %s", tr.raw)
	}
	tr, got = e.toolTurn(bo, bchat, "read_space_page", map[string]any{"space": space, "page": page})
	for _, leak := range []string{"MARKER", "Garden notes", "Quill", "zelda@", "plumber", "Water the", "Watering", "Allotment", "Order seeds", "Dig the beds"} {
		if strings.Contains(got, leak) || strings.Contains(tr.raw, leak) {
			t.Fatalf("bob's Copilot read %q:\n%s", leak, got)
		}
	}
	if strings.Count(got, "Could not:") < 6 {
		t.Fatalf("bob's refusals not said:\n%s", got)
	}
}

// TestCopilotLimits: a deployment has no limits until its admins set
// one; a limit counts per person and day, for reads when they run and
// for actions when confirmed (never for a proposal); a new day starts
// again; clearing the limits lifts them.
func TestCopilotLimits(t *testing.T) {
	e := newCopilotEnv(t)
	e.user("root", true, "user")
	ad := e.client()
	must(t, ad.signin("root", pw), 200)
	al, _ := e.person("alice")
	bo, _ := e.person("bob")
	upload(t, al, "/report.txt", "x")
	upload(t, bo, "/report.txt", "x")

	r := must(t, ad.do("GET", "/api/v1/admin/copilot", nil), 200)
	if !strings.Contains(string(r.raw), `"limits":{}`) || !strings.Contains(string(r.raw), `{"name":"search_files","title":"Search files","group":"files","kind":"read"}`) ||
		!strings.Contains(string(r.raw), `{"name":"create_task","title":"Add a task","group":"pim","kind":"action"}`) {
		t.Fatalf("admin view: %s", r.raw)
	}
	// Twice with no limit.
	for range 2 {
		if tr := al.ask(0, "Find 'report'"); !strings.Contains(tr.text(), "report.txt [1]") {
			t.Fatalf("no limit: %s", tr.raw)
		}
	}
	for _, bad := range []map[string]int{{"no_such_tool": 1}, {"search_files": 0}, {"search_files": 1_000_000}} {
		if r := ad.do("PUT", "/api/v1/admin/copilot/limits", map[string]any{"limits": bad}); r.status != 422 {
			t.Fatalf("limit %v: %d", bad, r.status)
		}
	}
	must(t, al.do("PUT", "/api/v1/admin/copilot/limits", map[string]any{"limits": map[string]int{"search_files": 1}}), 403)
	r = must(t, ad.do("PUT", "/api/v1/admin/copilot/limits", map[string]any{"limits": map[string]int{"search_files": 1, "create_task": 1}}), 200)
	if !strings.Contains(string(r.raw), `"limits":{"create_task":1,"search_files":1}`) {
		t.Fatalf("set: %s", r.raw)
	}
	// One search a day each: alice's second is refused and the model told
	// why; bob still has his.
	tr := al.ask(0, "Find 'report'")
	chat := tr.chat()
	if !strings.Contains(tr.text(), "report.txt [") {
		t.Fatalf("first under the limit: %s", tr.raw)
	}
	tr = al.ask(chat, "Find 'report'")
	steps := tr.of("step")
	if steps[len(steps)-1].Step.State != "failed" || !strings.Contains(e.toolResults(chat), "Could not: this server allows 1 of these a day per person, and today's are used") {
		t.Fatalf("over the limit: %s\n%s", tr.raw, e.toolResults(chat))
	}
	if tr := bo.ask(0, "Find 'report'"); !strings.Contains(tr.text(), "report.txt [1]") {
		t.Fatalf("bob's own day: %s", tr.raw)
	}
	// Actions: proposals are free, the confirmed run counts.
	decide := func(chat, action int64) turn {
		return al.stream("/api/v1/copilot/chats/"+itoa(chat)+"/actions/"+itoa(action), map[string]bool{"run": true})
	}
	first := al.ask(chat, "add a task 'One'").of("action")[0].Action
	if a := decide(chat, first.ID).of("action"); a[0].Action.State != "done" {
		t.Fatalf("first task: %+v", a[0].Action)
	}
	next := al.ask(chat, "add a task 'Two'").of("action")[0].Action
	if a := decide(chat, next.ID).of("action"); a[0].Action.State != "failed" || !strings.Contains(a[0].Action.Result, "allows 1 of these a day") {
		t.Fatalf("second task over the limit: %+v", a[0].Action)
	}
	// A new day: the count starts again.
	if _, err := e.app.Pool.Exec(context.Background(), `UPDATE copilot_tool_usage SET day = day - 1`); err != nil {
		t.Fatal(err)
	}
	if tr := al.ask(chat, "Find 'report'"); tr.of("step")[len(tr.of("step"))-1].Step.State != "done" {
		t.Fatalf("a new day: %s", tr.raw)
	}
	// Cleared: no limits at all.
	must(t, ad.do("PUT", "/api/v1/admin/copilot/limits", map[string]any{"limits": map[string]int{}}), 200)
	for range 2 {
		if tr := al.ask(chat, "Find 'report'"); tr.of("step")[len(tr.of("step"))-1].Step.State != "done" {
			t.Fatalf("cleared: %s", tr.raw)
		}
	}
}
