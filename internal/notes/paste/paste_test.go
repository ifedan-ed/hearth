package paste_test

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"hearth/internal/notes/doc"
	"hearth/internal/notes/paste"
)

// The fixtures (testdata) are one table, seven columns by eight rows
// with line breaks and bold in its cells, in every shape a clipboard
// gives it: HTML as chat answers are copied (table.html), HTML as WebKit
// makes it from a native app's styled text, with no heading cells and a
// paragraph a line (table-paragraphs.html), tab-separated text whose
// cells run over lines (table.tsv), a Markdown pipe table
// (pipe-table.md), and each with a heading before and a nested list
// after (mixed.*). web/e2e/notes-paste.spec.ts pastes the same files
// into the editor.

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// all are the nodes of a type under blocks, in order.
func all(blocks []*doc.Node, kind string) []*doc.Node {
	var out []*doc.Node
	for _, b := range blocks {
		doc.Walk(b, func(n *doc.Node) {
			if n.Type == kind {
				out = append(out, n)
			}
		})
	}
	return out
}

func text(n *doc.Node) string { return doc.PlainText(n) }

// marked reports whether some text under n carries the mark.
func marked(n *doc.Node, mark string) bool {
	found := false
	doc.Walk(n, func(c *doc.Node) {
		for _, m := range c.Marks {
			found = found || m.Type == mark
		}
	})
	return found
}

// savesAsItself: the blocks, as a page, are written and read back the
// same, as the browser sends them (through JSON).
func savesAsItself(t *testing.T, name string, blocks []*doc.Node) []byte {
	t.Helper()
	b, err := json.Marshal(&doc.Node{Type: "doc", Content: blocks})
	if err != nil {
		t.Fatal(err)
	}
	var d doc.Node
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	s := doc.Read(nil).Save(&d, doc.SaveOptions{})
	if s.Refused != nil {
		t.Fatalf("%s: the save is refused", name)
	}
	again := doc.Read(s.Bytes)
	if !doc.SameDocument(again.Doc, &d) {
		t.Errorf("%s: the file does not read as what was pasted:\n%s", name, s.Bytes)
	}
	if s2 := again.Save(&d, doc.SaveOptions{}); s2.Refused != nil || !bytes.Equal(s2.Bytes, s.Bytes) {
		t.Errorf("%s: saved again, the file changed", name)
	}
	return s.Bytes
}

func TestTheTableInEveryClipboardShape(t *testing.T) {
	for _, c := range []struct {
		file, kind string
		html       bool
		// bold: the first column is bold (the shapes that can say so).
		bold bool
		// lines: the cells' line breaks are in the clipboard.
		lines bool
		mixed bool
	}{
		{file: "table.html", kind: paste.HTML, html: true, bold: true, lines: true},
		{file: "table-paragraphs.html", kind: paste.HTML, html: true, bold: true, lines: true},
		{file: "mixed.html", kind: paste.HTML, html: true, bold: true, lines: true, mixed: true},
		{file: "table.tsv", kind: paste.Table, lines: true},
		{file: "mixed.txt", kind: paste.Table, lines: true, mixed: true},
		{file: "pipe-table.md", kind: paste.Markdown, bold: true},
		{file: "mixed.md", kind: paste.Markdown, bold: true, mixed: true},
	} {
		t.Run(c.file, func(t *testing.T) {
			var r paste.Result
			if c.html {
				// The plain text beside the HTML is not what is read.
				r = paste.Convert(fixture(t, c.file), "ignored")
			} else {
				r = paste.Convert("", fixture(t, c.file))
			}
			if r.Kind != c.kind {
				t.Fatalf("kind %q, want %q", r.Kind, c.kind)
			}
			tables := all(r.Blocks, "table")
			if len(tables) != 1 {
				t.Fatalf("%d tables, want 1", len(tables))
			}
			rows := tables[0].Content
			if len(rows) != 8 {
				t.Fatalf("%d rows, want 8", len(rows))
			}
			for i, row := range rows {
				if len(row.Content) != 7 {
					t.Fatalf("row %d: %d cells, want 7", i, len(row.Content))
				}
				for _, cell := range row.Content {
					want := "tableCell"
					if i == 0 {
						want = "tableHeader"
					}
					if cell.Type != want {
						t.Errorf("row %d: a %s, want %s", i, cell.Type, want)
					}
					if len(cell.Content) != 1 || cell.Content[0].Type != "paragraph" {
						t.Errorf("row %d: a cell is not one paragraph", i)
					}
				}
			}
			if got := text(rows[0].Content[6]); got != "Schools, Feel & Markets" {
				t.Errorf("last heading %q", got)
			}
			first := rows[1].Content[0]
			if got := text(first); got != "Alder Creek / Pine Hollow, North" {
				t.Errorf("first cell %q", got)
			}
			if marked(first, "bold") != c.bold {
				t.Errorf("first cell bold: %v, want %v", marked(first, "bold"), c.bold)
			}
			second := text(rows[1].Content[1])
			if c.lines {
				if want := "~23k–33k.\nAlder Creek:\n~2 hrs to the capital.\nPine Hollow: remote, on the old highway."; second != want {
					t.Errorf("a cell of four lines reads %q", second)
				}
			} else if want := "~23k–33k. Alder Creek: ~2 hrs to the capital. Pine Hollow: remote, on the old highway."; second != want {
				t.Errorf("second cell %q", second)
			}
			// The last column's lines stay in the last column, the last
			// row's too.
			for i, start := range []string{"", "Good schools in Alder Creek", "B/B- schools", "Average-to-good", "Average school ratings", "Smaller coastal schools", "Lower-rated country schools", "Lower-rated schools"} {
				if i > 0 && !strings.HasPrefix(text(rows[i].Content[6]), start) {
					t.Errorf("row %d: last cell %q", i, text(rows[i].Content[6]))
				}
			}
			if got := text(rows[7].Content[6]); !strings.HasSuffix(got, "Night market: daily.") {
				t.Errorf("last cell %q", got)
			}
			if got := text(rows[7].Content[0]); got != "Hazel Bay, South" {
				t.Errorf("last row's first cell %q", got)
			}
			if c.mixed {
				// Before the table its heading (as text where the
				// clipboard was plain text), after it the list, three
				// levels deep.
				if got := text(r.Blocks[0]); !strings.Contains(got, "Seven towns compared") && !strings.Contains(got, "Side by side") {
					t.Errorf("first block %q", got)
				}
				lists := all(r.Blocks, "bulletList")
				if len(lists) != 3 {
					t.Fatalf("%d bullet lists, want 3 (one inside another, twice)", len(lists))
				}
				if got := text(lists[2]); got != "Paid by the month." {
					t.Errorf("the deepest item %q", got)
				}
				if len(lists[0].Content) != 2 || len(lists[1].Content) != 2 {
					t.Errorf("the list has %d items and its inner one %d, want 2 and 2", len(lists[0].Content), len(lists[1].Content))
				}
			}
			savesAsItself(t, c.file, r.Blocks)
		})
	}
}

// Markdown, construct by construct (CommonMark and GitHub's additions):
// what each becomes is the table in docs/notes-syntax/README.md,
// "Pasting".
func TestMarkdownConstructs(t *testing.T) {
	for _, c := range []struct {
		name, md string
		check    func(t *testing.T, b []*doc.Node)
	}{
		{"ATX headings", "# One\n\n## Two\n\n### Three ###\n", func(t *testing.T, b []*doc.Node) {
			h := all(b, "heading")
			if len(h) != 3 || text(h[0]) != "One" || text(h[2]) != "Three" {
				t.Errorf("%d headings", len(h))
			}
		}},
		{"setext headings", "One\n===\n\nTwo\n---\n", func(t *testing.T, b []*doc.Node) {
			h := all(b, "heading")
			if len(h) != 2 || text(h[0]) != "One" || text(h[1]) != "Two" {
				t.Errorf("%d headings", len(h))
			}
		}},
		{"bold, italic, strikethrough, code", "**bold** *italic* _also_ ~~gone~~ `code` ***both***\n", func(t *testing.T, b []*doc.Node) {
			for _, m := range []string{"bold", "italic", "strike", "code"} {
				if !marked(b[0], m) {
					t.Errorf("no %s", m)
				}
			}
			if got := text(b[0]); got != "bold italic also gone code both" {
				t.Errorf("text %q", got)
			}
		}},
		{"fenced code with its language", "```go\nfunc main() {}\n\tx := 1\n```\n\n~~~\nplain\n~~~\n", func(t *testing.T, b []*doc.Node) {
			cb := all(b, "codeBlock")
			if len(cb) != 2 || cb[0].Attrs["language"] != "go" || text(cb[0]) != "func main() {}\n\tx := 1" || text(cb[1]) != "plain" {
				t.Errorf("code blocks: %d", len(cb))
			}
		}},
		{"quotes", "> quoted\n> more\n>\n> > inner\n", func(t *testing.T, b []*doc.Node) {
			if q := all(b, "blockquote"); len(q) != 2 || !strings.Contains(text(q[0]), "quoted") || text(q[1]) != "inner" {
				t.Errorf("%d quotes", len(q))
			}
		}},
		{"lists, nested and numbered", "- one\n- two\n  - deep\n    1. first\n    2. second\n* star\n\n3. three\n4. four\n", func(t *testing.T, b []*doc.Node) {
			if n := len(all(b, "bulletList")); n < 2 {
				t.Errorf("%d bullet lists", n)
			}
			ol := all(b, "orderedList")
			if len(ol) != 2 || len(ol[0].Content) != 2 || text(ol[0].Content[1]) != "second" {
				t.Fatalf("%d numbered lists", len(ol))
			}
			if start, _ := ol[1].Attrs["start"].(int); start != 3 {
				if f, _ := ol[1].Attrs["start"].(float64); f != 3 {
					t.Errorf("the second numbered list starts at %v", ol[1].Attrs["start"])
				}
			}
		}},
		{"to-dos", "- [ ] open\n- [x] done\n  - [ ] inner\n", func(t *testing.T, b []*doc.Node) {
			items := all(b, "taskItem")
			if len(items) != 3 || items[0].Attrs["checked"] != false || items[1].Attrs["checked"] != true {
				t.Errorf("%d to-dos", len(items))
			}
		}},
		{"links and bare addresses", "[text](https://example.org/a) <https://example.org/b> https://example.org/c\n", func(t *testing.T, b []*doc.Node) {
			var hrefs []string
			doc.Walk(b[0], func(n *doc.Node) {
				for _, m := range n.Marks {
					if h, _ := m.Attrs["href"].(string); m.Type == "link" && (len(hrefs) == 0 || hrefs[len(hrefs)-1] != h) {
						hrefs = append(hrefs, h)
					}
				}
			})
			if strings.Join(hrefs, " ") != "https://example.org/a https://example.org/b https://example.org/c" {
				t.Errorf("links %q", hrefs)
			}
		}},
		{"pictures", "![A picture](https://example.org/p.png)\n", func(t *testing.T, b []*doc.Node) {
			if im := all(b, "image"); len(im) != 1 || im[0].Attrs["src"] != "https://example.org/p.png" || im[0].Attrs["alt"] != "A picture" {
				t.Errorf("%d pictures", len(im))
			}
		}},
		{"tables: alignment, marks, breaks, escaped pipes", "| Left | Centre | Right |\n| :--- | :---: | ---: |\n| **b** and *i* | one<br>two | a \\| b |\n| `code` | [l](https://example.org) | ~~s~~ |\n", func(t *testing.T, b []*doc.Node) {
			tb := all(b, "table")
			if len(tb) != 1 || len(tb[0].Content) != 3 {
				t.Fatalf("%d tables", len(tb))
			}
			r := tb[0].Content[1].Content
			if !marked(r[0], "bold") || !marked(r[0], "italic") || text(r[1]) != "one\ntwo" || text(r[2]) != "a | b" {
				t.Errorf("cells %q %q %q", text(r[0]), text(r[1]), text(r[2]))
			}
			r = tb[0].Content[2].Content
			if !marked(r[0], "code") || !marked(r[1], "link") || !marked(r[2], "strike") {
				t.Errorf("marks in cells are lost")
			}
		}},
		{"rules", "above\n\n---\n\n***\n\nbelow\n", func(t *testing.T, b []*doc.Node) {
			if n := len(all(b, "horizontalRule")); n != 2 {
				t.Errorf("%d rules", n)
			}
		}},
		{"line breaks: two spaces, a backslash, a line's end", "**one**  \ntwo\\\nthree\nfour\n", func(t *testing.T, b []*doc.Node) {
			if len(b) != 1 || len(all(b, "hardBreak")) != 3 || text(b[0]) != "one\ntwo\nthree\nfour" {
				t.Errorf("%d blocks, %d breaks, %q", len(b), len(all(b, "hardBreak")), text(b[0]))
			}
		}},
		{"footnotes stay as written", "A claim.[^1]\n\n## Heading\n\n[^1]: The source.\n", func(t *testing.T, b []*doc.Node) {
			if len(all(b, "markdownInline")) != 1 || len(all(b, "markdown")) != 1 || len(all(b, "heading")) != 1 {
				t.Errorf("a footnote is not kept as its source")
			}
		}},
		{"marks alone in one line", "Call **now**.", func(t *testing.T, b []*doc.Node) {
			if len(b) != 1 || b[0].Type != "paragraph" || !marked(b[0], "bold") {
				t.Errorf("not one paragraph with bold")
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := paste.Convert("", c.md)
			if r.Kind != paste.Markdown {
				t.Fatalf("kind %q, want markdown", r.Kind)
			}
			c.check(t, r.Blocks)
			savesAsItself(t, c.name, r.Blocks)
		})
	}
}

// Ordinary text is pasted as typed: nothing in it is Markdown.
func TestProseIsLeftAlone(t *testing.T) {
	for _, s := range []string{
		"Hello there.",
		"Dear Ada,\n\nThanks for the notes. See you at 10.30 on Friday.\n\nKind regards,\nDaniel",
		"The file is my_notes_final.txt and 5 > 3, as C# shows.",
		"Prices: $5 to $10 (about 50% off) & more; ask at desk #4.",
		"Line one\nLine two\nLine three",
		"\tindented with a tab\n\tand again",
		"if x < y:\n    return x",
		"",
		"   \n\n",
	} {
		if r := paste.Convert("", s); r.Kind != paste.Plain || len(r.Blocks) != 0 {
			t.Errorf("%q: read as %q", s, r.Kind)
		}
	}
	// HTML with structure and no table is the editor's to read.
	if r := paste.Convert("<p>Some <strong>bold</strong> text</p>", "Some bold text"); r.Kind != paste.Plain {
		t.Errorf("HTML without a table: %q", r.Kind)
	}
	// HTML that only wraps text does not hide the Markdown in it.
	if r := paste.Convert(`<meta charset="utf-8"><span style="color: #000">`+"# Title</span>", "# Title\n\n- one\n- two\n"); r.Kind != paste.Markdown || len(all(r.Blocks, "heading")) != 1 {
		t.Errorf("Markdown under a wrapper of HTML: %q", r.Kind)
	}
}

func TestTabSeparatedRows(t *testing.T) {
	for _, c := range []struct {
		name, in string
		rows     [][]string
		// around: the text of the blocks before and after the table.
		around string
	}{
		{"plain rows", "Name\tAge\nAda\t36\nGrace\t45\n", [][]string{{"Name", "Age"}, {"Ada", "36"}, {"Grace", "45"}}, ""},
		{"a break inside a middle cell", "A\tB\tC\n1\ttwo\nlines\t3\n4\t5\t6\n", [][]string{{"A", "B", "C"}, {"1", "two\nlines", "3"}, {"4", "5", "6"}}, ""},
		{"a break inside the last cell", "A\tB\n1\ttwo\nlines\n3\t4\n", [][]string{{"A", "B"}, {"1", "two\nlines"}, {"3", "4"}}, ""},
		{"a short row", "A\tB\tC\n1\t2\n4\t5\t6\n", [][]string{{"A", "B", "C"}, {"1", "2", ""}, {"4", "5", "6"}}, ""},
		{"text around it", "Before\n\nA\tB\n1\t2\n\nAfter\n", [][]string{{"A", "B"}, {"1", "2"}}, "Before|After"},
		{"CRLF", "A\tB\r\n1\t2\r\n", [][]string{{"A", "B"}, {"1", "2"}}, ""},
	} {
		r := paste.Convert("", c.in)
		tb := all(r.Blocks, "table")
		if r.Kind != paste.Table || len(tb) != 1 {
			t.Errorf("%s: kind %q, %d tables", c.name, r.Kind, len(tb))
			continue
		}
		var got [][]string
		for _, row := range tb[0].Content {
			var cells []string
			for _, cell := range row.Content {
				cells = append(cells, text(cell))
			}
			got = append(got, cells)
		}
		a, _ := json.Marshal(got)
		b, _ := json.Marshal(c.rows)
		if !bytes.Equal(a, b) {
			t.Errorf("%s: rows %s, want %s", c.name, a, b)
		}
		var around []string
		for _, bl := range r.Blocks {
			if bl.Type != "table" {
				around = append(around, text(bl))
			}
		}
		if strings.Join(around, "|") != c.around {
			t.Errorf("%s: around the table %q", c.name, around)
		}
		savesAsItself(t, c.name, r.Blocks)
	}
	// Not tables: one line, lines that only start with a tab, tabs in code.
	for _, s := range []string{"one\ttwo", "\tone\n\ttwo\n\tthree", "x:\n\ty\tz"} {
		if r := paste.Convert("", s); r.Kind == paste.Table {
			t.Errorf("%q is read as a table", s)
		}
	}
	if r := paste.Convert("", "```\na\tb\nc\td\n```\n"); r.Kind != paste.Markdown || len(all(r.Blocks, "table")) != 0 || len(all(r.Blocks, "codeBlock")) != 1 {
		t.Errorf("tabs inside a code fence: %q", r.Kind)
	}
}

func TestBulletSigns(t *testing.T) {
	r := paste.Convert("", "Shopping\n• milk\n• eggs\n\t◦ brown\n\t◦ white\n\t\t▪ small\n• bread\n")
	lists := all(r.Blocks, "bulletList")
	if r.Kind != paste.Markdown || len(lists) != 3 || len(lists[0].Content) != 3 || len(lists[1].Content) != 2 || text(lists[2]) != "small" {
		t.Fatalf("indented bullets: kind %q, %d lists", r.Kind, len(lists))
	}
	// No indents: the signs say how deep.
	r = paste.Convert("", "• one\n◦ inner\n◦ inner too\n• two\n")
	lists = all(r.Blocks, "bulletList")
	if len(lists) != 2 || len(lists[0].Content) != 2 || len(lists[1].Content) != 2 {
		t.Fatalf("bullets by sign: %d lists", len(lists))
	}
	savesAsItself(t, "bullets", r.Blocks)
}

// A copied table with more than text in its cells (a list, a heading, a
// quote, a table) is still a table: such cells become lines.
func TestHTMLCellsOfBlocks(t *testing.T) {
	src := `<table><tr><td>Plan</td><td>Steps</td></tr>
<tr><td><h3>Week one</h3><p>Start <em>slowly</em>.</p></td><td><ul><li>Walk<ul><li>20 minutes</li></ul></li><li>Rest</li></ul><ol><li>Eat</li><li>Sleep</li></ol></td></tr>
<tr><td><blockquote>Keep going.</blockquote></td><td><table><tr><td>a</td><td>b</td></tr><tr><td>c</td><td>d</td></tr></table></td></tr></table>`
	r := paste.Convert(src, "")
	tb := all(r.Blocks, "table")
	if r.Kind != paste.HTML || len(tb) != 1 || len(tb[0].Content) != 3 {
		t.Fatalf("kind %q, %d tables", r.Kind, len(tb))
	}
	if tb[0].Content[0].Content[0].Type != "tableHeader" {
		t.Errorf("the first row is not the heading row")
	}
	cells := func(i int) []string {
		var out []string
		for _, c := range tb[0].Content[i].Content {
			out = append(out, text(c))
		}
		return out
	}
	want := [][]string{{"Plan", "Steps"}, {"Week one\nStart slowly.", "• Walk\n◦ 20 minutes\n• Rest\n1. Eat\n2. Sleep"}, {"Keep going.", "a · b\nc · d"}}
	for i, w := range want {
		if got := cells(i); strings.Join(got, "|") != strings.Join(w, "|") {
			t.Errorf("row %d: %q, want %q", i, got, w)
		}
	}
	if !marked(tb[0].Content[1].Content[0], "bold") || !marked(tb[0].Content[1].Content[0], "italic") {
		t.Errorf("the heading is not bold, or the italic is lost")
	}
	savesAsItself(t, "cells of blocks", r.Blocks)
}

// TestAlignedTables: a table's column alignment survives a paste, from a
// Markdown pipe table's colons, from HTML cells aligned by attribute (as
// GitHub draws one) and from HTML cells aligned by style (as chat
// answers draw one): every cell carries its column's, and the page saves
// the colons.
func TestAlignedTables(t *testing.T) {
	for name, clip := range map[string][2]string{
		"markdown": {"", "| A | B | C | D |\n| :--- | :---: | ---: | --- |\n| 1 | 2 | 3 | 4 |\n"},
		"html align": {`<table><thead><tr><th align="left">A</th><th align="center">B</th><th align="right">C</th><th>D</th></tr></thead>` +
			`<tbody><tr><td align="left">1</td><td align="center">2</td><td align="right">3</td><td>4</td></tr></tbody></table>`, "A\tB\tC\tD\n1\t2\t3\t4"},
		"html style": {`<table><thead><tr><th style="text-align: left">A</th><th style="text-align:center">B</th><th style="color: red; text-align: right;">C</th><th>D</th></tr></thead>` +
			`<tbody><tr><td style="text-align: left">1</td><td style="text-align:center">2</td><td style="text-align: right">3</td><td>4</td></tr></tbody></table>`, "A\tB\tC\tD\n1\t2\t3\t4"},
	} {
		t.Run(name, func(t *testing.T) {
			r := paste.Convert(clip[0], clip[1])
			tables := all(r.Blocks, "table")
			if len(tables) != 1 {
				t.Fatalf("%s: %d tables", r.Kind, len(tables))
			}
			want := []string{"left", "center", "right", ""}
			for _, row := range tables[0].Content {
				for j, c := range row.Content {
					got, _ := c.Attrs["align"].(string)
					if got != want[j] {
						t.Fatalf("column %d aligned %q, want %q", j, got, want[j])
					}
				}
			}
			md := doc.Markdown(&doc.Node{Type: "doc", Content: r.Blocks})
			if !strings.Contains(md, "| :--- | :---: | ---: | --- |") {
				t.Fatalf("saved without the colons:\n%s", md)
			}
		})
	}
}
