package importer

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"hearth/internal/notes/convert"
	"hearth/internal/notes/doc"
)

// Joplin reads a Joplin export (.jex): a tar of items, each "<id>.md"
// holding the item's text and then its properties ("key: value" lines),
// plus resources/<id>.<ext>. Folders (type_ 2) are notebooks; a
// top-level one becomes a Hearth notebook and the ones inside it its
// sections (deeper ones named "Parent - Child"); notes (type_ 1) are
// pages, with their tags (type_ 5, tied to a note by type_ 6);
// resources (type_ 4) the files they show (":/<id>"), and ":/<id>"
// links between notes become links between the imported pages.
func Joplin(r io.Reader, sink Sink) error {
	type item struct {
		props map[string]string
		body  string
		title string
	}
	items := map[string]*item{}
	data := map[string][]byte{} // resource id -> content
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("not a Joplin export: %w", err)
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		// A file with holes says any size in a few bytes; Joplin makes none.
		if slices.ContainsFunc(slices.Collect(maps.Keys(h.PAXRecords)), func(k string) bool { return strings.HasPrefix(k, "GNU.sparse.") }) {
			return fmt.Errorf("not a Joplin export: %s has holes", h.Name)
		}
		if h.Size > MaxFile {
			return fmt.Errorf("%s is too large", h.Name)
		}
		b, err := io.ReadAll(io.LimitReader(tr, MaxFile))
		if err != nil {
			return err
		}
		name := path.Clean(h.Name)
		if dir, file := path.Split(name); dir == "resources/" {
			data[strings.TrimSuffix(file, path.Ext(file))] = b
			continue
		}
		if path.Ext(name) != ".md" || strings.Contains(name, "/") {
			continue
		}
		title, body, props := joplinItem(string(b))
		items[props["id"]] = &item{props: props, body: body, title: title}
		if len(items) > MaxPages*2 {
			return fmt.Errorf("too many items")
		}
	}
	// Notebook and section of each folder.
	type place struct{ notebook, section string }
	var where func(id string, depth int) place
	where = func(id string, depth int) place {
		f := items[id]
		if f == nil || depth > 20 {
			return place{"Joplin", General}
		}
		name := cleanTitle(f.title, "Untitled")
		parent := f.props["parent_id"]
		if parent == "" || items[parent] == nil {
			return place{name, General}
		}
		p := where(parent, depth+1)
		if p.section == General {
			return place{p.notebook, name}
		}
		return place{p.notebook, p.section + " - " + name}
	}
	// Hearth ids for every note first, so links can point at them.
	ids := map[string]string{}
	for id, it := range items {
		if it.props["type_"] == "1" {
			ids[id] = newID()
		}
	}
	tags := map[string][]string{}
	for _, it := range items {
		if t := items[it.props["tag_id"]]; t != nil && it.props["type_"] == "6" {
			tags[it.props["note_id"]] = append(tags[it.props["note_id"]], t.title)
		}
	}
	for _, t := range tags {
		slices.Sort(t)
	}
	pages := 0
	for id, it := range items {
		if it.props["type_"] != "1" {
			continue
		}
		if pages++; pages > MaxPages {
			return fmt.Errorf("more than %d notes", MaxPages)
		}
		pl := where(it.props["parent_id"], 0)
		p := Page{ID: ids[id], Notebook: pl.notebook, Section: pl.section, Title: cleanTitle(it.title, "Untitled"),
			Created: joplinTime(it.props["user_created_time"], it.props["created_time"]), Source: it.props["source_url"], Files: map[string]File{}, Extra: doc.TagLines(tags[id])}
		if len(it.body) > MaxPage {
			if err := sink(p.tooLarge()); err != nil {
				return err
			}
			continue
		}
		d := doc.ParseMarkdown([]byte(it.body))
		if it.props["markup_language"] == "2" {
			// An HTML note (from Joplin's clipper).
			if res, err := convert.HTML(strings.NewReader(it.body), convert.Options{Pictures: keepJoplin}); err == nil {
				d = res.Doc
			}
		}
		rewrite(d, func(src string) (string, bool) {
			rid, ok := strings.CutPrefix(src, ":/")
			if !ok {
				return "", false
			}
			rid = strings.SplitN(rid, "#", 2)[0]
			if pid, ok := ids[rid]; ok {
				return doc.NoteScheme + pid, true
			}
			res := items[rid]
			b, ok := data[rid]
			if res == nil {
				return "", false
			}
			name := res.props["filename"]
			if name == "" {
				name = cleanTitle(res.title, rid)
			}
			if !ok {
				p.Skipped = append(p.Skipped, p.Title+": "+name+" is not in the export")
				return "", false
			}
			if ext := res.props["file_extension"]; ext != "" && path.Ext(name) == "" {
				name += "." + ext
			}
			p.Files[src] = File{Name: name, Data: b}
			return src, true
		})
		p.Doc = d
		if err := sink(p); err != nil {
			return err
		}
	}
	return nil
}

var propRe = regexp.MustCompile(`^([a-z_]+): ?(.*)$`)

// joplinItem splits an item file into its title, body and properties
// (the "key: value" lines after the last blank line).
func joplinItem(s string) (string, string, map[string]string) {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	props := map[string]string{}
	i := len(lines)
	for i > 0 {
		m := propRe.FindStringSubmatch(lines[i-1])
		if m == nil {
			break
		}
		props[m[1]] = m[2]
		i--
	}
	lines = lines[:i]
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return "", "", props
	}
	title := lines[0]
	body := ""
	if len(lines) > 2 {
		body = strings.Join(lines[2:], "\n")
	} else if len(lines) == 2 {
		body = lines[1]
	}
	return title, body, props
}

func joplinTime(vals ...string) time.Time {
	for _, v := range vals {
		if t, err := time.Parse(time.RFC3339Nano, v); err == nil && t.Year() > 1971 {
			return t.UTC().Truncate(time.Second)
		}
	}
	return time.Time{}
}

// keepJoplin keeps pictures that are Joplin resources (":/<id>") in an
// HTML note; others (on the web) are left out.
func keepJoplin(src string, svg []byte) string {
	if strings.HasPrefix(src, ":/") {
		return src
	}
	return ""
}
