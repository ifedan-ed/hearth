package extract

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

// zipOf is an office file made of the given parts.
func zipOf(t *testing.T, parts map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for name, body := range parts {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write([]byte(body))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

type fakePDF struct{}

func (fakePDF) PDFText(_ context.Context, data []byte, maxPages int) ([]string, error) {
	return []string{"page one ", "", "page three"}, nil
}

func TestText(t *testing.T) {
	x := New(fakePDF{})
	ctx := context.Background()
	docx := zipOf(t, map[string]string{
		"word/document.xml": `<w:document xmlns:w="w"><w:body>
			<w:p><w:r><w:t>Budget</w:t></w:r><w:r><w:tab/><w:t xml:space="preserve"> 2027</w:t></w:r></w:p>
			<w:tbl><w:tr><w:tc><w:p><w:r><w:t>Travel</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>3,400</w:t></w:r></w:p><w:p><w:r><w:t>EUR</w:t></w:r></w:p></w:tc></w:tr></w:tbl>
			<w:p><w:r><w:t>Line</w:t><w:br/><w:t>break</w:t></w:r></w:p></w:body></w:document>`,
		"word/comments.xml": `<w:comments xmlns:w="w"><w:comment><w:p><w:r><w:t>Check this</w:t></w:r></w:p></w:comment></w:comments>`,
	})
	xlsx := zipOf(t, map[string]string{
		"xl/workbook.xml":          `<workbook><sheets><sheet name="Costs"/><sheet name="Notes"/></sheets></workbook>`,
		"xl/sharedStrings.xml":     `<sst><si><t>Item</t></si><si><r><t>Tra</t></r><r><t>vel</t></r></si></sst>`,
		"xl/worksheets/sheet1.xml": `<worksheet><sheetData><row><c t="s"><v>0</v></c><c><v>12</v></c></row><row><c t="s"><v>1</v></c><c><v>3400</v></c><c/></row></sheetData></worksheet>`,
		"xl/worksheets/sheet2.xml": `<worksheet><sheetData><row><c t="inlineStr"><is><t>hello</t></is></c></row></sheetData></worksheet>`,
	})
	pptx := zipOf(t, map[string]string{
		"ppt/slides/slide2.xml":                 `<p:sld><a:p><a:r><a:t>Second</a:t></a:r></a:p></p:sld>`,
		"ppt/slides/slide10.xml":                `<p:sld><a:p><a:r><a:t>Tenth</a:t></a:r></a:p></p:sld>`,
		"ppt/slides/slide1.xml":                 `<p:sld><a:p><a:r><a:t>Title</a:t></a:r></a:p><a:p><a:r><a:t>Point</a:t></a:r></a:p></p:sld>`,
		"ppt/notesSlides/notesSlide1.xml":       `<p:notes><a:p><a:r><a:t>Say goodbye</a:t></a:r></a:p></p:notes>`,
		"ppt/notesSlides/notesSlide2.xml":       `<p:notes><a:p><a:r><a:t>1</a:t></a:r></a:p></p:notes>`,
		"ppt/slides/_rels/slide1.xml.rels":      `<Relationships><Relationship Id="rId2" Target="../notesSlides/notesSlide2.xml"/></Relationships>`,
		"ppt/slides/_rels/slide2.xml.rels":      `<Relationships><Relationship Id="rId1" Target="../slideLayouts/slideLayout1.xml"/></Relationships>`,
		"ppt/slides/_rels/slide10.xml.rels":     `<Relationships><Relationship Id="rId2" Target="/ppt/notesSlides/notesSlide1.xml"/></Relationships>`,
		"ppt/slideLayouts/slideLayout1.xml":     `<p:sldLayout><a:t>Layout words</a:t></p:sldLayout>`,
		"ppt/slideMasters/slideMaster1.xml":     `<x/>`,
		"ppt/presentation.xml":                  `<x/>`,
		"docProps/app.xml":                      `<x/>`,
		"ppt/notesMasters/notesMaster1.xml":     `<x/>`,
		"ppt/theme/theme1.xml":                  `<x/>`,
		"[Content_Types].xml":                   `<x/>`,
		"ppt/handoutMasters/handoutMaster1.xml": `<x/>`,
	})
	odt := zipOf(t, map[string]string{"content.xml": `<office:document-content><office:body><office:text>
		<text:h>Heading</text:h><text:p>One<text:s text:c="3"/>two<text:tab/>three <text:span>span</text:span></text:p>
		<table:table><table:table-row><table:table-cell><text:p>a</text:p></table:table-cell><table:table-cell><text:p>b</text:p></table:table-cell></table:table-row></table:table>
		</office:text></office:body></office:document-content>`})
	cases := []struct {
		name, mime string
		data       []byte
		want       []string
	}{
		{"a.docx", "", docx, []string{"Budget\t 2027", "Travel\t3,400 EUR\n", "Line\nbreak", "--- comments ---\nCheck this"}},
		{"a.xlsx", "", xlsx, []string{"--- Costs ---\nItem\t12\nTravel\t3400", "--- Notes ---\nhello"}},
		{"a.pptx", "", pptx, []string{"--- Slide 1 ---\nTitle\nPoint\n\n--- Slide 2 ---\nSecond\n\n--- Slide 3 ---\nTenth\nNotes: Say goodbye"}},
		{"a.odt", "", odt, []string{"Heading\nOne   two\tthree span", "a\tb"}},
		{"a.md", "text/markdown", []byte("\xef\xbb\xbf# Title\n\n\n\n\ntext   \n"), []string{"# Title\n\ntext"}},
		{"a.txt", "", []byte("caf\xe9 ok"), []string{"caf ok"}},
		{"page.html", "text/html", []byte(`<html><head><title>x</title><style>p{}</style></head><body><p>Hello</p><script>evil()</script><table><tr><td>a</td><td>b</td></tr></table></body></html>`),
			[]string{"Hello", "a\tb"}},
		{"short.html", "text/html", []byte(`<html><head><title>x</title><body>No head end`), []string{"No head end"}},
		{"scan.pdf", "application/pdf", []byte("%PDF"), []string{"--- Page 1 ---\npage one\n\n--- Page 3 ---\npage three"}},
		{"notes", "text/plain", []byte("by type"), []string{"by type"}},
	}
	for _, c := range cases {
		got, err := x.Text(ctx, c.name, c.mime, c.data)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: %q lacks %q", c.name, got, w)
			}
		}
		if strings.Contains(got, "evil") || strings.Contains(got, "Layout words") {
			t.Errorf("%s: %q has text it should not", c.name, got)
		}
	}
	if _, err := x.Text(ctx, "a.txt", "text/plain", []byte("binary\x00tail")); !errors.Is(err, ErrUnsupported) {
		t.Errorf("binary data with a text name: %v", err)
	}
	if got := tidy("First\x00second"); got != "First second" {
		t.Errorf("embedded zero in decoded document: %q", got)
	}
	if _, err := x.Text(ctx, "a.png", "image/png", []byte{1}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("png: %v", err)
	}
	if _, err := x.Text(ctx, "broken.docx", "", []byte("not a zip")); err == nil {
		t.Error("a broken docx gave no error")
	}
	if New(nil).Supported("a.pdf", "application/pdf") {
		t.Error("PDF without PDFium")
	}
	if HTMLText("<p>a</p><p>b</p>") != "a\nb" {
		t.Errorf("HTMLText %q", HTMLText("<p>a</p><p>b</p>"))
	}
}

// TestTextFormats: source and markup files are read as text by their
// extension whatever type they were stored with (2026-11-28: a Typst
// file, stored as application/octet-stream, "has no text to read"), and
// a few text types are known by their type alone; a binary is not text.
func TestTextFormats(t *testing.T) {
	x := New(nil)
	for _, name := range []string{"Document.typ", "notes.md", "rows.csv", "data.json", "paper.tex", "refs.bib", "main.go",
		"tool.py", "lib.rs", "App.kt", "page.vue", "style.scss", "run.sh", "conf.ini", "README.rst", "list.org"} {
		if !x.Supported(name, "application/octet-stream") || !x.Plain(name, "application/octet-stream") {
			t.Errorf("%s is not read as text", name)
		}
		got, err := x.Text(context.Background(), name, "application/octet-stream", []byte("= Notes on sleep\nlights out by 22:30\n"))
		if err != nil || !strings.Contains(got, "lights out by 22:30") {
			t.Errorf("%s reads as %q, %v", name, got, err)
		}
	}
	for _, mime := range []string{"text/x-typst", "application/json", "application/ld+json", "image/svg+xml", "application/x-sh"} {
		if !x.Supported("noextension", mime) {
			t.Errorf("a %s file is not read as text", mime)
		}
	}
	for _, c := range []struct{ name, mime string }{{"photo.jpg", "image/jpeg"}, {"blob.bin", "application/octet-stream"}, {"song.mp3", "audio/mpeg"}} {
		if x.Supported(c.name, c.mime) {
			t.Errorf("%s (%s) is read as text", c.name, c.mime)
		}
	}
}

// TestEPUB: a book is read through the EPUB reader it was given (the
// reader's own text of it), and is not supported without one.
func TestEPUB(t *testing.T) {
	x := New(nil)
	if x.Supported("a.epub", "application/epub+zip") {
		t.Error("an EPUB with no reader")
	}
	x = x.WithEPUB(func(data []byte) (string, error) { return "--- Chapter 1 ---\nIt was " + string(data) + ".\n", nil })
	if !x.Supported("a.epub", "application/epub+zip") {
		t.Fatal("an EPUB with a reader")
	}
	d, err := x.Read(context.Background(), "a.epub", "application/epub+zip", []byte("dark"))
	if err != nil || !strings.Contains(d.Text, "--- Chapter 1 ---") || !strings.Contains(d.Text, "It was dark.") {
		t.Errorf("read: %q %v", d.Text, err)
	}
}

// laidPages is a PDF of so many pages.
type laidPages int

func (n laidPages) PDFLaidText(_ context.Context, _ []byte, maxPages int) ([]string, error) {
	pages := make([]string, min(int(n), maxPages))
	for i := range pages {
		pages[i] = "words"
	}
	return pages, nil
}

// A model reading a PDF longer than is read is told where reading stopped.
func TestLongPDFSaysWhereItStops(t *testing.T) {
	for pages, want := range map[int]bool{199: false, 350: true} {
		text, err := New(fakePDF{}).WithLayout(laidPages(pages)).Text(context.Background(), "a.pdf", "application/pdf", []byte("%PDF-"))
		if err != nil || strings.Contains(text, "Reading stopped after page 200") != want {
			t.Errorf("%d pages: %v, %.60q", pages, err, text[max(0, len(text)-60):])
		}
	}
}
