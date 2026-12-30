package httpapi_test

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"hearth/internal/copilot"
	"hearth/internal/copilot/tool"
	"hearth/internal/copilot/tools/books"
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
	if !strings.Contains(got, "Long book.pdf (PDF, 1 000 pages, /Books/Long book.pdf)") || !strings.Contains(got, "Searched: all 1 000 pages.") ||
		!strings.Contains(got, `Words: 2 pages hold all of "zebrafish", best first:`) ||
		!strings.Contains(got, "] page 12: ") || !strings.Contains(got, "] page 777: ") {
		t.Fatalf("find_in_book:\n%s", got)
	}
	// A phrase and a word: the page holding both first, then the one
	// holding one, saying what it lacks.
	_, got = e.toolTurn(dan, 0, "find_in_book", map[string]any{"path": "/Books/Long book.pdf", "query": `"old lighthouse" zebrafish`})
	if !strings.Contains(got, "Words: 1 page holds all of") || !strings.Contains(got, `] page 12 (without "old lighthouse"): `) ||
		strings.Index(got, "page 12 (") < strings.Index(got, "] page 777: ") {
		t.Fatalf("find_in_book, best first:\n%s", got)
	}
	links := sourceLinks(tr)
	// Only its pages are numbered: a citation of the book as a whole would
	// open it at its start.
	if l, ok := links["Long book.pdf"]; ok {
		t.Fatalf("the book itself is numbered: %s", l)
	}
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

	// read_file numbers the pages too, and a page that goes on in the
	// next part.
	tr, got = e.toolTurn(dan, 0, "read_file", map[string]any{"path": "/Books/Long book.pdf"})
	if !strings.Contains(got, "] page 12 ---") || strings.Contains(got, "--- Page 12 ---") || !strings.Contains(got, tool.PageRule) {
		t.Fatalf("read_file:\n%.2000s", got)
	}
	if l := sourceLinks(tr)["Page 12 · Long book.pdf"]; l != fmt.Sprintf("/reader/%d?page=12", pdfID) {
		t.Fatalf("read_file's page source: %v", sourceLinks(tr))
	}
	if _, got = e.toolTurn(dan, 0, "read_file", map[string]any{"path": "/Books/Long book.pdf", "part": 2}); !strings.Contains(got, ", continued ---") {
		t.Fatalf("read_file, part 2:\n%.600s", got)
	}

	// Every part says how long the PDF is and that read_file stops early.
	for part := 1; part <= 2; part++ {
		_, got = e.toolTurn(dan, 0, "read_file", map[string]any{"path": "/Books/Long book.pdf", "part": part})
		if !strings.Contains(got, "(This PDF has 1000 pages; this text is only its first 200. find_in_book") {
			t.Fatalf("read_file, part %d does not say the PDF goes on:\n%.800s", part, got)
		}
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

// TestCopilotBookNotIndexed: PDFs the index has not read (indexing off
// here) are read from the file: every page of a book of at most 50
// pages; a few seconds' worth of a longer one, the result saying which
// pages were searched and that searching again reaches no further (how
// far those seconds reach is the machine's: either all of the book, said
// as such with the word found, or a part, said as a part; books'
// TestScanning holds the rule itself). Pages are read from the file.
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
	upload(t, dan, "/Short.pdf", string(testpdf.Book(40, 10, map[int]string{33: "A quiet axolotl sleeps here."})))
	upload(t, dan, "/Long.pdf", string(testpdf.Book(4500, 100, map[int]string{4400: "A quiet axolotl sleeps here."})))
	// A part of the long book, whatever the machine's speed.
	was := books.ScanTime
	books.ScanTime = 300 * time.Millisecond
	t.Cleanup(func() { books.ScanTime = was })
	warmPDF(t, dan, "/Short.pdf")
	tr, got := e.toolTurn(dan, 0, "find_in_book", map[string]any{"path": "/Short.pdf", "query": "axolotl"})
	if !strings.Contains(got, "Searched: every page: pages 1 to 40 (read from the file now).") ||
		!strings.Contains(got, `Words: 1 page holds all of "axolotl", best first:`) || !strings.Contains(got, "] page 33: ") {
		t.Fatalf("short:\n%s", got)
	}
	t0 := time.Now()
	_, got = e.toolTurn(dan, 0, "find_in_book", map[string]any{"path": "/Long.pdf", "query": "axolotl"})
	took := time.Since(t0)
	t.Logf("a 4,500-page book not indexed, searched in %v", took)
	if !strings.Contains(got, "(PDF, 4 500 pages, /Long.pdf)") {
		t.Fatalf("long:\n%s", got)
	}
	if strings.Contains(got, "Searched: every page: pages 1 to 4 500 (read from the file now).") {
		// A machine that reads all 4,500 of these light pages within the
		// search's few seconds (GitHub's runners did in 3.07 s on
		// 2026-12-09, and the test failed for wanting them slower): then
		// every page was searched, and the word on page 4,400 is found.
		if !strings.Contains(got, "] page 4400: ") || strings.Contains(got, "Not searched") {
			t.Fatalf("long, read whole:\n%s", got)
		}
	} else {
		// A part: said as a part, and the word found only if the read got
		// as far as its page.
		m := regexp.MustCompile(`Searched: pages 1 to ([0-9 ]+) \(read from the file now\)\. Not searched: pages `).FindStringSubmatch(got)
		if m == nil || !strings.Contains(got, "to 4 500. This book is not fully indexed") || !strings.Contains(got, "searching it again reaches no further") {
			t.Fatalf("long, read in part:\n%s", got)
		}
		reached, err := strconv.Atoi(strings.ReplaceAll(m[1], " ", ""))
		if err != nil || reached < 1 || reached >= 4500 || strings.Contains(got, "] page 4400: ") != (reached >= 4400) {
			t.Fatalf("long, read to page %d (%v):\n%s", reached, err, got)
		}
	}
	if _, got = e.toolTurn(dan, tr.chat(), "read_pages", map[string]any{"path": "/Long.pdf", "from": 4400, "to": 4400}); !strings.Contains(got, "axolotl") {
		t.Fatalf("read_pages from the file:\n%s", got)
	}
}

// TestCopilotBookWhole: a 4,500-page PDF of dense pages (over the 8
// million characters a document other than a paged one keeps) indexed
// whole, every page, and searched through the index: words on its first,
// middle and last pages, a phrase broken by a line-end hyphen on page
// 4,321. A text stored cut before (as the index kept PDFs until
// 2026-12-09) is searched where it reaches and read from the file past
// it, said plainly; indexed again, it is whole once more. Times and sizes
// are printed.
func TestCopilotBookWhole(t *testing.T) {
	e, _ := booksEnv(t)
	ctx := context.Background()
	dan, _ := e.person("dan")
	const n = 4500
	pdf := testpdf.Dense(n, 100, 20, map[int]string{1: "The okapi grazes at dawn.", 2250: "An okapi in the middle.",
		4321: "Infants are given iron-\nfortified formula from birth.", n: "The last okapi."})
	id := upload(t, dan, "/Big.pdf", string(pdf))
	warmPDF(t, dan, "/Big.pdf")
	t0 := time.Now()
	settleFor(t, e.env, 10*time.Minute)
	ref := strconv.FormatInt(id, 10)
	var chars, readMs, parts int
	var cut bool
	var bytes int64
	textOf := func() {
		t.Helper()
		if err := e.app.Pool.QueryRow(ctx, `SELECT t.chars, t.cut, t.read_ms, (SELECT count(*) FROM index_parts p WHERE p.hash = t.hash),
			(SELECT coalesce(sum(pg_column_size(p.*)), 0) FROM index_parts p WHERE p.hash = t.hash)
			FROM index_docs d JOIN index_texts t ON t.hash = d.hash WHERE d.kind = 'file' AND d.ref = $1`, ref).Scan(&chars, &cut, &readMs, &parts, &bytes); err != nil {
			t.Fatal(err)
		}
	}
	textOf()
	t.Logf("indexed %d pages (%d MB PDF) in %v (read %d ms): %d characters, %d parts, %d MB in index_parts", n, len(pdf)>>20, time.Since(t0), readMs, chars, parts, bytes>>20)
	if cut || chars < 8_000_000 {
		t.Fatalf("indexed cut: %d characters, cut %v", chars, cut)
	}
	// Each search in a chat of its own: what the model read is that
	// search's result alone.
	find := func(_ int64, q string) (turn, string) {
		t.Helper()
		t0 := time.Now()
		tr, got := e.toolTurn(dan, 0, "find_in_book", map[string]any{"path": "/Big.pdf", "query": q})
		t.Logf("find %s: %v", q, time.Since(t0))
		return tr, got
	}
	tr, got := find(0, "okapi")
	if !strings.Contains(got, "Searched: all 4 500 pages.") || !strings.Contains(got, `Words: 3 pages hold all of "okapi"`) ||
		!strings.Contains(got, "] page 1: ") || !strings.Contains(got, "] page 2250: ") || !strings.Contains(got, "] page 4500: ") {
		t.Fatalf("okapi:\n%s", got)
	}
	chat := tr.chat()
	if _, got = find(chat, "okapi"); !strings.Contains(got, "Searched: all 4 500 pages.") {
		t.Fatalf("again:\n%s", got)
	}
	if _, got = find(chat, `"iron-fortified formula"`); !strings.Contains(got, "Words: 1 page holds all of") || !strings.Contains(got, "] page 4321: ") {
		t.Fatalf("phrase:\n%s", got)
	}

	// Stored cut, as before: pages to 1,258 in the index.
	var hash []byte
	if err := e.app.Pool.QueryRow(ctx, `SELECT hash FROM index_docs WHERE kind = 'file' AND ref = $1`, ref).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	var headings []string
	if err := e.app.Pool.QueryRow(ctx, `SELECT array_agg(heading ORDER BY n) FROM (SELECT heading, n FROM index_parts WHERE hash = $1 AND n BETWEEN 1255 AND 1262) x`, hash).Scan(&headings); err != nil {
		t.Fatal(err)
	}
	tag, err := e.app.Pool.Exec(ctx, `DELETE FROM index_parts WHERE hash = $1 AND n >= (SELECT min(n) FROM index_parts WHERE hash = $1 AND heading = 'Page 1259')`, hash)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("parts 1255 to 1262 headed %q; %d parts deleted", headings, tag.RowsAffected())
	if _, err := e.app.Pool.Exec(ctx, `UPDATE index_texts SET cut = true WHERE hash = $1`, hash); err != nil {
		t.Fatal(err)
	}
	_, got = find(chat, "okapi")
	if !strings.Contains(got, "Searched: pages 1 to 1 257 (indexed) and pages 1 258 to ") || !strings.Contains(got, "Not searched: pages ") ||
		!strings.Contains(got, "searching it again reaches no further") || !strings.Contains(got, "] page 1: ") || strings.Contains(got, "] page 4500: ") {
		t.Fatalf("cut:\n%s", got)
	}
	// Indexed again: read whole once more.
	t0 = time.Now()
	if err := e.app.Content.IndexNow(ctx, "file", ref); err != nil {
		t.Fatal(err)
	}
	textOf()
	t.Logf("read again whole in %v: %d characters, %d parts", time.Since(t0), chars, parts)
	if cut || chars < 8_000_000 {
		t.Fatalf("read again cut: %d characters, cut %v", chars, cut)
	}
	if _, got = find(chat, "okapi"); !strings.Contains(got, "Searched: all 4 500 pages.") || !strings.Contains(got, "] page 4500: ") {
		t.Fatalf("whole again:\n%s", got)
	}
}

// TestCopilotBookSliced: a book whose pages each draw their whole
// chapter and show a slice of it through a clip (testpdf.Sliced, the
// shape of two textbooks whose pages read as their whole chapters).
// find_in_book gives a sentence's one page, not the twenty of its
// chapter, through the index and, for a book the index has not read,
// from the file;
// read_pages gives a page's own lines and no other page's.
func TestCopilotBookSliced(t *testing.T) {
	e, _ := booksEnv(t)
	ctx := context.Background()
	dan, _ := e.person("dan")
	words := map[int]string{37: "The zebrafish swims past the old lighthouse."}
	upload(t, dan, "/Sliced.pdf", string(testpdf.Sliced(45, 20, 40, words)))
	warmPDF(t, dan, "/Sliced.pdf")
	settle(t, e.env)
	// By its words (pages near in meaning, listed after, are other pages).
	onePage := func(how, got string) {
		t.Helper()
		words, _, _ := strings.Cut(got, "By meaning")
		if !strings.Contains(words, `Words: 1 page holds all of "zebrafish", best first:`) || !strings.Contains(words, "] page 37: ") ||
			strings.Count(words, "] page ") != 1 {
			t.Fatalf("find_in_book (%s):\n%s", how, got)
		}
	}
	_, got := e.toolTurn(dan, 0, "find_in_book", map[string]any{"path": "/Sliced.pdf", "query": "zebrafish"})
	if !strings.Contains(got, "Searched: all 45 pages.") {
		t.Fatalf("find_in_book through the index:\n%s", got)
	}
	onePage("through the index", got)
	// In a chat of its own: the lines are counted, and the search's
	// passage above holds some.
	_, got = e.toolTurn(dan, 0, "read_pages", map[string]any{"path": "/Sliced.pdf", "from": 37, "to": 38})
	for _, p := range []int{37, 38} {
		if !strings.Contains(got, fmt.Sprintf("Sliced page %d line 1:", p)) || !strings.Contains(got, fmt.Sprintf("Sliced page %d line 39:", p)) ||
			!strings.Contains(got, fmt.Sprintf("Note for page %d.", p)) || !strings.Contains(got, fmt.Sprintf("Folio %d", p)) {
			t.Fatalf("read_pages, page %d:\n%.3000s", p, got)
		}
	}
	if !strings.Contains(got, "zebrafish swims") || strings.Contains(got, "Sliced page 36 ") || strings.Contains(got, "Sliced page 39 ") ||
		strings.Count(got, "Sliced page 37 line ") != 38 || strings.Count(got, "Sliced page 38 line ") != 39 {
		t.Fatalf("read_pages gives more than the two pages' own lines (%d and %d of them):\n%.3000s",
			strings.Count(got, "Sliced page 37 line "), strings.Count(got, "Sliced page 38 line "), got)
	}
	// From the file, the index off.
	set, err := e.app.Content.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	set.Enabled = false
	if _, err := e.app.Content.SetSettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	// A book the index has not read (a text once indexed stays in use
	// with indexing off), with its sentence on another page.
	upload(t, dan, "/Sliced unread.pdf", string(testpdf.Sliced(45, 20, 40, map[int]string{12: "The zebrafish swims past the old lighthouse."})))
	warmPDF(t, dan, "/Sliced unread.pdf")
	_, got = e.toolTurn(dan, 0, "find_in_book", map[string]any{"path": "/Sliced unread.pdf", "query": "zebrafish"})
	hits, _, _ := strings.Cut(got, "By meaning")
	if !strings.Contains(got, "(read from the file now)") || !strings.Contains(hits, `Words: 1 page holds all of "zebrafish", best first:`) ||
		!strings.Contains(hits, "] page 12: ") || strings.Count(hits, "] page ") != 1 {
		t.Fatalf("find_in_book from the file:\n%s", got)
	}
}
