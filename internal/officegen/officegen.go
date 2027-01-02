// Package officegen makes Office files from Markdown: a Word document
// (docx) from any Markdown, a workbook (xlsx) from its tables, and a
// presentation (pptx) with a slide per heading. It also holds the blank
// documents every new Office file in Hearth starts from (blank/NOTICE
// says where they come from), which the presentation is built on.
//
// Why written here and not converted: the office engine's converter
// reads office files, not Markdown, and a conversion is a round trip
// through the engine, which fetches its source from Hearth by address
// (docs/decisions.md, "Office files to PDF"). The three formats are zips
// of XML that a few hundred lines write well for what Markdown holds
// (headings, paragraphs, emphasis, links, lists, quotes, code, tables),
// in memory, with no process started and no file read: the Copilot's
// "write a document" stays as fast and as confined as a file write.
//
// Every piece of text is written as XML character data (escaped, with
// characters XML forbids dropped), never as markup, so nothing in the
// Markdown can add parts, relationships or fields to the file. Pictures
// are not fetched: an image is written as its description.
package officegen

import (
	"archive/zip"
	"bytes"
	"embed"
	"encoding/xml"
	"errors"
	"io/fs"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"

	"hearth/internal/mdtable"
)

//go:embed blank/new.*
var blanks embed.FS

// Blank opens the blank document of an extension (docx, xlsx, pptx, odt,
// ods, odp).
func Blank(ext string) (fs.File, error) { return blanks.Open("blank/new." + ext) }

// Exts are the formats Make writes.
var Exts = []string{"docx", "xlsx", "pptx"}

// Refusals.
var (
	// ErrNoTable: a workbook is made from tables, and the text has none.
	ErrNoTable = errors.New("a spreadsheet is made from Markdown tables, and the text has none")
	// ErrFormat: not one of Exts.
	ErrFormat = errors.New("the format is docx, xlsx or pptx")
	// ErrTooLarge: the text is over MaxMarkdown.
	ErrTooLarge = errors.New("the text is too long for one document")
)

// MaxMarkdown bounds the text one document is made from.
const MaxMarkdown = 2 << 20

// Make writes the Markdown md as a file of the format ext, titled title
// (the document's properties, the first slide).
func Make(ext, title string, md []byte) ([]byte, error) {
	if len(md) > MaxMarkdown {
		return nil, ErrTooLarge
	}
	doc := parser.Parser().Parse(text.NewReader(md))
	switch ext {
	case "docx":
		return docx(title, doc, md)
	case "xlsx":
		return xlsx(title, doc, md)
	case "pptx":
		return pptx(title, doc, md)
	}
	return nil, ErrFormat
}

// parser reads Markdown as the Markdown viewer and the PDF export do
// (internal/typst): CommonMark with tables, strikethrough, task lists
// and bare links.
var parser = goldmark.New(goldmark.WithParser(mdtable.NewParser()), goldmark.WithExtensions(mdtable.Table, extension.Strikethrough, extension.TaskList, extension.Linkify))

// esc is text as XML character data: escaped, with the characters XML
// 1.0 may not hold (most control characters) left out.
// XMLText is s as XML character data, the characters XML forbids
// dropped: how every Office file Hearth writes holds text
// (internal/reports/docx too).
func XMLText(s string) string { return esc(s) }

func esc(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' || (r >= 0x20 && r <= 0xD7FF) || (r >= 0xE000 && r <= 0xFFFD) || r >= 0x10000 && r <= 0x10FFFF {
			return r
		}
		return -1
	}, s)
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// span is a run of text with its marks, as the three formats write it.
type span struct {
	text                 string
	bold, italic, strike bool
	code                 bool
	link                 string
	// br: a line break, not text.
	br bool
}

// spans are an inline node's runs, its marks carried down.
func spans(n ast.Node, src []byte) []span {
	var out []span
	var walk func(n ast.Node, s span)
	walk = func(n ast.Node, s span) {
		switch v := n.(type) {
		case *ast.Text:
			out = append(out, with(s, string(v.Segment.Value(src))))
			if v.HardLineBreak() {
				out = append(out, span{br: true})
			} else if v.SoftLineBreak() {
				out = append(out, with(s, " "))
			}
			return
		case *ast.String:
			out = append(out, with(s, string(v.Value)))
			return
		case *ast.CodeSpan:
			s.code = true
			out = append(out, with(s, plain(v, src)))
			return
		case *ast.Emphasis:
			if v.Level >= 2 {
				s.bold = true
			} else {
				s.italic = true
			}
		case *east.Strikethrough:
			s.strike = true
		case *ast.Link:
			s.link = string(v.Destination)
		case *ast.AutoLink:
			u := string(v.URL(src))
			if v.AutoLinkType == ast.AutoLinkEmail && !strings.HasPrefix(u, "mailto:") {
				u = "mailto:" + u
			}
			s.link = u
			out = append(out, with(s, string(v.Label(src))))
			return
		case *ast.Image:
			// Not fetched: its description stands in its place.
			s.italic = true
			out = append(out, with(s, "["+plain(v, src)+"]"))
			return
		case *ast.RawHTML:
			for i := 0; i < v.Segments.Len(); i++ {
				seg := v.Segments.At(i)
				out = append(out, with(s, string(seg.Value(src))))
			}
			return
		case *east.TaskCheckBox:
			if v.IsChecked {
				out = append(out, with(s, "☒ "))
			} else {
				out = append(out, with(s, "☐ "))
			}
			return
		}
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			walk(c, s)
		}
	}
	walk(n, span{})
	return merged(out)
}

func with(s span, t string) span { s.text = t; return s }

// merged joins neighbouring runs with the same marks: the parser cuts
// text at every character that might start markup (an em dash, a word
// a link could begin with), and each cut would be a run of its own in
// the file.
func merged(ss []span) []span {
	var out []span
	for _, s := range ss {
		if n := len(out); n > 0 && !s.br && !out[n-1].br && sameMarks(out[n-1], s) {
			out[n-1].text += s.text
			continue
		}
		out = append(out, s)
	}
	return out
}

func sameMarks(a, b span) bool {
	return a.bold == b.bold && a.italic == b.italic && a.strike == b.strike && a.code == b.code && a.link == b.link
}

// plain is a node's text without marks (a code span's, a picture's
// description, a table cell's).
func plain(n ast.Node, src []byte) string {
	var b strings.Builder
	var walk func(n ast.Node)
	walk = func(n ast.Node) {
		switch v := n.(type) {
		case *ast.Text:
			b.Write(v.Segment.Value(src))
			if v.SoftLineBreak() || v.HardLineBreak() {
				b.WriteByte(' ')
			}
			return
		case *ast.String:
			b.Write(v.Value)
			return
		case *ast.AutoLink:
			b.Write(v.Label(src))
			return
		}
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			walk(c)
		}
	}
	walk(n)
	return strings.TrimSpace(b.String())
}

// lines are a code block's lines as written.
func lines(n ast.Node, src []byte) []string {
	var out []string
	ls := n.Lines()
	for i := 0; i < ls.Len(); i++ {
		seg := ls.At(i)
		out = append(out, strings.TrimRight(string(seg.Value(src)), "\r\n"))
	}
	return out
}

// pack zips the parts, in order (the content types first, as Office
// writes them).
func pack(parts [][2]string) ([]byte, error) {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, p := range parts {
		w, err := z.Create(p[0])
		if err != nil {
			return nil, err
		}
		if _, err := w.Write([]byte(p[1])); err != nil {
			return nil, err
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

const xmlHead = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"

// core is the document's properties part, with its title.
func core(title string) string {
	return xmlHead + `<cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties" ` +
		`xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:dcterms="http://purl.org/dc/terms/" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">` +
		`<dc:title>` + esc(title) + `</dc:title><dc:creator>Hearth</dc:creator></cp:coreProperties>`
}

// rootRels are the package's relationships: the main part and the
// properties.
func rootRels(mainType, mainPart string) string {
	return xmlHead + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="` + mainType + `" Target="` + mainPart + `"/>` +
		`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties" Target="docProps/core.xml"/>` +
		`</Relationships>`
}

const officeDocRel = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument"
