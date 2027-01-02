package typst

// Markdown to Typst: how a Markdown file in Files becomes a PDF (its
// Export PDF). The file is parsed as the Markdown viewer reads it
// (CommonMark with tables, strikethrough, task lists and bare links) and
// written out as Typst markup under a fixed page style, then compiled as
// any document is, in the same confined job. Pictures the file names are
// read from its folder through the same Source, so a Markdown file can
// use only what its reader may read.
//
// Every piece of the file's text is written as data, never as markup:
// text goes through escape (every character Typst would read as syntax
// is escaped), code and link targets through Typst strings, and an
// expression within a line ends with ";", or Typst would take the text
// right after it for its arguments or a field of it. So nothing
// in a Markdown file can run Typst code, and the compile's own limits
// bound it besides.

import (
	"bufio"
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	east "github.com/yuin/goldmark/extension/ast"
	rhtml "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"

	"hearth/internal/mdtable"
)

// lineNumber is a number and a full stop opening a text. Escaped
// wherever a text begins: at the start of a line, a list item or a
// heading it would begin a numbered list.
var lineNumber = regexp.MustCompile(`^(\s*\d+)\.`)

var markdownParser = goldmark.New(goldmark.WithParser(mdtable.NewParser()), goldmark.WithExtensions(mdtable.Table, extension.Strikethrough, extension.TaskList, extension.Linkify))

// markdownStyle is the page every Markdown export is set on: A4, the
// bundled serif for text, Inter for headings, quiet code blocks.
const markdownStyle = `#set page(paper: "a4", margin: (x: 2.3cm, y: 2.4cm), numbering: "1")
#set text(font: "Libertinus Serif", size: 11pt)
#set par(justify: true, leading: 0.66em, spacing: 1.15em)
#show heading: set text(font: "Inter", weight: "semibold")
#show heading.where(level: 1): set text(size: 18pt)
#show heading.where(level: 2): set text(size: 14pt)
#show heading.where(level: 3): set text(size: 12pt)
#show raw: set text(font: "DejaVu Sans Mono", size: 9pt)
#show raw.where(block: true): block.with(fill: luma(246), inset: 9pt, radius: 3pt, width: 100%)
#show link: set text(fill: rgb("#1f5fbf"))
#show quote.where(block: true): it => block(inset: (left: 12pt), stroke: (left: 2pt + luma(200)), it.body)
#set table(stroke: 0.5pt + luma(190), inset: 6pt)
#set image(width: auto)
`

// MarkdownToTypst writes Markdown source as a Typst document. image
// resolves a picture's reference to a path inside the folder ("" leaves
// the picture out and says so, with its description: one that is missing,
// outside the folder or on the web, which the compile could never fetch).
func MarkdownToTypst(src []byte, image func(ref string) string) string {
	doc := markdownParser.Parser().Parse(text.NewReader(src))
	w := &mdWriter{src: src, image: image}
	w.b.WriteString(markdownStyle)
	w.b.WriteString("\n")
	w.blocks(doc)
	return w.b.String()
}

type mdWriter struct {
	b     strings.Builder
	src   []byte
	image func(string) string
	// depth is how many inline pieces stand around the one being written.
	depth int
}

// maxInline is how deep emphasis and links are written inside each other:
// goldmark has no limit, and writing them calls itself for each level, so
// one line of a few megabytes used up the stack, which ends the server.
const maxInline = 32

// escape makes text plain Typst text: every character with a meaning in
// markup is escaped.
func escape(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '\\', '#', '$', '*', '_', '`', '<', '>', '@', '=', '-', '+', '/', '[', ']', '~':
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// unescape is Markdown text as it reads: its backslash escapes and
// character references ("\*", "&amp;") stand for their characters. The
// parser leaves them in; its own HTML writer resolves them, so that does it
// here, and its HTML is read back.
func unescape(src []byte) string {
	var b strings.Builder
	w := bufio.NewWriter(&b)
	rhtml.DefaultWriter.Write(w, src)
	_ = w.Flush()
	return html.UnescapeString(b.String())
}

// str is s as a Typst string literal: the quote, the backslash and control
// characters escaped as Typst writes them, everything else as it is.
func str(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case unicode.IsControl(r):
			fmt.Fprintf(&b, `\u{%x}`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func (w *mdWriter) blocks(n ast.Node) {
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		w.block(c)
	}
}

func (w *mdWriter) block(n ast.Node) {
	switch n := n.(type) {
	case *ast.Heading:
		w.b.WriteString("#heading(level: " + strconv.Itoa(n.Level) + ")[")
		w.inlines(n)
		w.b.WriteString("]\n\n")
	case *ast.Paragraph, *ast.TextBlock:
		w.inlines(n)
		w.b.WriteString("\n\n")
	case *ast.ThematicBreak:
		w.b.WriteString("#line(length: 100%, stroke: 0.5pt + luma(180))\n\n")
	case *ast.FencedCodeBlock:
		w.code(n.Lines(), string(n.Language(w.src)))
	case *ast.CodeBlock:
		w.code(n.Lines(), "")
	case *ast.Blockquote:
		w.b.WriteString("#quote(block: true)[\n")
		w.blocks(n)
		w.b.WriteString("]\n\n")
	case *ast.List:
		w.list(n, 0)
		w.b.WriteString("\n")
	case *east.Table:
		w.table(n)
	case *ast.HTMLBlock:
		// Raw HTML is shown as the text it is, never interpreted.
		w.code(n.Lines(), "html")
	default:
		w.blocks(n)
	}
}

func (w *mdWriter) code(lines *text.Segments, lang string) {
	var b strings.Builder
	for i := 0; i < lines.Len(); i++ {
		s := lines.At(i)
		b.Write(s.Value(w.src))
	}
	fmt.Fprintf(&w.b, "#raw(block: true, lang: %s, %s)\n\n", str(strings.Fields(lang + " none")[0]), str(strings.TrimRight(b.String(), "\n")))
}

func (w *mdWriter) list(l *ast.List, depth int) {
	pad := strings.Repeat("  ", depth)
	start := l.Start
	for it := l.FirstChild(); it != nil; it = it.NextSibling() {
		marker := "- "
		if l.IsOrdered() {
			marker = strconv.Itoa(start) + ". "
			start++
		}
		w.b.WriteString(pad + marker)
		first := true
		for c := it.FirstChild(); c != nil; c = c.NextSibling() {
			switch c := c.(type) {
			case *ast.List:
				w.b.WriteString("\n")
				w.list(c, depth+1)
				first = false
			case *ast.Paragraph, *ast.TextBlock:
				if !first {
					w.b.WriteString("\n" + pad + "  ")
				}
				w.inlines(c)
				first = false
			default:
				w.b.WriteString("\n")
				w.block(c)
			}
		}
		w.b.WriteString("\n")
	}
}

func (w *mdWriter) table(t *east.Table) {
	cols := len(t.Alignments)
	if cols == 0 {
		return
	}
	align := make([]string, cols)
	for i, a := range t.Alignments {
		align[i] = map[east.Alignment]string{east.AlignLeft: "left", east.AlignRight: "right", east.AlignCenter: "center"}[a]
		if align[i] == "" {
			align[i] = "left"
		}
	}
	fmt.Fprintf(&w.b, "#table(columns: %d, align: (%s,),\n", cols, strings.Join(align, ", "))
	for row := t.FirstChild(); row != nil; row = row.NextSibling() {
		_, head := row.(*east.TableHeader)
		if head {
			w.b.WriteString("  table.header(")
		} else {
			w.b.WriteString("  ")
		}
		for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
			if head {
				w.b.WriteString("[*")
				w.inlines(cell)
				w.b.WriteString("*], ")
			} else {
				w.b.WriteString("[")
				w.inlines(cell)
				w.b.WriteString("], ")
			}
		}
		if head {
			w.b.WriteString("),")
		}
		w.b.WriteString("\n")
	}
	w.b.WriteString(")\n\n")
}

func (w *mdWriter) inlines(n ast.Node) {
	w.depth++
	defer func() { w.depth-- }()
	if w.depth > maxInline {
		w.innermost(n)
		return
	}
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		w.inline(c)
	}
}

// innermost writes the words inside n without the emphasis and links around
// them, and without calling itself.
func (w *mdWriter) innermost(n ast.Node) {
	for c := n.FirstChild(); c != nil; {
		if in := c.FirstChild(); in != nil {
			c = in
			continue
		}
		w.inline(c)
		for c.NextSibling() == nil {
			if c = c.Parent(); c == n {
				return
			}
		}
		c = c.NextSibling()
	}
}

func (w *mdWriter) inline(n ast.Node) {
	switch n := n.(type) {
	case *ast.Text:
		t := escape(unescape(n.Segment.Value(w.src)))
		w.b.WriteString(lineNumber.ReplaceAllString(t, `$1\.`))
		// On one line: the next one would stand outside a list item.
		switch {
		case n.HardLineBreak():
			w.b.WriteString(" \\ ")
		case n.SoftLineBreak():
			w.b.WriteString(" ")
		}
	case *ast.String:
		w.b.WriteString(escape(string(n.Value)))
	case *ast.CodeSpan:
		var b strings.Builder
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			if t, ok := c.(*ast.Text); ok {
				b.Write(t.Segment.Value(w.src))
			}
		}
		w.b.WriteString("#raw(" + str(b.String()) + ");")
	case *ast.Emphasis:
		f := "emph"
		if n.Level >= 2 {
			f = "strong"
		}
		w.b.WriteString("#" + f + "[")
		w.inlines(n)
		w.b.WriteString("];")
	case *east.Strikethrough:
		w.b.WriteString("#strike[")
		w.inlines(n)
		w.b.WriteString("];")
	case *east.TaskCheckBox:
		if n.IsChecked {
			w.b.WriteString("☑ ")
		} else {
			w.b.WriteString("☐ ")
		}
	case *ast.Link:
		w.link(unescape(n.Destination), func() { w.inlines(n) })
	case *ast.AutoLink:
		u := string(n.URL(w.src))
		w.link(u, func() { w.b.WriteString(escape(string(n.Label(w.src)))) })
	case *ast.Image:
		p := ""
		if w.image != nil {
			p = w.image(unescape(n.Destination))
		}
		if p == "" {
			w.b.WriteString("[Picture left out")
			if n.HasChildren() {
				w.b.WriteString(": ")
				w.inlines(n)
			}
			w.b.WriteString("]")
			return
		}
		w.b.WriteString("#box(image(" + str("/"+p) + ", width: 100%));")
	case *ast.RawHTML:
		for i := 0; i < n.Segments.Len(); i++ {
			s := n.Segments.At(i)
			w.b.WriteString(escape(string(s.Value(w.src))))
		}
	default:
		w.inlines(n)
	}
}

// link writes a link to the web or mail; anything else (a file in Files,
// a page anchor, a script address) is written as its text only.
func (w *mdWriter) link(dest string, label func()) {
	low := strings.ToLower(dest)
	if strings.HasPrefix(low, "https://") || strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "mailto:") {
		w.b.WriteString("#link(" + str(dest) + ")[")
		label()
		w.b.WriteString("];")
		return
	}
	label()
}
