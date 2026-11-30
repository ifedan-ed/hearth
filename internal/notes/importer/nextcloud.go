package importer

import (
	"path"
	"strings"
	"time"

	"hearth/internal/notes/doc"
)

// NextcloudNote is one note as Nextcloud's Notes app keeps it: Markdown,
// in a category (a folder, "Work/Projects"), with pictures and files in
// folders beside it that its links name relative to it.
type NextcloudNote struct {
	Title    string
	Category string
	Content  string
	Modified time.Time
}

// Nextcloud turns one Nextcloud note into a page of notebook, read the
// same way as a Markdown folder (Markdown above): its category is its
// section ("Work - Projects" for a nested one, General for none), its time
// is its date (Nextcloud keeps no other), and read fetches each file it
// links to, by the path relative to the note's folder. id is the page's
// id (the caller keeps it across runs, so links to the page last).
func Nextcloud(n NextcloudNote, notebook, id string, read func(rel string) ([]byte, bool)) Page {
	section := General
	if c := strings.Trim(path.Clean("/"+n.Category), "/"); c != "" {
		section = strings.ReplaceAll(c, "/", " - ")
	}
	meta, body := doc.SplitMeta([]byte(n.Content))
	created := meta.Created
	if created.IsZero() {
		created = n.Modified
	}
	p := Page{ID: id, Notebook: notebook, Section: section, Title: cleanTitle(n.Title, "Untitled"), Created: created}
	p.Doc = doc.ParseMarkdown(body)
	p.Files = localLinks(p.Doc, ".", nil, func(target string) ([]byte, bool) {
		if strings.HasPrefix(target, "../") || target == ".." {
			return nil, false
		}
		return read(target)
	})
	return p
}
