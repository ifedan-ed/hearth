package importer

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"

	"hearth/internal/notes/doc"
)

// The samples in testdata are real exports: joplin.jex and
// joplin-markdown.zip were made by Joplin's own terminal app (3.x) from
// three made-up notes; the .enex files come from evernote2md's tests
// (MIT, evernote2md-LICENCE); notes-folder.zip is a notes
// folder as the Notes app keeps it; onenote-page.mht follows OneNote
// 2016's "Single File Web Page" layout (written by hand: no OneNote here).

func collect(t *testing.T, run func(Sink) error) []Page {
	t.Helper()
	var out []Page
	if err := run(func(p Page) error { out = append(out, p); return nil }); err != nil {
		t.Fatal(err)
	}
	return out
}

func byTitle(ps []Page) map[string]Page {
	m := map[string]Page{}
	for _, p := range ps {
		m[p.Title] = p
	}
	return m
}

func md(p Page) string { return doc.Markdown(p.Doc) }

func TestJoplin(t *testing.T) {
	f, err := os.Open("testdata/joplin.jex")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	pages := byTitle(collect(t, func(s Sink) error { return Joplin(f, s) }))
	if len(pages) != 3 {
		t.Fatalf("%d pages: %v", len(pages), pages)
	}
	pc := pages["Pancakes"]
	if pc.Notebook != "Recipes" || pc.Section != General {
		t.Errorf("Pancakes in %s / %s", pc.Notebook, pc.Section)
	}
	m := md(pc)
	for _, w := range []string{"**flour**", "- [ ] buy eggs", "- [x] buy flour", "| Flour | 200 |", "![red.png](:/"} {
		if !strings.Contains(m, w) {
			t.Errorf("Pancakes lacks %q:\n%s", w, m)
		}
	}
	if len(pc.Files) != 1 {
		t.Fatalf("files: %v", pc.Files)
	}
	for _, f := range pc.Files {
		if f.Name != "red.png" || !bytes.HasPrefix(f.Data, []byte("\x89PNG")) {
			t.Errorf("resource %s %d bytes", f.Name, len(f.Data))
		}
	}
	mu := pages["Murmurs"]
	if mu.Notebook != "Medicine" || mu.Section != "Cardiology" || mu.Created.IsZero() {
		t.Errorf("Murmurs: %+v", mu)
	}
	// The link to another note points at that page's new id.
	if l := doc.NoteIDs(pages["Shopping"].Doc); len(l) != 1 || l[0] != pc.ID {
		t.Errorf("Shopping links to %v, Pancakes is %s", l, pc.ID)
	}
}

func TestEvernote(t *testing.T) {
	for _, name := range []string{"evernote-export.enex", "evernote-missing-recognition.enex"} {
		f, err := os.Open("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		pages := collect(t, func(s Sink) error { return Evernote(f, "Evernote", s) })
		f.Close()
		if len(pages) == 0 {
			t.Fatalf("%s: no pages", name)
		}
		p := pages[0]
		if p.Notebook != "Evernote" || p.Section != General || p.Title == "" {
			t.Errorf("%s: %+v", name, p)
		}
		if len(p.Files) == 0 {
			t.Errorf("%s: the picture was lost:\n%s", name, md(p))
		}
		for src, f := range p.Files {
			if !strings.HasPrefix(src, "res:") || len(f.Data) == 0 {
				t.Errorf("%s: resource %s", name, src)
			}
		}
	}
	f, _ := os.Open("testdata/evernote-export.enex")
	defer f.Close()
	p := collect(t, func(s Sink) error { return Evernote(f, "Evernote", s) })[0]
	m := md(p)
	if !strings.Contains(m, "text in the note") || !strings.Contains(m, "**bold text**") || !strings.Contains(m, "![1.jpg](res:") {
		t.Errorf("content:\n%s", m)
	}
	if p.Created.Year() != 2009 {
		t.Errorf("created %v", p.Created)
	}
	if err := Evernote(strings.NewReader("<html>not enex</html>"), "x", func(Page) error { return nil }); err == nil {
		t.Error("an HTML file was taken for an export")
	}
}

func TestMarkdownZips(t *testing.T) {
	read := func(name string) []byte {
		b, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	b := read("joplin-markdown.zip")
	pages := byTitle(collect(t, func(s Sink) error { return Markdown(zipOf(t, b), "Joplin", s) }))
	if len(pages) != 3 {
		t.Fatalf("%d pages", len(pages))
	}
	if p := pages["Murmurs"]; p.Section != "Medicine - Cardiology" || p.Notebook != "Joplin" {
		t.Errorf("Murmurs in %q", p.Section)
	}
	pc := pages["Pancakes"]
	if len(pc.Files) != 1 || pc.Created.IsZero() {
		t.Errorf("Pancakes: %+v", pc)
	}
	if l := doc.NoteIDs(pages["Shopping"].Doc); len(l) != 1 || l[0] != pc.ID {
		t.Errorf("relative link not made a page link: %v", l)
	}

	b = read("notes-folder.zip")
	pages = byTitle(collect(t, func(s Sink) error { return Markdown(zipOf(t, b), "Notes folder", s) }))
	if p := pages["Murmurs"]; p.Section != "Cardiology" || !strings.Contains(md(p), "**1**") {
		t.Errorf("Murmurs: %q\n%s", p.Section, md(p))
	}
	if p := pages["Shopping list"]; p.Section != General || !strings.Contains(md(p), "Buy milk") {
		t.Errorf("Shopping list: %+v", p)
	}
}

// The front matter of a page comes along, but what the page's own fields
// say already.
func TestMarkdownFrontMatter(t *testing.T) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	w, err := z.Create("n.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("---\ntitle: Asthma\ncreated: 2019-03-04 05:06\ntags:\n  - lungs\n  - clinic\nsource: https://example.org/a\naliases: [Wheeze]\n---\nWords\n")); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	p := collect(t, func(s Sink) error { return Markdown(zipOf(t, b.Bytes()), "Zip", s) })[0]
	if p.Title != "Asthma" || p.Created.Format("2006-01-02 15:04") != "2019-03-04 05:06" || p.Source != "https://example.org/a" {
		t.Errorf("%+v", p)
	}
	if got, want := strings.Join(p.Extra, "|"), "tags:|  - lungs|  - clinic|aliases: [Wheeze]"; got != want {
		t.Errorf("came along: %q, want %q", got, want)
	}
}

// readCounter counts the reads of a tree's files.
type readCounter struct {
	Tree
	reads map[string]int
}

func (c readCounter) Read(name string) ([]byte, error) {
	c.reads[name]++
	return c.Tree.Read(name)
}

// A file a page names many times in many ways comes along once, and is
// read only when it is stored: all of them in memory at once could be far
// more than the zip's size.
func TestMarkdownFilesReadOnce(t *testing.T) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, body := range map[string]string{
		"n.md":  "[a](a.bin) [b](./a.bin) [c](././a.bin) [d](other.bin)\n",
		"a.bin": "first", "other.bin": "second",
	} {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	tree := readCounter{zipOf(t, b.Bytes()), map[string]int{}}
	pages := collect(t, func(s Sink) error { return Markdown(tree, "Zip", s) })
	if len(pages) != 1 || len(pages[0].Files) != 2 {
		t.Fatalf("%+v", pages)
	}
	if tree.reads["a.bin"] != 0 || tree.reads["other.bin"] != 0 {
		t.Errorf("read before they are stored: %v", tree.reads)
	}
	if got := strings.Count(md(pages[0]), "(a.bin)"); got != 3 {
		t.Errorf("%d links to the one file:\n%s", got, md(pages[0]))
	}
	if d, err := pages[0].Files["a.bin"].Load(); err != nil || string(d) != "first" {
		t.Errorf("%q %v", d, err)
	}
}

func TestOneNoteMHT(t *testing.T) {
	f, err := os.Open("testdata/onenote-page.mht")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	pages := collect(t, func(s Sink) error { return OneNote(f, "OneNote", "Ward", s) })
	if len(pages) != 1 {
		t.Fatalf("%d pages", len(pages))
	}
	p := pages[0]
	m := md(p)
	if p.Title != "Ward round 24 November" || p.Section != "Ward" {
		t.Errorf("%q in %q", p.Title, p.Section)
	}
	for _, w := range []string{"**fever**", "*amoxicillin*", "- Repeat FBC", "| 4 | Home tomorrow |", "![Rash photo]("} {
		if !strings.Contains(m, w) {
			t.Errorf("lacks %q:\n%s", w, m)
		}
	}
	if len(p.Files) != 1 {
		t.Fatalf("files: %d", len(p.Files))
	}
	for _, f := range p.Files {
		if !bytes.HasPrefix(f.Data, []byte("\x89PNG")) {
			t.Error("picture not decoded")
		}
	}
}

func zipOf(t *testing.T, b []byte) Tree {
	z, err := Zip(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	return z
}

// A picture in a heading or a table's cell comes along like any other.
func TestMarkdownPicturesInHeadingAndCell(t *testing.T) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, body := range map[string]string{
		"n.md":     "# ![logo](logo.png) Clinic\n\n| a |\n| --- |\n| ![rash](./rash.png) |\n",
		"logo.png": "first", "rash.png": "second",
	} {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	p := collect(t, func(s Sink) error { return Markdown(zipOf(t, b.Bytes()), "Zip", s) })[0]
	if p.Files["logo.png"].Name != "logo.png" || p.Files["./rash.png"].Name != "rash.png" {
		t.Errorf("files %v", p.Files)
	}
}

// tarEntry is one entry of a tar as it stands in the file.
func tarEntry(name string, kind byte, body string) string {
	h := make([]byte, 512)
	copy(h, name)
	copy(h[100:], "0000644\x000000000\x000000000\x00")
	copy(h[124:], fmt.Sprintf("%011o\x00%011o\x00        ", len(body), 0))
	h[156] = kind
	copy(h[257:], "ustar\x0000")
	sum := 0
	for _, c := range h {
		sum += int(c)
	}
	copy(h[148:], fmt.Sprintf("%06o\x00 ", sum))
	return string(h) + body + strings.Repeat("\x00", (512-len(body)%512)%512)
}

// A file that says it is larger than its bytes in the export is refused.
func TestJoplinRefusesHoles(t *testing.T) {
	var pax string
	for _, kv := range []string{"GNU.sparse.major=1", "GNU.sparse.minor=0", "GNU.sparse.realsize=1048576"} {
		n := len(kv) + 4
		if n >= 100 || n < 10 {
			t.Fatal(kv)
		}
		pax += fmt.Sprintf("%d %s\n", n, kv)
	}
	jex := tarEntry("PaxHeaders/a", 'x', pax) + tarEntry("resources/a.bin", '0', "0\n"+strings.Repeat("\x00", 510)) + strings.Repeat("\x00", 1024)
	err := Joplin(strings.NewReader(jex), func(Page) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "holes") {
		t.Fatalf("taken: %v", err)
	}
}

// What does not come along is named, and the rest comes.
func TestImportsNameWhatIsLeftOut(t *testing.T) {
	big := strings.Repeat("a\n\n", MaxPage/3+2)
	jex := tarEntry("n1.md", '0', "Rash\n\n![arm](:/r1) and words\n\nid: n1\nparent_id: \ntype_: 1") +
		tarEntry("r1.md", '0', "arm.png\n\nid: r1\ntype_: 4") +
		tarEntry("n2.md", '0', "Long\n\n"+big+"\n\nid: n2\nparent_id: \ntype_: 1") + strings.Repeat("\x00", 1024)
	pages := byTitle(collect(t, func(s Sink) error { return Joplin(strings.NewReader(jex), s) }))
	if p := pages["Rash"]; p.Doc == nil || len(p.Skipped) != 1 || p.Skipped[0] != "Rash: arm.png is not in the export" {
		t.Errorf("Rash: %v", p.Skipped)
	}
	if p := pages["Long"]; p.Doc != nil || len(p.Skipped) != 1 {
		t.Errorf("Long was read: %v", p.Skipped)
	}
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, body := range map[string]string{"Big.md": big, "Small.md": "Words\n"} {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	pages = byTitle(collect(t, func(s Sink) error { return Markdown(zipOf(t, b.Bytes()), "Zip", s) }))
	if p := pages["Big"]; p.Doc != nil || len(p.Skipped) != 1 {
		t.Errorf("Big was read: %v", p.Skipped)
	}
	if p := pages["Small"]; p.Doc == nil {
		t.Error("Small did not come")
	}
}

// Pictures and files put into a page Obsidian's way come along.
func TestMarkdownObsidianEmbeds(t *testing.T) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, text := range map[string]string{
		"V/Sub/Page.md": "Look: ![[only one.png|300]] and ![[Files/plan.pdf#page=2]]\n\n![[Other]] ![[gone.png]]\n\n```\n![[only one.png]]\n```\n",
		"V/Other.md":    "Words\n", "V/Files/only one.png": "png", "V/Files/plan.pdf": "pdf",
	} {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	p := byTitle(collect(t, func(s Sink) error { return Markdown(zipOf(t, b.Bytes()), "Vault", s) }))["Page"]
	names := map[string]bool{}
	for _, f := range p.Files {
		names[f.Name] = true
	}
	text := md(p)
	if len(names) != 2 || !names["only one.png"] || !names["plan.pdf"] || !strings.Contains(text, "![only one.png](") || !strings.Contains(text, "![[only one.png]]") {
		t.Errorf("files %v\n%s", names, text)
	}
}

// The tags of Joplin's and Evernote's notes come along.
func TestTagsComeAlong(t *testing.T) {
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for name, text := range map[string]string{
		"n.md": "Beans\n\nWater them\n\nid: n\ntype_: 1",
		"t.md": "garden things\n\nid: t\ntype_: 5",
		"l.md": "id: l\nnote_id: n\ntag_id: t\ntype_: 6",
	} {
		if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(text))}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	p := collect(t, func(s Sink) error { return Joplin(&b, s) })
	if len(p) != 1 || strings.Join(p[0].Extra, "|") != `tags: ["garden things"]` {
		t.Errorf("Joplin: %+v", p)
	}
	enex := `<en-export><note><title>Beans</title><content><![CDATA[<en-note>Water them</en-note>]]></content><tag>plants</tag><tag>food</tag></note></en-export>`
	p = collect(t, func(s Sink) error { return Evernote(strings.NewReader(enex), "E", s) })
	if len(p) != 1 || strings.Join(p[0].Extra, "|") != "tags: [plants, food]" {
		t.Errorf("Evernote: %+v", p)
	}
}
