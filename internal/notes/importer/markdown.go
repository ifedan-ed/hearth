package importer

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"hearth/internal/notes/doc"
)

// Markdown reads a folder (a .zip, or a folder in Files) of Markdown (and plain text) files in folders:
// a notes app's folder (its categories are folders), Joplin's
// "Markdown + Front Matter" export, an Obsidian vault. The zip becomes
// one notebook: its top folders are sections (deeper ones "Parent /
// Child"), loose files go to General. A single folder holding everything
// (the Notes app's "Notes") is looked into. Relative links between the files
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
		// Hidden files are never pages, but a page may show one: the Notes
		// app keeps a note's pictures in ".attachments.<id>" beside it.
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
	named := byName(all)
	ids := map[string]string{}
	for _, n := range notes {
		ids[n] = newID()
	}
	for _, name := range notes {
		b, err := t.Read(name)
		rel := strings.TrimPrefix(name, top)
		dir := path.Dir(rel)
		section := General
		if dir != "." {
			section = strings.ReplaceAll(dir, "/", " - ")
		}
		title := strings.TrimSuffix(path.Base(name), path.Ext(name))
		if err != nil || len(b) > MaxPage {
			p := Page{Title: title}
			if err != nil {
				p.Skipped = []string{title + ": could not be read"}
			} else {
				p = p.tooLarge()
			}
			if err := sink(p); err != nil {
				return err
			}
			continue
		}
		meta, body := doc.SplitMeta(b)
		created := meta.Created
		var source string
		for _, l := range meta.Extra {
			k, v, _ := strings.Cut(l, ":")
			v = strings.Trim(strings.TrimSpace(v), `"'`)
			switch strings.TrimSpace(k) {
			case "title":
				if v != "" {
					title = v
				}
			case "source", "source_url":
				if strings.HasPrefix(v, "http") {
					source = v
				}
			}
		}
		if created.IsZero() {
			created = t.Modified(name)
		}
		p := Page{ID: ids[name], Notebook: notebook, Section: section, Title: cleanTitle(title, "Untitled"), Created: created, Source: source}
		// The rest of the front matter (tags, aliases, other tools' own)
		// comes along as it is.
		p.Extra = doc.WithoutKeys(meta.Extra, "title", doc.KeyCreated)
		if source != "" {
			p.Extra = doc.WithoutKeys(p.Extra, "source", "source_url")
		}
		p.Doc = doc.ParseMarkdown(embeds(body, path.Dir(name), top, all, named))
		p.Files = localLinks(p.Doc, path.Dir(name), ids, all, t.Read)
		if err := sink(p); err != nil {
			return err
		}
	}
	return nil
}

// localLinks points a page's relative links at what they name: another
// page being imported (ids, by its path) becomes a link to it; a file of
// the tree (all) comes along as one of the page's Files, once however
// many ways the page writes its address. base is the page's own folder;
// other links stay as they are.
func localLinks(d *doc.Node, base string, ids map[string]string, all map[string]bool, read func(target string) ([]byte, error)) map[string]File {
	files := map[string]File{}
	srcs := map[string]string{} // a file's path -> the link it is known by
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
		if !all[target] {
			return "", false
		}
		if known, ok := srcs[target]; ok {
			return known, true
		}
		srcs[target] = src
		files[src] = File{Name: path.Base(target), Load: func() ([]byte, error) { return read(target) }}
		return src, true
	})
	return files
}

// embed is a picture or a file put into a page Obsidian's way:
// ![[picture.png]], ![[Files/plan.pdf#page=2]], ![[picture.png|300]].
var embed = regexp.MustCompile(`!\[\[([^\]|#\n]+)(?:#[^\]|\n]*)?(?:\|[^\]\n]*)?\]\]`)

// byName is where each file of a name is, the one nearest the top first:
// Obsidian writes a file's name alone wherever it lies.
func byName(all map[string]bool) map[string]string {
	out := map[string]string{}
	for n := range all {
		k := strings.ToLower(path.Base(n))
		if was, ok := out[k]; !ok || len(n) < len(was) || (len(n) == len(was) && n < was) {
			out[k] = n
		}
	}
	return out
}

// embeds writes those of a page in the folder base as Markdown's own
// pictures and links, which localLinks then takes along. A page put into
// another, a file that is not there, and what stands in a code block stay
// as they are.
func embeds(body []byte, base, top string, all map[string]bool, named map[string]string) []byte {
	if !bytes.Contains(body, []byte("![[")) {
		return body
	}
	lines := strings.SplitAfter(string(body), "\n")
	code := false
	for i, l := range lines {
		if t := strings.TrimSpace(l); strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			code = !code
		}
		if code {
			continue
		}
		lines[i] = embed.ReplaceAllStringFunc(l, func(s string) string {
			name := strings.TrimSpace(embed.FindStringSubmatch(s)[1])
			target := path.Join(base, name)
			if !all[target] {
				target = path.Join(top, name)
			}
			if !all[target] {
				target = named[strings.ToLower(path.Base(name))]
			}
			rel, err := filepath.Rel(base, target)
			ext := strings.ToLower(path.Ext(target))
			if target == "" || err != nil || ext == ".md" || ext == ".markdown" {
				return s
			}
			src := strings.NewReplacer("(", "%28", ")", "%29").Replace((&url.URL{Path: filepath.ToSlash(rel)}).EscapedPath())
			link := "[" + strings.NewReplacer("[", "", "]", "").Replace(path.Base(target)) + "](" + src + ")"
			switch ext {
			case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".bmp", ".avif":
				return "!" + link
			}
			return link
		})
	}
	return []byte(strings.Join(lines, ""))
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
