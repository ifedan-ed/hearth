package httpapi_test

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/confined/jailtest"
	"hearth/internal/copilot"
	"hearth/internal/deck"
	"hearth/internal/extract"
	"hearth/internal/files"
	"hearth/internal/spaces"
)

// The Copilot's actions on spaces, Deck cards and documents (docs/
// copilot-v2.md, S6c): each a proposal that changes nothing until the
// person confirms it, done as the person once confirmed, declined
// nothing, and refused for another person and for a read-only role,
// with nothing of the owner's read.

// spaceFor makes a space of the owner's with a published page, and lets
// reader read it.
func spaceFor(t *testing.T, owner *client, readerID int64) (space, page int64) {
	t.Helper()
	space = num(t, must(t, owner.do("POST", "/api/v1/spaces", map[string]any{"title": "Garden club", "template": "blank"}), 201).body, "id")
	base := fmt.Sprintf("/api/v1/spaces/%d", space)
	page = num(t, must(t, owner.do("POST", base+"/pages", map[string]any{"kind": "page", "title": "Watering rota",
		"content": map[string]any{"blocks": []any{map[string]any{"id": "t1", "kind": "text", "span": 3, "text": "Water the tomatoes on Mondays.\nWeed on Fridays."}}}}), 201).body, "id")
	must(t, owner.do("POST", fmt.Sprintf("%s/pages/%d/publish", base, page), map[string]any{"comment": "go"}), 200)
	p := must(t, owner.do("GET", base+"/permissions?kind=space&object="+itoa(space), nil), 200)
	grants := append(p.body["grants"].([]any), map[string]any{"kind": "user", "id": readerID, "level": "read"})
	must(t, owner.do("PUT", base+"/permissions", map[string]any{"object": map[string]any{"kind": "space", "id": space}, "grants": grants}), 200)
	return space, page
}

// TestCopilotSpacesActions: a new page published after the yes; an
// edit of a page's text shown as a difference, saved after the yes
// and refused over a change made meanwhile; a news post; a list item
// added and changed. Bob may only read the space: refused; Carol has
// nothing of it.
func TestCopilotSpacesActions(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	bo, boID := e.person("bob")
	ca, _ := e.person("carol")
	space, page := spaceFor(t, al, boID)
	alice := spaces.Actor{ID: alID, Name: "alice"}
	pages := func() int {
		ps, err := e.app.Spaces.Pages(ctx, alice, space, "")
		if err != nil {
			t.Fatal(err)
		}
		return len(ps)
	}
	text := func(id int64) (string, string) {
		p, err := e.app.Spaces.Page(ctx, alice, space, id)
		if err != nil {
			t.Fatal(err)
		}
		return p.Content.Blocks[0].Text, p.State
	}

	// The search gives the numbers the actions take.
	tr := al.ask(0, call("search_spaces", map[string]any{"query": "tomatoes"}))
	chat := tr.chat()

	// A new page, published: nothing before the yes.
	n := pages()
	wp := proposal(t, al.ask(chat, call("write_space_page", map[string]any{"space": space, "title": "Seed list", "markdown": "- beans\n- peas", "publish": true})))
	if field(wp, "Text") != "- beans\n- peas" || !strings.HasPrefix(field(wp, "Who sees it"), "published: everyone who reads Garden club") || field(wp, "Kind") != "page" {
		t.Fatalf("write proposal %+v", wp.Fields)
	}
	if pages() != n {
		t.Fatal("written before the yes")
	}
	if got := decided(t, al.decide(chat, wp, true)); got.State != "done" || !strings.Contains(got.Link, "/pages/") {
		t.Fatalf("write: %+v", got)
	}
	if pages() != n+1 {
		t.Fatal("no new page")
	}

	// A news post is published as it is posted.
	np := proposal(t, al.ask(chat, call("write_space_page", map[string]any{"space": space, "kind": "news", "title": "Open day", "markdown": "Saturday at ten."})))
	if !strings.HasPrefix(np.Summary, "Post the news") {
		t.Fatalf("news proposal %+v", np)
	}
	al.decide(chat, np, true)
	news, _ := e.app.Spaces.News(ctx, alice, "space", space, 10)
	if len(news) != 1 || news[0].Title != "Open day" {
		t.Fatalf("news: %+v", news)
	}

	// An edit: the difference on the card; the text the same until the yes.
	ed := proposal(t, al.ask(chat, call("edit_space_page", map[string]any{"space": space, "page": page,
		"edits": []map[string]any{{"find": "Mondays", "replace": "Mondays and Thursdays"}}, "publish": true})))
	if d := field(ed, "Changes"); !strings.Contains(d, "-Water the tomatoes on Mondays.") || !strings.Contains(d, "+Water the tomatoes on Mondays and Thursdays.") {
		t.Fatalf("edit proposal %+v", ed.Fields)
	}
	if got, _ := text(page); got != "Water the tomatoes on Mondays.\nWeed on Fridays." {
		t.Fatalf("edited before the yes: %q", got)
	}
	if got := decided(t, al.decide(chat, ed, true)); got.State != "done" {
		t.Fatalf("edit: %+v", got)
	}
	if got, state := text(page); got != "Water the tomatoes on Mondays and Thursdays.\nWeed on Fridays." || state != "published" {
		t.Fatalf("not edited as shown: %q %s", got, state)
	}

	// An edit confirmed after someone else saved the page is refused.
	ed = proposal(t, al.ask(chat, call("edit_space_page", map[string]any{"space": space, "page": page,
		"edits": []map[string]any{{"find": "Fridays", "replace": "Sundays"}}})))
	cur, _ := e.app.Spaces.Page(ctx, alice, space, page)
	cur.Content.Blocks[0].Text += "\nBring gloves."
	if _, err := e.app.Spaces.SavePage(ctx, alice, space, page, spaces.PageEdit{Title: cur.Title, Content: cur.Content}); err != nil {
		t.Fatal(err)
	}
	if got := decided(t, al.decide(chat, ed, true)); got.State != "failed" || !strings.Contains(got.Result, "changed after this edit was proposed") {
		t.Fatalf("an edit over a change: %+v", got)
	}
	if got, _ := text(page); !strings.Contains(got, "Weed on Fridays.\nBring gloves.") {
		t.Fatalf("the other change was overwritten: %q", got)
	}
	// Declined: nothing.
	ed = proposal(t, al.ask(chat, call("edit_space_page", map[string]any{"space": space, "page": page, "title": "Rota"})))
	al.decide(chat, ed, false)
	if p, _ := e.app.Spaces.Page(ctx, alice, space, page); p.Title != "Watering rota" {
		t.Fatalf("declined, but renamed: %s", p.Title)
	}

	// A list item: without a list the refusal names the lists; added,
	// then changed, each after the yes.
	l, err := e.app.Spaces.CreateList(ctx, alice, space, spaces.ListEdit{Title: "Jobs", Template: "custom"})
	if err != nil {
		t.Fatal(err)
	}
	refused(t, al, chat, call("save_list_item", map[string]any{"space": space, "values": map[string]any{"title": "Mow"}}))
	if !strings.Contains(e.toolResults(chat), fmt.Sprintf("Jobs (list %d)", l.ID)) {
		t.Fatalf("the lists: %s", e.toolResults(chat))
	}
	items := func() []spaces.Item {
		lp, err := e.app.Spaces.Items(ctx, alice, space, l.ID, spaces.ItemQuery{})
		if err != nil {
			t.Fatal(err)
		}
		return lp.Items
	}
	ai := proposal(t, al.ask(chat, call("save_list_item", map[string]any{"space": space, "list": l.ID, "values": map[string]any{"Title": "Mow the lawn"}})))
	if field(ai, "Title") != "Mow the lawn" || len(items()) != 0 {
		t.Fatalf("item proposal %+v", ai.Fields)
	}
	al.decide(chat, ai, true)
	its := items()
	if len(its) != 1 || its[0].Data["title"] != "Mow the lawn" {
		t.Fatalf("items %+v", its)
	}
	ci := proposal(t, al.ask(chat, call("save_list_item", map[string]any{"space": space, "list": l.ID, "item": its[0].ID, "values": map[string]any{"title": "Mow the lawn twice"}})))
	if field(ci, "Title") != "Mow the lawn\n→ Mow the lawn twice" {
		t.Fatalf("change proposal %+v", ci.Fields)
	}
	al.decide(chat, ci, true)
	if its := items(); its[0].Data["title"] != "Mow the lawn twice" {
		t.Fatalf("not changed: %+v", its[0].Data)
	}

	// Bob reads the space and may change nothing on it.
	btr := bo.ask(0, call("load_tools", map[string]any{"groups": []string{"spaces_actions"}}))
	bchat := btr.chat()
	refused(t, bo, bchat,
		call("write_space_page", map[string]any{"space": space, "title": "Bob's", "markdown": "x"}),
		call("edit_space_page", map[string]any{"space": space, "page": page, "markdown": "Bob was here"}),
		call("save_list_item", map[string]any{"space": space, "list": l.ID, "values": map[string]any{"title": "Bob's job"}}))
	if got := e.toolResults(bchat); !strings.Contains(got, "you may only read the space Garden club") || !strings.Contains(got, "you may only read the page Watering rota") {
		t.Fatalf("bob's refusals: %s", got)
	}
	// Carol: nothing of Alice's, said or read.
	ctr := ca.ask(0, call("load_tools", map[string]any{"groups": []string{"spaces_actions"}}))
	cchat := ctr.chat()
	refused(t, ca, cchat,
		call("write_space_page", map[string]any{"space": space, "title": "Carol's", "markdown": "x"}),
		call("edit_space_page", map[string]any{"space": space, "page": page, "markdown": "Carol was here"}),
		call("save_list_item", map[string]any{"space": space, "list": l.ID, "values": map[string]any{"title": "x"}}))
	for _, leak := range []string{"Garden club", "Watering", "tomatoes", "Jobs", "Mow"} {
		if strings.Contains(e.toolResults(cchat), leak) {
			t.Fatalf("carol's Copilot read %q:\n%s", leak, e.toolResults(cchat))
		}
	}
	if got, _ := text(page); strings.Contains(got, "was here") || pages() != n+2 || len(items()) != 1 {
		t.Fatal("the others changed something")
	}
}

// TestCopilotDeckActions: a card moved, assigned, labelled, dated and
// commented on in one proposal with before and after; archived; refused
// over a change made meanwhile; a reader may comment but not move;
// Carol has nothing of the board.
func TestCopilotDeckActions(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	bo, boID := e.person("bob")
	ca, _ := e.person("carol")
	board := num(t, must(t, al.do("POST", "/api/v1/deck/boards", map[string]any{"title": "Allotment", "color": "#31CC7C"}), 201).body, "id")
	todo := num(t, must(t, al.do("POST", fmt.Sprintf("/api/v1/deck/boards/%d/stacks", board), map[string]any{"title": "To do"}), 200).body, "id")
	num(t, must(t, al.do("POST", fmt.Sprintf("/api/v1/deck/boards/%d/stacks", board), map[string]any{"title": "Done"}), 200).body, "id")
	card := num(t, must(t, al.do("POST", fmt.Sprintf("/api/v1/deck/stacks/%d/cards", todo), map[string]any{"title": "Order seeds"}), 201).body, "id")
	must(t, al.do("POST", fmt.Sprintf("/api/v1/deck/boards/%d/labels", board), map[string]any{"title": "Urgent", "color": "ff0000"}), 200)
	must(t, al.do("POST", fmt.Sprintf("/api/v1/deck/boards/%d/acl", board), map[string]any{"subject": map[string]any{"kind": "user", "id": boID}, "edit": false, "share": false, "manage": false}), 200)
	actor := deck.Actor{ID: alID, Username: "alice", Name: "alice"}
	get := func() (deck.Card, int64) {
		g, err := e.app.Deck.Authorize(ctx, alID, deck.Target{Kind: deck.OnCard, ID: card}, deck.NeedRead, false)
		if err != nil {
			t.Fatal(err)
		}
		c, err := e.app.Deck.Card(ctx, g, card)
		if err != nil {
			t.Fatal(err)
		}
		cs, _ := e.app.Deck.Comments(ctx, g, card)
		return c, int64(len(cs))
	}
	tr := al.ask(0, call("read_card", map[string]any{"card": card}))
	chat := tr.chat()
	before, _ := get()
	day := time.Now().AddDate(0, 0, 3).Format("2006-01-02")
	ch := proposal(t, al.ask(chat, call("change_card", map[string]any{"card": card, "stack": "done", "assign": []string{"bob"},
		"add_labels": []string{"urgent"}, "due": day, "comment": "Ordered from the usual place"})))
	if field(ch, "Stack") != "To do\n→ Done" || field(ch, "Assigned") != "(nobody)\n→ bob" || field(ch, "Labels") != "(none)\n→ Urgent" ||
		!strings.HasPrefix(field(ch, "Due"), "(none)\n→ ") || field(ch, "Comment") != "Ordered from the usual place" || field(ch, "Told") != "bob (a notification)" {
		t.Fatalf("change proposal %+v", ch.Fields)
	}
	if c, n := get(); c.Version != before.Version || n != 0 {
		t.Fatal("changed before the yes")
	}
	if got := decided(t, al.decide(chat, ch, true)); got.State != "done" {
		t.Fatalf("change: %+v", got)
	}
	c, comments := get()
	if c.StackID == todo || len(c.Assignees) != 1 || c.Assignees[0].ID != boID || len(c.Labels) != 1 || c.DueAt == nil || comments != 1 {
		t.Fatalf("not changed as shown: %+v, %d comments", c, comments)
	}

	// Refused over a change made meanwhile.
	ar := proposal(t, al.ask(chat, call("change_card", map[string]any{"card": card, "archive": true})))
	g, _ := e.app.Deck.Authorize(ctx, alID, deck.Target{Kind: deck.OnCard, ID: card}, deck.NeedEdit, false)
	if _, err := e.app.Deck.UpdateCard(ctx, actor, g, card, deck.CardEdit{Title: new("Order seeds now")}); err != nil {
		t.Fatal(err)
	}
	if got := decided(t, al.decide(chat, ar, true)); got.State != "failed" || !strings.Contains(got.Result, "changed after this was proposed") {
		t.Fatalf("a change over a change: %+v", got)
	}
	// Archived after the yes; declined nothing.
	ar = proposal(t, al.ask(chat, call("change_card", map[string]any{"card": card, "done": true})))
	al.decide(chat, ar, false)
	if c, _ := get(); c.DoneAt != nil {
		t.Fatal("declined, but done")
	}
	ar = proposal(t, al.ask(chat, call("change_card", map[string]any{"card": card, "archive": true})))
	if field(ar, "Archived") != "no\n→ yes" {
		t.Fatalf("archive proposal %+v", ar.Fields)
	}
	al.decide(chat, ar, true)
	if c, _ := get(); !c.Archived {
		t.Fatal("not archived")
	}

	// Bob may read the board: he may comment, as in Deck, but not move.
	btr := bo.ask(0, call("load_tools", map[string]any{"groups": []string{"deck_actions"}}))
	bchat := btr.chat()
	refused(t, bo, bchat, call("change_card", map[string]any{"card": card, "stack": "To do"}))
	bc := proposal(t, bo.ask(bchat, call("change_card", map[string]any{"card": card, "comment": "Thanks"})))
	bo.decide(bchat, bc, true)
	if _, n := get(); n != 2 {
		t.Fatalf("bob's comment: %d comments", n)
	}
	// Carol: nothing.
	ctr := ca.ask(0, call("load_tools", map[string]any{"groups": []string{"deck_actions"}}))
	cchat := ctr.chat()
	refused(t, ca, cchat, call("change_card", map[string]any{"card": card, "comment": "Carol was here"}),
		call("change_card", map[string]any{"card": card, "archive": false}))
	for _, leak := range []string{"Order seeds", "Allotment", "Urgent"} {
		if strings.Contains(e.toolResults(cchat), leak) {
			t.Fatalf("carol's Copilot read %q:\n%s", leak, e.toolResults(cchat))
		}
	}
	if c, n := get(); !c.Archived || n != 2 {
		t.Fatal("carol changed something")
	}
}

// typstCopilotEnv is the Copilot with Typst when TEST_TYPST is set (the
// PDFs of answers), without it otherwise.
func typstCopilotEnv(t *testing.T) (*copilotEnv, bool) {
	engine := os.Getenv("TEST_TYPST")
	if engine == "" {
		return newCopilotEnv(t), false
	}
	return newCopilotEnv(t, func(c *config.Config) {
		c.Typst = config.Typst{Engine: engine, Fonts: os.Getenv("TEST_TYPST_FONTS"), Jail: jailtest.Program(t), Workers: 2, Wait: 10 * time.Second, Threads: 2,
			Timeout: 30 * time.Second, MemoryMB: 1024, MaxInputMB: 16, MaxFiles: 100, MaxOutputMB: 32}
	}), true
}

// TestCopilotDocuments: the last answer saved as Markdown with its
// sources listed and as a PDF; a Word document and a workbook written
// from it; a workbook from text with no table refused; the answer's
// Save as on the web; nothing written before a yes or after a no;
// Bob's Copilot never saves into Alice's folder.
func TestCopilotDocuments(t *testing.T) {
	e, typst := typstCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	bo, _ := e.person("bob")
	alu := files.User{ID: alID, Username: "alice"}
	must(t, al.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Reports"}), 201)
	if _, _, err := e.app.Files.Write(ctx, alu, "/Budget plan.txt", strings.NewReader("budget for the garden"), 21, files.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	count := func() int {
		var n int
		if err := e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM fs_entries`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	read := func(p string) []byte {
		t.Helper()
		r, _, err := e.app.Files.Read(ctx, alu, p, 0, -1)
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		defer r.Close()
		b, _ := io.ReadAll(r)
		return b
	}

	// No answer yet: refused.
	tr := al.ask(0, call("save_answer", map[string]any{"format": "md"}))
	chat := tr.chat()
	if !strings.Contains(e.toolResults(chat), "there is no answer yet to save") {
		t.Fatalf("no answer: %s", e.toolResults(chat))
	}
	// An answer citing a file.
	tr = al.ask(chat, call("search_files", map[string]any{"query": "budget"}))
	if !strings.Contains(tr.text(), "[") {
		t.Fatalf("the answer cites nothing: %s", tr.text())
	}
	before := count()
	sv := proposal(t, al.ask(chat, call("save_answer", map[string]any{"format": "md", "folder": "/Reports", "name": "Budget answer"})))
	if field(sv, "Folder") != "/Reports" || field(sv, "Name") != "Budget answer.md" || !strings.Contains(field(sv, "Text"), "## Sources") ||
		!strings.Contains(field(sv, "From"), "your last answer") {
		t.Fatalf("save proposal %+v", sv.Fields)
	}
	if count() != before {
		t.Fatal("saved before the yes")
	}
	al.decide(chat, sv, true)
	md := string(read("/Reports/Budget answer.md"))
	if !strings.Contains(md, "Found Budget plan.txt [1]") || !strings.Contains(md, "## Sources\n\n- [1] [Budget plan.txt](<"+e.app.Config.Origin()+"/files/all/Budget%20plan.txt>)") {
		t.Fatalf("the saved answer:\n%s", md)
	}
	// Declined: nothing.
	sv = proposal(t, al.ask(chat, call("save_answer", map[string]any{"format": "md", "folder": "/Reports", "name": "Budget answer"})))
	if field(sv, "Name") != "Budget answer (2).md" {
		t.Fatalf("a free name: %+v", sv.Fields)
	}
	n := count()
	al.decide(chat, sv, false)
	if count() != n {
		t.Fatal("declined, but saved")
	}
	if typst {
		pd := proposal(t, al.ask(chat, call("save_answer", map[string]any{"format": "pdf", "folder": "/Reports", "name": "Budget answer"})))
		al.decide(chat, pd, true)
		if b := read("/Reports/Budget answer.pdf"); !strings.HasPrefix(string(b), "%PDF-") {
			t.Fatalf("not a PDF: %q", b[:min(len(b), 20)])
		}
	} else {
		t.Log("TEST_TYPST not set: the PDF of an answer is not tested")
	}

	// A Word document of a rich answer (headings, a list, a table).
	tr = al.ask(chat, "a rich answer please")
	wd := proposal(t, al.ask(chat, call("write_document", map[string]any{"format": "docx", "folder": "/Reports"})))
	if field(wd, "Name") != "A rich answer.docx" {
		t.Fatalf("docx proposal %+v", wd.Fields)
	}
	al.decide(chat, wd, true)
	got, err := extract.New(nil).Text(ctx, "a.docx", "", read("/Reports/A rich answer.docx"))
	if err != nil || !strings.Contains(got, "Amoxicillin") || !strings.Contains(got, "A rich answer") {
		t.Fatalf("the document's text: %q %v", got, err)
	}
	// A workbook from text with no table is refused before the card.
	refused(t, al, chat, call("write_document", map[string]any{"format": "xlsx", "markdown": "# Notes\n\nNo table."}))

	// The web's Save as on that answer's turn: a presentation, at once.
	run := tr.of("run")[0].Run.ID
	r := must(t, al.do("POST", fmt.Sprintf("/api/v1/copilot/chats/%d/runs/%d/save", chat, run), copilot.SaveAs{Format: "pptx", Folder: "/Reports"}), 201)
	if r.body["path"] != "/Reports/A rich answer.pptx" {
		t.Fatalf("save as: %s", r.raw)
	}
	if got, _ := extract.New(nil).Text(ctx, "a.pptx", "", read("/Reports/A rich answer.pptx")); !strings.Contains(got, "Gentamicin") {
		t.Fatalf("the presentation's text: %q", got)
	}

	// Bob saves only into his own files: Alice's folder is not there, so
	// the folder he named is a new one of his own, on his card.
	btr := bo.ask(0, "a rich answer please")
	bchat := btr.chat()
	bo.ask(bchat, call("load_tools", map[string]any{"groups": []string{"documents"}}))
	b := count()
	bcard := proposal(t, bo.ask(bchat, call("save_answer", map[string]any{"format": "md", "folder": "/Reports"})))
	if field(bcard, "New folder") != "/Reports" {
		t.Fatalf("bob's card: %+v", bcard.Fields)
	}
	bo.decide(bchat, bcard, false)
	if r := bo.do("POST", fmt.Sprintf("/api/v1/copilot/chats/%d/runs/%d/save", chat, run), copilot.SaveAs{Format: "md"}); r.status != 404 {
		t.Fatalf("bob saving alice's answer: %d", r.status)
	}
	if count() != b {
		t.Fatal("bob wrote something")
	}
}

// TestCopilotNothingWithoutConfirmS6c: every S6c action, called with
// arguments it would run with, only proposes: pages, list items, cards,
// comments and files are the same before any yes, passed-over proposals
// never run, and the last, declined, changes nothing either.
func TestCopilotNothingWithoutConfirmS6c(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	_, boID := e.person("bob")
	space, page := spaceFor(t, al, boID)
	l, err := e.app.Spaces.CreateList(ctx, spaces.Actor{ID: alID, Name: "alice"}, space, spaces.ListEdit{Title: "Jobs", Template: "custom"})
	if err != nil {
		t.Fatal(err)
	}
	board := num(t, must(t, al.do("POST", "/api/v1/deck/boards", map[string]any{"title": "Allotment", "color": "#31CC7C"}), 201).body, "id")
	todo := num(t, must(t, al.do("POST", fmt.Sprintf("/api/v1/deck/boards/%d/stacks", board), map[string]any{"title": "To do"}), 200).body, "id")
	must(t, al.do("POST", fmt.Sprintf("/api/v1/deck/boards/%d/stacks", board), map[string]any{"title": "Done"}), 200)
	card := num(t, must(t, al.do("POST", fmt.Sprintf("/api/v1/deck/stacks/%d/cards", todo), map[string]any{"title": "Order seeds"}), 201).body, "id")
	snapshot := func() string {
		var b strings.Builder
		for _, q := range []string{
			`SELECT count(*)::text || ' ' || coalesce(string_agg(id || ':' || major || '.' || minor || ':' || state, ',' ORDER BY id),'') FROM space_pages`,
			`SELECT count(*)::text || ' ' || coalesce(string_agg(id || ':' || version, ',' ORDER BY id),'') FROM tbl_rows`,
			`SELECT count(*)::text || ' ' || coalesce(string_agg(id || ':' || version || ':' || stack_id, ',' ORDER BY id),'') FROM deck_cards`,
			`SELECT count(*)::text FROM deck_comments`,
			`SELECT count(*)::text || ' ' || coalesce(string_agg(name || ':' || etag, ',' ORDER BY id),'') FROM fs_entries`,
		} {
			var s string
			if err := e.app.Pool.QueryRow(ctx, q).Scan(&s); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
			b.WriteString(s + "\n")
		}
		return b.String()
	}
	tr := al.ask(0, "a rich answer please")
	chat := tr.chat()
	al.ask(chat, call("load_tools", map[string]any{"groups": []string{"spaces_actions", "deck_actions", "documents"}}))
	// Opened as a person opens the Copilot: their Copilot folder is there.
	must(t, al.do("GET", "/api/v1/copilot/chats", nil), 200)
	before := snapshot()
	calls := []string{
		call("write_space_page", map[string]any{"space": space, "title": "New", "markdown": "text", "publish": true}),
		call("write_space_page", map[string]any{"space": space, "kind": "news", "title": "News", "markdown": "text"}),
		call("edit_space_page", map[string]any{"space": space, "page": page, "markdown": "All new", "publish": true}),
		call("save_list_item", map[string]any{"space": space, "list": l.ID, "values": map[string]any{"title": "Mow"}}),
		call("change_card", map[string]any{"card": card, "stack": "Done", "comment": "moved", "archive": true}),
		call("write_document", map[string]any{"format": "docx"}),
		call("save_answer", map[string]any{"format": "md"}),
	}
	var pending []*copilot.ActionView
	for _, cl := range calls {
		pending = append(pending, proposal(t, al.ask(chat, cl)))
	}
	if got := snapshot(); got != before {
		t.Fatalf("something changed before any yes:\n%s\n%s", before, got)
	}
	for _, a := range pending[:len(pending)-1] {
		if tr := al.stream("/api/v1/copilot/chats/"+itoa(chat)+"/actions/"+itoa(a.ID), map[string]bool{"run": true}); tr.status != 404 {
			t.Fatalf("a passed-over %s could run: %d", a.Tool, tr.status)
		}
	}
	al.decide(chat, pending[len(pending)-1], false)
	if got := snapshot(); got != before {
		t.Fatalf("something changed after a no:\n%s\n%s", before, got)
	}
}
