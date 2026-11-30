package importer

import (
	"archive/zip"
	"fmt"
	"io"
	"net/url"
	"path"
	"sort"
	"strings"
	"time"

	"hearth/internal/notes/doc"
)

// Markdown reads a folder (a .zip, or a folder in Files) of Markdown (and plain text) files in folders:
// Nextcloud Notes' folder (its categories are folders), Joplin's
// "Markdown + Front Matter" export, an Obsidian vault. The zip becomes
// one notebook: its top folders are sections (deeper ones "Parent /
// Child"), loose files go to General. A single folder holding everything
// (Nextcloud's "Notes") is looked into. Relative links between the files
// become links between pages, and the pictures and files they point at
// come along.
func Markdown(t Tree, notebook string, sink Sink) error {
	names, err := t.Names()
	if err != nil {
		return err
	}
	all := map[string]bool{}
	var notes []string
	for _, n := range names {
		name := path.Clean(strings.TrimPrefix(strings.ReplaceAll(n, "\\", "/"), "/"))
		if strings.HasPrefix(name, "../") || strings.HasPrefix(name, "__MACOSX/") {
			continue
		}
		// Hidden files are never pages, but a page may show one: Nextcloud
		// Notes keeps a note's pictures in ".attachments.<id>" beside it.
		all[name] = true
		if strings.Contains(name, "/.") || strings.HasPrefix(name, ".") {
			continue
		}
		if ext := strings.ToLower(path.Ext(name)); ext == ".md" || ext == ".markdown" || ext == ".txt" {
			notes = append(notes, name)
		}
	}
	if len(notes) > MaxPages {
		return fmt.Errorf("more than %d notes", MaxPages)
	}
	sort.Strings(notes)
	top := commonTop(notes)
	ids := map[string]string{}
	for _, n := range notes {
		ids[n] = newID()
	}
	for _, name := range notes {
		b, err := t.Read(name)
		if err != nil {
			return err
		}
		rel := strings.TrimPrefix(name, top)
		dir := path.Dir(rel)
		section := General
		if dir != "." {
			section = strings.ReplaceAll(dir, "/", " - ")
		}
		meta, body := doc.SplitMeta(b)
		title := strings.TrimSuffix(path.Base(name), path.Ext(name))
		created := time.Time{}
		var source string
		for _, l := range meta.Extra {
			k, v, _ := strings.Cut(l, ":")
			v = strings.Trim(strings.TrimSpace(v), `"'`)
			switch strings.TrimSpace(k) {
			case "title":
				if v != "" {
					title = v
				}
			case "created":
				for _, layout := range []string{"2006-01-02 15:04:05Z", time.RFC3339, "2006-01-02 15:04:05", "2006-01-02"} {
					if t, err := time.Parse(layout, v); err == nil {
						created = t
						break
					}
				}
			case "source", "source_url":
				if strings.HasPrefix(v, "http") {
					source = v
				}
			}
		}
		if !meta.Created.IsZero() {
			created = meta.Created
		}
		if created.IsZero() {
			created = t.Modified(name)
		}
		p := Page{ID: ids[name], Notebook: notebook, Section: section, Title: cleanTitle(title, "Untitled"), Created: created, Source: source}
		p.Doc = doc.ParseMarkdown(body)
		p.Files = localLinks(p.Doc, path.Dir(name), ids, func(target string) ([]byte, bool) {
			if !all[target] {
				return nil, false
			}
			data, err := t.Read(target)
			return data, err == nil
		})
		if err := sink(p); err != nil {
			return err
		}
	}
	return nil
}

// localLinks points a page's relative links at what they name: another
// page being imported (ids, by its path) becomes a link to it; a file
// read() finds comes along as one of the page's Files. base is the
// page's own folder; other links stay as they are.
func localLinks(d *doc.Node, base string, ids map[string]string, read func(target string) ([]byte, bool)) map[string]File {
	files := map[string]File{}
	rewrite(d, func(src string) (string, bool) {
		if !doc.IsLocal(src) {
			return "", false
		}
		u, err := url.PathUnescape(strings.SplitN(src, "#", 2)[0])
		if err != nil {
			u = src
		}
		target := path.Clean(path.Join(base, u))
		if id, ok := ids[target]; ok {
			return doc.NoteScheme + id, true
		}
		data, ok := read(target)
		if !ok {
			return "", false
		}
		files[src] = File{Name: path.Base(target), Data: data}
		return src, true
	})
	return files
}

// commonTop is the folder every note sits in ("Notes/"), or "" when they
// do not share one.
func commonTop(names []string) string {
	if len(names) == 0 {
		return ""
	}
	first, _, ok := strings.Cut(names[0], "/")
	if !ok {
		return ""
	}
	for _, n := range names[1:] {
		if t, _, ok := strings.Cut(n, "/"); !ok || t != first {
			return ""
		}
	}
	return first + "/"
}

// Tree is a folder of files to import: a zip, or a folder in Files.
type Tree interface {
	// Names are the files' paths, "/"-separated, relative to the top.
	Names() ([]string, error)
	Read(name string) ([]byte, error)
	// Modified is a file's time (zero when unknown).
	Modified(name string) time.Time
}

// Zip is a .zip as a Tree.
func Zip(r io.ReaderAt, size int64) (Tree, error) {
	z, err := zip.NewReader(r, size)
	if err != nil {
		return nil, fmt.Errorf("not a zip file: %w", err)
	}
	t := zipTree{files: map[string]*zip.File{}}
	for _, f := range z.File {
		if !f.FileInfo().IsDir() {
			t.files[path.Clean(strings.TrimPrefix(strings.ReplaceAll(f.Name, "\\", "/"), "/"))] = f
		}
	}
	return t, nil
}

type zipTree struct{ files map[string]*zip.File }

func (z zipTree) Names() ([]string, error) {
	out := make([]string, 0, len(z.files))
	for n := range z.files {
		out = append(out, n)
	}
	return out, nil
}

func (z zipTree) Read(name string) ([]byte, error) {
	f, ok := z.files[name]
	if !ok {
		return nil, fmt.Errorf("%s: not in the zip", name)
	}
	if f.UncompressedSize64 > MaxFile {
		return nil, fmt.Errorf("%s is too large", name)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, MaxFile))
}

func (z zipTree) Modified(name string) time.Time {
	if f, ok := z.files[name]; ok {
		return f.Modified.UTC().Truncate(time.Second)
	}
	return time.Time{}
}
