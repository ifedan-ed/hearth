package doc

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func txt(s string, marks ...string) *Node {
	n := &Node{Type: "text", Text: s}
	for _, m := range marks {
		if h, ok := strings.CutPrefix(m, "link="); ok {
			n.Marks = append(n.Marks, Mark{Type: "link", Attrs: map[string]any{"href": h}})
			continue
		}
		n.Marks = append(n.Marks, Mark{Type: m})
	}
	return n
}

func para(in ...*Node) *Node { return &Node{Type: "paragraph", Content: in} }

func item(t string, attrs map[string]any, blocks ...*Node) *Node {
	return &Node{Type: t, Attrs: attrs, Content: blocks}
}

// sample is a document with every node and mark the editor makes.
func sample() *Node {
	cell := func(t, s string) *Node {
		return &Node{Type: t, Attrs: map[string]any{"colspan": float64(1), "rowspan": float64(1), "colwidth": nil}, Content: []*Node{para(txt(s))}}
	}
	return &Node{Type: "doc", Content: []*Node{
		{Type: "heading", Attrs: map[string]any{"level": float64(1)}, Content: []*Node{txt("Ward round")}},
		para(txt("Plain, "), txt("bold", "bold"), txt(", "), txt("italic", "italic"), txt(", "), txt("both", "bold", "italic"),
			txt(", "), txt("struck", "strike"), txt(", "), txt("under", "underline"), txt(", "), txt("lit", "highlight"),
			txt(", "), txt("x := 1", "code"), txt(" and a "), txt("link", "link=https://example.org/a?b=c"), txt(".")),
		para(txt("See "), txt("Cardiology", "link=note:7b1e1c4e-0000-4000-8000-000000000001"), txt(" and 2 * 3 _ [x] <y> &amp; ok")),
		para(txt("1. not a list")),
		para(txt("line one"), &Node{Type: "hardBreak"}, txt("line two")),
		para(),
		{Type: "bulletList", Content: []*Node{
			item("listItem", nil, para(txt("one"))),
			item("listItem", nil, para(txt("two")), &Node{Type: "bulletList", Content: []*Node{item("listItem", nil, para(txt("two a")))}}),
		}},
		{Type: "orderedList", Attrs: map[string]any{"start": float64(3)}, Content: []*Node{
			item("listItem", nil, para(txt("three"))),
			item("listItem", nil, para(txt("four"))),
		}},
		{Type: "taskList", Content: []*Node{
			item("taskItem", map[string]any{"checked": true}, para(txt("done"))),
			item("taskItem", map[string]any{"checked": false}, para(txt("to do"))),
		}},
		{Type: "blockquote", Content: []*Node{para(txt("quoted")), para(txt("twice"))}},
		{Type: "codeBlock", Attrs: map[string]any{"language": "go"}, Content: []*Node{txt("func main() {\n\t```\n}")}},
		{Type: "horizontalRule"},
		{Type: "image", Attrs: map[string]any{"src": "../_resources/scan 1.png", "alt": "A scan", "title": nil}},
		{Type: "ink", Attrs: map[string]any{"src": "../_resources/ab12.ink.svg"}},
		{Type: "sketch", Attrs: map[string]any{"src": "../_resources/cd34.excalidraw.png"}},
		{Type: "attachment", Attrs: map[string]any{"src": "../_resources/report.pdf", "name": "report.pdf"}},
		{Type: "table", Content: []*Node{
			{Type: "tableRow", Content: []*Node{cell("tableHeader", "Drug"), cell("tableHeader", "Dose | mg")}},
			{Type: "tableRow", Content: []*Node{cell("tableCell", "Amoxicillin"), cell("tableCell", "500")}},
		}},
	}}
}

func norm(t *testing.T, n *Node) string {
	t.Helper()
	b, err := json.MarshalIndent(n, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRoundTrip(t *testing.T) {
	d := sample()
	meta := Meta{ID: "7b1e1c4e-0000-4000-8000-000000000002", Created: time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC), Extra: []string{"source: joplin"}}
	out := Render(meta, d)
	m2, d2 := Parse(out)
	if !reflect.DeepEqual(m2, meta) {
		t.Fatalf("meta: %+v", m2)
	}
	if a, b := norm(t, d), norm(t, d2); a != b {
		t.Fatalf("round trip changed the document.\nmarkdown:\n%s\nwant:\n%s\ngot:\n%s", out, a, b)
	}
	// Written twice, the same bytes: saving never churns the file.
	if again := Render(m2, d2); string(again) != string(out) {
		t.Fatalf("not stable:\n%s\n---\n%s", out, again)
	}
}

func TestMarkdownReadsAsPeopleWriteIt(t *testing.T) {
	src := "# Title\n\nSome *soft*\nwrapped __text__ with https://example.org and <u>under</u>.\n\n* a\n* b\n\n- [ ] task\n- [x] done\n\n![pic](img.png) after\n\n    indented code\n\n<div>raw</div>\n"
	d := ParseMarkdown([]byte(src))
	got := norm(t, d)
	for _, want := range []string{`"text": "Title"`, `"text": "soft"`, `"type": "italic"`, `"text": " wrapped "`, `"type": "bold"`,
		`"href": "https://example.org"`, `"type": "underline"`, `"type": "taskList"`, `"checked": true`, `"type": "image"`,
		`"text": "after"`, `"type": "codeBlock"`, `"text": "indented code"`, `div\u003eraw`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in\n%s", want, got)
		}
	}
}

func TestLinksResourcesText(t *testing.T) {
	d := sample()
	if l := NoteIDs(d); len(l) != 1 || l[0] != "7b1e1c4e-0000-4000-8000-000000000001" {
		t.Fatal(l)
	}
	res := Resources(d)
	want := []string{"../_resources/scan 1.png", "../_resources/ab12.ink.svg", "../_resources/cd34.excalidraw.png", "../_resources/report.pdf"}
	if !reflect.DeepEqual(res, want) {
		t.Fatal(res)
	}
	pt := PlainText(d)
	for _, w := range []string{"Ward round", "Amoxicillin", "report.pdf", "quoted"} {
		if !strings.Contains(pt, w) {
			t.Errorf("plain text lacks %q: %s", w, pt)
		}
	}
	for _, s := range []string{"https://x.org", "note:abc", "/abs", "mailto:a@b"} {
		if IsLocal(s) {
			t.Error(s)
		}
	}
	if !IsLocal("../_resources/a.png") {
		t.Error("relative")
	}
}

func TestNoFrontMatter(t *testing.T) {
	m, d := Parse([]byte("---\nnot closed\n\ntext"))
	if m.ID != "" || len(d.Content) == 0 {
		t.Fatal(m, d)
	}
	if string(Render(Meta{}, Empty())) != "" {
		t.Fatal("empty page should be an empty file")
	}
}

// TestEmbedInCell: an embed's size is set off by "\\|" in a table's cell;
// the page is linked, and followed when it moves.
func TestEmbedInCell(t *testing.T) {
	f := Read([]byte("| a |\n| --- |\n| ![[Dose chart\\|300]] |\n\n![[Other#Top|200]]\n"))
	if got := PageLinks(f.Doc); len(got) != 2 || got[0].Target != "Dose chart" || got[1].Target != "Other" || got[1].Anchor != "Top" {
		t.Fatalf("links %+v", got)
	}
	d, changed := MapTargets(f.Doc, func(l PageLink) string { return "New/" + l.Target })
	s := f.Save(d, SaveOptions{})
	if want := "| a |\n| --- |\n| ![[New/Dose chart\\|300]] |\n\n![[New/Other#Top|200]]\n"; !changed || s.Refused != nil || string(s.Bytes) != want {
		t.Fatalf("%v %v\n%s", changed, s.Refused, s.Bytes)
	}
}
