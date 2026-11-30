package corpus

import (
	"fmt"
	"path"
	"strings"

	"hearth/scripts/copilot-eval/formats"
)

// build collects the documents as the generators make them, and the
// questions they offer (a generator knows its own facts, so the exact,
// name and scan questions come from it; the meaning, multi-document and
// permission questions are written by hand in needles.go).
type build struct {
	g     *gen
	docs  []*Doc
	byID  map[string]*Doc
	paths map[string]bool
	// offered questions by category, in the order made.
	offered map[string][]Question
}

func newBuild() *build {
	return &build{g: newGen(), byID: map[string]*Doc{}, paths: map[string]bool{}, offered: map[string][]Question{}}
}

// add files a document. A file whose path is taken gets " (2)" (as a
// download or copy does), so names repeat but paths do not.
func (b *build) add(d *Doc) *Doc {
	if b.byID[d.ID] != nil {
		panic("corpus: two documents with id " + d.ID)
	}
	if d.Path != "" {
		key := d.Owner + ":" + d.Path
		for n := 2; b.paths[key]; n++ {
			ext := path.Ext(d.Path)
			base := strings.TrimSuffix(d.Path, ext)
			if i := strings.LastIndex(base, " ("); i > 0 {
				base = base[:i]
			}
			d.Path = fmt.Sprintf("%s (%d)%s", base, n, ext)
			if d.Kind == "file" {
				d.Title = path.Base(d.Path)
			}
			key = d.Owner + ":" + d.Path
		}
		b.paths[key] = true
	}
	if d.Text == "" {
		switch {
		case d.Sheets != nil:
			d.Text = formats.SheetText(d.Title, d.Sheets)
		case d.Blocks != nil:
			d.Text = formats.PlainText(docTitle(d), d.Blocks)
		}
	}
	b.docs = append(b.docs, d)
	b.byID[d.ID] = d
	return d
}

// docTitle is the title written at the top of a document's text: a
// file's name without its extension.
func docTitle(d *Doc) string {
	if d.Kind == "file" {
		return strings.TrimSuffix(d.Title, path.Ext(d.Title))
	}
	return d.Title
}

// offer keeps a question a generator can ask about its own document.
func (b *build) offer(q Question) {
	b.offered[q.Category] = append(b.offered[q.Category], q)
}

// file makes a file document of the given format in an owner's folder.
func file(id, owner, dir, name, format string) *Doc {
	return &Doc{ID: id, Kind: "file", Owner: owner, Path: path.Join(dir, name), Title: name, Format: format}
}
