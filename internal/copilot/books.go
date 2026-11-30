package copilot

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"hearth/internal/copilot/tool"
	"hearth/internal/copilot/tools/books"
	"hearth/internal/db/store"
	"hearth/internal/extract"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/preview"
	"hearth/internal/reader"
)

// A book in play: when a question is about one long book or PDF (it is
// attached, or open beside the Copilot in the reader or the PDF
// workspace), the turn offers the book tools (internal/copilot/tools/
// books) from its first step and tells the model which file it is, so
// "what does chapter 12 say" goes to that file directly, whatever its
// length. A plain question has no book in play and its tool list and
// instructions stay exactly as before (docs/copilot-v2.md, C7).

// BooksGroup is the book tools' group (tools/books).
const BooksGroup = "books"

// OpenFile is the file open beside the Copilot as the person asks: its id
// and the app it is open in ("reader" or "pdf").
type OpenFile = tool.OpenFile

// openBook is the book open beside the Copilot, as the person may read
// it: nil when the file is not a PDF or an EPUB, is gone, or sits in a
// folder encrypted end to end (then it is only named, as any page is).
// One lookup, and only on a turn that names an open file.
func (s *Service) openBook(ctx context.Context, p Person, o *OpenFile) (*OpenFile, files.Node) {
	if o == nil || o.ID <= 0 || s.files == nil {
		return nil, files.Node{}
	}
	nodes, err := s.files.ByIDs(ctx, p.Files, []int64{o.ID})
	if err != nil || len(nodes) == 0 || nodes[0].IsDir || reader.KindOf(nodes[0].Name, nodes[0].Mime) == "" {
		return nil, files.Node{}
	}
	if c, err := s.files.CryptOf(ctx, p.Files, nodes[0].Path); err != nil || c != nil && c.Mode == files.CryptE2EE {
		return nil, files.Node{}
	}
	in := o.In
	if in != "pdf" {
		in = "reader"
	}
	return &OpenFile{ID: o.ID, In: in}, nodes[0]
}

// bookRule is the instructions' line for a book in play: the file open
// beside the Copilot (numbered as a source, so the model can cite it), or
// books attached to the question.
func bookRule(ctx context.Context, cites *citations, open *OpenFile, node files.Node, attached []store.CopilotAttachment) (string, error) {
	var b strings.Builder
	if open != nil {
		where := "the reader"
		if open.In == "pdf" {
			where = "the PDF workspace"
		}
		link := "/reader/" + idStr(node.ID)
		if open.In == "pdf" {
			link = "/pdf/" + idStr(node.ID)
		}
		n, err := cites.Number(ctx, "file", idStr(node.ID), node.Name, link, "open")
		if err != nil {
			return "", err
		}
		b.WriteString("\nThey have [" + strconv.Itoa(n) + "] " + node.Name + " (" + node.Path + ") open in " + where + ". ")
		b.WriteString("For a question about it (this, here, the book, the PDF), use find_in_book, read_pages and book_contents on it (path left out means this file): they reach every page. Other questions are not about it: leave it closed.\n")
	}
	books := 0
	for _, a := range attached {
		if a.Kind == "book" {
			books++
		}
	}
	switch {
	case books == 1 && open == nil:
		b.WriteString("\nThe attached book is too long to read whole: find_in_book, read_pages and book_contents reach every page of it (path left out means this book).\n")
	case books > 0:
		b.WriteString("\nAn attached book is too long to read whole: find_in_book, read_pages and book_contents reach every page of it, by its path.\n")
	}
	if b.Len() > 0 {
		b.WriteString("Cite a book by the page or section numbers those tools give, not the book's own number, when the fact is from a page.\n")
	}
	return b.String(), nil
}

// defaultBook is the book a book tool works on when the model names none:
// the one open beside the Copilot, else the only book attached.
func defaultBook(open *OpenFile, attached []store.CopilotAttachment) *OpenFile {
	if open != nil {
		return open
	}
	var only *OpenFile
	for _, a := range attached {
		if a.Kind != "book" {
			continue
		}
		if only != nil {
			return nil
		}
		only = &OpenFile{ID: a.FileID, In: "reader"}
	}
	return only
}

// booksWanted: whether this step offers the book tools without the model
// asking for them (a book is open or attached now).
func booksWanted(open *OpenFile, attached []store.CopilotAttachment) bool {
	if open != nil {
		return true
	}
	for _, a := range attached {
		if a.Kind == "book" {
			return true
		}
	}
	return false
}

// bookPages: a PDF longer than this is attached as a book. It is the
// pages internal/extract reads of a PDF for a question (extract.New), so
// a book is never sent as its first pages taken for the whole.
const bookPages = 200

// bookLines: the contents lines an attached book's description carries;
// book_contents gives the rest.
const bookLines = 60

// bookTools: the book tools are offered on this server (the reader is
// there), so a long book can be attached as one.
func (s *Service) bookTools() bool { return s.reader != nil && s.files != nil }

// readDocument reads a file attached as a document: its text, or, for a
// book too long to read whole (an EPUB, a PDF of more than bookPages
// pages or larger than extract reads, a PDF whose text is too long), a
// description of it, kind "book".
func (s *Service) readDocument(ctx context.Context, p Person, n files.Node) (kind, body string, err error) {
	rk := reader.KindOf(n.Name, n.Mime)
	if s.bookTools() {
		switch rk {
		case reader.KindEPUB:
			body, err = s.bookBody(ctx, p, n, 0, nil)
			return "book", body, err
		case reader.KindPDF:
			if s.pdfPages != nil {
				if src, err := books.Source(ctx, s.files, n.ID); err == nil {
					if pages, outline, err := s.pdfPages.PDFOutline(ctx, src); err == nil && (pages > bookPages || n.Size > extract.MaxInput) {
						body, err = s.bookBody(ctx, p, n, pages, outline)
						return "book", body, err
					}
				}
			}
		}
	}
	if s.extract == nil || !s.extract.Supported(n.Name, n.Mime) {
		return "", "", errNotAttachable
	}
	body, err = s.documentText(ctx, p, n)
	if fe, ok := fault.As(err); ok && (fe.Code == "too_long" || fe.Code == "too_large") && s.bookTools() && rk != "" {
		body, err = s.bookBody(ctx, p, n, 0, nil)
		return "book", body, err
	}
	return "document", body, err
}

// bookBody is an attached book's description for the model: what and
// where it is, how long, and the start of its contents.
func (s *Service) bookBody(ctx context.Context, p Person, n files.Node, pages int, outline []preview.OutlineEntry) (string, error) {
	var b strings.Builder
	var lines []string
	if reader.KindOf(n.Name, n.Mime) == reader.KindEPUB {
		o, err := s.reader.Contents(ctx, p.Files, n.ID)
		if err != nil {
			if fe, ok := fault.As(err); ok {
				return "", fault.Invalid("unreadable", n.Name+" could not be read as a book: "+fe.Message)
			}
			return "", err
		}
		b.WriteString("A book (EPUB) at " + n.Path + ": " + o.Title)
		if o.Author != "" {
			b.WriteString(", by " + o.Author)
		}
		b.WriteString(fmt.Sprintf(", %d sections.", len(o.Chapters)))
		lines = books.EPUBLines(o)
	} else {
		b.WriteString("A PDF at " + n.Path)
		if pages > 0 {
			b.WriteString(", " + thousands(pages) + " pages")
		}
		b.WriteString(", too long to read whole.")
		lines = books.OutlineLines(outline, pages)
	}
	b.WriteString(" The book tools read it a part at a time.")
	if len(lines) > 0 {
		b.WriteString("\nContents:\n" + strings.Join(lines[:min(len(lines), bookLines)], "\n"))
		if len(lines) > bookLines {
			b.WriteString(fmt.Sprintf("\n... and %d more lines (book_contents)", len(lines)-bookLines))
		}
	}
	return b.String(), nil
}
