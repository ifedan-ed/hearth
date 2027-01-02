package doc_test

// What an editor can hold beyond what a file can say (docs/notes-syntax,
// "Tables"): tables pasted from other programs and edited in the editor
// have cells of several paragraphs, lists in cells, cells spanning
// columns and no heading row. Each is saved as what the file can say and
// reads back as saved; none is refused (a paste of a table from a chat
// answer on a phone was, 2026-12-08).

import (
	"bytes"
	"strings"
	"testing"

	"hearth/internal/notes/doc"
)

// Builders of documents as the editor sends them.
func nd(t string, kids ...*doc.Node) *doc.Node { return &doc.Node{Type: t, Content: kids} }
func tx(s string, marks ...string) *doc.Node {
	n := &doc.Node{Type: "text", Text: s}
	for _, m := range marks {
		n.Marks = append(n.Marks, doc.Mark{Type: m})
	}
	return n
}
func para(kids ...*doc.Node) *doc.Node { return nd("paragraph", kids...) }
func br() *doc.Node                    { return nd("hardBreak") }
func cell(kind string, kids ...*doc.Node) *doc.Node {
	return &doc.Node{Type: kind, Attrs: map[string]any{"colspan": 1, "rowspan": 1, "colwidth": nil}, Content: kids}
}
func td(kids ...*doc.Node) *doc.Node  { return cell("tableCell", kids...) }
func th(kids ...*doc.Node) *doc.Node  { return cell("tableHeader", kids...) }
func row(kids ...*doc.Node) *doc.Node { return nd("tableRow", kids...) }
func li(kids ...*doc.Node) *doc.Node  { return nd("listItem", kids...) }

func TestEditorShapesSave(t *testing.T) {
	head := row(th(para(tx("A"))), th(para(tx("B"))))
	cases := map[string][]*doc.Node{
		"tsv paragraphs":       {para(tx("Town\tSize\tRent")), para(tx("Alder Creek\t~23k–33k. ~2 hrs to the capital.")), para(tx("Pine Hollow: remote.\t~$300k–$350k+, plus $90k\t~$260k"))},
		"leading tab":          {para(tx("• item")), para(tx("\t◦ sub item")), para(tx("\t\t▪ deep"))},
		"leading spaces":       {para(tx("    four spaces"))},
		"inner tab":            {para(tx("a\tb"))},
		"table basic":          {nd("table", head, row(td(para(tx("Alder Creek", "bold"))), td(para(tx("one"), br(), tx("two")))))},
		"table no header":      {nd("table", row(td(para(tx("a"))), td(para(tx("b")))), row(td(para(tx("c"))), td(para(tx("d")))))},
		"table header only":    {nd("table", head)},
		"cell list":            {nd("table", head, row(td(nd("bulletList", li(para(tx("x"))), li(para(tx("y"))))), td(para(tx("b")))))},
		"cell two paragraphs":  {nd("table", head, row(td(para(tx("x")), para(tx("y"))), td(para(tx("b")))))},
		"cell empty":           {nd("table", head, row(td(para()), td(para(tx("b")))))},
		"cell empty between":   {nd("table", head, row(td(para(tx("x")), para(), para(tx("y"))), td(para(tx("b")))))},
		"cell heading":         {nd("table", head, row(td(&doc.Node{Type: "heading", Attrs: map[string]any{"level": 3}, Content: []*doc.Node{tx("x")}}), td(para(tx("b")))))},
		"cell trailing break":  {nd("table", head, row(td(para(tx("x"), br())), td(para(tx("b")))))},
		"cell leading break":   {nd("table", head, row(td(para(br(), tx("x"))), td(para(tx("b")))))},
		"cell only break":      {nd("table", head, row(td(para(br())), td(para(tx("b")))))},
		"cell double break":    {nd("table", head, row(td(para(tx("x"), br(), br(), tx("y"))), td(para(tx("b")))))},
		"cell bold over break": {nd("table", head, row(td(para(tx("x", "bold"), br(), tx("y", "bold"))), td(para(tx("b")))))},
		"cell bold then text":  {nd("table", head, row(td(para(tx("Cleanest streets:", "bold"), tx(" virtually zero"))), td(para(tx("b")))))},
		"cell bold space":      {nd("table", head, row(td(para(tx("Alder Creek ", "bold"), tx("x"))), td(para(tx("b")))))},
		"cell tab":             {nd("table", head, row(td(para(tx("x\ty"))), td(para(tx("b")))))},
		"cell nbsp":            {nd("table", head, row(td(para(tx("\u00a0"))), td(para(tx(" b ")))))},
		"cell pipe tilde":      {nd("table", head, row(td(para(tx("a | b ~x~ $5 and $6 50%–60% *s* _u_ <b> [l](x)"))), td(para(tx("b")))))},
		"cell code block":      {nd("table", head, row(td(&doc.Node{Type: "codeBlock", Content: []*doc.Node{tx("x")}}), td(para(tx("b")))))},
		"cell picture":         {nd("table", head, row(td(para(tx("x")), &doc.Node{Type: "image", Attrs: map[string]any{"src": "../_resources/a|b c.png", "alt": "p | q", "title": nil}}), td(&doc.Node{Type: "ink", Attrs: map[string]any{"src": "../_resources/i.ink.svg"}})))},
		"cell file":            {nd("table", head, row(td(&doc.Node{Type: "attachment", Attrs: map[string]any{"src": "../_resources/f.pdf", "name": "f.pdf"}}), td(para(tx("b")))))},
		"cell table":           {nd("table", head, row(td(nd("table", row(td(para(tx("i")))))), td(para(tx("b")))))},
		"ragged rows":          {nd("table", head, row(td(para(tx("x")))), row(td(para(tx("x"))), td(para(tx("y"))), td(para(tx("z")))))},
		"header bold":          {nd("table", row(th(para(tx("A", "bold"))), th(para(tx("B", "bold")))), row(td(para(tx("x"))), td(para(tx("y")))))},
		"table in item":        {nd("bulletList", li(para(tx("x")), nd("table", head, row(td(para(tx("x"))), td(para(tx("y")))))))},
		"table in quote":       {nd("blockquote", nd("table", head, row(td(para(tx("x"))), td(para(tx("y"))))))},
		"table then list":      {nd("table", head, row(td(para(tx("x"))), td(para(tx("y"))))), nd("bulletList", li(para(tx("one")), nd("bulletList", li(para(tx("deep")), nd("bulletList", li(para(tx("deeper"))))))), li(para(tx("two"))))},
		"heading table list":   {&doc.Node{Type: "heading", Attrs: map[string]any{"level": 2}, Content: []*doc.Node{tx("1. Master Side-by-Side Comparison")}}, nd("table", head, row(td(para(tx("x"))), td(para(tx("y"))))), nd("bulletList", li(para(tx("one"))))},
		"two tables":           {nd("table", head), nd("table", head)},
		"paragraph table":      {para(tx("before")), nd("table", head), para(tx("after"))},
		"list item two paras":  {nd("bulletList", li(para(tx("Pay:", "bold"), tx(" x")), para(tx("more"))))},
		"list bold break":      {nd("bulletList", li(para(tx("Pay", "bold"), br(), tx("x"))))},
		"mixed list":           {nd("orderedList", li(para(tx("x")), nd("bulletList", li(para(tx("y"))))))},
	}
	for _, base := range []string{"", "Some text.\n", "Some text.\n\n- a list\n"} {
		for name, blocks := range cases {
			f := doc.Read([]byte(base))
			d := viaJSON(t, &doc.Node{Type: "doc", Content: append(append([]*doc.Node{}, f.Doc.Content...), blocks...)})
			s := f.Save(d, doc.SaveOptions{})
			if s.Refused != nil {
				t.Errorf("base %q, %s: refused; tried\n%s", base, name, doc.Tried(s))
				continue
			}
			// The file reads as the document saved, and saving that
			// document again writes nothing.
			again := doc.Read(s.Bytes)
			if !doc.SameDocument(again.Doc, d) {
				t.Errorf("base %q, %s: the file does not read as the document:\n%s", base, name, s.Bytes)
			}
			if s2 := again.Save(viaJSON(t, d), doc.SaveOptions{}); s2.Refused != nil || !bytes.Equal(s2.Bytes, s.Bytes) {
				t.Errorf("base %q, %s: saved again, the file changed:\n%s\n---\n%s", base, name, s.Bytes, s2.Bytes)
			}
		}
	}
}

// What the file says for the shapes a file cannot hold as they are.
func TestTableAsTheFileHoldsIt(t *testing.T) {
	head := row(th(para(tx("A"))), th(para(tx("B"))))
	for _, c := range []struct {
		name string
		in   *doc.Node
		want string
	}{
		{"a first row of cells is the heading row", nd("table", row(td(para(tx("a"))), td(para(tx("b")))), row(td(para(tx("c"))), td(para(tx("d"))))),
			"| a | b |\n| --- | --- |\n| c | d |\n"},
		{"paragraphs are lines of the cell", nd("table", head, row(td(para(tx("x")), para(tx("y", "bold"))), td(para(tx("one"), br(), tx("two"))))),
			"| A | B |\n| --- | --- |\n| x<br>**y** | one<br>two |\n"},
		{"a list is a line an item", nd("table", head, row(td(nd("bulletList", li(para(tx("x")), nd("bulletList", li(para(tx("deep"))))), li(para(tx("y"))))), td(para(tx("b"))))),
			"| A | B |\n| --- | --- |\n| • x<br>◦ deep<br>• y | b |\n"},
		{"a cell over two columns leaves the second empty", nd("table", head, row(&doc.Node{Type: "tableCell", Attrs: map[string]any{"colspan": 2, "rowspan": 1}, Content: []*doc.Node{para(tx("wide"))}})),
			"| A | B |\n| --- | --- |\n| wide |  |\n"},
		{"short rows end with empty cells", nd("table", head, row(td(para(tx("x"))))),
			"| A | B |\n| --- | --- |\n| x |  |\n"},
	} {
		s := doc.Read(nil).Save(viaJSON(t, &doc.Node{Type: "doc", Content: []*doc.Node{c.in}}), doc.SaveOptions{})
		if s.Refused != nil {
			t.Errorf("%s: refused; tried\n%s", c.name, doc.Tried(s))
		} else if got := string(s.Bytes); got != c.want {
			t.Errorf("%s:\n%s\nwant\n%s", c.name, got, c.want)
		}
	}
}

// Pasted Markdown keeps its lines: the end of a line inside a paragraph
// is a line break there, a space in a page's file.
func TestParsePastedKeepsLines(t *testing.T) {
	src := []byte("one\ntwo\n\nthree\n")
	if got := doc.PlainText(doc.ParsePasted(src)); got != "one\ntwo\nthree" {
		t.Errorf("pasted: %q", got)
	}
	if got := doc.PlainText(doc.ParseMarkdown(src)); got != "one two\nthree" {
		t.Errorf("a file: %q", got)
	}
	var breaks int
	doc.Walk(doc.ParsePasted(src), func(n *doc.Node) {
		if n.Type == "hardBreak" {
			breaks++
		}
	})
	if breaks != 1 {
		t.Errorf("%d line breaks, want 1", breaks)
	}
	if !strings.Contains(string(doc.Read(nil).Save(doc.ParsePasted(src), doc.SaveOptions{}).Bytes), "one\\\ntwo") {
		t.Errorf("the break is not written as a line break")
	}
}
