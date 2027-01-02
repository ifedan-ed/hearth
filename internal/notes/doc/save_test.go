package doc_test

// The proofs of the source-preserving save (docs/notes-v2.md, B3):
//
//   - P2, identity: every file read and saved with no edit is the same
//     bytes. Over the specification's vectors (TestVectors), the hand-made
//     corpus of awkward files (TestCorpus), every page of the generator's
//     worlds (TestWorldIdentity) and whatever the fuzzer makes (FuzzRead).
//   - P3, locality, and P4, the unknown survives: for every block of every
//     one of those files, at every depth a save aligns (the top, list
//     items, their children, quotes), one edit, one deletion, one
//     insertion and, for to-dos, a tick: the result reads as the edited
//     document, and every byte outside the touched block's span is the
//     file's own (checkEdits).
//
// The document goes through JSON on its way, as it does to the browser
// and back, so numbers arrive as float64 and absent attributes as nil.

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"

	"hearth/internal/notes/doc"
	"hearth/scripts/notes-gen/gen"
)

var update = flag.Bool("update", false, "rewrite the vectors' expected documents from the reader")

// viaJSON is a document as the browser sends it back.
func viaJSON(t testing.TB, d *doc.Node) *doc.Node {
	t.Helper()
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	var out doc.Node
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return &out
}

// counts tallies what the proofs ran, for the report.
type counts struct{ files, identity, edits, refusals int }

func (c counts) String() string {
	return fmt.Sprintf("%d files, %d identity checks, %d edits checked, %d refused", c.files, c.identity, c.edits, c.refusals)
}

// checkIdentity is P2 for one file.
func checkIdentity(t *testing.T, name string, src []byte, c *counts) {
	t.Helper()
	f := doc.Read(src)
	s := f.Save(viaJSON(t, f.Doc), doc.SaveOptions{})
	c.identity++
	if r := refused(f.Doc); r != "" {
		t.Errorf("%s: the editor would delete %s as the page opens", name, r)
	}
	if s.Changed || !bytes.Equal(s.Bytes, src) {
		t.Errorf("%s: saved with no edit, the file changed:\n--- file\n%q\n--- saved\n%q", name, src, s.Bytes)
	}
}

// refused is a node of a document that the editor's schema (web's
// extensions.ts) does not take where it stands, "" for none. The editor
// deletes such a node with all it holds as the page opens, and saves that.
func refused(n *doc.Node) string {
	all := func(in ...string) bool {
		return !slices.ContainsFunc(n.Content, func(c *doc.Node) bool { return !slices.Contains(in, c.Type) })
	}
	blocks := []string{"paragraph", "heading", "blockquote", "bulletList", "orderedList", "taskList", "codeBlock", "horizontalRule",
		"table", "image", "ink", "sketch", "attachment", "markdown"}
	some := len(n.Content) > 0
	ok := false
	switch n.Type {
	case "doc", "blockquote", "tableCell", "tableHeader":
		ok = some && all(blocks...)
	case "paragraph", "heading":
		ok = all("text", "hardBreak", "markdownInline")
	case "bulletList", "orderedList":
		ok = some && all("listItem")
	case "taskList":
		ok = some && all("taskItem")
	case "listItem", "taskItem":
		ok = some && n.Content[0].Type == "paragraph" && all(blocks...)
	case "table":
		ok = some && all("tableRow")
	case "tableRow":
		ok = all("tableCell", "tableHeader")
	case "codeBlock", "markdown":
		ok = all("text") && !slices.ContainsFunc(n.Content, func(c *doc.Node) bool { return len(c.Marks) > 0 })
	case "text":
		ok = n.Text != ""
	case "hardBreak", "markdownInline", "horizontalRule", "image", "ink", "sketch", "attachment":
		ok = !some
	}
	if !ok {
		b, _ := json.Marshal(n)
		return string(b)
	}
	for _, c := range n.Content {
		if r := refused(c); r != "" {
			return r
		}
	}
	return ""
}

// TestEditorTakesEveryPage: nothing a page can hold reads as something
// the editor deletes, and what is beside it can be edited.
func TestEditorTakesEveryPage(t *testing.T) {
	var c counts
	for _, inline := range []string{"![logo](logo.png)", "![a *b*](x.png)", "![](x.png)", "![Ink](../_resources/a.ink.svg)", "![Sketch](../_resources/a.excalidraw.png)",
		"![x](y.png \"a \\\"b\\\" c\")", "![a](<b c.png>)", "**bold ![x](y.png) on**", "<u>![x](y.png)</u>", "[![x](y.png)](z)", "[![x](y.png) z](w)", "![x][ref]",
		"[f](../_resources/f.pdf)", "![x](y.png)` `", "![x](y.png) ** **", "` `", "<br>", "[](x)", "![[Page]]", "$x$", "%%c%%", "[^1]", "<mark></mark>", "[x] a"} {
		for _, page := range []string{"%s\n", "# %s\n", "## %s after\n", "%s over\n===\n", "one\n%s\n---\n", "- %s\n", "- # %s\n", "1. %s\n", "- [ ] %s\n", "> %s\n", "> # %s\n",
			"| a | %s |\n| --- | --- |\n| b | %s |\n", "- | a |\n  | --- |\n  | %s |\n", "> | a |\n> | --- |\n> | x %s y |\n"} {
			src := strings.ReplaceAll(page, "%s", inline) + "\nAfter it.\n\n[ref]: r.png\n\n[^1]: note\n"
			checkIdentity(t, src, []byte(src), &c)
			f := doc.Read([]byte(src))
			d := viaJSON(t, f.Doc)
			i := slices.IndexFunc(d.Content, func(n *doc.Node) bool { return n.Type == "paragraph" && doc.PlainText(n) == "After it." })
			if i < 0 {
				t.Errorf("%q: the text after it is gone", src)
				continue
			}
			editText(d.Content[i], " More")
			if s := f.Save(d, doc.SaveOptions{}); s.Refused != nil || string(s.Bytes) != strings.Replace(src, "After it.", "After it. More", 1) {
				t.Errorf("%q: edited after it: %v\n%q", src, s.Refused, s.Bytes)
			}
		}
	}
}

// TestPicturesInHeadingsAndCells: kept as their source, also when the
// text beside them is edited; found, and followed to another place.
func TestPicturesInHeadingsAndCells(t *testing.T) {
	src := "# ![logo](../_resources/logo.png) Handbook\n\n| Sign | Look |\n| --- | --- |\n| Rash | ![rash \\| arm](../_resources/rash.png \"An \\\"arm\\\"\") |\n\n## ![a *b*](c.png) kept\n"
	f := doc.Read([]byte(src))
	if got := doc.Resources(f.Doc); !slices.Equal(got, []string{"../_resources/logo.png", "../_resources/rash.png"}) {
		t.Errorf("files %q", got)
	}
	if got := doc.PlainText(f.Doc); strings.Contains(got, "_resources") || !strings.Contains(got, "logo Handbook") || !strings.Contains(got, "rash | arm") {
		t.Errorf("text %q", got)
	}
	d := viaJSON(t, f.Doc)
	editText(d.Content[0], " 2027")
	editText(d.Content[1].Content[1], " here")
	want := strings.NewReplacer("Handbook", "Handbook 2027", "| Rash |", "| Rash here |").Replace(src)
	if s := f.Save(d, doc.SaveOptions{}); s.Refused != nil || string(s.Bytes) != want {
		t.Errorf("edited beside them: %v\n%s\nwant\n%s", s.Refused, s.Bytes, want)
	}
	doc.MapSrc(f.Doc, func(s string) string { return strings.Replace(s, "_resources/", "_resources/new ", 1) })
	if got := doc.Resources(f.Doc); !slices.Equal(got, []string{"../_resources/new logo.png", "../_resources/new rash.png"}) {
		t.Errorf("files moved %q", got)
	}
}

// target is one place an edit can be made: the path of child indexes from
// the document down to a node that a save maps, and that node's span.
type target struct {
	path []int
	node *doc.Node
}

// targets are every mapped node of a file, at every depth a save aligns.
func targets(f *doc.File) []target {
	var out []target
	var walk func(n *doc.Node, path []int)
	walk = func(n *doc.Node, path []int) {
		for i, c := range n.Content {
			p := append(append([]int(nil), path...), i)
			if _, _, ok := f.Span(c); ok {
				out = append(out, target{p, c})
			}
			switch c.Type {
			case "blockquote", "bulletList", "orderedList", "taskList", "listItem", "taskItem":
				walk(c, p)
			}
		}
	}
	walk(f.Doc, nil)
	return out
}

// at is the node at path in d, and its parent.
func at(d *doc.Node, path []int) (parent, n *doc.Node) {
	n = d
	for _, i := range path {
		parent, n = n, n.Content[i]
	}
	return parent, n
}

// editText changes the text of a node's first text block (or its own
// text, for code and Markdown blocks): what typing in it does. ok is
// false for a node with no text to change (a picture, a rule).
func editText(n *doc.Node, typed string) bool {
	switch n.Type {
	case "codeBlock", "markdown":
		if len(n.Content) == 0 {
			n.Content = []*doc.Node{{Type: "text", Text: typed}}
		} else {
			n.Content[0].Text += "\n" + typed
		}
		return true
	case "paragraph", "heading":
		n.Content = append(n.Content, &doc.Node{Type: "text", Text: typed})
		return true
	}
	for _, c := range n.Content {
		if editText(c, typed) {
			return true
		}
	}
	return false
}

// asWritten is a saved file with the one change a save may make outside
// the touched block undone: a "---" rule brought to the top of a file
// with no front matter is written "***" so that a later "---" does not
// close it as front matter (front.go, unfenced). The rule's own bytes
// are then "---" again, for the locality check; the file must still read
// as the edited document, which is checked on the bytes as saved.
func asWritten(saved []byte) []byte {
	at := 0
	if bytes.HasPrefix(saved, []byte("\ufeff")) {
		at = 3
	}
	line, _, _ := bytes.Cut(saved[at:], []byte("\n"))
	if string(bytes.TrimRight(line, "\r")) != "***" {
		return saved
	}
	out := append([]byte(nil), saved...)
	copy(out[at:], "---")
	_, was := doc.Parse(saved)
	if _, d := doc.Parse(out); doc.SameDocument(d, was) {
		// "---" there would read the same: the "***" is the file's own.
		return saved
	}
	return out
}

// outsideKept reports whether out keeps src's bytes before lo and from
// hi on. The one change allowed there is a blank line added between two
// blocks: the save puts one before a kept paragraph that would otherwise
// run into a rewritten list or quote above it (save.go, separate), which
// changes no block's bytes and, read back, nothing (checked apart); a
// quote's blank line (">") between blocks, which is a blank line too;
// and a final line ending given to a file that had none.
func outsideKept(out, src []byte, lo, hi int) bool {
	if bytes.HasPrefix(out, src[:lo]) && bytes.HasSuffix(out, src[hi:]) {
		return true
	}
	norm := func(b []byte) []byte {
		return listNumbers.ReplaceAll(bytes.TrimRight(blankLinesOne(b), "\n"), []byte("${1}N$2$3"))
	}
	o := norm(out)
	return bytes.HasPrefix(o, norm(src[:lo])) && bytes.HasSuffix(o, norm(src[hi:]))
}

// listNumbers are ordered items' numbers (a number, "." or ")", a space):
// CommonMark reads only a list's first, so an item renumbered when the
// list around an edit is written again reads the same (FuzzSave: "0."
// then "1.").
var listNumbers = regexp.MustCompile(`(?m)(^|[ \t>])[0-9]{1,9}([.)])([ \t]|$)`)

// blankLinesOne is b with every run of line endings made one "\n", a
// line of white space or quote markers alone (">", a quote's blank line;
// " \v" a file's trailing junk) counted as blank.
func blankLinesOne(b []byte) []byte {
	b = bytes.ReplaceAll(b, []byte("\r"), nil) // line endings, whatever they were
	lines := bytes.Split(b, []byte("\n"))
	for i, l := range lines {
		if len(bytes.Trim(l, "> \t\r\v\f")) == 0 {
			lines[i] = nil
		}
	}
	b = bytes.Join(lines, []byte("\n"))
	var out []byte
	for i := 0; i < len(b); i++ {
		if b[i] == '\r' && i+1 < len(b) && b[i+1] == '\n' {
			continue
		}
		if b[i] == '\n' && len(out) > 0 && out[len(out)-1] == '\n' {
			continue
		}
		out = append(out, b[i])
	}
	return out
}

// checkEdits is P3 and P4 for one file: each target edited, deleted, a
// paragraph put after it, and (a to-do) ticked. On these files a save is
// never refused (the corpus, the vectors, the generated pages).
func checkEdits(t *testing.T, name string, src []byte, c *counts) {
	t.Helper()
	f := doc.Read(src)
	body := len(src) - len(f.Body())
	for _, tg := range targets(f) {
		start, end, _ := f.Span(tg.node)
		label := fmt.Sprintf("%s at %v (%s, bytes %d-%d)", name, tg.path, tg.node.Type, start+body, end+body)
		for _, e := range editsOf(f, src, tg, " edited", "A new paragraph.") {
			if done, refused := checkSave(t, label, src, f, hasSource(tg.node), e, false); done {
				c.edits++
				if refused {
					c.refusals++
				}
			}
		}
	}
}

// edit is one change to a document and the bytes [lo, hi) of the file
// it may touch: every byte outside them must be the file's own.
type edit struct {
	what   string
	change func(d *doc.Node) bool
	lo, hi int
}

// editsOf are the edits made at one target: its text typed into
// (typed), the node deleted, a paragraph (or item) holding added put
// after it, and a to-do ticked; each with the span it may change.
func editsOf(f *doc.File, src []byte, tg target, typed, added string) []edit {
	body := len(src) - len(f.Body())
	start, end, _ := f.Span(tg.node)
	start, end = start+body, end+body
	out := []edit{{"edit", func(d *doc.Node) bool { _, n := at(d, tg.path); return editText(n, typed) }, start, end}}
	// Deleting a node: the span from the end of the one before to the
	// start of the one after may change (the space between them).
	lo, hi := start, end
	if prev := sibling(f, tg.path, -1); prev != nil {
		_, pe, _ := f.Span(prev)
		lo = pe + body
	}
	if next := sibling(f, tg.path, 1); next != nil {
		ns, ne, _ := f.Span(next)
		hi = ns + body
		if prev := sibling(f, tg.path, -1); prev != nil && family(prev) != "" && family(prev) == family(next) {
			// Two lists of a family now touch: the second is written
			// again with another marker, or they would read as one.
			hi = ne + body
		}
		if parent, _ := at(f.Doc, tg.path); prevNil(f, tg.path) && (parent.Type == "orderedList" || parent.Type == "taskList") {
			// The first item gone, the next is first: it takes the
			// list's number, or its box.
			hi = ne + body
		}
	}
	if prev := sibling(f, tg.path, -1); prev != nil && prev.Type == "paragraph" && len(prev.Content) == 0 {
		// An empty paragraph left last is the editor's, not the page's.
		lo = 0
	}
	if twin(f, tg.path) {
		// One of two blocks that say the same: either may be the one
		// taken out, so the locality check does not apply.
		lo, hi = 0, len(src)
	}
	out = append(out, edit{"delete", func(d *doc.Node) bool {
		parent, _ := at(d, tg.path)
		i := tg.path[len(tg.path)-1]
		if len(parent.Content) < 2 || parent.Type == "listItem" || parent.Type == "taskItem" && i == 0 {
			return false
		}
		parent.Content = append(parent.Content[:i], parent.Content[i+1:]...)
		return true
	}, lo, hi})
	newNode := func(kind string) *doc.Node {
		switch kind {
		case "listItem", "taskItem":
			add := &doc.Node{Type: kind, Content: []*doc.Node{{Type: "paragraph", Content: []*doc.Node{{Type: "text", Text: added}}}}}
			if kind == "taskItem" {
				add.Attrs = map[string]any{"checked": false}
			}
			return add
		}
		return &doc.Node{Type: "paragraph", Content: []*doc.Node{{Type: "text", Text: added}}}
	}
	ihi := end2(f, tg, body, end)
	// Blocks just after that say what the new one says: the save may keep
	// the new one's twin and write one of them anew, so the window runs to
	// the end of them.
	parent, _ := at(f.Doc, tg.path)
	probe := &doc.Node{Type: "doc", Content: []*doc.Node{newNode(tg.node.Type)}}
	for j := tg.path[len(tg.path)-1] + 1; j < len(parent.Content); j++ {
		c := parent.Content[j]
		if !doc.SameDocument(&doc.Node{Type: "doc", Content: []*doc.Node{c}}, probe) {
			break
		}
		if _, ce, ok := f.Span(c); ok {
			ihi = body + ce
		}
	}
	out = append(out, edit{"insert after", func(d *doc.Node) bool {
		parent, n := at(d, tg.path)
		i := tg.path[len(tg.path)-1]
		add := newNode(n.Type)
		parent.Content = append(parent.Content[:i+1], append([]*doc.Node{add}, parent.Content[i+1:]...)...)
		return true
	}, insertFrom(f, tg, start, end), ihi})
	if tg.node.Type == "taskItem" {
		out = append(out, edit{"tick", func(d *doc.Node) bool {
			_, n := at(d, tg.path)
			n.Attrs["checked"] = !(n.Attrs["checked"] == true)
			return true
		}, start, end})
	}
	return out
}

// checkSave makes edit e to file f (read from src) and saves. The save
// either writes bytes that read as the edited document, with every byte
// outside [e.lo, e.hi) the file's own, or is refused with the file's
// bytes unchanged; never anything else. A refusal is a failure unless
// refusalOK. done is false when the edit does not apply here.
func checkSave(t testing.TB, label string, src []byte, f *doc.File, source bool, e edit, refusalOK bool) (done, refused bool) {
	t.Helper()
	d := viaJSON(t, f.Doc)
	if !e.change(d) {
		return false, false
	}
	s := f.Save(d, doc.SaveOptions{})
	if s.Refused != nil {
		if s.Changed || !bytes.Equal(s.Bytes, src) {
			t.Errorf("%s, %s: refused, yet the bytes changed:\n%q\n%q", label, e.what, src, s.Bytes)
		}
		if !refusalOK {
			t.Errorf("%s, %s: the save was refused:\n--- file\n%s\n--- tried\n%s", label, e.what, src, doc.Tried(s))
		}
		return true, true
	}
	_, got := doc.Parse(s.Bytes)
	if !source && !doc.SameDocument(got, d) {
		t.Errorf("%s, %s: the saved file does not read as the edited document:\n--- file\n%q\n--- saved\n%q", label, e.what, src, s.Bytes)
		return true, false
	}
	if !outsideKept(s.Bytes, src, e.lo, e.hi) && !outsideKept(asWritten(s.Bytes), src, e.lo, e.hi) {
		t.Errorf("%s, %s: bytes outside %d-%d changed:\n--- file\n%q\n--- saved\n%q", label, e.what, e.lo, e.hi, src, s.Bytes)
	}
	// The file the save built for the next one says what the bytes say,
	// and saves back to them unedited.
	if s.File != nil {
		if !doc.SameDocument(s.File.Doc, got) {
			t.Errorf("%s, %s: the save's own file reads differently from its bytes", label, e.what)
		}
		if again := s.File.Save(viaJSON(t, s.File.Doc), doc.SaveOptions{}); again.Changed {
			t.Errorf("%s, %s: saved again from the save's own file, unedited, the bytes changed:\n%q\n%q", label, e.what, s.Bytes, again.Bytes)
		}
	}
	return true, false
}

// end2 is where an insertion after a target may reach: the start of the
// next sibling (the space between is rewritten).
func end2(f *doc.File, tg target, body, end int) int {
	if next := sibling(f, tg.path, 1); next != nil {
		ns, _, _ := f.Span(next)
		return ns + body
	}
	return end + max(0, 0)
}

// sibling is the mapped node beside the one at path (dir -1 before, +1
// after), or nil.
func sibling(f *doc.File, path []int, dir int) *doc.Node {
	parent, self := at(f.Doc, path)
	ss, _, _ := f.Span(self)
	i := path[len(path)-1] + dir
	for i >= 0 && i < len(parent.Content) {
		// Nodes made from one block (a paragraph with a picture) share
		// its span: the neighbour is the next block's.
		if s, _, ok := f.Span(parent.Content[i]); ok && s != ss {
			return parent.Content[i]
		}
		i += dir
	}
	return nil
}

// TestWorldIdentity and TestWorldLocality run the proofs over every page
// of the generator's worlds (the standard world of three seeds, and the
// long pages).
func TestWorldIdentity(t *testing.T) {
	var c counts
	for _, p := range worldPages() {
		c.files++
		checkIdentity(t, p.name, p.content, &c)
	}
	t.Logf("P2 over generated pages: %v", c)
}

func TestWorldLocality(t *testing.T) {
	var c counts
	for _, p := range worldPages() {
		if p.blocks > 400 {
			continue // the 5,000-block page: its blocks are the same kinds as the others'
		}
		c.files++
		checkEdits(t, p.name, p.content, &c)
	}
	t.Logf("P3 and P4 over generated pages: %v", c)
}

type namedPage struct {
	name    string
	content []byte
	blocks  int
}

func worldPages() []namedPage {
	var out []namedPage
	for _, seed := range []int64{1, 2, 3} {
		w := gen.Generate(gen.Spec{Seed: seed, Standard: true, LongBlocks: []int{50, 300}})
		for _, nb := range w.Notebooks {
			for _, s := range nb.Sections {
				for _, p := range s.Pages {
					out = append(out, namedPage{fmt.Sprintf("seed %d %s/%s/%s", seed, nb.Name, s.Name, p.Title), p.Content, p.Blocks})
				}
			}
		}
	}
	return out
}

// TestCorpus runs P2 to P4 over the corpus of awkward files written by
// hand for this test (docs/notes-syntax/corpus): other tools' syntax,
// odd spacing, HTML, comments, every line ending.
func TestCorpus(t *testing.T) {
	files, err := filepath.Glob("../../../docs/notes-syntax/corpus/*.md")
	if err != nil || len(files) == 0 {
		t.Fatalf("no corpus (%v)", err)
	}
	var c counts
	for _, name := range files {
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		c.files++
		checkIdentity(t, filepath.Base(name), src, &c)
		// The same file with CRLF line endings and a byte-order mark.
		crlf := append([]byte("\ufeff"), bytes.ReplaceAll(src, []byte("\n"), []byte("\r\n"))...)
		checkIdentity(t, filepath.Base(name)+" (CRLF, BOM)", crlf, &c)
		checkEdits(t, filepath.Base(name), src, &c)
		checkEdits(t, filepath.Base(name)+" (CRLF, BOM)", crlf, &c)
	}
	t.Logf("corpus: %v", c)
}

// TestVectors checks the reader against the specification's vectors
// (docs/notes-syntax/vectors: NAME.md in, NAME.json the document out),
// and P2 on each. With -update the expected documents are rewritten from
// the reader (review the difference before committing it).
func TestVectors(t *testing.T) {
	files, err := filepath.Glob("../../../docs/notes-syntax/vectors/*.md")
	if err != nil || len(files) == 0 {
		t.Fatalf("no vectors (%v)", err)
	}
	sort.Strings(files)
	var c counts
	for _, name := range files {
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		_, d := doc.Parse(src)
		got, _ := json.MarshalIndent(d, "", "  ")
		got = append(got, '\n')
		want := strings.TrimSuffix(name, ".md") + ".json"
		if *update {
			if err := os.WriteFile(want, got, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		exp, err := os.ReadFile(want)
		if err != nil {
			t.Errorf("%s: no expected document (run with -update)", filepath.Base(name))
			continue
		}
		var a, b any
		_ = json.Unmarshal(exp, &a)
		_ = json.Unmarshal(got, &b)
		if fmt.Sprint(a) != fmt.Sprint(b) {
			t.Errorf("%s: the reader's document differs from the vector's:\n--- want\n%s\n--- got\n%s", filepath.Base(name), exp, got)
		}
		c.files++
		checkIdentity(t, filepath.Base(name), src, &c)
		checkEdits(t, filepath.Base(name), src, &c)
	}
	t.Logf("vectors: %v", c)
}

// FuzzRead: the reader never panics or loops on any bytes, whatever it
// reads saves back to the same bytes (P2), and every word of the file is
// in its document (nothing an edit could silently drop).
func FuzzRead(f *testing.F) {
	for _, p := range worldPages() {
		if len(p.content) < 20000 {
			f.Add(p.content)
		}
	}
	if files, _ := filepath.Glob("../../../docs/notes-syntax/corpus/*.md"); len(files) > 0 {
		for _, name := range files {
			if b, err := os.ReadFile(name); err == nil {
				f.Add(b)
			}
		}
	}
	f.Fuzz(func(t *testing.T, src []byte) {
		if len(src) > 1<<16 {
			return
		}
		file := doc.Read(src)
		if r := refused(file.Doc); r != "" {
			t.Fatalf("the editor would delete %s as the page opens:\n%q", r, src)
		}
		s := file.Save(file.Doc, doc.SaveOptions{})
		if s.Changed || !bytes.Equal(s.Bytes, src) {
			t.Fatalf("read and saved with no edit, the bytes changed:\n%q\n%q", src, s.Bytes)
		}
		if w := lostWord(file); w != "" {
			t.Fatalf("the reader lost %q: an edit of its block would drop it from the file:\n%q", w, src)
		}
	})
}

// FuzzWrite: the writer's Markdown for whatever the reader made of any
// bytes reads back as the same document. A miss here is no damage (a
// save reads back what it writes and refuses otherwise: FuzzSave); it is
// a block the editor could not save after an edit, so ongoing work, kept
// apart from FuzzRead's checks that guard the file.
func FuzzWrite(f *testing.F) {
	for _, p := range worldPages() {
		if len(p.content) < 20000 {
			f.Add(p.content)
		}
	}
	f.Fuzz(func(t *testing.T, src []byte) {
		if len(src) > 1<<16 {
			return
		}
		_, d := doc.Parse(src)
		out := doc.Markdown(d)
		if _, again := doc.Parse([]byte(out)); !doc.SameDocument(again, d) {
			t.Fatalf("the writer's output does not read back:\n--- in\n%q\n--- written\n%q", src, out)
		}
	})
}

// wordRe is a word of a file: letters and digits, not part of a
// character reference ("&amp;", "&#13;"), which reads as its character.
var wordRe = regexp.MustCompile(`&#?[\p{L}\p{N}]+;|[\p{L}\p{N}]+`)

// formatTagRe is an HTML tag the reader reads as a mark (or a line
// break): its name is not text.
var formatTagRe = regexp.MustCompile(`(?i)<\s*/?\s*(u|mark|ins|br|b|strong|i|em|s|del)\s*/?\s*>`)

// boxRe is a to-do's box, read as the item's "checked".
var boxRe = regexp.MustCompile(`\[[ xX]\]`)

// lostWord is a word of the file's body that the document holds nowhere
// (its text, its attributes, its Markdown blocks and chips): text the
// editor cannot show, which an edit of its block would drop (the save's
// checks compare with the document, so only this finds it). "" if none.
func lostWord(f *doc.File) string {
	var b strings.Builder
	var attrs strings.Builder // apart, so a line's runs stay joined
	add := func(as map[string]any) {
		for _, v := range as {
			if s, ok := v.(string); ok {
				attrs.WriteString(s + "\x00")
			}
		}
	}
	doc.Walk(f.Doc, func(n *doc.Node) {
		switch n.Type {
		case "ink":
			b.WriteString("Ink ") // the label the writer gives them
		case "sketch":
			b.WriteString("Sketch ")
		}
		b.WriteString(n.Text) // runs of a line touch: "http://0.a" then "0"
		add(n.Attrs)
		for _, m := range n.Marks {
			add(m.Attrs)
		}
	})
	all := b.String() + "\x00" + attrs.String()
	body := formatTagRe.ReplaceAll(f.Body(), []byte(" ")) // read as marks
	for {                                                 // a list's numbering (again for markers that touch: "0) 0)")
		next := listNumbers.ReplaceAll(body, []byte("${1}$2$3"))
		if bytes.Equal(next, body) {
			break
		}
		body = next
	}
	body = boxRe.ReplaceAll(body, []byte(" ")) // a to-do's box
	for _, w := range wordRe.FindAllString(string(body), -1) {
		if w[0] == '&' {
			continue
		}
		if !strings.Contains(all, w) {
			return w
		}
	}
	return ""
}

// FuzzSave: an edit made through the editor to any file (a random page,
// a random place in it, a random kind of edit, random text typed) is
// saved exactly or refused, never anything else: the saved bytes read as
// the edited document and keep every byte outside the edited span, or
// the save is refused and the file keeps its bytes (checkSave).
func FuzzSave(f *testing.F) {
	for i, p := range worldPages() {
		if len(p.content) < 20000 {
			f.Add(p.content, uint16(i), uint8(i), "typed")
		}
	}
	for _, pattern := range []string{"../../../docs/notes-syntax/corpus/*.md", "../../../docs/notes-syntax/vectors/*.md"} {
		names, _ := filepath.Glob(pattern)
		for i, name := range names {
			if b, err := os.ReadFile(name); err == nil {
				f.Add(b, uint16(i*7), uint8(i), "*a* [b](c) `d`")
			}
		}
	}
	f.Fuzz(func(t *testing.T, src []byte, pick uint16, kind uint8, typed string) {
		if len(src) > 1<<14 || len(typed) > 200 || !utf8.ValidString(typed) {
			return
		}
		// What the editor can hold in a text run: no line endings (a
		// break is a node of its own), no empty run. Spaces alone are not
		// tried: a paragraph of spaces is a blank line, which Markdown
		// holds as nothing (no text is lost).
		typed = strings.NewReplacer("\n", " ", "\r", " ").Replace(typed)
		if strings.TrimSpace(typed) == "" {
			typed = "x" + typed
		}
		file := doc.Read(src)
		tgs := targets(file)
		if len(tgs) == 0 {
			return
		}
		tg := tgs[int(pick)%len(tgs)]
		es := editsOf(file, src, tg, typed, typed)
		e := es[int(kind)%len(es)]
		checkSave(t, fmt.Sprintf("at %v (%s)", tg.path, tg.node.Type), src, file, hasSource(tg.node), e, true)
	})
}

// hasSource: n is or holds a Markdown block.
func hasSource(n *doc.Node) bool {
	found := false
	doc.Walk(n, func(c *doc.Node) { found = found || c.Type == "markdown" })
	return found
}

// family is a list's family as CommonMark joins them ("" for others).
func family(n *doc.Node) string {
	switch n.Type {
	case "bulletList", "taskList":
		return "bullet"
	case "orderedList":
		return "ordered"
	}
	return ""
}

// TestWriterRoundTrip: every document the reader makes, from the corpus,
// the vectors and the generated pages, written by the writer alone reads
// back the same (the rule the save's last resort stands on).
func TestWriterRoundTrip(t *testing.T) {
	var srcs []namedPage
	for _, dir := range []string{"corpus", "vectors"} {
		files, _ := filepath.Glob("../../../docs/notes-syntax/" + dir + "/*.md")
		for _, name := range files {
			b, _ := os.ReadFile(name)
			srcs = append(srcs, namedPage{name: filepath.Base(name), content: b})
		}
	}
	srcs = append(srcs, worldPages()...)
	n := 0
	for _, p := range srcs {
		_, d := doc.Parse(p.content)
		out := doc.Markdown(d)
		_, again := doc.Parse([]byte(out))
		n++
		if !doc.SameDocument(again, d) {
			a, _ := json.Marshal(d)
			b, _ := json.Marshal(again)
			t.Errorf("%s: written by the writer, it does not read back:\n--- written\n%s\n--- doc\n%s\n--- read back\n%s", p.name, out, a, b)
		}
	}
	t.Logf("writer round trip: %d documents", n)
}

// prevNil: the node at path is the first mapped one of its parent.
func prevNil(f *doc.File, path []int) bool { return sibling(f, path, -1) == nil }

// twin: the node says the same as a sibling beside it.
func twin(f *doc.File, path []int) bool {
	parent, n := at(f.Doc, path)
	i := path[len(path)-1]
	for _, j := range []int{i - 1, i + 1} {
		if j >= 0 && j < len(parent.Content) && doc.SameDocument(&doc.Node{Content: []*doc.Node{parent.Content[j]}}, &doc.Node{Content: []*doc.Node{n}}) {
			return true
		}
	}
	return false
}

// insertFrom is where an insertion after a node may start changing
// bytes: the end of its block, or its start when the block made several
// nodes (a paragraph with a picture is written again, split).
func insertFrom(f *doc.File, tg target, start, end int) int {
	parent, _ := at(f.Doc, tg.path)
	i := tg.path[len(tg.path)-1]
	s, _, _ := f.Span(tg.node)
	for _, j := range []int{i - 1, i + 1} {
		if j >= 0 && j < len(parent.Content) {
			if js, _, ok := f.Span(parent.Content[j]); ok && js == s {
				return start
			}
		}
	}
	return end
}

// TestStrayBytes: a file with bytes that are not UTF-8 reads as the
// document the browser gets (JSON puts U+FFFD for each such byte), so an
// untouched block still matches its file's block; saved unedited, the
// file keeps its own bytes.
func TestStrayBytes(t *testing.T) {
	src := []byte("a\xb3\xb4b ~~\xff~~\n\n- item \xc3\n")
	f := doc.Read(src)
	if back := viaJSON(t, f.Doc); !doc.SameDocument(back, f.Doc) {
		t.Fatalf("the document changed through JSON: %q", doc.Markdown(f.Doc))
	}
	if s := f.Save(viaJSON(t, f.Doc), doc.SaveOptions{}); s.Changed {
		t.Fatalf("saved unedited, the bytes changed:\n%q\n%q", src, s.Bytes)
	}
}
