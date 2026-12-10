// Package paste turns what a person pastes into a page (the clipboard's
// HTML and its plain text) into the page's blocks, when the clipboard
// holds more than plain words: a table copied from a chat answer, a
// spreadsheet or a web page; Markdown text; tab-separated rows; lines
// behind bullet signs.
//
// It is one place for every editor of a page (the web's, the native
// apps'), so a paste reads the same wherever it is made, and it reads
// Markdown with the page file's own reader (internal/notes/doc), so what
// a paste makes is exactly what the same text would be as a page's file:
// it always saves. The rules are written down for people in
// docs/notes-syntax/README.md, "Pasting".
//
// Nothing here stores anything: pictures in pasted HTML are left out
// (their alt text stays), as they are when the editor reads HTML itself.
package paste

import (
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"hearth/internal/notes/convert"
	"hearth/internal/notes/doc"
)

// The kinds of paste Convert answers.
const (
	// Plain: nothing to convert; the editor pastes the clipboard as it
	// always has (the text as typed, or its own reading of the HTML).
	Plain = ""
	// HTML: the clipboard's HTML held a table and was converted whole.
	HTML = "html"
	// Markdown: the plain text was Markdown.
	Markdown = "markdown"
	// Table: the plain text held tab-separated rows (with or without
	// Markdown around them).
	Table = "table"
)

// Result is a paste as blocks of a page.
type Result struct {
	Kind   string
	Blocks []*doc.Node
}

// Convert reads a clipboard: its HTML (may be empty) and its plain text.
//
//  1. HTML with a table in it is converted whole (headings, lists and
//     text around the table too), the table's first row its headings,
//     each cell's line breaks, paragraphs and lists kept as lines of the
//     cell.
//  2. Otherwise the plain text is read (when the HTML is only a wrapper
//     around text, or there is none): tab-separated rows become tables,
//     lines behind bullet signs become lists, and the rest is read as
//     Markdown.
//  3. Text in which the Markdown reader finds nothing but paragraphs of
//     words is Plain: ordinary prose is pasted as typed.
func Convert(htmlSrc, text string) Result {
	if htmlSrc != "" {
		root, err := html.Parse(strings.NewReader(htmlSrc))
		if err == nil && has(root, atom.Table) {
			if r, ok := fromHTML(root); ok {
				return r
			}
		}
		if err == nil && structured(root) {
			// Real HTML with no table: the editor reads it itself.
			return Result{}
		}
	}
	return fromText(text)
}

// fromHTML converts HTML that holds a table.
func fromHTML(root *html.Node) (Result, bool) {
	flattenCells(root)
	res, err := convert.Node(root, convert.Options{})
	if err != nil || res.Doc == nil {
		return Result{}, false
	}
	blocks := trimmed(res.Doc.Content)
	tables := 0
	for _, b := range blocks {
		doc.Walk(b, func(n *doc.Node) {
			if n.Type == "table" {
				tables++
				singleBreaks(n)
			}
		})
	}
	// No table came out (one the converter could not write, such as a
	// table with a rule inside): the editor's own reading is no worse.
	if tables == 0 || !saves(blocks) {
		return Result{}, false
	}
	return Result{Kind: HTML, Blocks: blocks}, true
}

// singleBreaks leaves one line break where a cell had several in a row
// (a cell of paragraphs arrives with two between each), none at a cell's
// ends, and no spaces beside a break.
func singleBreaks(table *doc.Node) {
	doc.Walk(table, func(n *doc.Node) {
		if n.Type != "paragraph" {
			return
		}
		var out []*doc.Node
		atStart := func() bool { return len(out) == 0 || out[len(out)-1].Type == "hardBreak" }
		for _, c := range n.Content {
			switch {
			case c.Type == "hardBreak":
				if k := len(out) - 1; k >= 0 && out[k].Type == "text" {
					if out[k].Text = strings.TrimRight(out[k].Text, " "); out[k].Text == "" {
						out = out[:k]
					}
				}
				if atStart() {
					continue
				}
			case c.Type == "text" && atStart():
				if c.Text = strings.TrimLeft(c.Text, " "); c.Text == "" {
					continue
				}
			}
			out = append(out, c)
		}
		for len(out) > 0 && out[len(out)-1].Type == "hardBreak" {
			out = out[:len(out)-1]
		}
		n.Content = out
	})
}

// has reports whether the tree holds an element.
func has(n *html.Node, a atom.Atom) bool {
	if n.Type == html.ElementNode && n.DataAtom == a {
		return true
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if has(c, a) {
			return true
		}
	}
	return false
}

// structural are the elements that make HTML more than a wrapper around
// text: with any of them the HTML is what was copied, and its plain text
// is not read as Markdown.
var structural = map[atom.Atom]bool{
	atom.H1: true, atom.H2: true, atom.H3: true, atom.H4: true, atom.H5: true, atom.H6: true,
	atom.Ul: true, atom.Ol: true, atom.Li: true, atom.Blockquote: true, atom.Pre: true, atom.Code: true,
	atom.A: true, atom.Strong: true, atom.B: true, atom.Em: true, atom.I: true, atom.U: true, atom.S: true,
	atom.Del: true, atom.Mark: true, atom.Img: true, atom.Hr: true, atom.Table: true,
}

// structured reports whether HTML holds any structural element.
func structured(n *html.Node) bool {
	if n.Type == html.ElementNode && structural[n.DataAtom] {
		return true
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if structured(c) {
			return true
		}
	}
	return false
}

// fromText converts plain text.
func fromText(text string) Result {
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text)
	if strings.TrimSpace(text) == "" {
		return Result{}
	}
	var blocks []*doc.Node
	tables := 0
	marked := false
	for _, s := range segments(strings.Split(text, "\n")) {
		if s.rows != nil {
			blocks = append(blocks, table(s.rows))
			tables++
			continue
		}
		md, listed := bullets(s.text)
		got := trimmed(doc.ParsePasted([]byte(md)).Content)
		marked = marked || listed || isMarkdown(got, fenced(md))
		blocks = append(blocks, got...)
	}
	switch {
	case tables == 0 && !marked, !saves(blocks):
		return Result{}
	case tables > 0:
		return Result{Kind: Table, Blocks: blocks}
	}
	return Result{Kind: Markdown, Blocks: blocks}
}

// isMarkdown reports whether the reader found Markdown in the text:
// any block that is not a paragraph, or any mark on a paragraph's text.
// Not Markdown, so pasted as typed: paragraphs of plain words; what the
// reader only keeps as source (a line of HTML or of code that happens
// to look like a tag, math, a comment); and lines that are code only
// because they are indented (text copied with its indents), which count
// when the text has a code fence (fenced) and not otherwise.
func isMarkdown(blocks []*doc.Node, fenced bool) bool {
	found := false
	for _, b := range blocks {
		doc.Walk(b, func(n *doc.Node) {
			switch n.Type {
			case "doc", "paragraph", "hardBreak", "markdown", "markdownInline":
			case "codeBlock":
				found = found || fenced
			case "text":
				found = found || len(n.Marks) > 0
			default:
				found = true
			}
		})
	}
	return found
}

// fenced reports whether a line of the text opens a code fence.
func fenced(text string) bool {
	for _, l := range strings.Split(text, "\n") {
		if fenceOf(strings.TrimLeft(l, " ")) != "" {
			return true
		}
	}
	return false
}

// trimmed is blocks without empty paragraphs at either end (a reader's
// answer to nothing, or to blank lines).
func trimmed(blocks []*doc.Node) []*doc.Node {
	empty := func(n *doc.Node) bool { return n.Type == "paragraph" && len(n.Content) == 0 }
	for len(blocks) > 0 && empty(blocks[0]) {
		blocks = blocks[1:]
	}
	for len(blocks) > 0 && empty(blocks[len(blocks)-1]) {
		blocks = blocks[:len(blocks)-1]
	}
	return blocks
}

// saves reports whether the blocks, as a page, are written to a file
// that reads as them: only then are they handed to an editor, which
// could not save anything else (doc.ErrNotExact).
func saves(blocks []*doc.Node) bool {
	if len(blocks) == 0 {
		return false
	}
	s := doc.Read(nil).Save(&doc.Node{Type: "doc", Content: blocks}, doc.SaveOptions{})
	return s.Refused == nil
}
