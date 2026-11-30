package importer

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	"hearth/internal/notes/doc"
)

// The samples in testdata are real exports: joplin.jex and
// joplin-markdown.zip were made by Joplin's own terminal app (3.x) from
// three made-up notes; the .enex files come from evernote2md's tests
// (MIT, evernote2md-LICENCE); nextcloud-notes.zip is a Nextcloud Notes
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

	b = read("nextcloud-notes.zip")
	pages = byTitle(collect(t, func(s Sink) error { return Markdown(zipOf(t, b), "Nextcloud Notes", s) }))
	if p := pages["Murmurs"]; p.Section != "Cardiology" || !strings.Contains(md(p), "**1**") {
		t.Errorf("Murmurs: %q\n%s", p.Section, md(p))
	}
	if p := pages["Shopping list"]; p.Section != General || !strings.Contains(md(p), "Buy milk") {
		t.Errorf("Shopping list: %+v", p)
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

// One Nextcloud note as the Notes app's API gives it: its category is its
// section, its date its time, and the picture beside it (in the hidden
// .attachments folder the app makes) comes along; a link out of the
// notes folder does not.
func TestNextcloudNote(t *testing.T) {
	when := time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC)
	asked := []string{}
	p := Nextcloud(NextcloudNote{Title: "  Ward  round ", Category: "Work/Projects", Modified: when,
		Content: "# Ward round\n\n![scan](.attachments.42/scan%20one.png)\n\n[secret](../../other.txt)\n"},
		"Nextcloud Notes", "page-1", func(rel string) ([]byte, bool) {
			asked = append(asked, rel)
			return []byte("png"), rel == ".attachments.42/scan one.png"
		})
	if p.ID != "page-1" || p.Title != "Ward round" || p.Section != "Work - Projects" || !p.Created.Equal(when) {
		t.Errorf("page %+v", p)
	}
	if f, ok := p.Files[".attachments.42/scan%20one.png"]; !ok || f.Name != "scan one.png" || string(f.Data) != "png" {
		t.Errorf("files %+v", p.Files)
	}
	if len(asked) != 1 {
		t.Errorf("read %v (a path out of the folder must not be read)", asked)
	}
	if p := Nextcloud(NextcloudNote{Title: "", Content: "x"}, "N", "page-2", nil); p.Section != General || p.Title != "Untitled" {
		t.Errorf("uncategorised: %+v", p)
	}
}
