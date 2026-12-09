// Package books is the Copilot's tools for one long book or PDF, offered
// on demand (tool.OnDemand): searching inside it over every page,
// reading the pages or chapter asked for, and its table of contents.
//
// The content index reads a PDF's every page for words but only its
// first 200 for meaning, and read_file gives the model at most the first
// 200 pages; a person asking "in my history of Rome, what does it say about
// …" or "summarise chapter 12 of …" wants that book, all of it. These
// tools go to the one file named (or attached, or open beside the
// Copilot) and work on it a part at a time, so a 3,000-page book is
// never loaded into the model whole:
//
//   - find_in_book: the word index over every page (index.Within,
//     through the reader's Find, which also searches an EPUB's chapters)
//     plus meaning on the pages that have vectors (index.Nearest);
//   - read_pages: a range of a PDF's pages read from the file through
//     PDFium, laid out for reading (tables as Markdown tables, columns
//     one after the other; internal/pdflayout), the index's text for a
//     scanned page; or one section of an EPUB;
//   - book_contents: the PDF's outline or the EPUB's table of contents,
//     with pages, so "chapter 12" becomes a page range.
//
// Every passage and page is cited as a source of its own, named with its
// page (or chapter) and linked to that place: the reader at the page, or
// the PDF workspace when the person has the PDF open there.
//
// Every call goes through Files, the reader and the index as the person:
// the file is found with their rights, folders encrypted end to end are
// refused, and the index and the reader check again before any text is
// read.
package books

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/copilot/tool"
	"hearth/internal/fault"
	filesvc "hearth/internal/files"
	indexsvc "hearth/internal/index"
	"hearth/internal/preview"
	"hearth/internal/reader"
)

// PDF reads a PDF a part at a time (internal/preview's PDFium pool).
type PDF interface {
	PDFOutline(ctx context.Context, src preview.Source) (int, []preview.OutlineEntry, error)
	PDFPageText(ctx context.Context, src preview.Source, from, to int) ([]string, int, error)
	PDFEachPage(ctx context.Context, src preview.Source, from, to int, fn func(page int, text string) bool) (int, error)
}

// Reading a file for PDFium: in blocks of blockSize, the latest
// keptBlocks kept (16 MB), so its jumps about the file are not each a new
// read from storage (preview.Blocks).
const (
	blockSize  = 256 << 10
	keptBlocks = 64
)

// Source is a file read as the server for PDFium, once Files has found
// it for the person: streamed in blocks, never read whole.
func Source(ctx context.Context, f *filesvc.Service, id int64) (preview.Source, error) {
	src, _, err := f.OpenEntry(ctx, id)
	if err != nil {
		return nil, err
	}
	return preview.Blocks(src, blockSize, keptBlocks), nil
}

// Deps is what the module works with. Index nil leaves find_in_book
// without PDFs' words and meaning (an EPUB is still searched); PDF nil
// leaves PDFs' outlines out and their pages to the index alone.
type Deps struct {
	Files  *filesvc.Service
	Reader *reader.Service
	Index  *indexsvc.Service
	PDF    PDF
}

var access = tool.Access{Area: "files", Check: "files.Service as the person (their files, shares and spaces' libraries; end-to-end encrypted folders refused), then reader.Service and index.Service, which check the file again as the person before reading any of its text"}

type module struct{ Deps }

// on: the tools need Files and the reader.
func (m module) on() bool { return m.Files != nil && m.Reader != nil }

// Module is the book tools.
func Module(d Deps) tool.Module {
	m := module{d}
	return tool.Module{Name: "books", Tools: []*tool.Tool{m.find(), m.read(), m.contents()},
		OnDemand: &tool.OnDemand{Summary: "search, read pages or chapters of, and list the contents of one long book or PDF, every page",
			Hints: []string{"book", "books", "textbook", "chapter", "chapters", "page", "pages", "epub"}}}
}

// Bounds of one call: what the model reads stays a part of the book.
const (
	// wordsShown and wordsMax: passages found by their words shown by
	// default and at most; the pages of the rest are listed.
	wordsShown, wordsMax = 12, 30
	// meaningShown: passages found by meaning.
	meaningShown = 6
	// passageChars: each passage's length.
	passageChars = 500
	// pagesMax and pageChars: pages one read_pages call gives, and the
	// most text; a range longer than either stops early and says where
	// to go on.
	pagesMax, pageChars = 15, 24000
	// alsoPages: further pages named after the passages shown.
	alsoPages = 60
	// maxLines: the contents' lines at most.
	maxLines = 400
)

var (
	errNoBook  = tool.Refuse("name the book: its path (from search_files or search), or have it open or attached")
	errNotBook = func(name string) error {
		return tool.Refuse(name + " is not a PDF or an EPUB book; read_file reads it")
	}
	errEncrypted = fault.New(403, "encrypted", "This is in a folder encrypted end to end; only its members' devices can read it, not Hearth or the Copilot")
)

// book is the file a call works on.
type book struct {
	node filesvc.Node
	kind string // reader.KindPDF or reader.KindEPUB
	// in is where its citations open: "pdf" for the PDF workspace,
	// otherwise the reader.
	in string
}

func (b book) id() string { return strconv.FormatInt(b.node.ID, 10) }

// folder is where the book is, a source's detail line (nothing for the
// top folder): the title already names the page.
func (b book) folder() string { return strings.TrimPrefix(path.Dir(b.node.Path), "/") }

// pageLink is where a page of the book opens.
func (b book) pageLink(page int) string {
	if b.in == "pdf" {
		return "/pdf/" + b.id() + "?page=" + strconv.Itoa(page)
	}
	return "/reader/" + b.id() + "?page=" + strconv.Itoa(page)
}

// sectionLink is where a section (a chapter of the spine) of an EPUB
// opens.
func (b book) sectionLink(i int) string {
	return "/reader/" + b.id() + "?chapter=" + strconv.Itoa(i)
}

// bookAt finds the book a call names: its path, or else the file open
// beside the Copilot. Found as the person, so a file they cannot read is
// not found.
func (m module) bookAt(ctx context.Context, c *tool.Call) (book, error) {
	var n filesvc.Node
	in := ""
	switch p := strings.TrimSpace(c.Args.Str("path")); {
	case p != "":
		if !strings.HasPrefix(p, "/") {
			p = "/" + p
		}
		var err error
		n, err = m.Files.Stat(ctx, c.Person.Files, path.Clean(p))
		if errors.Is(err, filesvc.ErrNotFound) {
			return book{}, tool.Refuse("there is no " + path.Clean(p) + " in the person's files; search_files finds it by name")
		}
		if err != nil {
			return book{}, err
		}
		if c.Open != nil && c.Open.ID == n.ID {
			in = c.Open.In
		}
	case c.Open != nil:
		nodes, err := m.Files.ByIDs(ctx, c.Person.Files, []int64{c.Open.ID})
		if err != nil {
			return book{}, err
		}
		if len(nodes) == 0 {
			if c.Off(tool.AreaFiles) {
				// A book attached from their files while they keep the
				// Copilot out of them (one uploaded to the chat is read).
				return book{}, tool.SwitchedOff(tool.AreaFiles)
			}
			return book{}, errNoBook
		}
		n, in = nodes[0], c.Open.In
	default:
		return book{}, errNoBook
	}
	if n.IsDir {
		return book{}, tool.Refuse(n.Path + " is a folder")
	}
	kind := reader.KindOf(n.Name, n.Mime)
	if kind == "" {
		return book{}, errNotBook(n.Name)
	}
	cr, err := m.Files.CryptOf(ctx, c.Person.Files, n.Path)
	if err != nil {
		return book{}, err
	}
	if cr != nil && cr.Mode == filesvc.CryptE2EE {
		return book{}, errEncrypted
	}
	c.Args["path"] = n.Path
	return book{node: n, kind: kind, in: in}, nil
}

// cite numbers the book itself and writes its line for the model.
func (m module) cite(ctx context.Context, c *tool.Call, b book, pages int) (string, error) {
	link := "/reader/" + b.id()
	if b.in == "pdf" {
		link = "/pdf/" + b.id()
	}
	num, err := c.Sources.Number(ctx, "file", b.id(), b.node.Name, link, b.folder())
	if err != nil {
		return "", err
	}
	what := "EPUB book"
	if b.kind == reader.KindPDF {
		what = "PDF"
		if pages > 0 {
			what += ", " + thousands(pages) + " pages"
		}
	}
	return fmt.Sprintf("[%d] %s (%s, %s)", num, b.node.Name, what, b.node.Path), nil
}

// Sources' titles name the place first ("Page 19 · Long book.pdf"): a
// chip cut short on a phone still shows which page it opens.

// page numbers one page of a PDF as a source of its own and gives its
// number.
func (m module) page(ctx context.Context, c *tool.Call, b book, p int) (int, error) {
	return c.Sources.Number(ctx, "file", b.id()+"#p"+strconv.Itoa(p), "Page "+strconv.Itoa(p)+" · "+b.node.Name, b.pageLink(p), b.folder())
}

// section numbers one section of an EPUB as a source of its own.
func (m module) section(ctx context.Context, c *tool.Call, b book, i int, title string) (int, error) {
	name := sectionName(i, title) + " · " + b.node.Name
	return c.Sources.Number(ctx, "file", b.id()+"#c"+strconv.Itoa(i), name, b.sectionLink(i), b.folder())
}

// entrySource numbers a contents entry of an EPUB as a source of its
// own; it opens at the entry's section.
func (m module) entrySource(ctx context.Context, c *tool.Call, b book, e entry) (int, error) {
	return c.Sources.Number(ctx, "file", b.id()+"#e"+strconv.Itoa(e.N), e.Title+" · "+b.node.Name, b.sectionLink(e.Section), b.folder())
}

// sectionName is how a section is named to the model and the person: its
// chapter title, or its number in the book's order (from 1).
func sectionName(i int, title string) string {
	if title = strings.TrimSpace(title); title != "" {
		return title
	}
	return "section " + strconv.Itoa(i+1)
}

// source is the book read as the server, for PDFium, once Files has
// found it for the person (bookAt).
func (m module) source(ctx context.Context, b book) (preview.Source, error) {
	return Source(ctx, m.Files, b.node.ID)
}

func (m module) find() *tool.Tool {
	return &tool.Tool{
		Name:  "find_in_book",
		Areas: tool.Areas{tool.AreaMail: tool.Never, tool.AreaFiles: tool.Part, tool.AreaCalendar: tool.Never, tool.AreaNotes: tool.Never},
		Title: "Search inside a book",
		Description: "Search inside one book or PDF, every page, by its words and by meaning. " +
			"Returns passages with their page (or chapter), each a numbered source to cite.",
		Params: `{"type":"object","properties":{` +
			`"path":{"type":"string","description":"The book's path; leave out for the one open or attached"},` +
			`"query":{"type":"string","description":"Words, a phrase in quotes, or a question"},` +
			`"limit":{"type":"integer","minimum":1,"maximum":30,"description":"Passages found by their words (default 12)"}},"required":["query"]}`,
		Access: access, Cites: []string{"file"}, Parallel: true, Needs: m.on,
		// A PDF the index has not read is scanned for up to scanBudget.
		Timeout: scanBudget + 25*time.Second, MaxResult: 24000,
		Label: func(a tool.Args) string { return "Searching the book for " + a.Str("query") },
		Run:   m.runFind,
	}
}

func (m module) runFind(ctx context.Context, c *tool.Call) (tool.Result, error) {
	q := c.Args.Str("query")
	if q == "" {
		return tool.Result{}, tool.Refuse("query is empty")
	}
	b, err := m.bookAt(ctx, c)
	if err != nil {
		return tool.Result{}, err
	}
	limit := int(c.Args.Num("limit"))
	if limit <= 0 {
		limit = wordsShown
	}
	limit = min(limit, wordsMax)
	head, err := m.cite(ctx, c, b, 0)
	if err != nil {
		return tool.Result{}, err
	}
	var out strings.Builder
	out.WriteString(head + "\n")
	shown := 0
	// Words, over every page or chapter, in the book's order: the
	// index's (a PDF) or the book's own chapters (an EPUB); a PDF the
	// index has not read (too large for it, or not yet) is scanned here,
	// as far as the time allows.
	var ep *epubView
	wq := q
	if b.kind == reader.KindEPUB {
		if ep, err = m.epub(ctx, c, b); err != nil {
			return tool.Result{}, err
		}
		// A book is searched for the words as one phrase; quotes are
		// not part of it.
		wq = strings.Trim(strings.TrimSpace(q), `"'“”`)
	}
	words, err := m.Reader.Find(ctx, c.Person.Files, b.node.ID, wq)
	fe, _ := fault.As(err)
	off := fe != nil && fe.Code == "search_off"
	if err != nil && !off {
		return tool.Result{}, err
	}
	scanned := ""
	if b.kind == reader.KindPDF && m.PDF != nil {
		if words, scanned, err = m.wordsBeyond(ctx, c, b, q, words, off); err != nil {
			return tool.Result{}, err
		}
		off = false
	}
	switch {
	case off:
		out.WriteString("Words: searching inside PDFs is not set up on this server.\n")
	case words.State != "" && words.State != "ready":
		out.WriteString("Words: " + notReady(words.State, words.Reason) + "\n")
	case len(words.Found) == 0:
		out.WriteString("Words: no page" + scanned + " holds all of " + strconv.Quote(q) + ".\n")
	default:
		total := tool.Count(len(words.Found), "place")
		if words.More {
			total = fmt.Sprintf("more than %d places", len(words.Found))
		}
		fmt.Fprintf(&out, "Words: %s%s, in the book's order:\n", total, scanned)
		for i, f := range words.Found {
			if i == limit {
				break
			}
			line, err := m.place(ctx, c, b, ep, f.Page, f)
			if err != nil {
				return tool.Result{}, err
			}
			out.WriteString(line)
			shown++
		}
		if rest := words.Found[min(limit, len(words.Found)):]; len(rest) > 0 {
			out.WriteString("Also on " + elsewhere(b, rest) + ".\n")
		}
	}
	// Meaning, on the pages that have vectors (a PDF's first
	// indexsvc.EmbedPages pages; EPUBs are not in the index).
	if b.kind == reader.KindPDF && m.Index != nil {
		near, err := m.Index.Nearest(ctx, indexsvc.Viewer{ID: c.Person.ID, Files: c.Person.Files}, "file", b.id(), q, meaningShown)
		if err != nil && !errors.Is(err, indexsvc.ErrEmptyQuery) {
			return tool.Result{}, err
		}
		if near.State == "on" && len(near.Passages) > 0 {
			fmt.Fprintf(&out, "By meaning (pages 1 to %d only):\n", indexsvc.EmbedPages)
			for _, p := range near.Passages {
				line, err := m.place(ctx, c, b, ep, p.Page, reader.Found{Page: p.Page, Text: p.Text})
				if err != nil {
					return tool.Result{}, err
				}
				out.WriteString(line)
				shown++
			}
		}
	}
	if shown == 0 {
		return tool.Result{Text: out.String(), Note: "nothing found"}, nil
	}
	return tool.Result{Text: out.String(), Note: tool.Count(shown, "passage")}, nil
}

// wordsBeyond completes a PDF's word search with the pages the index
// does not hold: all of them when it has not read the PDF (not yet, too
// large for it, or no index), else those after the last page it read
// (the index reads a PDF's first pages only). They are scanned from the
// file for up to scanBudget; where says how far, when not to the end
// (" in pages 1 to 800 of 2 400 ...").
func (m module) wordsBeyond(ctx context.Context, c *tool.Call, b book, q string, words reader.Search, off bool) (reader.Search, string, error) {
	from := 1
	if !off && words.State == "ready" {
		if m.Index == nil {
			return words, "", nil
		}
		last, err := m.Index.LastPage(ctx, indexsvc.Viewer{ID: c.Person.ID, Files: c.Person.Files}, "file", b.id())
		if err != nil {
			return words, "", err
		}
		src, err := m.source(ctx, b)
		if err != nil {
			return words, "", err
		}
		pages, _, err := m.PDF.PDFOutline(ctx, src)
		if err != nil || last == 0 || last >= pages {
			return words, "", nil
		}
		if len(words.Found) >= reader.MaxFound {
			return words, "", nil
		}
		from = last + 1
	} else {
		words = reader.Search{State: "ready", Found: []reader.Found{}}
	}
	more, read, total, err := m.scan(ctx, b, q, from, reader.MaxFound-len(words.Found))
	if err != nil {
		return words, "", err
	}
	words.Found = append(words.Found, more...)
	if len(words.Found) >= reader.MaxFound {
		words.More = true
	}
	if read < total && !words.More {
		return words, fmt.Sprintf(" in pages 1 to %s of %s (the time it had; read_pages reads any page)", thousands(read), thousands(total)), nil
	}
	return words, "", nil
}

// place is one passage's line: its own source number, where it is (its
// page; in an EPUB its contents entry, from ep), its words.
func (m module) place(ctx context.Context, c *tool.Call, b book, ep *epubView, page int, f reader.Found) (string, error) {
	text := tool.OneLine(pageLines.ReplaceAllString(f.Text, " "), passageChars)
	if b.kind == reader.KindPDF {
		if page <= 0 {
			page = 1
		}
		n, err := m.page(ctx, c, b, page)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("[%d] page %d: %s\n", n, page, text), nil
	}
	n, name, err := ep.cite(ctx, c, f.Chapter, f.Offset)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("[%d] %s: %s\n", n, name, text), nil
}

// pageLines are the index's page lines in a passage ("--- Page 12 ---"),
// taken out of the words the model reads: the passage's page is given.
var pageLines = regexp.MustCompile(`-{3} Page \d+ -{3}`)

// epubView is an EPUB's contents and the sections read so far, for one
// call: places are named by the contents entry they fall under.
type epubView struct {
	m     module
	b     book
	o     reader.Opened
	es    []entry
	texts map[int]sectionText
}

// epub reads an EPUB's contents for a call.
func (m module) epub(ctx context.Context, c *tool.Call, b book) (*epubView, error) {
	o, err := m.Reader.Contents(ctx, c.Person.Files, b.node.ID)
	if err != nil {
		return nil, err
	}
	return &epubView{m: m, b: b, o: o, es: entries(o), texts: map[int]sectionText{}}, nil
}

// text is a section's text, read once per call.
func (v *epubView) text(ctx context.Context, c *tool.Call, i int) (sectionText, error) {
	if st, ok := v.texts[i]; ok {
		return st, nil
	}
	h, err := v.m.Reader.Chapter(ctx, c.Person.Files, v.b.node.ID, i, func(string) string { return "" })
	if err != nil {
		return sectionText{}, err
	}
	st := readSectionText(h)
	v.texts[i] = st
	return st, nil
}

// cite numbers a place in section i (offset in the reader's units) as a
// source: its contents entry when the book's contents name one there,
// else the section; and gives the name to show.
func (v *epubView) cite(ctx context.Context, c *tool.Call, i, offset int) (int, string, error) {
	st, err := v.text(ctx, c, i)
	if err != nil {
		return 0, "", err
	}
	if e, ok := under(v.es, st, i, offset); ok {
		n, err := v.m.entrySource(ctx, c, v.b, e)
		return n, e.Title, err
	}
	title := ""
	if i >= 0 && i < len(v.o.Chapters) {
		title = v.o.Chapters[i].Title
	}
	n, err := v.m.section(ctx, c, v.b, i, title)
	return n, sectionName(i, title), err
}

// elsewhere names the pages (or sections) of the places not shown, each
// once, at most alsoPages of them.
func elsewhere(b book, rest []reader.Found) string {
	var names []string
	seen := map[int]bool{}
	for _, f := range rest {
		at := f.Page
		if b.kind != reader.KindPDF {
			at = f.Chapter
		}
		if seen[at] {
			continue
		}
		seen[at] = true
		if len(names) == alsoPages {
			names = append(names, "more")
			break
		}
		if b.kind == reader.KindPDF {
			names = append(names, strconv.Itoa(at))
		} else {
			names = append(names, "section "+strconv.Itoa(at+1))
		}
	}
	if b.kind == reader.KindPDF {
		return "pages " + strings.Join(names, ", ")
	}
	return strings.Join(names, ", ")
}

// notReady says why a PDF's text cannot be searched yet.
func notReady(state, reason string) string {
	switch state {
	case "waiting", "none":
		return "the book's text is still being read for search; read_pages and book_contents work now."
	case "skipped", "failed":
		if reason != "" {
			return "the book could not be read for search (" + reason + ")."
		}
		return "the book could not be read for search."
	}
	return "the book cannot be searched now."
}

func (m module) read() *tool.Tool {
	return &tool.Tool{
		Name:  "read_pages",
		Areas: tool.Areas{tool.AreaMail: tool.Never, tool.AreaFiles: tool.Part, tool.AreaCalendar: tool.Never, tool.AreaNotes: tool.Never},
		Title: "Read pages of a book",
		Description: fmt.Sprintf("Read pages of a PDF (from, to; at most %d pages a call), or a chapter of an EPUB book (entry, as book_contents numbers them; section for a book without contents). ", pagesMax) +
			"Each page or chapter is a numbered source to cite.",
		Params: `{"type":"object","properties":{` +
			`"path":{"type":"string","description":"The book's path; leave out for the one open or attached"},` +
			`"from":{"type":"integer","minimum":1,"description":"First page (PDF)"},` +
			`"to":{"type":"integer","minimum":1,"description":"Last page (PDF)"},` +
			`"entry":{"type":"integer","minimum":1,"description":"Contents entry (EPUB)"},` +
			`"section":{"type":"integer","minimum":1,"description":"Section (EPUB without contents)"},` +
			`"part":{"type":"integer","minimum":1,"description":"Part of a long chapter, from 1"}}}`,
		Access: access, Cites: []string{"file"}, Parallel: true, Needs: m.on,
		Timeout: time.Minute, MaxResult: pageChars + 2000,
		Label: func(a tool.Args) string {
			if e := a.Num("entry"); e > 0 {
				return "Reading chapter " + strconv.FormatInt(e, 10) + " of the contents"
			}
			if s := a.Num("section"); s > 0 {
				return "Reading section " + strconv.FormatInt(s, 10)
			}
			from, to := a.Num("from"), a.Num("to")
			if to > from {
				return fmt.Sprintf("Reading pages %d to %d", from, to)
			}
			return fmt.Sprintf("Reading page %d", max(from, 1))
		},
		Run: m.runRead,
	}
}

func (m module) runRead(ctx context.Context, c *tool.Call) (tool.Result, error) {
	b, err := m.bookAt(ctx, c)
	if err != nil {
		return tool.Result{}, err
	}
	if b.kind == reader.KindEPUB {
		return m.readSection(ctx, c, b)
	}
	from := max(int(c.Args.Num("from")), 1)
	to := int(c.Args.Num("to"))
	if to < from {
		to = from
	}
	cut := to > from+pagesMax-1
	to = min(to, from+pagesMax-1)
	pages, total, err := m.pageTexts(ctx, c, b, from, to)
	if err != nil {
		return tool.Result{}, err
	}
	if total > 0 && from > total {
		return tool.Result{}, tool.Refuse(fmt.Sprintf("the PDF has %d pages", total))
	}
	head, err := m.cite(ctx, c, b, total)
	if err != nil {
		return tool.Result{}, err
	}
	var out strings.Builder
	out.WriteString(head + "\n")
	last, chars := from-1, 0
	for _, p := range pages {
		if chars > 0 && chars+len(p.Text) > pageChars {
			cut = true
			break
		}
		text := p.Text
		if len(text) > pageChars {
			text = tool.Clip(text, pageChars)
		}
		n, err := m.page(ctx, c, b, p.Page)
		if err != nil {
			return tool.Result{}, err
		}
		fmt.Fprintf(&out, "\n[%d] page %d:\n%s\n", n, p.Page, text)
		chars += len(text)
		last = p.Page
	}
	if len(pages) == 0 {
		out.WriteString("\n(no text on these pages: scans or pictures without a text layer)\n")
		last = to
	}
	if cut && (total == 0 || last < total) {
		fmt.Fprintf(&out, "\n(stopped after page %d; read on from page %d)\n", last, last+1)
	}
	note := fmt.Sprintf("pages %d to %d", from, max(last, from))
	if last <= from {
		note = fmt.Sprintf("page %d", from)
	}
	return tool.Result{Text: out.String(), Note: note}, nil
}

// pageTexts are a PDF's pages from to to with text, and its page count
// when known (0 when only the index was read). Through PDFium they are
// read from the file laid out for reading (preview's PDFPageText: tables
// as Markdown, columns one after the other), and a page without a text
// layer there takes the index's text of it, which holds what text
// recognition read of a scan. Without PDFium, the index's text alone.
func (m module) pageTexts(ctx context.Context, c *tool.Call, b book, from, to int) ([]indexsvc.PageText, int, error) {
	if m.PDF == nil {
		if m.Index != nil {
			got, err := m.indexPages(ctx, c, b, from, to)
			if err != nil || got.State == "ready" {
				return got.Pages, 0, err
			}
		}
		return nil, 0, tool.Refuse("this server cannot read PDFs' pages")
	}
	src, err := m.source(ctx, b)
	if err != nil {
		return nil, 0, err
	}
	texts, total, err := m.PDF.PDFPageText(ctx, src, from, to)
	if errors.Is(err, preview.ErrUnsupported) {
		return nil, 0, tool.Refuse(b.node.Name + " could not be opened as a PDF (broken or protected by a password)")
	}
	if err != nil {
		return nil, 0, err
	}
	var out []indexsvc.PageText
	have := map[int]bool{}
	for i, t := range texts {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, indexsvc.PageText{Page: from + i, Text: t})
			have[from+i] = true
		}
	}
	if len(out) == len(texts) || m.Index == nil {
		return out, total, nil
	}
	got, err := m.indexPages(ctx, c, b, from, to)
	if err != nil {
		return nil, 0, err
	}
	if got.State != "ready" {
		return out, total, nil
	}
	for _, p := range got.Pages {
		if !have[p.Page] {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b indexsvc.PageText) int { return a.Page - b.Page })
	return out, total, nil
}

// indexPages are the index's text of a PDF's pages from to to, read as
// the person.
func (m module) indexPages(ctx context.Context, c *tool.Call, b book, from, to int) (indexsvc.Paged, error) {
	return m.Index.Pages(ctx, indexsvc.Viewer{ID: c.Person.ID, Files: c.Person.Files}, "file", b.id(), from, to)
}

// readSection reads an EPUB a chapter at a time: one contents entry (from
// its anchor to the next entry's), or one section (a file of the book),
// in parts of pageChars when long.
func (m module) readSection(ctx context.Context, c *tool.Call, b book) (tool.Result, error) {
	ep, err := m.epub(ctx, c, b)
	if err != nil {
		return tool.Result{}, err
	}
	var (
		text      []rune
		cite      func() (int, error)
		where     string
		note      string
		sectionNo = int(c.Args.Num("section"))
	)
	switch en := int(c.Args.Num("entry")); {
	case en > 0:
		if en > len(ep.es) {
			return tool.Result{}, tool.Refuse(fmt.Sprintf("give entry, from 1 to %d (book_contents lists them)", len(ep.es)))
		}
		e := ep.es[en-1]
		st, err := ep.text(ctx, c, e.Section)
		if err != nil {
			return tool.Result{}, err
		}
		text, where, note = []rune(span(ep.es, st, e)), e.Title, "entry "+strconv.Itoa(en)
		cite = func() (int, error) { return m.entrySource(ctx, c, b, e) }
	case sectionNo >= 1 && sectionNo <= len(ep.o.Chapters):
		st, err := ep.text(ctx, c, sectionNo-1)
		if err != nil {
			return tool.Result{}, err
		}
		title := ep.o.Chapters[sectionNo-1].Title
		text, where, note = []rune(strings.TrimSpace(st.text)), sectionName(sectionNo-1, title), "section "+strconv.Itoa(sectionNo)
		cite = func() (int, error) { return m.section(ctx, c, b, sectionNo-1, title) }
	default:
		return tool.Result{}, tool.Refuse(fmt.Sprintf("give entry (1 to %d) or section (1 to %d); book_contents lists them", len(ep.es), len(ep.o.Chapters)))
	}
	parts := max((len(text)+pageChars-1)/pageChars, 1)
	part := max(int(c.Args.Num("part")), 1)
	if part > parts {
		return tool.Result{}, tool.Refuse(fmt.Sprintf("it has %d parts", parts))
	}
	head, err := m.cite(ctx, c, b, 0)
	if err != nil {
		return tool.Result{}, err
	}
	n, err := cite()
	if err != nil {
		return tool.Result{}, err
	}
	chunk := strings.TrimSpace(string(text[(part-1)*pageChars : min(part*pageChars, len(text))]))
	if chunk == "" {
		chunk = "(no text here)"
	}
	if parts > 1 {
		where += fmt.Sprintf(", part %d of %d", part, parts)
		note += fmt.Sprintf(", part %d of %d", part, parts)
	}
	return tool.Result{Text: fmt.Sprintf("%s\n\n[%d] %s:\n%s\n", head, n, where, chunk), Note: note}, nil
}

func (m module) contents() *tool.Tool {
	return &tool.Tool{
		Name:        "book_contents",
		Areas:       tool.Areas{tool.AreaMail: tool.Never, tool.AreaFiles: tool.Part, tool.AreaCalendar: tool.Never, tool.AreaNotes: tool.Never},
		Title:       "Contents of a book",
		Description: "The table of contents of a PDF (its outline, with pages) or an EPUB book (its sections), to find a chapter's pages before reading them.",
		Params: `{"type":"object","properties":{` +
			`"path":{"type":"string","description":"The book's path; leave out for the one open or attached"}}}`,
		Access: access, Cites: []string{"file"}, Parallel: true, Needs: m.on,
		Timeout: 30 * time.Second, MaxResult: 24000,
		Label:  func(tool.Args) string { return "Reading the book's contents" },
		DidOne: "read a book's contents", DidMany: "read # books' contents",
		Run: m.runContents,
	}
}

func (m module) runContents(ctx context.Context, c *tool.Call) (tool.Result, error) {
	b, err := m.bookAt(ctx, c)
	if err != nil {
		return tool.Result{}, err
	}
	var lines []string
	pages := 0
	if b.kind == reader.KindEPUB {
		o, err := m.Reader.Contents(ctx, c.Person.Files, b.node.ID)
		if err != nil {
			return tool.Result{}, err
		}
		lines = EPUBLines(o)
	} else {
		if m.PDF == nil {
			return tool.Result{}, tool.Refuse("this server cannot read PDFs' outlines")
		}
		src, err := m.source(ctx, b)
		if err != nil {
			return tool.Result{}, err
		}
		var outline []preview.OutlineEntry
		pages, outline, err = m.PDF.PDFOutline(ctx, src)
		if errors.Is(err, preview.ErrUnsupported) {
			return tool.Result{}, tool.Refuse(b.node.Name + " could not be opened as a PDF (broken or protected by a password)")
		}
		if err != nil {
			return tool.Result{}, err
		}
		lines = OutlineLines(outline, pages)
	}
	head, err := m.cite(ctx, c, b, pages)
	if err != nil {
		return tool.Result{}, err
	}
	if len(lines) == 0 {
		msg := head + "\nIt has no table of contents."
		if b.kind == reader.KindPDF {
			msg += " find_in_book finds a chapter by its heading's words (\"Chapter 12\")."
		}
		return tool.Result{Text: msg, Note: "no contents"}, nil
	}
	note := tool.Count(len(lines), "line")
	if len(lines) > maxLines {
		lines = append(lines[:maxLines], fmt.Sprintf("... and %d more lines", len(lines)-maxLines))
	}
	return tool.Result{Text: head + "\n" + strings.Join(lines, "\n"), Note: note}, nil
}

// EPUBLines are an EPUB's contents: its table of contents with each
// entry's number (read_pages' entry), or its sections in order (read_pages'
// section) when it has none.
func EPUBLines(o reader.Opened) []string {
	var lines []string
	for _, e := range entries(o) {
		lines = append(lines, fmt.Sprintf("%s%s (entry %d)", strings.Repeat("  ", e.Depth), e.Title, e.N))
	}
	if len(lines) == 0 {
		for i, ch := range o.Chapters {
			if ch.Linear {
				lines = append(lines, fmt.Sprintf("section %d: %s", i+1, sectionName(i, ch.Title)))
			}
		}
	}
	return lines
}

// OutlineLines are a PDF's outline lines, each with its pages: from the
// page it opens to the page before the next entry at its level or above
// (the last runs to the end of the book).
func OutlineLines(outline []preview.OutlineEntry, pages int) []string {
	type flat struct {
		title       string
		depth, page int
	}
	var all []flat
	var walk func(es []preview.OutlineEntry, depth int)
	walk = func(es []preview.OutlineEntry, depth int) {
		for _, e := range es {
			all = append(all, flat{e.Title, depth, e.Page})
			walk(e.Children, depth+1)
		}
	}
	walk(outline, 0)
	lines := make([]string, 0, len(all))
	for i, f := range all {
		indent := strings.Repeat("  ", f.depth)
		if f.page <= 0 {
			lines = append(lines, indent+f.title)
			continue
		}
		end := pages
		for _, g := range all[i+1:] {
			if g.depth <= f.depth && g.page > 0 {
				end = max(g.page-1, f.page)
				break
			}
		}
		switch {
		case end > f.page:
			lines = append(lines, fmt.Sprintf("%s%s (pages %d to %d)", indent, f.title, f.page, end))
		default:
			lines = append(lines, fmt.Sprintf("%s%s (page %d)", indent, f.title, f.page))
		}
	}
	return lines
}

// thousands writes 2400 as "2 400", as the rest of Hearth's text does.
func thousands(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + " " + s[i:]
	}
	return s
}
