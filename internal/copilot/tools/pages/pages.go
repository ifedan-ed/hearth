// Package pages is the Copilot's interactive pages, offered on demand:
// make_page writes an HTML page (a quiz, flashcards, a calculator, a
// simulation, a chart to play with) that the chat shows beside the
// answer, working, in a sandboxed frame; edit_page changes one as a new
// page. A page is kept with the chat (tool.Pages) and delivered as a new
// file in the person's Copilot folder, or the folder they named
// (files.Deliver: never over a file of theirs, so nothing asks first;
// Maintainer, 2026-12-02: "a deliverable lands in its proper place as a
// file"); an edit is the file's next version while nobody changed it
// meanwhile, else a new file. It runs with no network and no access to
// Hearth (internal/htmlpage), in the chat and in Files alike.
package pages

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"hearth/internal/copilot/tool"
	filestool "hearth/internal/copilot/tools/files"
	"hearth/internal/copilot/tools/pictures"
	filesvc "hearth/internal/files"
	"hearth/internal/htmlpage"
)

// Deps is what the pages module writes with: Files delivers pages (nil
// keeps them in the chat only).
type Deps struct {
	Files *filesvc.Service
}

// module holds the services for the tools' functions.
type module struct{ Deps }

// access is what both tools touch: nothing of the person's.
var access = tool.Access{Area: "pages", Check: "none of the person's data: the page is kept with the person's chat and served sandboxed (htmlpage.Policy: its own origin, no network)"}

// View is what the chat's page card draws (web/src/screens/copilot/views/Page.tsx).
type View struct {
	ID    int64  `json:"id"`
	Key   string `json:"key"`
	Title string `json:"title"`
	// Size is the page's length in bytes, shown on the card.
	Size int `json:"size"`
	// File is the file it was delivered as (0: none) and Path where.
	File int64  `json:"file,omitempty"`
	Path string `json:"path,omitempty"`
}

// Module is the pages module.
func Module(d Deps) tool.Module {
	m := module{d}
	return tool.Module{Name: "pages", Tools: []*tool.Tool{m.makePage(), m.editPage()},
		OnDemand: &tool.OnDemand{Summary: "interactive HTML pages shown working: quizzes, calculators, simulations, games",
			Hints: []string{"html", "interactive", "quiz", "quizzes", "flashcards", "calculator", "simulation", "simulator", "widget", "game", "webpage"}}}
}

// rules is what both descriptions say of a page, short (on-demand
// declarations ride on every later turn of the chat).
const rules = "The page runs sandboxed: inline script and style only, no network, no storage, no files from outside " +
	"(pictures and fonts as data: URLs, charts as inline SVG or canvas). Make it work on a phone and in light and dark."

func (m module) makePage() *tool.Tool {
	return &tool.Tool{
		Name:  "make_page",
		Areas: tool.Areas{tool.AreaFiles: tool.Part},
		Title: "Make a page",
		Description: "Make an interactive HTML page shown working beside your answer (a quiz, flashcards, a calculator, a simulation, a game, an interactive chart). " +
			rules + " html is a whole document or the body's content. It is saved in the person's Copilot folder, or folder if they named one.",
		Params:  `{"type":"object","properties":{"title":{"type":"string"},"html":{"type":"string"},"folder":{"type":"string"}},"required":["title","html"]}`,
		Access:  access,
		Timeout: 20 * time.Second, MaxResult: 2000,
		Label: func(a tool.Args) string { return "Making " + tool.OneLine(a.Str("title"), 60) },
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			title := strings.TrimSpace(c.Args.Str("title"))
			if title == "" {
				return tool.Result{}, tool.Refuse("the page needs a title")
			}
			return m.keep(ctx, c, title, c.Args.Raw("html"), tool.Page{})
		},
	}
}

func (m module) editPage() *tool.Tool {
	return &tool.Tool{
		Name:  "edit_page",
		Areas: tool.Areas{tool.AreaFiles: tool.Part},
		Title: "Change a page",
		Description: "Change a page made in this chat (make_page's page number): edits (each find occurs once in its HTML and is replaced) or the whole new html. " +
			"The changed page is a new page beside the old. " + rules,
		Params:  `{"type":"object","properties":{"page":{"type":"integer"},"title":{"type":"string","description":"A new title, if it changes"},` + tool.EditsParam + `,"html":{"type":"string"}},"required":["page"]}`,
		Access:  access,
		Timeout: 20 * time.Second, MaxResult: 2000,
		Label: func(a tool.Args) string { return "Changing page " + a.Str("page") },
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			if c.Pages == nil {
				return tool.Result{}, tool.Refuse("pages are made in a chat")
			}
			old, err := c.Pages.Get(ctx, c.Args.Num("page"))
			if err != nil {
				return tool.Result{}, err
			}
			now, err := tool.EditText(old.HTML, c.Args, "html", "the page")
			if err != nil {
				return tool.Result{}, err
			}
			title := strings.TrimSpace(c.Args.Str("title"))
			if title == "" {
				title = old.Title
			}
			if now == old.HTML && title == old.Title {
				return tool.Result{}, tool.Refuse("the change changes nothing")
			}
			return m.keep(ctx, c, title, now, old)
		},
	}
}

// keep checks a page, makes it a whole document, keeps it with the chat
// and delivers it as a file (from: the page it was changed from, whose
// file it becomes the next version of); the result tells the model its
// number and the card its key and file.
func (m module) keep(ctx context.Context, c *tool.Call, title, html string, from tool.Page) (tool.Result, error) {
	if c.Pages == nil {
		return tool.Result{}, tool.Refuse("pages are made in a chat")
	}
	if err := htmlpage.Check(html); err != nil {
		return tool.Result{}, tool.Refuse(err.Error())
	}
	doc := htmlpage.Document(title, html)
	p, err := c.Pages.Keep(ctx, tool.Page{Title: title, HTML: doc, From: from.ID})
	if err != nil {
		return tool.Result{}, err
	}
	view := View{ID: p.ID, Key: p.Key, Title: title, Size: len(doc)}
	where, err := m.deliver(ctx, c, p.ID, title, doc, from)
	switch {
	case errors.Is(err, filestool.ErrNotDelivered):
		where = delivered{text: "It stays in this chat (the Copilot is kept out of their files)."}
	case err != nil:
		text, ok := filestool.NotSaved(err)
		if !ok {
			return tool.Result{}, err
		}
		where = delivered{text: text}
	default:
		view.File, view.Path = where.id, where.path
	}
	verb := "Made"
	if from.ID != 0 {
		verb = fmt.Sprintf("Changed page %d into", from.ID)
	}
	return tool.Result{
		Text: fmt.Sprintf("%s page %d, %q, shown working to the person beside your answer (do not repeat its code). %s "+
			"To change it, call edit_page with page %d.", verb, p.ID, title, where.text, p.ID),
		Note: "made", View: view}, nil
}

// delivered is where a page was written, and what the model is told.
type delivered struct {
	id   int64
	path string
	text string
}

// deliver writes the page as a file: an edit as the next version of the
// file its page was written to, while that file is as it was written;
// anything else (a new page, the file changed or gone) as a new file.
func (m module) deliver(ctx context.Context, c *tool.Call, id int64, title, doc string, from tool.Page) (delivered, error) {
	if m.Files == nil || c.Off(tool.AreaFiles) {
		return delivered{}, filestool.ErrNotDelivered
	}
	if from.File != 0 && from.FileETag != "" {
		if p, _, err := m.Files.PathOfID(ctx, c.Person.Files, from.File); err == nil {
			n, _, err := m.Files.Write(ctx, c.Person.Files, p, strings.NewReader(doc), int64(len(doc)), filesvc.WriteOptions{IfMatch: from.FileETag})
			if err == nil {
				if err := c.Pages.Delivered(ctx, id, n.ID, n.ETag); err != nil {
					return delivered{}, err
				}
				return delivered{n.ID, n.Path, "Saved over its file " + n.Path + " (the old page stays a version)."}, nil
			}
		}
	}
	n, err := filestool.Deliver(ctx, m.Files, c, c.Args.Str("folder"), pictures.TitleName(title, "Page")+".html", []byte(doc))
	if err != nil {
		return delivered{}, err
	}
	if err := c.Pages.Delivered(ctx, id, n.ID, n.ETag); err != nil {
		return delivered{}, err
	}
	text := n.Where
	if from.File != 0 {
		text = "The earlier file was changed or moved meanwhile, so this is a new file. " + text
	}
	return delivered{n.ID, n.Path, text}, nil
}
