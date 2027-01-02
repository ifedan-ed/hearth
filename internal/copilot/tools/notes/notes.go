// Package notes is the Copilot's Notes actions, offered on demand
// (tool.OnDemand): a new page in a notebook's section from Markdown, and
// Markdown added at the end of a page. Each is a proposal showing the
// text exactly as it will be written; nothing changes before the
// person's yes.
//
// Reading notes needs no tool of its own: pages are Markdown files, and
// the content search (index) and read_file find and read them. So a page
// is named here by its file's path, as those tools give it.
//
// Every call goes through notes.Service as the person (Notebooks,
// CreatePage, PageByFile, Page: their notebooks and those shared with
// them, with the share's rights). Adding to a page writes its file
// through files.Service as the person, over the version the proposal
// was made from (If-Match), the way any outside edit reaches a page:
// Notes' own file observer then indexes it again, starts the page's
// co-editing state again from the file and tells open editors to
// reload. Saving through the editor's save without the co-editing state
// would leave that state behind the file, and the next editor to open
// the page would load the old text over the new.
package notes

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/copilot/tool"
	filesvc "hearth/internal/files"
	notesvc "hearth/internal/notes"
	"hearth/internal/notes/doc"
)

// Deps is what the module works with.
type Deps struct {
	Notes *notesvc.Service
	Files *filesvc.Service
}

type module struct{ Deps }

// Bounds: the text one call writes, what the card shows of it, and the
// largest page added to (Notes reads pages up to 8 MB).
const (
	maxText  = 200_000
	maxShown = 6000
	maxPage  = 8 << 20
)

// Actions is the Notes actions module.
func Actions(d Deps) tool.Module {
	m := module{d}
	return tool.Module{Name: "notes_actions", Tools: []*tool.Tool{m.create(), m.appendTo()},
		OnDemand: &tool.OnDemand{Summary: "write or add to note pages",
			Hints: []string{"note", "notes", "notebook", "jot"}}}
}

func (m module) on() bool { return m.Notes != nil && m.Files != nil }

// markdown is the call's text as Notes will write it: read into the
// editor's document and written out again, so the card shows exactly
// the Markdown the page file gets (Notes' own spelling of lists, marks
// and headings).
func markdown(c *tool.Call) (*doc.Node, string, error) {
	raw := c.Args.Raw("markdown")
	if strings.TrimSpace(raw) == "" {
		return nil, "", tool.Refuse("markdown is empty")
	}
	if len([]rune(raw)) > maxText {
		return nil, "", tool.Refuse(fmt.Sprintf("at most %d characters at once", maxText))
	}
	d := doc.ParseMarkdown([]byte(raw))
	return d, strings.TrimSpace(string(doc.Render(doc.Meta{}, d))), nil
}

// shown is a text for the card: whole, or its start and how much more.
func shown(s string) string {
	r := []rune(s)
	if len(r) <= maxShown {
		return s
	}
	return string(r[:maxShown]) + fmt.Sprintf("\n[... and %d more characters, written as well]", len(r)-maxShown)
}

// Link is where a page opens.
func Link(id string) string { return "/notes/p/" + id }

func (m module) create() *tool.Tool {
	return &tool.Tool{
		Name:  "create_note_page",
		Areas: tool.Areas{tool.AreaFiles: tool.Never, tool.AreaNotes: tool.Whole},
		Title: "Write a note page",
		Kind:  tool.Action,
		Description: "Make a new page in one of the person's notebooks from Markdown. notebook and section are names; " +
			"leave notebook out for their default folder (the notebook Notes, section Notes, made when missing).",
		Params: `{"type":"object","properties":{"title":{"type":"string"},"markdown":{"type":"string"},"notebook":{"type":"string"},"section":{"type":"string"}},` +
			`"required":["title","markdown"]}`,
		Access: tool.Access{Area: "notes", Check: "notes.Service as the person: a notebook of theirs or shared with them that they may write in (CreatePage)"},
		Needs:  m.on, Cites: []string{"file"}, MarkdownFields: []string{"Text"},
		Timeout: 30 * time.Second, MaxResult: 2000,
		Label: func(a tool.Args) string { return "Writing the page " + strconv.Quote(a.Str("title")) },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			nb, sec, text, _, err := m.planCreate(ctx, c, false)
			if err != nil {
				return tool.Proposal{}, err
			}
			// Of two notebooks with one name, theirs and a shared one, the
			// card says which.
			in := nb.Name
			if nb.Shared && nb.Owner != "" {
				in += " (shared by " + nb.Owner + ")"
			}
			return tool.Proposal{Summary: "Write the page " + strconv.Quote(c.Args.Str("title")) + " in " + nb.Name, Fields: []tool.ActionField{
				{Label: "Notebook", Value: in}, {Label: "Section", Value: sec.Name}, {Label: "Title", Value: c.Args.Str("title")},
				{Label: "Text", Value: shown(text)}}}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			nb, sec, _, d, err := m.planCreate(ctx, c, true)
			if err != nil {
				return tool.Result{}, err
			}
			p, err := m.Notes.CreatePage(ctx, c.Person.Files, sec.ID, notesvc.NewNotePage{Title: c.Args.Str("title"), Doc: d})
			if err != nil {
				return tool.Result{}, err
			}
			n, err := c.Sources.Number(ctx, "file", strconv.FormatInt(p.FileID, 10), p.Title, Link(p.ID), nb.Name+" › "+sec.Name)
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Result{Text: fmt.Sprintf("Done: [%d] %s is in %s › %s (%s).", n, p.Title, nb.Name, sec.Name, p.Path), Note: "page written", Link: Link(p.ID)}, nil
		},
	}
}

// planCreate finds the notebook and section a new page goes in, by their
// names (any case), and the page's document and text. With no notebook
// named the page goes into the person's default folder, as a page made
// outside a folder in Notes does (docs/decisions.md, 2026-12-09, "Notes'
// default folder"); a section named then is looked for in the default's
// notebook. The proposal changes nothing, so a missing default folder is
// shown by its names and made only by the run (create).
func (m module) planCreate(ctx context.Context, c *tool.Call, create bool) (notesvc.Notebook, notesvc.NoteSection, string, *doc.Node, error) {
	fail := func(err error) (notesvc.Notebook, notesvc.NoteSection, string, *doc.Node, error) {
		return notesvc.Notebook{}, notesvc.NoteSection{}, "", nil, err
	}
	if strings.TrimSpace(c.Args.Str("title")) == "" {
		return fail(tool.Refuse("the page needs a title"))
	}
	d, text, err := markdown(c)
	if err != nil {
		return fail(err)
	}
	books, err := m.Notes.Notebooks(ctx, c.Person.Files)
	if err != nil {
		return fail(err)
	}
	want := strings.ToLower(c.Args.Str("notebook"))
	var nb notesvc.Notebook
	var sec notesvc.NoteSection
	if want == "" {
		if nb, sec, err = m.defaultFolder(ctx, c, books, create); err != nil {
			return fail(err)
		}
	} else {
		i := slices.IndexFunc(books, func(b notesvc.Notebook) bool { return strings.ToLower(b.Name) == want })
		if i < 0 {
			var names []string
			for _, b := range books {
				names = append(names, b.Name)
			}
			return fail(tool.Refuse("no notebook " + strconv.Quote(c.Args.Str("notebook")) + "; the notebooks are " + strings.Join(names, ", ")))
		}
		nb = books[i]
		if !nb.CanEdit {
			return fail(tool.Refuse("you may only read the notebook " + nb.Name))
		}
		if len(nb.Sections) == 0 {
			return fail(tool.Refuse("the notebook " + nb.Name + " has no section; add one in Notes first"))
		}
		sec = nb.Sections[0]
	}
	if want := strings.ToLower(c.Args.Str("section")); want != "" {
		j := slices.IndexFunc(nb.Sections, func(s notesvc.NoteSection) bool { return strings.ToLower(s.Name) == want })
		if j < 0 {
			var names []string
			for _, s := range nb.Sections {
				names = append(names, s.Name)
			}
			return fail(tool.Refuse("no section " + strconv.Quote(c.Args.Str("section")) + " in " + nb.Name + "; its sections are " + strings.Join(names, ", ")))
		}
		sec = nb.Sections[j]
	}
	if want != "" {
		// What the proposal named is what the run writes into. The
		// default folder is not pinned by name: before it is made it has
		// no notebook to be found by its name, and the run's default is
		// the person's at the yes.
		c.Args["notebook"], c.Args["section"] = nb.Name, sec.Name
	}
	return nb, sec, text, d, nil
}

func (m module) appendTo() *tool.Tool {
	return &tool.Tool{
		Name:  "append_note_page",
		Areas: tool.Areas{tool.AreaFiles: tool.Never, tool.AreaNotes: tool.Whole},
		Title: "Add to a note page",
		Kind:  tool.Action,
		Description: "Add Markdown at the end of one of the person's note pages, named by its file's path (as search and read_file give it, " +
			"/Notebooks/<notebook>/<section>/<page>.md). The page's text before stays as a version.",
		Params: `{"type":"object","properties":{"path":{"type":"string"},"markdown":{"type":"string"}},"required":["path","markdown"]}`,
		Access: tool.Access{Area: "notes", Check: "notes.Service as the person (PageByFile, Page: a page they see, CanEdit); the file written through files.Service as the person over the version shown (If-Match)"},
		Needs:  m.on, Cites: []string{"file"}, MarkdownFields: []string{"Added at the end"},
		Timeout: 30 * time.Second, MaxResult: 2000,
		Label: func(a tool.Args) string { return "Adding to " + strings.TrimSuffix(path.Base(a.Str("path")), ".md") },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			p, text, err := m.planAppend(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			return tool.Proposal{Summary: "Add to the page " + strconv.Quote(p.Title), Fields: []tool.ActionField{
				{Label: "Page", Value: p.Title}, {Label: "Where", Value: p.Notebook.Name + " › " + p.Section.Name},
				{Label: "Added at the end", Value: shown(text)}, {Label: "Before", Value: "the page's text before stays as a version"}}}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			p, text, err := m.planAppend(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			rc, n, err := m.Files.Read(ctx, c.Person.Files, p.Path, 0, -1)
			if err != nil {
				return tool.Result{}, err
			}
			old, err := io.ReadAll(io.LimitReader(rc, maxPage+1))
			rc.Close()
			if err != nil {
				return tool.Result{}, err
			}
			if n.ETag != p.ETag {
				return tool.Result{}, tool.Refuse(p.Title + " changed while waiting; read it again and propose the addition anew")
			}
			next := append(bytes.TrimRight(old, "\n"), []byte("\n\n"+text+"\n")...)
			if len(next) > maxPage {
				return tool.Result{}, tool.Refuse(p.Title + " would be larger than a page may be (8 MB)")
			}
			saved, _, err := m.Files.Write(ctx, c.Person.Files, p.Path, bytes.NewReader(next), int64(len(next)), filesvc.WriteOptions{IfMatch: p.ETag})
			if errors.Is(err, filesvc.ErrPrecondition) {
				return tool.Result{}, tool.Refuse(p.Title + " changed while waiting; read it again and propose the addition anew")
			}
			if err != nil {
				return tool.Result{}, err
			}
			num, err := c.Sources.Number(ctx, "file", strconv.FormatInt(saved.ID, 10), p.Title, Link(p.ID), p.Notebook.Name+" › "+p.Section.Name)
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Result{Text: fmt.Sprintf("Done: added to [%d] %s.", num, p.Title), Note: "added to " + p.Title, Link: Link(p.ID)}, nil
		},
	}
}

// planAppend is the page a call names (by its file, as the person sees
// it), checked writable and unchanged since the proposal, and the text
// to add.
func (m module) planAppend(ctx context.Context, c *tool.Call) (notesvc.NotePage, string, error) {
	_, text, err := markdown(c)
	if err != nil {
		return notesvc.NotePage{}, "", err
	}
	p := strings.TrimSpace(c.Args.Str("path"))
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	p = path.Clean(p)
	n, err := m.Files.Stat(ctx, c.Person.Files, p)
	if errors.Is(err, filesvc.ErrNotFound) {
		return notesvc.NotePage{}, "", tool.Refuse("there is no " + p + " in your files")
	}
	if err != nil {
		return notesvc.NotePage{}, "", err
	}
	id, err := m.Notes.PageByFile(ctx, c.Person.Files, n.ID)
	if errors.Is(err, notesvc.ErrNotFound) {
		return notesvc.NotePage{}, "", tool.Refuse(p + " is not a page of a notebook; edit_file changes other files")
	}
	if err != nil {
		return notesvc.NotePage{}, "", err
	}
	page, err := m.Notes.Page(ctx, c.Person.Files, id)
	if err != nil {
		return page, "", err
	}
	if !page.CanEdit {
		return page, "", tool.Refuse("you may only read the page " + page.Title)
	}
	if seen := c.Args.Str("etag"); seen != "" && seen != page.ETag {
		return page, "", tool.Refuse(page.Title + " changed after this was proposed; read it again and propose the addition anew")
	}
	c.Args["path"], c.Args["etag"] = page.Path, page.ETag
	return page, text, nil
}

// defaultFolder is the person's default folder and its notebook, as the
// notebooks list marks them; when they have none yet, the folder
// notesvc.DefaultFolder makes: made here when create, else only named.
func (m module) defaultFolder(ctx context.Context, c *tool.Call, books []notesvc.Notebook, create bool) (notesvc.Notebook, notesvc.NoteSection, error) {
	for _, nb := range books {
		if !nb.Default {
			continue
		}
		for _, sec := range nb.Sections {
			if sec.Default {
				return nb, sec, nil
			}
		}
	}
	nb := notesvc.Notebook{Name: notesvc.DefaultName, CanEdit: true}
	sec := notesvc.NoteSection{Name: notesvc.DefaultName}
	if create {
		d, err := m.Notes.DefaultFolder(ctx, c.Person.Files)
		if err != nil {
			return nb, sec, err
		}
		nb.ID, sec.ID = d.NotebookID, d.SectionID
	}
	nb.Sections = []notesvc.NoteSection{sec}
	return nb, sec, nil
}
