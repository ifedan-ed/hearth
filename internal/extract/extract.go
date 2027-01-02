// Package extract turns a file's bytes into plain text for the Copilot:
// plain text and Markdown as they are, HTML without its markup, office
// documents (Word, Excel and PowerPoint's OOXML; OpenDocument text,
// spreadsheets and presentations) from the XML inside their zip, and PDF
// through PDFium (the same pool Hearth's previews use). Everything runs
// on the server in Go; nothing is sent elsewhere to be read.
//
// Text is what a model reads, so layout is reduced to what carries
// meaning: paragraphs on their own lines, table cells separated by tabs,
// each sheet and slide headed by its name or number.
package extract

import (
	"bytes"
	"context"
	"errors"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// MaxInput is the largest file read whole: an office document or PDF
// is read into memory (zip and PDFium need random access). A PDF read
// through ReadPDF (stream.go) has no such bound.
const MaxInput = 40 << 20

// ErrUnsupported: the kind of file has no text to give (pictures,
// archives, audio).
var ErrUnsupported = errors.New("no text can be read from this kind of file")

// PDF reads a PDF's text, page by page (internal/preview's PDFium pool).
type PDF interface {
	PDFText(ctx context.Context, data []byte, maxPages int) ([]string, error)
}

// LaidPDF reads a PDF's text page by page laid out for reading (tables as
// Markdown, columns one after the other; internal/preview's PDFLaidText),
// for an extractor whose reader is a model rather than an index.
type LaidPDF interface {
	PDFLaidText(ctx context.Context, data []byte, maxPages int) ([]string, error)
}

// EPUB reads an EPUB book's text (internal/reader BookText, given by the
// caller so this package needs no reader of its own): its chapters in
// order, each headed "--- Chapter N ---".
type EPUB func(data []byte) (string, error)

// Extractor reads files' text.
type Extractor struct {
	pdf PDF
	// epub reads books; nil leaves them unsupported.
	epub EPUB
	// MaxPages bounds the pages of a PDF read.
	maxPages int
	// stream reads PDFs page by page from where they live (stream.go);
	// nil: only whole files in memory, through pdf.
	stream PDFStream
	// laid, when set, reads whole PDFs in memory in place of pdf
	// (WithLayout).
	laid LaidPDF
}

// New is an extractor reading at most the first 200 pages of a PDF (a
// question's attachment, a page read from the web); pdf nil leaves PDFs
// unsupported.
func New(pdf PDF) *Extractor { return &Extractor{pdf: pdf, maxPages: 200} }

// BookPages is how many pages of a PDF the content index reads: every
// page of any real book (the reader's search finds words on all of them;
// decisions.md, 2026-11-28, "Every page of a PDF for words"), with a
// bound against a file that claims millions.
const BookPages = 20000

// WithEPUB is the same extractor reading EPUB books through epub.
func (x *Extractor) WithEPUB(epub EPUB) *Extractor { c := *x; c.epub = epub; return &c }

// WithLayout is the same extractor reading PDFs in memory through laid:
// the Copilot's, whose model reads a table better as a Markdown table
// than as loose words. The content index and version comparison keep
// PDFium's text as it is.
func (x *Extractor) WithLayout(laid LaidPDF) *Extractor { c := *x; c.laid = laid; return &c }

// WithPages is the same extractor reading up to n pages of a PDF.
func (x *Extractor) WithPages(n int) *Extractor { c := *x; c.maxPages = n; return &c }

// Supported says whether a file of this name and type has text to read.
func (x *Extractor) Supported(name, mime string) bool {
	return x.kind(name, mime) != ""
}

// Plain says whether a file of this name and type is read as plain text
// (so its first part can be read alone, without the rest of the file).
func (x *Extractor) Plain(name, mime string) bool { return x.kind(name, mime) == "text" }

// kind is how a file is read: text, html, docx, xlsx, pptx, odf, epub, pdf, or
// "" when it has no text.
func (x *Extractor) kind(name, mime string) string {
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
	switch ext {
	case "docx", "docm", "dotx":
		return "docx"
	case "xlsx", "xlsm":
		return "xlsx"
	case "pptx", "pptm":
		return "pptx"
	case "odt", "ods", "odp", "ott":
		return "odf"
	case "pdf":
		if x.pdf == nil {
			return ""
		}
		return "pdf"
	case "epub":
		if x.epub == nil {
			return ""
		}
		return "epub"
	case "html", "htm", "xhtml":
		return "html"
	case "txt", "text", "md", "markdown", "mdx", "rst", "adoc", "org", "csv", "tsv", "json", "jsonl", "xml", "yaml", "yml",
		"ics", "vcf", "log", "ini", "cfg", "conf", "toml", "env", "properties",
		"typ", "tex", "bib", "sty", "cls", "srt", "vtt", "rtf",
		"go", "py", "js", "mjs", "cjs", "ts", "tsx", "jsx", "vue", "svelte", "css", "scss", "less", "sql", "sh", "bash", "zsh", "ps1",
		"rs", "java", "kt", "kts", "swift", "dart", "scala", "c", "h", "cc", "cpp", "hpp", "cs", "m", "rb", "php", "pl", "lua", "r", "jl",
		"hs", "ex", "exs", "erl", "clj", "el", "lisp", "nix", "tf", "proto", "graphql", "gradle", "cmake", "mk", "dockerfile":
		return "text"
	}
	if strings.HasPrefix(mime, "text/") || textTypes[mime] || strings.HasSuffix(mime, "+json") || strings.HasSuffix(mime, "+xml") {
		return "text"
	}
	return ""
}

// textTypes are types outside text/ that are text all the same (the
// extensions above cover most files; these catch one named otherwise).
var textTypes = map[string]bool{
	"application/json": true, "application/xml": true, "application/javascript": true, "application/x-sh": true,
	"application/sql": true, "application/x-tex": true, "application/x-yaml": true, "application/toml": true,
}

// Text is a file's text, given its name, type and bytes.
func (x *Extractor) Text(ctx context.Context, name, mime string, data []byte) (string, error) {
	d, err := x.Read(ctx, name, mime, data)
	return d.Text, err
}

// Doc is what Read gives: the text, and for a PDF how many pages it has
// (0 for other kinds), so an index can tell a scan (pages with almost no
// text) from a document.
type Doc struct {
	Text  string
	Pages int
}

// Read is a file's text and page count, given its name, type and bytes.
func (x *Extractor) Read(ctx context.Context, name, mime string, data []byte) (Doc, error) {
	var (
		out   string
		err   error
		pages []string
	)
	switch x.kind(name, mime) {
	case "text":
		// A text name can hide binary data. NUL is valid UTF-8 but
		// cannot be stored in PostgreSQL text or passed on as prose.
		if bytes.IndexByte(data, 0) >= 0 {
			return Doc{}, ErrUnsupported
		}
		out = plain(data)
	case "html":
		out = fromHTML(data)
	case "docx":
		out, err = docx(data)
	case "xlsx":
		out, err = xlsx(data)
	case "pptx":
		out, err = pptx(data)
	case "odf":
		out, err = odf(data)
	case "epub":
		out, err = x.epub(data)
	case "pdf":
		if x.laid != nil {
			pages, err = x.laid.PDFLaidText(ctx, data, x.maxPages)
		} else {
			pages, err = x.pdf.PDFText(ctx, data, x.maxPages)
		}
		var b strings.Builder
		for i, p := range pages {
			if strings.TrimSpace(p) == "" {
				continue
			}
			if len(pages) > 1 {
				b.WriteString("--- Page " + strconv.Itoa(i+1) + " ---\n")
			}
			b.WriteString(strings.TrimSpace(p) + "\n\n")
		}
		if x.laid != nil && b.Len() > 0 && len(pages) == x.maxPages {
			// A model would take it for the whole document.
			b.WriteString("(Reading stopped after page " + strconv.Itoa(len(pages)) + ": what follows, if anything, is not here.)\n")
		}
		out = b.String()
	default:
		return Doc{}, ErrUnsupported
	}
	if err != nil {
		return Doc{}, err
	}
	return Doc{Text: tidy(out), Pages: len(pages)}, nil
}

// plain is text as UTF-8: invalid bytes (a Latin-1 file) are dropped
// rather than sent to the model as replacement characters in bulk.
func plain(b []byte) string {
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	if utf8.Valid(b) {
		return string(b)
	}
	return strings.ToValidUTF8(string(b), "")
}

// HTMLText is an HTML document's visible text (an HTML-only mail).
func HTMLText(s string) string { return tidy(fromHTML([]byte(s))) }

// fromHTML is a page's visible text: scripts and styles left out, block
// elements on their own lines.
func fromHTML(data []byte) string {
	var b strings.Builder
	z := html.NewTokenizer(bytes.NewReader(data))
	skip := 0
	for {
		switch z.Next() {
		case html.ErrorToken:
			return b.String()
		case html.StartTagToken, html.SelfClosingTagToken:
			name, _ := z.TagName()
			switch string(name) {
			case "script", "style", "head", "noscript":
				skip++
			case "body":
				// </head> may be left out.
				skip = 0
			case "p", "div", "br", "li", "tr", "h1", "h2", "h3", "h4", "h5", "h6", "section", "article", "table":
				b.WriteByte('\n')
			case "td", "th":
				b.WriteByte('\t')
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			switch string(name) {
			case "script", "style", "head", "noscript":
				if skip > 0 {
					skip--
				}
			}
		case html.TextToken:
			if skip == 0 {
				b.Write(z.Text())
			}
		}
	}
}

// tidy trims each line's trailing blanks and folds runs of empty lines,
// so a model is not sent pages of whitespace. PDFium's mark for a hyphen
// it took off at a line's end (\x02, with no space: "for\x02tified") is
// taken out, so the word is whole again for the word index and the model;
// it is also the index's own highlight mark (index search.go, markOpen).
func tidy(s string) string {
	// Document decoders can return embedded zeroes between words.
	s = strings.ReplaceAll(s, "\x00", " ")
	s = strings.ReplaceAll(s, "\x02", "")
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	var b strings.Builder
	empty := 0
	for _, l := range lines {
		l = strings.TrimRight(l, " \t ")
		if strings.TrimSpace(l) == "" {
			empty++
			if empty > 1 {
				continue
			}
			l = ""
		} else {
			empty = 0
		}
		b.WriteString(l)
		b.WriteByte('\n')
	}
	return strings.TrimSpace(b.String())
}
