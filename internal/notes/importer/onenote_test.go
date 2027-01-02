package importer

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"hearth/internal/notes/doc"
	"hearth/internal/notes/importer/onenote"
)

// OneNote's own files, through the confined reader. The samples are
// public (testdata/onenote/NOTICE): msiemens' sample notebook packed as a
// .onepkg, a real OneNote export and a OneDrive download from Joplin's
// tests, and three of Microsoft's protocol test files.

func readOneNote(t *testing.T, name string) ([]Page, OneNoteReport, error) {
	t.Helper()
	if !onenote.Built() {
		t.Skip("the OneNote reader is not built (scripts/build-onenote.sh)")
	}
	b, err := os.ReadFile("testdata/onenote/" + name)
	if err != nil {
		t.Fatal(err)
	}
	r := bytes.NewReader(b)
	var pages []Page
	rep, err := OneNoteFile(context.Background(), r, int64(len(b)), SniffOneNote(r), name, "Imported", func(p Page) error {
		pages = append(pages, p)
		return nil
	})
	return pages, rep, err
}

func mustOneNote(t *testing.T, name string) ([]Page, OneNoteReport) {
	t.Helper()
	pages, rep, err := readOneNote(t, name)
	if err != nil {
		t.Fatal(err)
	}
	return pages, rep
}

func TestSniffOneNote(t *testing.T) {
	for name, want := range map[string]string{
		"onenote/notebook.onepkg": FormatPackage, "onenote/OneWithFileData.one": FormatSection,
		"onenote/AlternativePackaging.one": FormatSection, "onenote/onedrive-subpages.zip": FormatFolder,
		"onenote-page.mht": FormatMHT,
	} {
		b, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if got := SniffOneNote(bytes.NewReader(b)); got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
	toc := []byte(tocGUID + "rest of a table of contents")
	if got := SniffOneNote(bytes.NewReader(toc)); got != FormatTOC {
		t.Errorf("toc: %s", got)
	}
}

// A notebook package: sections in order with groups and colours, and a
// page with every kind of content OneNote's sample has.
func TestOneNotePackage(t *testing.T) {
	pages, rep := mustOneNote(t, "notebook.onepkg")
	if len(rep.Skipped) != 0 {
		t.Errorf("skipped: %v", rep.Skipped)
	}
	var got []string
	for _, p := range pages {
		got = append(got, p.Section+"/"+p.Title)
	}
	want := []string{"New Section 1/Test Page", "New Section Group - New Section 1/Test Page 2",
		"New Section Group - New Section 2/Test Page 3", "New Section Group - New Section 2/Test Page 4"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("pages:\n%v\nwant\n%v", got, want)
	}
	tp := pages[0]
	if tp.Notebook != "Imported" || tp.SectionOrder != 1 || tp.SectionColor != "#8aa8e4" || tp.Order != 1 {
		t.Errorf("Test Page: %+v", tp)
	}
	if want := time.Date(2020, 10, 27, 10, 52, 0, 0, time.UTC); tp.Created.Before(want.Add(-24*time.Hour)) || tp.Created.After(want) {
		t.Errorf("created %v", tp.Created)
	}
	if pages[3].Order != 2 || pages[3].SectionOrder != 3 {
		t.Errorf("Test Page 4 order: %d in section %d", pages[3].Order, pages[3].SectionOrder)
	}
	m := md(tp)
	for _, w := range []string{
		"# ABCDEF",                    // a heading
		"- [ ] ABCDEF\n- [x] ABCDEFG", // to-do boxes, open and ticked
		"⭐ ABCDEFGH",                  // a tag
		"**Lorem** ipsum *dolor* sit <u>amet</u>, consetetur ~~sadipscing~~", // formatting
		"<mark>invidunt</mark>",        // highlight
		"[magna](https://example.com)", // a link
		"- Lorem ipsum",                // bullets
		"\n  - Lorem ipsum",            // nested two deep
		"\n    - Lorem ipsum",
		"1. Lorem ipsum", // numbering
		"\n   1. Lorem ipsum",
		"| A | B | C |\n| --- | --- | --- |\n| 1 | 2 | 3 |",  // a table
		"![example images from TESTIMAGES archive](onenote:", // a picture with its alt text
		"![Ink](onenote:ink:",                                // a drawing
	} {
		if !strings.Contains(m, w) {
			t.Errorf("Test Page lacks %q:\n%s", w, m)
		}
	}
	// The picture is there, and the drawing is Hearth ink with its points.
	var pic, ink bool
	for _, f := range tp.Files {
		switch {
		case strings.HasSuffix(f.Name, doc.InkSuffix):
			ink = bytes.Contains(f.Data, []byte(`<metadata id="hearth-ink">{"v":1,`)) && bytes.Contains(f.Data, []byte(`"p":[[`)) && bytes.Contains(f.Data, []byte("<polyline "))
		case bytes.HasPrefix(f.Data, []byte("\x89PNG")) || bytes.HasPrefix(f.Data, []byte("\xff\xd8\xff")):
			pic = len(f.Data) > 1000
		}
	}
	if !pic || !ink {
		t.Errorf("picture %v, ink %v: %d files", pic, ink, len(tp.Files))
	}
	// An attached file comes with its name and bytes.
	att := pages[3]
	if !strings.Contains(md(att), "[ff-16b-2c-44100hz.mp3](onenote:") || len(att.Files) != 1 {
		t.Errorf("attachment page:\n%s", md(att))
	}
	for _, f := range att.Files {
		if f.Name != "ff-16b-2c-44100hz.mp3" || len(f.Data) < 1000 {
			t.Errorf("attachment %s, %d bytes", f.Name, len(f.Data))
		}
	}
}

// A real OneNote export (LZX compressed): a link between pages becomes a
// link to the imported page; section groups follow the sections.
func TestOneNoteExportLinks(t *testing.T) {
	pages, _ := mustOneNote(t, "joplin-test.onepkg")
	by := byTitle(pages)
	from, to := by["Testing…"], by["Page 2"]
	if l := doc.NoteIDs(from.Doc); len(l) != 1 || l[0] != to.ID {
		t.Errorf("link from Testing… to Page 2 (%s): %v\n%s", to.ID, l, md(from))
	}
	if from.Section != "Tést!" || to.Section != "Another section" {
		t.Errorf("sections %q %q", from.Section, to.Section)
	}
	last := pages[len(pages)-1]
	if last.Section != "Section group - B" {
		t.Errorf("last section %q", last.Section)
	}
	if !strings.Contains(md(to), "![Ink](onenote:ink:") {
		t.Errorf("Page 2's drawing:\n%s", md(to))
	}
	// A page without a title is named so.
	if _, ok := by[untitledPage]; !ok {
		t.Errorf("no untitled page in %v", by)
	}
}

// OneDrive's download (a zip of the notebook folder): subpages stay in
// order after their page and keep their level.
func TestOneNoteOneDriveFolder(t *testing.T) {
	pages, _ := mustOneNote(t, "onedrive-subpages.zip")
	var order []string
	for _, p := range pages {
		lvl := "1"
		for _, x := range p.Extra {
			if v, ok := strings.CutPrefix(x, "onenote-level: "); ok {
				lvl = v
			}
		}
		order = append(order, p.Title+":"+lvl)
	}
	want := "Page 1:1 Page 1-a:2 Page 1-b:2 Page 2:1 Page 2-a:2 Page 2-a-a:3 Page 2-a-b:3 Page 2-b:2 Page 2-b-a:3"
	if strings.Join(order, " ") != want {
		t.Errorf("order:\n%s\nwant\n%s", strings.Join(order, " "), want)
	}
	if strings.TrimSpace(md(pages[5])) != "Page 2-a-a content" {
		t.Errorf("Page 2-a-a: %q", md(pages[5]))
	}
}

// Tags: to-do boxes become a task list (nested ones too), the others a
// sign or their name before the text.
func TestOneNoteTags(t *testing.T) {
	pages, _ := mustOneNote(t, "tagged-lines.one")
	m := md(pages[0])
	for _, w := range []string{"## Tagged list", "❗ Exclamation point", "❓ Question mark", "- [x] Checkbox (complete)\n  - [ ] Sub-checkbox (incomplete)", "⭐ Star", `\[Book to read\] Book`} {
		if !strings.Contains(m, w) {
			t.Errorf("lacks %q:\n%s", w, m)
		}
	}
}

// Both of OneNote's file layouts: the desktop one (with an attached
// file) and OneDrive's packaging.
func TestOneNoteFormats(t *testing.T) {
	pages, _ := mustOneNote(t, "OneWithFileData.one")
	if len(pages) != 1 || !strings.Contains(md(pages[0]), "[testing.docx](onenote:") {
		t.Fatalf("desktop section: %v", pages)
	}
	for _, f := range pages[0].Files {
		if f.Name != "testing.docx" || !bytes.HasPrefix(f.Data, []byte("PK")) {
			t.Errorf("attached %s: %q", f.Name, f.Data[:min(4, len(f.Data))])
		}
	}
	pages, _ = mustOneNote(t, "AlternativePackaging.one")
	if len(pages) != 1 || pages[0].Title != "Test Suite Sample" || pages[0].Section != "TestSuiteSampleSection" {
		t.Fatalf("OneDrive section: %+v", pages)
	}
}

// A damaged section among good ones is skipped and named; the rest come in.
func TestOneNoteDamagedSectionSkipped(t *testing.T) {
	pages, rep := mustOneNote(t, "onedrive-truncated.zip")
	if len(pages) != 1 || pages[0].Title != "Test note" {
		t.Fatalf("pages: %+v", pages)
	}
	if len(rep.Skipped) != 1 || rep.Skipped[0] != "truncated: could not be read" {
		t.Errorf("skipped: %v", rep.Skipped)
	}
}

// A section group whose only section is password-protected is named in the
// report, and a notebook that holds nothing else says why it is refused.
func TestOneNoteProtectedGroupNamed(t *testing.T) {
	if !onenote.Built() {
		t.Skip("the OneNote reader is not built (scripts/build-onenote.sh)")
	}
	read := func(files map[string]string) (OneNoteReport, error) {
		var buf bytes.Buffer
		z := zip.NewWriter(&buf)
		for name, from := range files {
			b, err := os.ReadFile("testdata/onenote/" + from)
			if err != nil {
				t.Fatal(err)
			}
			w, err := z.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write(b); err != nil {
				t.Fatal(err)
			}
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		return OneNoteFile(context.Background(), bytes.NewReader(buf.Bytes()), int64(buf.Len()), FormatFolder, "NB.zip", "NB", func(Page) error { return nil })
	}
	group := map[string]string{"NB/Private/Open Notebook.onetoc2": "group.onetoc2", "NB/Private/New Section 1.one": "Encryption.one"}
	if _, err := read(group); err == nil || !strings.Contains(err.Error(), "password-protected") {
		t.Errorf("nothing but a protected section: %v", err)
	}
	group["NB/Open.one"] = "OneWithFileData.one"
	rep, err := read(group)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Skipped) != 1 || !strings.HasPrefix(rep.Skipped[0], "New Section 1: password-protected") {
		t.Errorf("skipped: %v", rep.Skipped)
	}
}

// What cannot be imported says why, in words the person can act on.
func TestOneNoteRefusals(t *testing.T) {
	_, _, err := readOneNote(t, "Encryption.one")
	if err == nil || !strings.Contains(err.Error(), "password-protected") {
		t.Errorf("encrypted: %v", err)
	}
	toc := []byte(tocGUID + strings.Repeat("x", 100))
	_, err = OneNoteFile(context.Background(), bytes.NewReader(toc), int64(len(toc)), FormatTOC, "x.onetoc2", "NB", func(Page) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "table of contents") {
		t.Errorf("toc alone: %v", err)
	}
	cut, err := os.ReadFile("testdata/onenote/OneWithFileData.one")
	if err != nil {
		t.Fatal(err)
	}
	cut = cut[:len(cut)/2]
	_, err = OneNoteFile(context.Background(), bytes.NewReader(cut), int64(len(cut)), FormatSection, "x.one", "NB", func(Page) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Errorf("cut in half: %v", err)
	}
	_, err = OneNoteFile(context.Background(), bytes.NewReader(nil), onenote.MaxInput+1, FormatSection, "x.one", "NB", func(Page) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("too large: %v", err)
	}
}
