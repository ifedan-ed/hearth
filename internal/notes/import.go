package notes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
	"time"

	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/notes/doc"
	"hearth/internal/notes/importer"
)

// Import kinds.
const (
	ImportJoplin   = "joplin"   // .jex
	ImportEvernote = "evernote" // .enex
	ImportOneNote  = "onenote"  // .one, .onepkg, OneDrive's .zip, or a .mht page
	ImportMarkdown = "markdown" // .zip of Markdown (a notes folder, Joplin's Markdown, Obsidian)
)

// NotesImported says what an import made, and what it could not bring
// in (in words, for the person).
type NotesImported struct {
	Notebooks []NoteRef `json:"notebooks"`
	Sections  int       `json:"sections"`
	Pages     int       `json:"pages"`
	Skipped   []string  `json:"skipped"`
}

// Upload is an export file to import, read from a temporary file.
type Upload interface {
	io.Reader
	io.ReaderAt
}

// Import reads another app's export into new notebooks of u's. name is
// the notebook's name for formats that carry none (Evernote, OneNote,
// Markdown zips); Joplin's own notebooks keep their names.
func (s *Service) Import(ctx context.Context, u files.User, kind, name string, r Upload, size int64) (NotesImported, error) {
	name, err := cleanName(name)
	if err != nil {
		name = "Imported"
	}
	im := &importing{ctx: ctx, s: s, u: u, books: map[string]string{}, sections: map[string]string{}}
	switch kind {
	case ImportJoplin:
		err = importer.Joplin(r, im.page)
	case ImportEvernote:
		err = importer.Evernote(r, name, im.page)
	case ImportOneNote:
		// OneNote's own files and its .mht pages are told apart by their
		// first bytes, so one choice in the dialog covers all of them.
		if f := importer.SniffOneNote(r); f == importer.FormatMHT {
			err = importer.OneNote(r, name, importer.General, im.page)
		} else {
			var rep importer.OneNoteReport
			rep, err = importer.OneNoteFile(ctx, r, size, f, name, name, im.page)
			im.skipped = append(im.skipped, rep.Skipped...)
		}
	case ImportMarkdown:
		var t importer.Tree
		if t, err = importer.Zip(r, size); err == nil {
			err = importer.Markdown(t, name, im.page)
		}
	default:
		return NotesImported{}, fault.Invalid("bad_kind", "Unknown kind of export")
	}
	if err != nil {
		var f *fault.Error
		if !errors.As(err, &f) && im.pages == 0 {
			// The file itself could not be read: the person's mistake.
			return im.result(), fault.Invalid("bad_export", "That file could not be read: "+err.Error())
		}
	}
	return im.done(err)
}

// ImportFolder reads a folder of u's Files holding Markdown notes (a
// notes app's folder, as it syncs into Files) into a
// new notebook. The folder is left as it is.
func (s *Service) ImportFolder(ctx context.Context, u files.User, folder, name string) (NotesImported, error) {
	n, err := s.files.Stat(ctx, u, folder)
	if err != nil {
		return NotesImported{}, err
	}
	if !n.IsDir {
		return NotesImported{}, files.ErrNotDir
	}
	if name, err = cleanName(name); err != nil {
		name = n.Name
	}
	im := &importing{ctx: ctx, s: s, u: u, books: map[string]string{}, sections: map[string]string{}}
	return im.done(importer.Markdown(&filesTree{ctx: ctx, s: s, u: u, root: n.Path}, name, im.page))
}

// importing writes imported pages as they come.
type importing struct {
	ctx      context.Context
	s        *Service
	u        files.User
	books    map[string]string // importer's notebook name -> its folder
	sections map[string]string // notebook folder + "\x00" + section -> folder
	made     []NoteRef
	pages    int
	skipped  []string
	// ids are the pages written, whose links between each other (by id,
	// as the importers make them) are written by name once all are in.
	ids []string
}

// linked writes the imported pages' links by name ([[Page]]): only now
// does every page they point at have its name.
func (im *importing) linked() {
	for _, id := range im.ids {
		if _, err := im.s.upgradeLinks(im.ctx, im.u, id); err != nil {
			im.s.log.WarnContext(im.ctx, "notes: imported page's links not written by name", "page", id, "err", err)
		}
	}
}

// done ends an import. One that stopped part of the way says so with what
// it made: an error alone would hide the pages that are in.
func (im *importing) done(err error) (NotesImported, error) {
	im.linked()
	if err != nil && im.pages > 0 {
		im.s.log.WarnContext(im.ctx, "notes: an import stopped part of the way", "pages", im.pages, "err", err)
		im.skipped = append([]string{"Everything after the first " + strconv.Itoa(im.pages) + " pages: " + err.Error()}, im.skipped...)
		err = nil
	}
	return im.result(), err
}

// maxSkipped bounds the skipped list sent back (a damaged notebook can
// miss a picture on every page); the count of the rest is said.
const maxSkipped = 50

func (im *importing) result() NotesImported {
	out := NotesImported{Notebooks: im.made, Sections: len(im.sections), Pages: im.pages, Skipped: im.skipped}
	if out.Notebooks == nil {
		out.Notebooks = []NoteRef{}
	}
	if len(out.Skipped) > maxSkipped {
		out.Skipped = append(out.Skipped[:maxSkipped:maxSkipped], fmt.Sprintf("and %d more", len(im.skipped)-maxSkipped))
	}
	if out.Skipped == nil {
		out.Skipped = []string{}
	}
	return out
}

// notebook makes (once) the notebook an imported page goes in, under a
// free name.
func (im *importing) notebook(ctx context.Context, name string) (string, error) {
	if p, ok := im.books[name]; ok {
		return p, nil
	}
	clean, err := cleanName(name)
	if err != nil || clean == resourceDir {
		clean = "Imported"
	}
	if _, err := im.s.files.Mkdir(ctx, im.u, "/"+Root); err != nil && !errors.Is(err, files.ErrExists) {
		return "", err
	}
	_, children, err := im.s.files.List(ctx, im.u, "/"+Root)
	if err != nil {
		return "", err
	}
	taken := map[string]bool{}
	for _, c := range children {
		taken[strings.ToLower(c.Name)] = true
	}
	p := freePath("/"+Root, clean, func(n string) bool { return taken[n] })
	n, err := im.s.files.Mkdir(ctx, im.u, p)
	if err != nil {
		return "", err
	}
	im.books[name] = n.Path
	im.made = append(im.made, NoteRef{ID: n.ID, Name: n.Name})
	return n.Path, nil
}

// section makes (once) the section an imported page goes in, with the
// colour and place the source gave it.
func (im *importing) section(ctx context.Context, notebook string, p importer.Page) (string, error) {
	key := notebook + "\x00" + p.Section
	if dir, ok := im.sections[key]; ok {
		return dir, nil
	}
	dir := notebook + "/" + sectionName(p.Section)
	n, err := im.s.files.Mkdir(ctx, im.u, dir)
	if err != nil && !errors.Is(err, files.ErrExists) {
		return "", err
	}
	if err == nil && (p.SectionColor != "" || p.SectionOrder > 0) {
		// The source's colour and order go into the notebook's settings
		// file (an order key per place, so sections sort as they did).
		nb, serr := im.s.files.Stat(ctx, im.u, notebook)
		if serr != nil {
			return "", serr
		}
		if err := im.s.changeSettings(ctx, im.u, nb, func(raw map[string]json.RawMessage) error {
			secs := sectionsOf(raw)
			m := secs[n.Name]
			if m == nil {
				m = map[string]json.RawMessage{}
			}
			setKey(m, "color", p.SectionColor)
			if p.SectionOrder > 0 {
				setKey(m, "order", rankKey(p.SectionOrder))
			}
			secs[n.Name] = m
			putSections(raw, secs)
			return nil
		}); err != nil {
			return "", err
		}
	}
	im.sections[key] = dir
	return dir, nil
}

// page stores one imported page with its files.
func (im *importing) page(p importer.Page) error {
	ctx := im.ctx
	if im.pages >= importer.MaxPages {
		return fmt.Errorf("more than %d pages", importer.MaxPages)
	}
	if p.Doc == nil {
		im.skipped = append(im.skipped, p.Skipped...)
		return nil
	}
	nb, err := im.notebook(ctx, p.Notebook)
	if err != nil {
		return err
	}
	sec, err := im.section(ctx, nb, p)
	if err != nil {
		return err
	}
	d, meta, err := im.s.importedDoc(ctx, im.u, nb, &p)
	if err != nil {
		return err
	}
	if p.Order > 0 {
		meta.Order = rankKey(p.Order)
	}
	im.skipped = append(im.skipped, p.Skipped...)
	id, _, err := im.s.writeNewPage(ctx, im.u, sec, p.Title, meta, d, time.Time{})
	if errors.Is(err, ErrTooLarge) {
		im.skipped = append(im.skipped, p.Title+": too large for a page (over 8 MB)")
		return nil
	}
	if err != nil {
		return err
	}
	im.ids = append(im.ids, id)
	im.pages++
	return nil
}

// sectionName is the folder name for an imported section.
func sectionName(name string) string {
	clean, err := cleanName(name)
	if err != nil || clean == resourceDir {
		return FirstSection
	}
	return clean
}

// importedDoc stores an imported page's files in its notebook's
// _resources, points the page at them, and makes its front matter.
func (s *Service) importedDoc(ctx context.Context, u files.User, notebook string, p *importer.Page) (*doc.Node, doc.Meta, error) {
	stored := map[string]string{}
	for key, f := range p.Files {
		data := f.Data
		if f.Load != nil {
			var err error
			if data, err = f.Load(); err != nil {
				// Not to be read, or too large: its link stays as it was.
				p.Skipped = append(p.Skipped, p.Title+": "+f.Name+" could not be read")
				continue
			}
		}
		r, err := s.storeBytes(ctx, u, notebook, f.Name, data)
		if err != nil {
			return nil, doc.Meta{}, err
		}
		stored[key] = r.Src
	}
	doc.MapSrc(p.Doc, func(src string) string {
		if v, ok := stored[src]; ok {
			return v
		}
		return src
	})
	doc.Walk(p.Doc, func(n *doc.Node) {
		for i, m := range n.Marks {
			if href, ok := m.Attrs["href"].(string); ok && m.Type == "link" {
				if v, ok := stored[href]; ok {
					n.Marks[i].Attrs = map[string]any{"href": v}
				}
			}
		}
	})
	// Written and read once, so the stored page is exactly what the
	// editor will load (a lone link to a file becomes an attachment).
	d := doc.ParseMarkdown([]byte(doc.Markdown(p.Doc)))
	created := p.Created
	if created.IsZero() {
		created = time.Now()
	}
	meta := doc.Meta{ID: p.ID, Created: created.UTC().Truncate(time.Second), Extra: append(sourceLine(p.Source), p.Extra...)}
	// Read back too, for the tags among the extra lines.
	meta, _ = doc.SplitMeta(doc.Render(meta, doc.Empty()))
	return d, meta, nil
}

// filesTree is a folder of u's Files as an importer.Tree.
type filesTree struct {
	ctx  context.Context
	s    *Service
	u    files.User
	root string
}

func (t *filesTree) Names() ([]string, error) {
	var out []string
	var walk func(dir string, depth int) error
	walk = func(dir string, depth int) error {
		if depth > 8 || len(out) > importer.MaxPages*2 {
			return nil
		}
		_, children, err := t.s.files.List(t.ctx, t.u, dir)
		if err != nil {
			return err
		}
		for _, c := range children {
			if c.IsDir {
				if err := walk(c.Path, depth+1); err != nil {
					return err
				}
				continue
			}
			out = append(out, strings.TrimPrefix(c.Path, t.root+"/"))
		}
		return nil
	}
	return out, walk(t.root, 0)
}

func (t *filesTree) Read(name string) ([]byte, error) {
	r, _, err := t.s.files.Read(t.ctx, t.u, path.Join(t.root, name), 0, -1)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, importer.MaxFile+1))
	if err == nil && len(b) > importer.MaxFile {
		return nil, fmt.Errorf("%s is too large", name)
	}
	return b, err
}

func (t *filesTree) Modified(name string) time.Time {
	n, err := t.s.files.Stat(t.ctx, t.u, path.Join(t.root, name))
	if err != nil {
		return time.Time{}
	}
	return n.MTime.UTC().Truncate(time.Second)
}
