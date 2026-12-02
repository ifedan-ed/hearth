// Package pages is the Copilot's interactive pages, offered on demand:
// make_page writes an HTML page (a quiz, flashcards, a calculator, a
// simulation, a chart to play with) that the chat shows beside the
// answer, working, in a sandboxed frame; edit_page changes one as a new
// page. A page is kept with the chat (tool.Pages), never in the person's
// files until they press Save to Files on it, and runs with no network
// and no access to Hearth (internal/htmlpage): it touches none of the
// person's data, so making one asks nothing.
//
// To put an .html file straight into the person's files, create_file
// writes it (confirmed, as every file is); Files then shows it the same
// sandboxed way.
package pages

import (
	"context"
	"fmt"
	"strings"
	"time"

	"hearth/internal/copilot/tool"
	"hearth/internal/htmlpage"
)

// access is what both tools touch: nothing of the person's.
var access = tool.Access{Area: "pages", Check: "none of the person's data: the page is kept with the person's chat and served sandboxed (htmlpage.Policy: its own origin, no network)"}

// View is what the chat's page card draws (web/src/screens/copilot/views/Page.tsx).
type View struct {
	ID    int64  `json:"id"`
	Key   string `json:"key"`
	Title string `json:"title"`
	// Size is the page's length in bytes, shown on the card.
	Size int `json:"size"`
}

// Module is the pages module.
func Module() tool.Module {
	return tool.Module{Name: "pages", Tools: []*tool.Tool{makePage(), editPage()},
		OnDemand: &tool.OnDemand{Summary: "interactive HTML pages shown working: quizzes, calculators, simulations, games",
			Hints: []string{"html", "interactive", "quiz", "quizzes", "flashcards", "calculator", "simulation", "simulator", "widget", "game", "webpage"}}}
}

// rules is what both descriptions say of a page, short (on-demand
// declarations ride on every later turn of the chat).
const rules = "The page runs sandboxed: inline script and style only, no network, no storage, no files from outside " +
	"(pictures and fonts as data: URLs, charts as inline SVG or canvas). Make it work on a phone and in light and dark."

func makePage() *tool.Tool {
	return &tool.Tool{
		Name:  "make_page",
		Title: "Make a page",
		Description: "Make an interactive HTML page shown working beside your answer (a quiz, flashcards, a calculator, a simulation, a game, an interactive chart). " +
			rules + " html is a whole document or the body's content.",
		Params:  `{"type":"object","properties":{"title":{"type":"string"},"html":{"type":"string"}},"required":["title","html"]}`,
		Access:  access,
		Timeout: 20 * time.Second, MaxResult: 2000,
		Label: func(a tool.Args) string { return "Making " + tool.OneLine(a.Str("title"), 60) },
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			title := strings.TrimSpace(c.Args.Str("title"))
			if title == "" {
				return tool.Result{}, tool.Refuse("the page needs a title")
			}
			return keep(ctx, c, title, c.Args.Raw("html"), 0)
		},
	}
}

func editPage() *tool.Tool {
	return &tool.Tool{
		Name:  "edit_page",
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
			return keep(ctx, c, title, now, old.ID)
		},
	}
}

// keep checks a page, makes it a whole document and keeps it with the
// chat; the result tells the model its number and the card its key.
func keep(ctx context.Context, c *tool.Call, title, html string, from int64) (tool.Result, error) {
	if c.Pages == nil {
		return tool.Result{}, tool.Refuse("pages are made in a chat")
	}
	if err := htmlpage.Check(html); err != nil {
		return tool.Result{}, tool.Refuse(err.Error())
	}
	doc := htmlpage.Document(title, html)
	p, err := c.Pages.Keep(ctx, tool.Page{Title: title, HTML: doc, From: from})
	if err != nil {
		return tool.Result{}, err
	}
	verb := "Made"
	if from != 0 {
		verb = fmt.Sprintf("Changed page %d into", from)
	}
	return tool.Result{
		Text: fmt.Sprintf("%s page %d, %q, shown working to the person beside your answer (do not repeat its code). "+
			"To change it, call edit_page with page %d; the person saves it to their files from the page itself.", verb, p.ID, title, p.ID),
		Note: "made", View: View{ID: p.ID, Key: p.Key, Title: title, Size: len(doc)}}, nil
}
