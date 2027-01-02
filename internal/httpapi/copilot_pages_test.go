package httpapi_test

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	"hearth/internal/audit"
	"hearth/internal/files"
	"hearth/internal/htmlpage"
)

// The Copilot's pages, any text file and charts from a table
// (docs/plans/copilot-parity.md): a page is kept with the chat, served
// only sandboxed, to its person or while the chat is shared, and
// delivered as a new file in the Copilot folder (an edit its next
// version); an HTML file at a path the person names is written after the
// yes like any file, and Files serves it as a page only when asked, with
// the same policy; a chart's numbers come from the table itself, and the
// chart is delivered too.

// TestCopilotPages: make_page and edit_page, the page's route and its
// policy, who may see and save it.
func TestCopilotPages(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	bo, _ := e.person("bob")
	tr := al.ask(0, "make an interactive quiz page")
	chat := tr.chat()
	v := stepView(t, tr, "make_page")
	key, id := v["key"].(string), int64(v["id"].(float64))
	if v["title"] != "Capitals quiz" || v["size"].(float64) <= 0 {
		t.Fatalf("view %v", v)
	}
	pg := must(t, al.do("GET", "/api/v1/copilot/pages/"+key, nil), 200)
	if got := pg.header.Get("Content-Security-Policy"); got != htmlpage.Policy {
		t.Fatalf("policy %q", got)
	}
	if pg.header.Get("X-Frame-Options") != "SAMEORIGIN" || !strings.HasPrefix(pg.header.Get("Content-Type"), "text/html") ||
		!strings.Contains(string(pg.raw), "capital of France") || !strings.HasPrefix(string(pg.raw), "<!doctype html>") {
		t.Fatalf("page %v %.200s", pg.header, pg.raw)
	}
	// In a tab of its own it is still framed, by a document that runs
	// nothing and whose frame stays at Hearth.
	tab := must(t, al.do("GET", "/api/v1/copilot/pages/"+key+"?alone=true", nil), 200)
	if got := tab.header.Get("Content-Security-Policy"); got != htmlpage.AlonePolicy || !strings.Contains(got, "default-src 'none'; frame-src 'self'") {
		t.Fatalf("policy of the tab %q", got)
	}
	if doc := string(tab.raw); strings.Contains(doc, "capital of France") || strings.Contains(doc, "<script") || !strings.Contains(doc, `src="/api/v1/copilot/pages/`+key+`"`) ||
		!strings.Contains(doc, `sandbox="allow-scripts allow-forms allow-modals"`) || !strings.Contains(doc, "<title>Capitals quiz</title>") {
		t.Fatalf("the tab: %s", doc)
	}
	if dl := must(t, al.do("GET", "/api/v1/copilot/pages/"+key+"?download=true", nil), 200); !strings.Contains(dl.header.Get("Content-Disposition"), "Capitals%20quiz.html") {
		t.Fatalf("download %v", dl.header)
	}
	// Another person: nothing, until the chat is shared by link; even
	// then it is never saved into their files.
	must(t, bo.do("GET", "/api/v1/copilot/pages/"+key, nil), 404)
	must(t, al.do("PUT", "/api/v1/copilot/chats/"+itoa(chat)+"/share", map[string]any{"on": true}), 200)
	must(t, bo.do("GET", "/api/v1/copilot/pages/"+key, nil), 200)
	must(t, bo.do("POST", "/api/v1/copilot/pages/"+key+"/save", nil), 404)
	must(t, al.do("PUT", "/api/v1/copilot/chats/"+itoa(chat)+"/share", map[string]any{"on": false}), 200)
	must(t, bo.do("GET", "/api/v1/copilot/pages/"+key, nil), 404)

	// Delivered: a new file in the Copilot folder, which was made for it.
	fu := files.User{ID: alID, Username: "alice"}
	n, err := e.app.Files.Stat(ctx, fu, "/Copilot/Capitals quiz.html")
	if err != nil || n.Size == 0 || v["path"] != "/Copilot/Capitals quiz.html" || int64(v["file"].(float64)) != n.ID {
		t.Fatalf("delivered: %v %v", v, err)
	}
	// Save to Files still writes a copy, in the Copilot folder as all it
	// makes (a page kept in the chat only, for a person who keeps the
	// Copilot out of Files).
	sp := must(t, al.do("POST", "/api/v1/copilot/pages/"+key+"/save", nil), 201)
	if p, _ := sp.body["path"].(string); !strings.HasPrefix(p, "/Copilot/Capitals quiz") {
		t.Fatalf("saved as %v", sp.body["path"])
	} else if _, err := e.app.Files.Stat(ctx, fu, p); err != nil {
		t.Fatalf("saved: %v", err)
	}

	// An edit is a new page; the old one stays.
	tr = al.ask(chat, "change the quiz page "+itoa(id))
	v2 := stepView(t, tr, "edit_page")
	if v2["key"] == key {
		t.Fatal("the edit replaced the page")
	}
	if got := must(t, al.do("GET", "/api/v1/copilot/pages/"+v2["key"].(string), nil), 200); !strings.Contains(string(got.raw), "capital of Italy") {
		t.Fatalf("edited %.200s", got.raw)
	}
	if got := must(t, al.do("GET", "/api/v1/copilot/pages/"+key, nil), 200); !strings.Contains(string(got.raw), "capital of France") {
		t.Fatal("the old page changed")
	}
	// The edit is the delivered file's next version, not another file.
	if int64(v2["file"].(float64)) != n.ID {
		t.Fatalf("edit delivered as %v, not file %d", v2, n.ID)
	}
	rc, _, err := e.app.Files.Read(ctx, fu, "/Copilot/Capitals quiz.html", 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(rc)
	rc.Close()
	if !strings.Contains(string(body), "capital of Italy") {
		t.Fatalf("file after the edit: %.200s", body)
	}
	// Bob's chat has no page of that number; a page needing the network is refused.
	if bt := bo.ask(0, call("edit_page", map[string]any{"page": id, "html": "<p>x</p>"})); !strings.Contains(e.toolResults(bt.chat()), "there is no page") {
		t.Fatalf("bob edited alice's page: %s", e.toolResults(bt.chat()))
	}
	al.ask(chat, call("make_page", map[string]any{"title": "x", "html": `<script>fetch("/api/v1/files/list")</script>`}))
	if got := e.toolResults(chat); !strings.Contains(got, "network requests") {
		t.Fatalf("refusal: %s", got)
	}
	// No room left in her files: the page is shown all the same, and the
	// model told that it was not saved.
	if err := e.app.Files.SetUserQuota(ctx, audit.Actor{}, alID, 1); err != nil {
		t.Fatal(err)
	}
	full := stepView(t, al.ask(chat, call("make_page", map[string]any{"title": "Full", "html": "<p>here</p>"})), "make_page")
	must(t, al.do("GET", "/api/v1/copilot/pages/"+full["key"].(string), nil), 200)
	if got := e.toolResults(chat); full["path"] != nil || !strings.Contains(got, "could not be saved to their files (Not enough storage space)") {
		t.Fatalf("with no room left: %v %s", full, got)
	}
}

// TestCopilotWritesAnyTextFile: an HTML page (the owner's refused quiz)
// is proposed, written only after the yes, and Files serves it as a page
// with the sandbox policy only when asked; a Word file is still refused.
func TestCopilotWritesAnyTextFile(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	fu := files.User{ID: alID, Username: "alice"}
	tr := al.ask(0, "save the file /Quiz.html")
	chat := tr.chat()
	pr := proposal(t, tr)
	if field(pr, "Name") != "Quiz.html" || !strings.Contains(field(pr, "Opens as"), "sandboxed") || !strings.Contains(field(pr, "Content"), "capital of France") {
		t.Fatalf("card %+v", pr.Fields)
	}
	if _, err := e.app.Files.Stat(ctx, fu, "/Copilot/Quiz.html"); err == nil {
		t.Fatal("written before the yes")
	}
	if got := decided(t, al.decide(chat, pr, true)); got.State != "done" {
		t.Fatalf("decided %+v", got)
	}
	plain := must(t, al.do("GET", "/api/v1/files/content?path=/Copilot/Quiz.html", nil), 200)
	if got := plain.header.Get("Content-Security-Policy"); got == htmlpage.Policy || !strings.HasSuffix(got, "sandbox") {
		t.Fatalf("plain policy %q", got)
	}
	page := must(t, al.do("GET", "/api/v1/files/content?path=/Copilot/Quiz.html&page=true", nil), 200)
	if page.header.Get("Content-Security-Policy") != htmlpage.Policy || page.header.Get("X-Frame-Options") != "SAMEORIGIN" {
		t.Fatalf("page headers %v", page.header)
	}
	// page=true on another kind of file changes nothing.
	al.put("/a.txt", "<script>alert(1)</script>")
	if got := must(t, al.do("GET", "/api/v1/files/content?path=/a.txt&page=true", nil), 200); got.header.Get("Content-Security-Policy") == htmlpage.Policy {
		t.Fatal("a text file served as a page")
	}
	al.ask(chat, call("create_file", map[string]any{"path": "/Report.docx", "content": "x"}))
	if got := e.toolResults(chat); !strings.Contains(got, "write_document") {
		t.Fatalf("docx refusal: %s", got)
	}
	// read_file with source gives the markup, for an edit.
	al.ask(chat, call("read_file", map[string]any{"path": "/Copilot/Quiz.html", "source": true}))
	if got := e.toolResults(chat); !strings.Contains(got, "<button data-a=") {
		t.Fatalf("source: %s", got)
	}
}

// TestCopilotChartData: a chart from a CSV of the person's, its numbers
// summed by Hearth and told to the model; a table it cannot read refused.
func TestCopilotChartData(t *testing.T) {
	e := newCopilotEnv(t)
	al, _ := e.person("alice")
	al.put("/sales.csv", "Region,Sales\nNorth,1200\nSouth,800\nNorth,1500\n")
	tr := al.ask(0, "chart /sales.csv")
	chat := tr.chat()
	v := stepView(t, tr, "chart_data")
	if v["kind"] != "figure" || v["path"] != "/Copilot/Sales by region.svg" {
		t.Fatalf("view %v", v)
	}
	if got := must(t, al.do("GET", "/api/v1/copilot/pictures/"+v["key"].(string), nil), 200); !strings.Contains(string(got.raw), "<svg") {
		t.Fatal("no chart")
	}
	if got := e.toolResults(chat); !strings.Contains(got, "North") || !strings.Contains(got, "2700") || !strings.Contains(got, "sales.csv") {
		t.Fatalf("result: %s", got)
	}
	// A sheet of a workbook, its empty cell keeping the columns in place.
	var book bytes.Buffer
	zw := zip.NewWriter(&book)
	for name, body := range map[string]string{
		"xl/workbook.xml":      `<workbook><sheets><sheet name="Sales"/></sheets></workbook>`,
		"xl/sharedStrings.xml": `<sst><si><t>Region</t></si><si><t>Units</t></si><si><t>Sales</t></si><si><t>North</t></si><si><t>South</t></si></sst>`,
		"xl/worksheets/sheet1.xml": `<worksheet><sheetData><row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c><c r="C1" t="s"><v>2</v></c></row>` +
			`<row r="2"><c r="A2" t="s"><v>3</v></c><c r="C2"><v>4100</v></c></row><row r="3"><c r="A3" t="s"><v>4</v></c><c r="B3"><v>2</v></c><c r="C3"><v>900</v></c></row></sheetData></worksheet>`,
	} {
		f, _ := zw.Create(name)
		_, _ = f.Write([]byte(body))
	}
	_ = zw.Close()
	must(t, al.do("PUT", "/api/v1/files/content?path=/sales.xlsx", book.Bytes()), 200)
	al.ask(chat, call("chart_data", map[string]any{"path": "/sales.xlsx", "sheet": "Sales", "type": "bar_chart", "x": "Region", "y": []string{"Sales"}, "title": "Workbook sales"}))
	if got := e.toolResults(chat); !strings.Contains(got, "North 4100") || !strings.Contains(got, "South 900") {
		t.Fatalf("workbook result: %s", got)
	}
	bo, _ := e.person("bob")
	bt := bo.ask(0, call("chart_data", map[string]any{"path": "/sales.csv", "type": "bar_chart", "x": "Region", "y": []string{"Sales"}, "title": "x"}))
	if got := e.toolResults(bt.chat()); !strings.Contains(got, "Could not") || strings.Contains(got, "2700") {
		t.Fatalf("bob charted alice's table: %s", got)
	}
}
