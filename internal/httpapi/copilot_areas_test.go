package httpapi_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/copilot/tool"
	"hearth/internal/copilot/tools"
	"hearth/internal/files"
	"hearth/internal/mailapp"
	"hearth/internal/notes"
	"hearth/internal/testpdf"
)

// The person's four switches (Settings, Copilot, Uses: Mail, Files,
// "Calendar, contacts and tasks", Notes) against every way the Copilot
// reaches an area besides its one search (copilot_search_areas_test.go):
// the tools that read files by path, the files tools under the
// notebooks, mail's attachments and its contacts line, a space library's
// files, a project's file list, the "where they are" line, and what a
// turn reads again from earlier turns. Each test drives the stand-in
// model with "/tool <name> <json>", so what is checked is what the model
// was given: the tool results stored with the chat and the instructions
// of the request.

// uses sets a person's switches.
func uses(t *testing.T, c *client, body map[string]any) {
	t.Helper()
	must(t, c.do("PUT", "/api/v1/me/copilot", body), 200)
}

// uploadIn writes a file, making the folders above it, and gives its id.
func uploadIn(t *testing.T, c *client, p, body string) int64 {
	t.Helper()
	must(t, c.putBytes(p, []byte(body)), 200)
	return fileID(t, c, p)
}

// The refusals' words for each switch (tool.SwitchedOff).
const (
	filesKept    = "the Copilot is kept out of their files"
	notesKept    = "the Copilot is kept out of their notes"
	calendarKept = "the Copilot is kept out of their calendar, contacts and tasks"
)

// refusedFor asks for one tool call in a new chat and wants the switch's
// refusal and none of the leaks in what the model read.
func (e *copilotEnv) refusedFor(c *client, name string, args map[string]any, want string, leaks ...string) {
	e.t.Helper()
	tr, got := e.toolTurn(c, 0, name, args)
	if len(tr.of("action")) != 0 {
		e.t.Fatalf("%s %v: proposed:\n%s", name, args, tr.raw)
	}
	if !strings.Contains(got, want) {
		e.t.Fatalf("%s %v: no refusal naming the switch (%q):\n%s", name, args, want, got)
	}
	// What the model read: the stream also carries the call's own
	// arguments (the path asked for), which are no read.
	for _, l := range leaks {
		if strings.Contains(got, l) {
			e.t.Fatalf("%s %v: the Copilot read %q:\n%s", name, args, l, got)
		}
	}
}

// TestCopilotFilesOffKeepsFileToolsOut (item 1): with Files off, the
// tools that read a file by its path outside the files modules give
// nothing: the book tools, the book open beside the panel, the picture
// tools, and a presentation's or a report's files and pictures. The part
// of a tool that needs no file still works (a presentation from its
// subject alone), and so does a book the person uploaded to the chat.
func TestCopilotFilesOffKeepsFileToolsOut(t *testing.T) {
	e, _ := booksEnv(t)
	dan, _ := e.person("dan")
	pdf := testpdf.Book(30, 10, map[int]string{7: "The zebrafish swims past the old lighthouse."})
	pdfID := uploadIn(t, dan, "/Books/Harbour.pdf", string(pdf))
	uploadIn(t, dan, "/Docs/Facts.txt", "QUOKKA facts: quokkas live on Rottnest Island.")
	uploadIn(t, dan, "/Photos/cat.png", string(pngOf(t)))
	// A book handed to the Copilot in a chat lies in the uploads folder
	// (long enough to be attached as a book, read by the book tools).
	upID := uploadIn(t, dan, "/Copilot uploads/Tides.pdf", string(testpdf.Book(260, 20, map[int]string{5: "Spring tides follow the new moon."})))
	warmPDF(t, dan, "/Books/Harbour.pdf")
	warmPDF(t, dan, "/Copilot uploads/Tides.pdf")
	settle(t, e.env)

	// Files on: the tools read.
	if _, got := e.toolTurn(dan, 0, "read_pages", map[string]any{"path": "/Books/Harbour.pdf", "from": 7, "to": 7}); !strings.Contains(got, "zebrafish") {
		t.Fatalf("files on, read_pages:\n%s", got)
	}
	// And searched: the book tools now hold its indexed pages in memory
	// (books' pageCache), which Files off must keep from the next search
	// as it keeps the file.
	if _, got := e.toolTurn(dan, 0, "find_in_book", map[string]any{"path": "/Books/Harbour.pdf", "query": "zebrafish"}); !strings.Contains(got, "zebrafish swims") {
		t.Fatalf("files on, find_in_book:\n%s", got)
	}

	uses(t, dan, map[string]any{"files": false})
	book := []string{"zebrafish", "This is page", "Chapter 1"}
	e.refusedFor(dan, "find_in_book", map[string]any{"path": "/Books/Harbour.pdf", "query": "zebrafish"}, filesKept, book...)
	e.refusedFor(dan, "read_pages", map[string]any{"path": "/Books/Harbour.pdf", "from": 7, "to": 7}, filesKept, book...)
	e.refusedFor(dan, "book_contents", map[string]any{"path": "/Books/Harbour.pdf"}, filesKept, book...)
	e.refusedFor(dan, "view_picture", map[string]any{"path": "/Photos/cat.png"}, filesKept, "shown to you")
	e.refusedFor(dan, "edit_picture", map[string]any{"path": "/Photos/cat.png", "ops": []any{map[string]any{"op": "rotate", "turns": 1}}}, filesKept)
	e.refusedFor(dan, "chart_data", map[string]any{"path": "/Docs/Facts.txt", "type": "bar", "x": "a", "y": []string{"b"}}, filesKept)
	e.refusedFor(dan, "read_file", map[string]any{"path": "/Docs/Facts.txt"}, filesKept, "QUOKKA")
	for _, name := range []string{"make_presentation", "make_report", "make_infographic"} {
		e.refusedFor(dan, name, map[string]any{"subject": "quokkas", "files": []string{"/Docs/Facts.txt"}}, filesKept, "QUOKKA")
	}
	e.refusedFor(dan, "make_presentation", map[string]any{"subject": "cats", "pictures": []string{"/Photos"}}, filesKept, "cat.png")

	// The book open beside the panel is not "this book": neither named
	// in the instructions nor read.
	tr := dan.stream("/api/v1/copilot/send", map[string]any{"chat": 0, "text": `/tool find_in_book {"query":"zebrafish"}`,
		"open": map[string]any{"file": pdfID, "in": "pdf"}})
	if tr.status != 200 {
		t.Fatalf("open book: %d %s", tr.status, tr.raw)
	}
	if sys := systemOf(t, e); strings.Contains(sys, "Harbour") {
		t.Fatalf("the open book is named with Files off:\n%s", sys)
	}
	if got := e.toolResults(tr.chat()); strings.Contains(got, "zebrafish swims") || strings.Contains(got, "Harbour") {
		t.Fatalf("the open book was read with Files off:\n%s", got)
	}

	// The part that needs no file: a presentation from its subject alone.
	tr, got := e.toolTurn(dan, 0, "make_presentation", map[string]any{"subject": "tides"})
	if !strings.Contains(got, "being made") {
		t.Fatalf("a presentation from nothing, Files off:\n%s\n%s", got, tr.raw)
	}

	// What the person handed over in the chat is read: a book uploaded
	// to the Copilot, attached to the question, by the book tools.
	att := must(t, dan.do("POST", "/api/v1/copilot/attachments", map[string]any{"file": upID}), 201).body
	// (The stand-in reads no arguments once the book's description
	// follows the question: the tool reads from the book's first page.
	// The pages are read from the file, so the book's line has its page
	// count: until 2026-12-09 an indexed book's came from the index,
	// which does not know it.)
	tr = dan.stream("/api/v1/copilot/send", map[string]any{"chat": 0, "text": "/tool read_pages {}", "attachments": []float64{att["id"].(float64)}})
	if got := e.toolResults(tr.chat()); !strings.Contains(got, "Tides.pdf (PDF, 260 pages, /Copilot uploads/Tides.pdf)") || !strings.Contains(got, "This is page 1 of the long book.") {
		t.Fatalf("an uploaded book, Files off:\n%s\n%s", got, tr.raw)
	}

	// Files on again: read again.
	uses(t, dan, map[string]any{"files": true})
	if _, got := e.toolTurn(dan, 0, "read_pages", map[string]any{"path": "/Books/Harbour.pdf", "from": 7, "to": 7}); !strings.Contains(got, "zebrafish") {
		t.Fatalf("files on again, read_pages:\n%s", got)
	}
}

// TestCopilotNotesOffKeepsFilesToolsOutOfNotebooks (item 2): the Notes
// area is the person's notebooks folder and everything under it
// (notes.Holds). With Notes off and Files on, no files tool finds, lists,
// reads or writes anything there: the top folder is listed without it,
// and a path into it is refused in the switch's name. A notebook someone
// shared with them is kept out the same way. The other way round, Files
// off and Notes on, the notes tools still write pages.
func TestCopilotNotesOffKeepsFilesToolsOutOfNotebooks(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	bo, boID := e.person("bob")
	alu, bou := files.User{ID: alID, Username: "alice"}, files.User{ID: boID, Username: "bob"}
	nb, err := e.app.Notes.CreateNotebook(ctx, alu, "Work")
	if err != nil {
		t.Fatal(err)
	}
	sec := nb.Sections[0].Name
	root := "/" + notes.Root
	page := root + "/Work/" + sec + "/Ideas.md"
	must(t, al.put(page, "# Ideas\n\nNARWHAL plans for the spring.\n"), 200)
	must(t, al.putBytes(root+"/Work/"+sec+"/_resources/sketch.txt", []byte("NARWHAL sketch")), 200)
	uploadIn(t, al, "/Docs/Ideas for lunch.txt", "soup")
	// Bob's notebook, shared with alice: it lies in his notebooks.
	bnb, err := e.app.Notes.CreateNotebook(ctx, bou, "Shared plans")
	if err != nil {
		t.Fatal(err)
	}
	bpage := root + "/Shared plans/" + bnb.Sections[0].Name + "/Budget.md"
	must(t, bo.put(bpage, "# Budget\n\nOKAPI figures.\n"), 200)
	must(t, bo.do("POST", "/api/v1/shares", map[string]any{"path": root + "/Shared plans", "type": "user", "withId": alID, "permissions": 1}), 201)
	var sharedAt string
	_, top, err := e.app.Files.List(ctx, alu, "/")
	if err != nil {
		t.Fatal(err)
	}
	// In her files, or waiting under "Shared with you".
	if _, waiting, err := e.app.Files.List(ctx, alu, "/"+files.PendingRoot); err == nil {
		top = append(top, waiting...)
	}
	for _, n := range top {
		if n.Mount == files.MountShare {
			sharedAt = n.Path
		}
	}
	if sharedAt == "" {
		t.Fatalf("bob's notebook is not in alice's files: %+v", top)
	}
	sharedPage := sharedAt + "/" + bnb.Sections[0].Name + "/Budget.md"

	// Notes on: the files tools read the pages (they are files too).
	if _, got := e.toolTurn(al, 0, "read_file", map[string]any{"path": page}); !strings.Contains(got, "NARWHAL") {
		t.Fatalf("notes on, read_file:\n%s", got)
	}

	uses(t, al, map[string]any{"notes": false})
	leaks := []string{"NARWHAL", "Ideas.md", "OKAPI", "Budget"}
	e.refusedFor(al, "read_file", map[string]any{"path": page}, notesKept, leaks...)
	e.refusedFor(al, "read_file", map[string]any{"path": root + "/Work/" + sec + "/_resources/sketch.txt"}, notesKept, leaks...)
	e.refusedFor(al, "list_folder", map[string]any{"path": root}, notesKept, "Work")
	e.refusedFor(al, "list_folder", map[string]any{"path": root + "/Work/" + sec}, notesKept, leaks...)
	e.refusedFor(al, "read_file", map[string]any{"path": sharedPage}, notesKept, leaks...)
	e.refusedFor(al, "edit_file", map[string]any{"path": page, "find": "plans", "replace": "plots"}, notesKept, leaks...)
	e.refusedFor(al, "copy_files", map[string]any{"paths": []string{page}, "to": "/Docs"}, notesKept, "NARWHAL")
	e.refusedFor(al, "move_files", map[string]any{"paths": []string{"/Docs/Ideas for lunch.txt"}, "to": root + "/Work/" + sec}, notesKept)
	e.refusedFor(al, "create_file", map[string]any{"path": root + "/Work/" + sec + "/New.md", "content": "x"}, notesKept)
	e.refusedFor(al, "delete_files", map[string]any{"paths": []string{root + "/Work"}}, notesKept)
	e.refusedFor(al, "create_note_page", map[string]any{"title": "More", "markdown": "x"}, notesKept)
	// The top folder: listed, without the notebooks and the shared one.
	tr, got := e.toolTurn(al, 0, "list_folder", map[string]any{"path": "/"})
	if !strings.Contains(got, "Docs") || strings.Contains(got, notes.Root) || strings.Contains(got, strings.TrimPrefix(sharedAt, "/")) {
		t.Fatalf("the top folder with Notes off:\n%s\n%s", got, tr.raw)
	}
	// By name: the file outside is found, the page is not.
	tr, got = e.toolTurn(al, 0, "search_files", map[string]any{"query": "Ideas"})
	if !strings.Contains(got, "Ideas for lunch.txt") || strings.Contains(got, "Ideas.md") || strings.Contains(tr.raw, "Ideas.md") {
		t.Fatalf("search_files with Notes off:\n%s", got)
	}
	if _, got = e.toolTurn(al, 0, "search_files", map[string]any{"query": "Budget"}); strings.Contains(got, "Budget.md") {
		t.Fatalf("search_files found the shared notebook's page with Notes off:\n%s", got)
	}
	// Nothing was changed by the refused calls.
	if _, err := e.app.Files.Stat(ctx, alu, page); err != nil {
		t.Fatalf("the page after the refusals: %v", err)
	}
	if _, err := e.app.Files.Stat(ctx, alu, "/Docs/Ideas for lunch.txt"); err != nil {
		t.Fatalf("the file after the refused move: %v", err)
	}

	// The other way round: Files off, Notes on. The files tools are out,
	// the notes tools write a page and add to one.
	uses(t, al, map[string]any{"notes": true, "files": false})
	e.refusedFor(al, "read_file", map[string]any{"path": page}, filesKept, "NARWHAL")
	// append_note_page writes pages only: a file outside the notebooks is
	// refused in Files' name, and left as it was.
	e.refusedFor(al, "append_note_page", map[string]any{"path": "/Docs/Ideas for lunch.txt", "markdown": "more soup"}, filesKept, "soup")
	tr = al.ask(0, call("create_note_page", map[string]any{"title": "Harvest", "markdown": "# Harvest\n\nBeans."}))
	chat := tr.chat()
	if got := decided(t, al.decide(chat, proposal(t, tr), true)); got.State != "done" {
		t.Fatalf("create_note_page with Files off: %+v", got)
	}
	ap := proposal(t, al.ask(chat, call("append_note_page", map[string]any{"path": page, "markdown": "Added with Files off."})))
	if got := decided(t, al.decide(chat, ap, true)); got.State != "done" {
		t.Fatalf("append_note_page with Files off: %+v", got)
	}

	// The organisation's policy keeps Notes out as the person's switch
	// does.
	uses(t, al, map[string]any{"files": true})
	e.user("boss", true, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	setPolicy(t, admin, 0, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "aiOffAreas": []string{"notes"}})
	e.refusedFor(al, "read_file", map[string]any{"path": page}, notesKept, leaks...)
	must(t, admin.do("DELETE", "/api/v1/admin/security/policies/0", nil), 204)
	if _, got := e.toolTurn(al, 0, "read_file", map[string]any{"path": page}); !strings.Contains(got, "NARWHAL") {
		t.Fatalf("policy gone, read_file:\n%s", got)
	}
}

// TestCopilotMailKeepsToItsOwnArea (items 3, 6 and 7): mail's tools reach
// two other areas. With Files off and Mail on, a message is still sent,
// but not with a file attached (a new message, a reply or a forward, all
// the same); one proposed with an attachment before
// the switch went off is not sent when confirmed after. With the
// calendar off, the card no longer says who among the recipients is not
// in the person's contacts (that is read from their contacts).
func TestCopilotMailKeepsToItsOwnArea(t *testing.T) {
	base, users := mailTestEnv(t)
	e := newCopilotEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20, OAuthClients: map[string]string{}}
	})
	run := fmt.Sprintf("a%d", time.Now().UnixNano()%1e9)
	ada, adaID := e.person("ada")
	e.setProfile("ada", "", users[0].login)
	sam, _ := e.person("sam")
	connect := func(c *client, u mailUser) int {
		r := must(t, c.do("POST", "/api/v1/mail/accounts", map[string]string{"address": base, "username": u.login, "secret": u.password, "auth": "password"}), 201)
		return int(r.body["account"].(map[string]any)["id"].(float64))
	}
	a1 := connect(ada, users[0])
	s1 := connect(sam, users[2])
	js := must(t, sam.do("GET", fmt.Sprintf("/api/v1/mail/accounts/%d/session", s1), nil), 200).body["primaryAccounts"].(map[string]any)["urn:ietf:params:jmap:mail"].(string)
	arrived := func() int { return len(sam.query(s1, js, sam.boxes(s1, js)["inbox"], run)) }
	upload(t, ada, "/report.txt", "the quarterly report")
	send := func(subject string, attach bool) string {
		args := map[string]any{"to": []string{users[2].login}, "subject": subject + " " + run, "body": "Here it is."}
		if attach {
			args["attachments"] = []string{"/report.txt"}
		}
		return call("send_mail", args)
	}

	// Everything on: the card names the attachment and the stranger.
	tr := ada.ask(0, send("Before", true))
	chat := tr.chat()
	before := proposal(t, tr)
	if field(before, "Attachments") != "report.txt" || field(before, "Not in your contacts") != users[2].login {
		t.Fatalf("all on: %+v", before.Fields)
	}

	// A message of Sam's for Ada to answer or pass on: the reply and the
	// forward attach files as the send does.
	ja := must(t, ada.do("GET", fmt.Sprintf("/api/v1/mail/accounts/%d/session", a1), nil), 200).body["primaryAccounts"].(map[string]any)["urn:ietf:params:jmap:mail"].(string)
	sam.send(s1, js, users[2].login, users[0].login, "Ask "+run, "Please send the report.")
	var ask string
	eventually(t, "the question to arrive", 20*time.Second, func() bool {
		ids := ada.query(a1, ja, ada.boxes(a1, ja)["inbox"], run)
		if len(ids) == 1 {
			ask = ids[0]
		}
		return len(ids) == 1
	})

	// Files off: no file goes with a message, the message alone does.
	uses(t, ada, map[string]any{"files": false})
	e.refusedFor(ada, "send_mail", map[string]any{"to": []string{users[2].login}, "subject": "With " + run, "body": "x", "attachments": []string{"/report.txt"}}, filesKept, "report.txt")
	e.refusedFor(ada, "reply_mail", map[string]any{"account": a1, "id": ask, "body": "x", "attachments": []string{"/report.txt"}}, filesKept, "report.txt")
	e.refusedFor(ada, "forward_mail", map[string]any{"account": a1, "id": ask, "to": []string{users[2].login}, "attachments": []string{"/report.txt"}}, filesKept, "report.txt")
	// The one proposed before the switch, confirmed after it: not sent.
	if got := decided(t, ada.decide(chat, before, true)); got.State == "done" {
		t.Fatalf("a message with a file went after Files was switched off: %+v", got)
	}
	plain := proposal(t, ada.ask(chat, send("Plain", false)))
	if got := decided(t, ada.decide(chat, plain, true)); got.State != "done" {
		t.Fatalf("a message without a file, Files off: %+v", got)
	}
	// A file uploaded to the Copilot for another chat is one of their
	// files like any other.
	uploadIn(t, ada, "/Copilot uploads/old.txt", "an old upload")
	e.refusedFor(ada, "send_mail", map[string]any{"to": []string{users[2].login}, "subject": "Old " + run, "body": "x", "attachments": []string{"/Copilot uploads/old.txt"}},
		filesKept, "an old upload")
	// The send itself reads the file as the call's person, not through
	// mail's own Files user: a person who cannot reach it sends nothing,
	// whatever was proposed (here the run is called alone, as a confirm
	// is after its proposal).
	var sendTool *tool.Tool
	for _, m := range tools.All(tools.Deps{Files: e.app.Files, Mail: e.app.Mail}) {
		for _, tl := range m.Tools {
			if tl.Name == "send_mail" {
				sendTool = tl
			}
		}
	}
	hidden := files.User{ID: adaID, Username: "ada"}.Hiding(func(_, inner string) string {
		if inner != "" {
			return tool.AreaFiles
		}
		return ""
	})
	_, err := sendTool.Run(context.Background(), &tool.Call{
		Person: tool.Person{ID: adaID, Username: "ada", Files: hidden, Mail: mailapp.User{ID: adaID, Username: "ada", Email: users[0].login}},
		Args:   tool.Args{"to": []any{users[2].login}, "subject": "Direct " + run, "body": "x", "attachments": []any{"/report.txt"}, "account": float64(a1)},
	})
	if err == nil {
		t.Fatal("send_mail's run attached a file its person cannot reach")
	}
	eventually(t, "the plain message to arrive", 20*time.Second, func() bool { return arrived() == 1 })
	time.Sleep(2 * time.Second)
	if n := arrived(); n != 1 {
		t.Fatalf("%d messages arrived; only the one without a file should have", n)
	}

	// Calendar off: the card reads nothing from the contacts.
	uses(t, ada, map[string]any{"files": true, "calendar": false})
	card := proposal(t, ada.ask(chat, send("Quiet", false)))
	if field(card, "Not in your contacts") != "" || field(card, "To") != users[2].login {
		t.Fatalf("calendar off, the card still reads the contacts: %+v", card.Fields)
	}
	ada.decide(chat, card, false)
	e.refusedFor(ada, "search_contacts", map[string]any{"query": "sam"}, calendarKept)
}

// TestCopilotSpacesLibraryIsFiles (item 4): a space library's files are
// files. With Files off search_spaces still finds the space's pages,
// which no switch covers, and names none of its library's files.
func TestCopilotSpacesLibraryIsFiles(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	alu := files.User{ID: alID, Username: "alice"}
	space := num(t, must(t, al.do("POST", "/api/v1/spaces", map[string]any{"title": "Garden club", "template": "blank"}), 201).body, "id")
	base := fmt.Sprintf("/api/v1/spaces/%d", space)
	page := num(t, must(t, al.do("POST", base+"/pages", map[string]any{"kind": "page", "title": "Tomato rota",
		"content": map[string]any{"blocks": []any{map[string]any{"id": "t1", "kind": "text", "span": 3, "text": "Water the tomato beds on Mondays."}}}}), 201).body, "id")
	must(t, al.do("POST", fmt.Sprintf("%s/pages/%d/publish", base, page), map[string]any{"comment": "go"}), 200)
	if libs, _ := must(t, al.do("GET", base+"/contents", nil), 200).body["libraries"].([]any); len(libs) == 0 {
		must(t, al.do("POST", base+"/libraries", map[string]any{"title": "Documents"}), 201)
	}
	e.app.Files.Invalidate(alID)
	_, top, err := e.app.Files.List(ctx, alu, "/")
	if err != nil {
		t.Fatal(err)
	}
	lib := ""
	for _, n := range top {
		if n.MountKind == files.MountLibrary {
			lib = n.Path
		}
	}
	if lib == "" {
		t.Fatalf("the space's library is not in alice's files: %+v", top)
	}
	must(t, al.put(lib+"/Tomato seed order.txt", "TAMARILLO seeds, 40 packets."), 200)

	find := map[string]any{"query": "tomato"}
	if _, got := e.toolTurn(al, 0, "search_spaces", find); !strings.Contains(got, "Tomato rota") || !strings.Contains(got, "Tomato seed order.txt") {
		t.Fatalf("files on, search_spaces:\n%s", got)
	}
	uses(t, al, map[string]any{"files": false})
	tr, got := e.toolTurn(al, 0, "search_spaces", find)
	if !strings.Contains(got, "Tomato rota") {
		t.Fatalf("files off, the space's page is gone:\n%s", got)
	}
	if strings.Contains(got, "seed order") || strings.Contains(tr.raw, "seed order") {
		t.Fatalf("files off, search_spaces names a library's file:\n%s", got)
	}
	// Nor by its path through Files.
	e.refusedFor(al, "read_file", map[string]any{"path": lib + "/Tomato seed order.txt"}, filesKept, "TAMARILLO")
}

// TestCopilotInstructionsCarryNothingSwitchedOff (items 5 and 6): what
// every turn's instructions say of the person's things follows the
// switches. A project's file list is left out with Files off (its
// instructions stay), and a note page in it with Notes off; the "where
// they are" line of a Files screen names a folder and is left out the
// same way; the Office document open beside the panel is a file.
func TestCopilotInstructionsCarryNothingSwitchedOff(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	alu := files.User{ID: alID, Username: "alice"}
	nb, err := e.app.Notes.CreateNotebook(ctx, alu, "Journal")
	if err != nil {
		t.Fatal(err)
	}
	notePath := "/" + notes.Root + "/Journal/" + nb.Sections[0].Name + "/Tuesday.md"
	must(t, al.put(notePath, "# Tuesday\n"), 200)
	must(t, al.put("/Plan.md", "# Plan\n"), 200)
	// The Office document beside the panel: one in their files, one
	// attached to a note page (in the page's _resources, so in Notes).
	letter := uploadIn(t, al, "/Docs/Letter.docx", "stand-in")
	pasted := uploadIn(t, al, "/"+notes.Root+"/Journal/"+nb.Sections[0].Name+"/_resources/Minutes.docx", "stand-in")
	folder := int64(must(t, al.do("POST", "/api/v1/copilot/folders", map[string]any{"name": "Garden"}), 201).body["id"].(float64))
	must(t, al.do("PUT", "/api/v1/copilot/folders/"+itoa(folder)+"/project", map[string]any{"instructions": "Use metric units.",
		"files": []int64{fileID(t, al, "/Plan.md"), fileID(t, al, notePath)}}), 200)
	sysFor := func(body map[string]any) string {
		t.Helper()
		body["chat"], body["text"] = 0, "hello"
		if tr := al.stream("/api/v1/copilot/send", body); tr.status != 200 {
			t.Fatalf("send: %d %s", tr.status, tr.raw)
		}
		return systemOf(t, e)
	}
	in := func() map[string]any {
		return map[string]any{"folder": folder, "page": "Files, folder /Accounts 2026",
			"document": map[string]any{"file": letter, "name": "Letter.docx", "text": "Dear PANGOLIN owner"}}
	}
	// The document in the notebook's _resources, with Notes on or off.
	minutes := func() map[string]any {
		return map[string]any{"document": map[string]any{"file": pasted, "name": "Minutes.docx", "text": "AARDVARK minutes"}}
	}
	has := func(what, sys string, want, not []string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(sys, w) {
				t.Fatalf("%s: %q missing:\n%s", what, w, sys)
			}
		}
		for _, n := range not {
			if strings.Contains(sys, n) {
				t.Fatalf("%s: %q told:\n%s", what, n, sys)
			}
		}
	}
	has("all on", sysFor(in()), []string{"Use metric units.", "Plan.md (/Plan.md)", "Tuesday.md", "Accounts 2026", "PANGOLIN"}, nil)
	has("all on, a document under the notebooks", sysFor(minutes()), []string{"AARDVARK"}, nil)

	uses(t, al, map[string]any{"files": false})
	// The note page stays: Notes is on, and so is a document there.
	has("files off", sysFor(in()), []string{"Use metric units.", "Tuesday.md"}, []string{"Plan.md", "Accounts 2026", "PANGOLIN", "Letter.docx"})
	has("files off, a document under the notebooks", sysFor(minutes()), []string{"AARDVARK"}, nil)

	uses(t, al, map[string]any{"files": true, "notes": false})
	has("notes off", sysFor(in()), []string{"Use metric units.", "Plan.md (/Plan.md)", "Accounts 2026", "PANGOLIN"}, []string{"Tuesday.md", "Journal"})
	// A document attached to a page is in Notes: its text is not sent.
	has("notes off, a document under the notebooks", sysFor(minutes()), nil, []string{"AARDVARK", "Minutes.docx"})
	// A folder of the notebooks as the place they are.
	body := in()
	body["page"] = "Files, folder /" + notes.Root + "/Journal"
	has("notes off, in the notebooks", sysFor(body), []string{"Plan.md (/Plan.md)"}, []string{"Journal"})
	// Another app's line names nothing of the areas and stays.
	body = in()
	body["page"] = "Deck, board 3"
	uses(t, al, map[string]any{"files": false})
	has("deck, all but notes and files", sysFor(body), []string{"Deck, board 3"}, []string{"Plan.md", "Tuesday.md"})
}

// TestCopilotReadsNothingAgainAfterASwitch (item 7): what was read before
// a switch went off stays in the chat as the words the tool gave; nothing
// is read again. The one thing a turn reads again from an earlier step
// is a picture a tool showed (view_picture): its file is looked up for
// each later request, to send it again or to name it. With Files off it
// is neither sent nor named.
//
// The picture engine is not on every test machine, so the tool's result
// is made by hand here: a stored read whose row names the picture's file,
// as view_picture stores it.
func TestCopilotReadsNothingAgainAfterASwitch(t *testing.T) {
	e := newCopilotEnv(t)
	al, _ := e.person("alice")
	cat := uploadIn(t, al, "/Photos/whiskers the cat.png", string(pngOf(t)))
	uploadIn(t, al, "/Docs/Facts.txt", "QUOKKA facts.")
	tr, got := e.toolTurn(al, 0, "read_file", map[string]any{"path": "/Docs/Facts.txt"})
	chat := tr.chat()
	if !strings.Contains(got, "QUOKKA") {
		t.Fatalf("files on, read_file:\n%s", got)
	}
	if _, err := e.app.Pool.Exec(context.Background(), `UPDATE copilot_messages SET pictures = $2 WHERE chat_id = $1 AND role = 'tool'`, chat, []int64{cat}); err != nil {
		t.Fatal(err)
	}
	sent := func() (text string, pictures int) {
		reqs := e.llm.Requests()
		var b strings.Builder
		for _, m := range reqs[len(reqs)-1].Messages[1:] {
			b.WriteString(m.Text() + "\n")
			pictures += len(m.Pictures())
		}
		return b.String(), pictures
	}
	// Files on: the next question names the picture from Files.
	al.ask(chat, "and what else?")
	if text, _ := sent(); !strings.Contains(text, "whiskers the cat.png is not shown to you now") || !strings.Contains(text, "QUOKKA") {
		t.Fatalf("files on, the next question:\n%s", text)
	}
	uses(t, al, map[string]any{"files": false})
	al.ask(chat, "and now?")
	text, pictures := sent()
	if !strings.Contains(text, "QUOKKA") {
		t.Fatalf("what was read before the switch is gone from the chat:\n%s", text)
	}
	if strings.Contains(text, "whiskers") || pictures != 0 {
		t.Fatalf("with Files off the picture's file was looked up again (%d sent):\n%s", pictures, text)
	}
}

// TestCopilotFilesOffReadsOnlyThisChatsAttachments (review, 1 and 5):
// with Files off the one part of their files the Copilot still reads is
// what the person attached to the chat it is in, wherever the file lies:
// a long book attached from their files is read by the book tools, in
// that chat, in later turns too. A file uploaded to the Copilot for
// another chat is a file like any other: refused by its path, and the
// book attached here is refused in a new chat.
func TestCopilotFilesOffReadsOnlyThisChatsAttachments(t *testing.T) {
	e, _ := booksEnv(t)
	dan, _ := e.person("dan")
	// An upload of an earlier chat (a book, and a text), and a long book
	// in their files.
	uploadIn(t, dan, "/Copilot uploads/Tides.pdf", string(testpdf.Book(30, 10, map[int]string{7: "Spring tides follow the new moon."})))
	uploadIn(t, dan, "/Copilot uploads/Old notes.txt", "WALRUS sightings by the pier.")
	bookID := uploadIn(t, dan, "/Books/Estuary.pdf", string(testpdf.Book(260, 20, map[int]string{2: "The heron waits at low water."})))
	warmPDF(t, dan, "/Copilot uploads/Tides.pdf")
	warmPDF(t, dan, "/Books/Estuary.pdf")
	settle(t, e.env)
	uses(t, dan, map[string]any{"files": false})

	// Uploaded long ago, attached to no question here: not read.
	e.refusedFor(dan, "read_pages", map[string]any{"path": "/Copilot uploads/Tides.pdf", "from": 7, "to": 7}, filesKept, "Spring tides")
	e.refusedFor(dan, "make_report", map[string]any{"subject": "walruses", "files": []string{"/Copilot uploads/Old notes.txt"}}, filesKept, "WALRUS")

	// Attached from their files to this chat: read, though Files is off.
	att := must(t, dan.do("POST", "/api/v1/copilot/attachments", map[string]any{"file": bookID}), 201).body
	if att["kind"] != "book" {
		t.Fatalf("the long book was attached as %v", att["kind"])
	}
	tr := dan.stream("/api/v1/copilot/send", map[string]any{"chat": 0, "text": "/tool read_pages {}", "attachments": []float64{att["id"].(float64)}})
	chat := tr.chat()
	if got := e.toolResults(chat); !strings.Contains(got, "Estuary.pdf (PDF, 260 pages, /Books/Estuary.pdf)") || !strings.Contains(got, "This is page 1 of the long book.") {
		t.Fatalf("a book attached from Files, Files off:\n%s\n%s", got, tr.raw)
	}
	// A later question of the same chat reads it by its path.
	if _, got := e.toolTurn(dan, chat, "read_pages", map[string]any{"path": "/Books/Estuary.pdf", "from": 2, "to": 2}); !strings.Contains(got, "heron waits") {
		t.Fatalf("the attached book in a later turn of its chat:\n%s", got)
	}
	// Another chat: not attached there, not read.
	e.refusedFor(dan, "read_pages", map[string]any{"path": "/Books/Estuary.pdf", "from": 2, "to": 2}, filesKept, "heron")
}

// TestCopilotNotesOffSearchSkipsNotebookFiles (review): the content
// index's search with Notes off leaves out not only the pages but every
// file under the notebooks (a picture's or a document's text in a page's
// _resources), which the index holds as files: the hits are read as the
// person the switches leave.
func TestCopilotNotesOffSearchSkipsNotebookFiles(t *testing.T) {
	e, _ := booksEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	nb, err := e.app.Notes.CreateNotebook(ctx, files.User{ID: alID, Username: "alice"}, "Work")
	if err != nil {
		t.Fatal(err)
	}
	must(t, al.putBytes("/"+notes.Root+"/Work/"+nb.Sections[0].Name+"/_resources/plan.txt", []byte("CAPYBARA enclosure plan.")), 200)
	uploadIn(t, al, "/Docs/Zoo.txt", "CAPYBARA feeding times.")
	settle(t, e.env)
	find := map[string]any{"query": "CAPYBARA", "match": "words"}
	if _, got := e.toolTurn(al, 0, "search", find); !strings.Contains(got, "plan.txt") || !strings.Contains(got, "Zoo.txt") {
		t.Fatalf("notes on, search:\n%s", got)
	}
	uses(t, al, map[string]any{"notes": false})
	tr, got := e.toolTurn(al, 0, "search", find)
	if !strings.Contains(got, "Zoo.txt") || strings.Contains(got, "plan.txt") || strings.Contains(got, "enclosure") {
		t.Fatalf("notes off, search finds a file under the notebooks:\n%s\n%s", got, tr.raw)
	}
}

// TestCopilotConfirmAfterASwitchSaysWhy (review): an action proposed
// while an area was on and confirmed after it went off is not run, and
// what the model is told names the switch (so it tells the person why),
// not that the tool is gone.
func TestCopilotConfirmAfterASwitchSaysWhy(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	tr := al.ask(0, call("create_file", map[string]any{"path": "/Plan.md", "content": "# Plan"}))
	chat := tr.chat()
	p := proposal(t, tr)
	uses(t, al, map[string]any{"files": false})
	if got := decided(t, al.decide(chat, p, true)); got.State == "done" {
		t.Fatalf("an action of Files ran after Files was switched off: %+v", got)
	}
	if _, err := e.app.Files.Stat(ctx, files.User{ID: alID, Username: "alice"}, "/Plan.md"); err == nil {
		t.Fatal("the file was made after Files was switched off")
	}
	if got := e.toolResults(chat); !strings.Contains(got, filesKept) {
		t.Fatalf("the model is not told the switch:\n%s", got)
	}
}

// TestCopilotFilesOffKeepsOwnTablesOut (the owner, 2026-12-05: a
// person's own tables count as Files): the content index holds the rows
// of a person's own tables beside a space's lists, all of the kind
// "row". With Files off the search finds none of their own tables' rows,
// and with every switch off the search finds nothing at all; Files on,
// the row is found.
func TestCopilotFilesOffKeepsOwnTablesOut(t *testing.T) {
	e, _ := booksEnv(t)
	al, _ := e.person("alice")
	tb := num(t, must(t, al.do("POST", "/api/v1/tables", map[string]any{"title": "Spares", "template": "custom"}), 201).body, "id")
	must(t, al.do("POST", fmt.Sprintf("/api/v1/tables/%d/rows", tb), map[string]any{"rows": []any{map[string]any{"title": "Impeller sparecode"}}}), 201)
	settle(t, e.env)
	find := map[string]any{"query": "sparecode", "match": "words"}
	if _, got := e.toolTurn(al, 0, "search", find); !strings.Contains(got, "Impeller sparecode") {
		t.Fatalf("files on, search:\n%s", got)
	}
	uses(t, al, map[string]any{"files": false})
	if tr, got := e.toolTurn(al, 0, "search", find); strings.Contains(got, "Impeller") || strings.Contains(tr.raw, "Impeller") {
		t.Fatalf("files off, search finds a row of the person's own table:\n%s", got)
	}
	uses(t, al, map[string]any{"files": false, "mail": false, "calendar": false, "notes": false})
	if tr, got := e.toolTurn(al, 0, "search", find); strings.Contains(got, "Impeller") || strings.Contains(tr.raw, "Impeller") {
		t.Fatalf("every switch off, search finds a row of the person's own table:\n%s", got)
	}
}

// TestCopilotContinueKeepsTheSwitches (review of 50225e4c5): a run
// continued after it stopped (Continue) runs its tools as the person
// the switches leave, as a new question does. The stand-in asks for the
// same tool again on the continue (the question is the run's last), so
// what the continue read is in the chat's tool results: with Notes off
// no note page, with Files off no upload from another chat.
func TestCopilotContinueKeepsTheSwitches(t *testing.T) {
	e, _ := booksEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	nb, err := e.app.Notes.CreateNotebook(ctx, files.User{ID: alID, Username: "alice"}, "Work")
	if err != nil {
		t.Fatal(err)
	}
	page := "/" + notes.Root + "/Work/" + nb.Sections[0].Name + "/Ideas.md"
	must(t, al.put(page, "# Ideas\n\nNARWHAL plans.\n"), 200)
	uploadIn(t, al, "/Copilot uploads/Tides.pdf", string(testpdf.Book(30, 10, map[int]string{7: "Spring tides follow the new moon."})))
	warmPDF(t, al, "/Copilot uploads/Tides.pdf")
	settle(t, e.env)

	// continued asks for a tool, marks the run stopped (as the person's
	// Stop leaves it), continues it and gives what the chat's tools read.
	continued := func(name string, args map[string]any) string {
		t.Helper()
		tr, _ := e.toolTurn(al, 0, name, args)
		chat := tr.chat()
		var run int64
		if err := e.app.Pool.QueryRow(ctx, `UPDATE copilot_runs SET state = 'stopped' WHERE chat_id = $1 RETURNING id`, chat).Scan(&run); err != nil {
			t.Fatal(err)
		}
		if c := al.stream(fmt.Sprintf("/api/v1/copilot/chats/%d/runs/%d/continue", chat, run), map[string]any{}); c.status != 200 {
			t.Fatalf("continue: %d %s", c.status, c.raw)
		}
		return e.toolResults(chat)
	}
	uses(t, al, map[string]any{"notes": false})
	if got := continued("read_file", map[string]any{"path": page}); strings.Contains(got, "NARWHAL") {
		t.Fatalf("a continued run read a note page with Notes off:\n%s", got)
	}
	uses(t, al, map[string]any{"notes": true, "files": false})
	if got := continued("read_pages", map[string]any{"path": "/Copilot uploads/Tides.pdf", "from": 7, "to": 7}); strings.Contains(got, "Spring tides") {
		t.Fatalf("a continued run read an upload of another chat with Files off:\n%s", got)
	}
}
