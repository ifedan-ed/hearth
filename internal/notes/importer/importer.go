// Package importer reads other note apps' exports into Notes' pages:
// Joplin (.jex), Evernote (.enex), OneNote (its own .one sections and
// .onepkg packages, OneDrive's .zip of a notebook, and .mht pages) and
// Markdown folders in a .zip (a notes app's folder, Joplin's and
// Obsidian's Markdown exports).
//
// Each importer hands pages to a Sink one at a time, so a large export is
// never held whole: a page carries its notebook and section names, its
// document (internal/notes/doc), and the files it shows, keyed by the
// address its nodes use for them. internal/notes stores the files beside
// the page and points the document at them.
package importer

import (
	"strings"
	"time"

	"github.com/google/uuid"

	"hearth/internal/notes/doc"
)

// File is a picture or attachment a page shows: its bytes, or how to read
// them (Load). A folder's or a zip's files are read one at a time, as each
// is stored: a page can name more of them than memory holds.
type File struct {
	Name string
	Data []byte
	Load func() ([]byte, error)
}

// Page is one imported page.
type Page struct {
	// ID is the page's id in Hearth, chosen here so links between
	// imported pages (note:<id>) can be written before the pages are.
	ID       string
	Notebook string
	Section  string
	Title    string
	Created  time.Time
	// Source is where the page came from (a clipped address), if known.
	Source string
	Doc    *doc.Node
	// Files are what the document's src and href values name: the
	// importer's own keys, replaced by the stored files' paths.
	Files map[string]File
	// Skipped is what of the page could not come along, in words; a page
	// that could not itself has no Doc.
	Skipped []string
	// Extra are front matter lines kept with the page ("key: value").
	Extra []string
	// Order is the page's place in its section, from 1, for sources that
	// keep an order (OneNote); 0 leaves pages in creation order.
	Order int
	// SectionOrder and SectionColor are the section's place among the
	// notebook's sections (from 1; 0: by name) and colour (#rrggbb or
	// empty), taken from the page that makes the section.
	SectionOrder int
	SectionColor string
}

// Sink receives each page.
type Sink func(Page) error

// General is the section for pages that sat in a notebook itself.
const General = "General"

// Limits on one import: pages, and bytes of one file inside it.
const (
	MaxPages = 20000
	MaxFile  = 200 << 20
	// MaxPage bounds a page's text: one Notes can open again. Read into a
	// document, a page takes hundreds of times the memory of its text.
	MaxPage = 8 << 20
)

// tooLarge is the page without its document, when its text is over
// MaxPage.
func (p Page) tooLarge() Page {
	p.Skipped = append(p.Skipped, p.Title+": too large for a page (over 8 MB)")
	return p
}

// newID is a page id.
func newID() string { return uuid.NewString() }

// cleanTitle is a title on one line.
func cleanTitle(t, fallback string) string {
	t = strings.Join(strings.Fields(t), " ")
	if t == "" {
		return fallback
	}
	return t
}

// rewrite points a document's src and href values at new addresses
// (map from old to new); values not in the map stay.
func rewrite(d *doc.Node, to func(string) (string, bool)) {
	doc.MapSrc(d, func(src string) string {
		if v, ok := to(src); ok {
			return v
		}
		return src
	})
	doc.Walk(d, func(n *doc.Node) {
		for i, m := range n.Marks {
			if m.Type != "link" {
				continue
			}
			if href, ok := m.Attrs["href"].(string); ok {
				if v, ok := to(href); ok {
					n.Marks[i].Attrs = map[string]any{"href": v}
				}
			}
		}
	})
}
