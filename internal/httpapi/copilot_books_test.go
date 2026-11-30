package httpapi_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"hearth/internal/copilot"
	"hearth/internal/testpdf"
)

// booksEnv is a Copilot on the stand-in model with the content index
// running (its words; meaning too when TEST_QDRANT_URL is set).
func booksEnv(t *testing.T) (*copilotEnv, bool) {
	e, llm, meaning := indexEnv(t)
	if _, err := e.app.Copilot.SetAdmin(context.Background(), copilot.CopilotAdmin{Enabled: true, Model: "standin"}); err != nil {
		t.Fatal(err)
	}
	return &copilotEnv{env: e, llm: llm}, meaning
}

// warmPDF waits for a PDF's thumbnail: PDFium's WebAssembly is compiled
// on first use, which takes long on a loaded test machine, and a book
// tool's call must not pay that inside its own time limit.
func warmPDF(t *testing.T, c *client, p string) {
	t.Helper()
	for i := 0; ; i++ {
		res, b := c.raw("GET", "/api/v1/files/preview?path="+q(p)+"&w=64&h=64", nil, nil)
		if res.StatusCode == 200 {
			return
		}
		if i == 10 {
			t.Fatalf("preview of %s: %d %.200s", p, res.StatusCode, b)
		}
	}
}

// sourceLinks are the links of the sources a turn numbered, by title.
func sourceLinks(tr turn) map[string]string {
	out := map[string]string{}
	for _, ev := range tr.of("source") {
		out[ev.Source.Title] = ev.Source.Link
	}
	return out
}

// TestCopilotBooks: a 1,000-page PDF and an EPUB, worked on whole by the
// book tools: words found on page 777 (past the 200 pages read for
// meaning and by read_file), cited by page with a link to that page;
// pages read in a range, capped per call; "chapter 8" found in the
// outline with its pages; an EPUB's sections searched, listed and read;
// the book open beside the panel and a book attached, each worked on
// without naming its path; someone else gets nothing of either.
func TestCopilotBooks(t *testing.T) {
	e, meaning := booksEnv(t)
	dan, _ := e.person("dan")
	eve, _ := e.person("eve")
	must(t, dan.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Books"}), 201)
	pdf := testpdf.Book(1000, 100, map[int]string{777: "The zebrafish swims past the old lighthouse.", 12: "Zebrafish appear early too."})
	pdfID := upload(t, dan, "/Books/Long book.pdf", string(pdf))
	epubID := upload(t, dan, "/Books/Story.epub", string(readerBook(t)))
	warmPDF(t, dan, "/Books/Long book.pdf")
	settle(t, e.env)

	// Words over every page, in the book's order, each page its own source.
	tr, got := e.toolTurn(dan, 0, "find_in_book", map[string]any{"path": "/Books/Long book.pdf", "query": "zebrafish"})
	chat := tr.chat()
	if !strings.Contains(got, "Long book.pdf (PDF, /Books/Long book.pdf)") || !strings.Contains(got, "Words: 2 places, in the book's order:") ||
		!strings.Contains(got, "] page 12: ") || !strings.Contains(got, "] page 777: ") || strings.Index(got, "page 12:") > strings.Index(got, "page 777:") {
		t.Fatalf("find_in_book:\n%s", got)
	}
	links := sourceLinks(tr)
	if links["Page 777 · Long book.pdf"] != fmt.Sprintf("/reader/%d?page=777", pdfID) {
		t.Fatalf("page source: %v", links)
	}
	if meaning && !strings.Contains(got, "By meaning (pages 1 to 200 only)") {
		t.Errorf("no meaning passages:\n%s", got)
	}
	// The answer cites the pages by their numbers.
	if !strings.Contains(tr.text(), "page 777") {
		t.Errorf("answer: %s", tr.text())
	}

	// A range of pages, past the first 200; a long range stops at 15.
	_, got = e.toolTurn(dan, chat, "read_pages", map[string]any{"path": "/Books/Long book.pdf", "from": 776, "to": 778})
	for _, p := range []int{776, 777, 778} {
		if !strings.Contains(got, fmt.Sprintf("] page %d:\nThis is page %d of the long book.", p, p)) {
			t.Fatalf("read_pages 776-778, page %d:\n%.2000s", p, got)
		}
	}
	if !strings.Contains(got, "zebrafish swims") {
		t.Fatalf("page 777's words:\n%.2000s", got)
	}
	_, got = e.toolTurn(dan, chat, "read_pages", map[string]any{"path": "/Books/Long book.pdf", "from": 901, "to": 990})
	if !strings.Contains(got, "page 915:") || strings.Contains(got, "page 916:") || !strings.Contains(got, "read on from page 916") {
		t.Fatalf("read_pages capped:\n%.400s ... %s", got, got[max(0, len(got)-300):])
	}

	// The outline: chapter 8 is pages 701 to 800.
	_, got = e.toolTurn(dan, chat, "book_contents", map[string]any{"path": "/Books/Long book.pdf"})
	if !strings.Contains(got, "1 000 pages") || !strings.Contains(got, "Chapter 8 (pages 701 to 800)") || !strings.Contains(got, "Chapter 10 (pages 901 to 1000)") {
		t.Fatalf("book_contents:\n%s", got)
	}

	// An EPUB: found in its sections, listed, read.
	tr, got = e.toolTurn(dan, chat, "find_in_book", map[string]any{"path": "/Books/Story.epub", "query": "dark night"})
	if !strings.Contains(got, "(EPUB book, /Books/Story.epub)") || !strings.Contains(got, "] One: ") {
		t.Fatalf("find_in_book epub:\n%s", got)
	}
	if l := sourceLinks(tr)["One · Story.epub"]; l != fmt.Sprintf("/reader/%d?chapter=0", epubID) {
		t.Fatalf("section source: %v", sourceLinks(tr))
	}
	if _, got = e.toolTurn(dan, chat, "book_contents", map[string]any{"path": "/Books/Story.epub"}); !strings.Contains(got, "One (entry 1)\nTwo (entry 2)") {
		t.Fatalf("book_contents epub:\n%s", got)
	}
	if _, got = e.toolTurn(dan, chat, "read_pages", map[string]any{"path": "/Books/Story.epub", "section": 2}); !strings.Contains(got, "] Two:\nThe end.") {
		t.Fatalf("read_pages epub:\n%s", got)
	}
	if _, got = e.toolTurn(dan, chat, "read_pages", map[string]any{"path": "/Books/Story.epub", "entry": 1}); !strings.Contains(got, "] One:\nOne\nIt was a dark night.") {
		t.Fatalf("read_pages epub entry:\n%s", got)
	}

	// The book open beside the panel: the tools are offered from the
	// first step and work on it without its path; its pages open where
	// it is read (the PDF workspace here).
	tr = dan.stream("/api/v1/copilot/send", map[string]any{"chat": 0, "text": "In this book, what about 'zebrafish'?",
		"open": map[string]any{"file": pdfID, "in": "pdf"}})
	if tr.status != 200 {
		t.Fatalf("open book: %d %s", tr.status, tr.raw)
	}
	reqs := e.llm.Requests()
	first := reqs[len(reqs)-2]
	if !first.HasTool("find_in_book") || !strings.Contains(first.Messages[0].Text(), "Long book.pdf (/Books/Long book.pdf) open in the PDF workspace") {
		t.Fatalf("the open book is not in play: tools %v", first.Tools)
	}
	if got := e.toolResults(tr.chat()); !strings.Contains(got, "] page 777: ") {
		t.Fatalf("open book search:\n%s", got)
	}
	if l := sourceLinks(tr)["Page 777 · Long book.pdf"]; l != fmt.Sprintf("/pdf/%d?page=777", pdfID) {
		t.Fatalf("open book's page link: %v", sourceLinks(tr))
	}

	// A plain question offers no book tools.
	dan.ask(0, "hello there")
	reqs = e.llm.Requests()
	if reqs[len(reqs)-1].HasTool("find_in_book") {
		t.Fatal("a plain question was offered the book tools")
	}

	// A book attached: kind book, a description (not 1,000 pages of
	// text), and the tools work on it.
	att := must(t, dan.do("POST", "/api/v1/copilot/attachments", map[string]any{"file": pdfID}), 201).body
	if att["kind"] != "book" {
		t.Fatalf("attached: %v", att)
	}
	tr = dan.stream("/api/v1/copilot/send", map[string]any{"chat": 0, "text": "In the book, find 'zebrafish'", "attachments": []float64{att["id"].(float64)}})
	reqs = e.llm.Requests()
	first = reqs[len(reqs)-2]
	user := first.Messages[len(first.Messages)-1].Text()
	if !first.HasTool("read_pages") || !strings.Contains(user, "Attached book Long book.pdf:\nA PDF at /Books/Long book.pdf, 1 000 pages") ||
		!strings.Contains(user, "Chapter 8 (pages 701 to 800)") || len(user) > 4000 {
		t.Fatalf("attached book: %.600s", user)
	}
	if got := e.toolResults(tr.chat()); !strings.Contains(got, "] page 777: ") {
		t.Fatalf("attached book search:\n%s", got)
	}

	// Not hers: nothing, not even whether the words are there.
	_, got = e.toolTurn(eve, 0, "find_in_book", map[string]any{"path": "/Books/Long book.pdf", "query": "zebrafish"})
	if strings.Contains(got, "page 777") || !strings.Contains(got, "Could not: there is no /Books/Long book.pdf") {
		t.Fatalf("someone else:\n%s", got)
	}
	tr = eve.stream("/api/v1/copilot/send", map[string]any{"chat": 0, "text": "In this book, 'zebrafish'", "open": map[string]any{"file": pdfID, "in": "reader"}})
	if got := e.toolResults(tr.chat()); strings.Contains(got, "page 777") {
		t.Fatalf("someone else's open book:\n%s", got)
	}
}

// TestCopilotBookNotIndexed: a PDF the index has not read (indexing off
// here) is still searched, its pages scanned through PDFium, and its
// pages read from the file.
func TestCopilotBookNotIndexed(t *testing.T) {
	e, _ := booksEnv(t)
	ctx := context.Background()
	set, err := e.app.Content.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	set.Enabled = false
	if _, err := e.app.Content.SetSettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	dan, _ := e.person("dan")
	upload(t, dan, "/Scan me.pdf", string(testpdf.Book(300, 50, map[int]string{250: "A quiet axolotl sleeps here."})))
	warmPDF(t, dan, "/Scan me.pdf")
	tr, got := e.toolTurn(dan, 0, "find_in_book", map[string]any{"path": "/Scan me.pdf", "query": "axolotl"})
	if !strings.Contains(got, "Words: 1 place, in the book's order:") || !strings.Contains(got, "] page 250: ") {
		t.Fatalf("scan:\n%s", got)
	}
	if _, got = e.toolTurn(dan, tr.chat(), "read_pages", map[string]any{"path": "/Scan me.pdf", "from": 250, "to": 250}); !strings.Contains(got, "300 pages") || !strings.Contains(got, "axolotl") {
		t.Fatalf("read_pages from the file:\n%s", got)
	}
}
