package spaces

// The Spaces actions, offered on demand (module spaces_actions): write a
// new page, wiki page or news post, edit a page's text, and add or
// change a list item. Each is a proposal showing what will be written
// (an edit as the difference, line by line); nothing changes before
// the person's yes.
//
// Every write goes through spaces.Service as the person, so their role
// on the space, the page's or list's own permissions, page approval and
// content approval are exactly the web app's. Edits are written over
// the version the proposal was made from: a page's version ("1.2") goes
// into the save (spaces.PageEdit.Over, checked in the save's
// transaction) and an item's version into UpdateItem, so a change
// confirmed after someone else saved is refused, never written over
// theirs.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/copilot/tool"
	"hearth/internal/fault"
	spacesvc "hearth/internal/spaces"
	"hearth/internal/tables/cols"
	"hearth/internal/textdiff"
)

// Bounds: what one call writes, and what the card shows of it.
const (
	maxPageText = 100_000
	maxShown    = 6000
	maxDiff     = 8000
)

var actAccess = tool.Access{Area: "spaces", Check: "spaces.Service as the person: edit on the space, page or list (or a list taking submissions), page and content approval; edits over the version shown"}

// Actions is the Spaces actions module.
func Actions(d Deps) tool.Module {
	m := module{d}
	return tool.Module{Name: "spaces_actions", Tools: []*tool.Tool{m.writePage(), m.editPage(), m.saveItem()},
		OnDemand: &tool.OnDemand{Summary: "write space pages, wiki pages and news; add or change list items",
			Hints: []string{"wiki", "publish", "post", "announce", "announcement", "intranet"}}}
}

// shown is a text for the card: whole, or its start and how much more.
func shown(s string) string {
	r := []rune(s)
	if len(r) <= maxShown {
		return s
	}
	return string(r[:maxShown]) + fmt.Sprintf("\n[... and %d more characters, written as well]", len(r)-maxShown)
}

// pageLink is where a page opens in the web app.
func pageLink(space spacesvc.Space, id int64) string {
	return "/spaces/" + space.Slug + "/pages/" + strconv.FormatInt(id, 10)
}

// blockID is a new text block's id: random, so it never meets one the
// page has.
func blockID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return "cp" + hex.EncodeToString(b)
}

// kinds people know a page by.
var kindNames = map[string]string{"page": "page", "news": "news post", "wiki": "wiki page"}

// afterSave says who sees a page after the action: what PublishPage will
// do for this person (published, or sent to the owners for approval), or
// that it stays a draft. The person's level is the page's (or the
// space's, for a new page).
func afterSave(space spacesvc.Space, kind, level string, publish bool) string {
	switch {
	case kind == "wiki":
		return "published at once (wiki pages need no approval)"
	case !publish:
		return "a draft that only the space's editors see; publish it from the page"
	case space.PageApproval && level != "full":
		return "sent to the space's owners for approval; readers see it once approved"
	}
	return "published: everyone who reads " + space.Title + " sees it"
}

func (m module) writePage() *tool.Tool {
	return &tool.Tool{
		Name:  "write_space_page",
		Areas: tool.Areas{tool.AreaFiles: tool.Never},
		Title: "Write a space page",
		Kind:  tool.Action,
		Description: "Make a new page on a space the person edits, from Markdown: kind page (the default), wiki, or news (a news post, published or " +
			"sent for approval). publish true publishes a page at once (a wiki page always is). parent: a wiki page's parent page number.",
		Params: `{"type":"object","properties":{"space":{"type":"integer"},"kind":{"type":"string","enum":["page","wiki","news"]},"title":{"type":"string"},` +
			`"markdown":{"type":"string"},"publish":{"type":"boolean"},"parent":{"type":"integer"}},"required":["space","title","markdown"]}`,
		Access: actAccess, Cites: []string{"page"}, Needs: m.on,
		Timeout: 30 * time.Second, MaxResult: 2000,
		Label: func(a tool.Args) string { return "Writing the page " + strconv.Quote(a.Str("title")) },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			space, kind, err := m.planWrite(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			what := kindNames[kind]
			verb := "Write the " + what
			if kind == "news" {
				verb = "Post the news"
			}
			fields := []tool.ActionField{{Label: "Space", Value: space.Title}, {Label: "Kind", Value: what}, {Label: "Title", Value: c.Args.Str("title")},
				{Label: "Text", Value: shown(c.Args.Raw("markdown"))},
				{Label: "Who sees it", Value: afterSave(space, kind, space.Level, kind == "news" || c.Args.Bool("publish"))}}
			return tool.Proposal{Summary: verb + " " + strconv.Quote(c.Args.Str("title")) + " on " + space.Title, Fields: fields}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			space, kind, err := m.planWrite(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			p, err := m.Spaces.CreatePage(ctx, c.Person.Spaces, space.ID, spacesvc.NewPage{Kind: kind, Title: c.Args.Str("title"), ParentID: c.Args.Num("parent"),
				Content: spacesvc.Content{Blocks: []spacesvc.Block{{ID: blockID(), Kind: "text", Span: 3, Text: c.Args.Raw("markdown")}}}})
			if err != nil {
				return tool.Result{}, err
			}
			state := "written as a draft"
			if kind != "wiki" && (kind == "news" || c.Args.Bool("publish")) {
				made := p.ID
				if p, err = m.Spaces.PublishPage(ctx, c.Person.Spaces, space.ID, made, ""); err != nil {
					return tool.Result{}, tool.Partly(fmt.Sprintf("the page is written as a draft (page %d), but it could not be published", made), err)
				}
			}
			switch p.State {
			case "published":
				state = "published"
			case "pending":
				state = "sent for approval"
			}
			link := pageLink(space, p.ID)
			n, err := c.Sources.Number(ctx, "page", fmt.Sprintf("%d:%d", space.ID, p.ID), p.Title, link, space.Title+" · "+p.Kind)
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Result{Text: fmt.Sprintf("Done: [%d] %s is on %s (page %d), %s.", n, p.Title, space.Title, p.ID, state), Note: state, Link: link}, nil
		},
	}
}

// planWrite checks a new page's arguments as the person: a space they
// may edit, a known kind, a title and text within bounds.
func (m module) planWrite(ctx context.Context, c *tool.Call) (spacesvc.Space, string, error) {
	kind := c.Args.Str("kind")
	if kind == "" {
		kind = "page"
	}
	if kindNames[kind] == "" {
		return spacesvc.Space{}, "", tool.Refuse("kind is page, wiki or news")
	}
	c.Args["kind"] = kind
	if t := c.Args.Str("title"); t == "" || len([]rune(t)) > 200 {
		return spacesvc.Space{}, "", tool.Refuse("the title needs 1 to 200 characters")
	}
	md := c.Args.Raw("markdown")
	if strings.TrimSpace(md) == "" {
		return spacesvc.Space{}, "", tool.Refuse("markdown is empty")
	}
	if len([]rune(md)) > maxPageText {
		return spacesvc.Space{}, "", tool.Refuse(fmt.Sprintf("at most %d characters on a page", maxPageText))
	}
	if c.Args.Num("parent") != 0 && kind != "wiki" {
		return spacesvc.Space{}, "", tool.Refuse("only wiki pages have a parent")
	}
	space, err := m.Spaces.Get(ctx, c.Person.Spaces, c.Args.Num("space"))
	if err != nil {
		return space, "", err
	}
	if space.Level != "edit" && space.Level != "full" {
		return space, "", tool.Refuse("you may only read the space " + space.Title)
	}
	return space, kind, nil
}

// joint separates a page's text blocks while an edit is made on them as
// one text: a character no edit's find holds, so a find never spans two
// blocks and the blocks come apart again where they were.
const joint = "\n\x00\n"

// pageEdit is an edit of a page's text as planned: the page and its space,
// the text before and after (the text blocks, joined for the card), and
// the content to save.
type pageEdit struct {
	space    spacesvc.Space
	page     spacesvc.Page
	title    string
	old, now string
	content  spacesvc.Content
}

func (m module) editPage() *tool.Tool {
	return &tool.Tool{
		Name:  "edit_space_page",
		Areas: tool.Areas{tool.AreaFiles: tool.Never},
		Title: "Edit a space page",
		Kind:  tool.Action,
		Description: "Change the text of a space page the person edits (space and page numbers as search_spaces gives them): edits (each find occurs once " +
			"in the page's text and is replaced) or the whole new markdown (for a page with one text part); title renames it. publish true " +
			"publishes the change (a wiki page always is). The previous text stays as a version.",
		Params: `{"type":"object","properties":{"space":{"type":"integer"},"page":{"type":"integer"},` + tool.EditsParam +
			`,"markdown":{"type":"string"},"title":{"type":"string"},"publish":{"type":"boolean"}},"required":["space","page"]}`,
		Access: actAccess, Cites: []string{"page"}, Needs: m.on,
		Timeout: 30 * time.Second, MaxResult: 2000,
		Label: func(tool.Args) string { return "Editing a space page" },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			e, err := m.planEdit(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			fields := []tool.ActionField{{Label: "Page", Value: e.page.Title}, {Label: "Space", Value: e.space.Title}}
			if e.title != e.page.Title {
				fields = append(fields, tool.ActionField{Label: "Title", Value: e.page.Title + "\n→ " + e.title})
			}
			if e.now != e.old {
				removed, added := textdiff.Counts(e.old, e.now)
				diff := textdiff.Unified(e.old, e.now, 2)
				if r := []rune(diff); len(r) > maxDiff {
					diff = string(r[:maxDiff]) + "\n[... the rest of the changes are made as well]"
				}
				fields = append(fields, tool.ActionField{Label: "Lines", Value: fmt.Sprintf("%d removed, %d added; version %s stays in its history", removed, added, e.page.Version)},
					tool.ActionField{Label: "Changes", Value: diff})
			}
			fields = append(fields, tool.ActionField{Label: "Who sees it", Value: afterSave(e.space, e.page.Kind, e.page.Level, c.Args.Bool("publish"))})
			return tool.Proposal{Summary: "Edit " + strconv.Quote(e.page.Title) + " on " + e.space.Title, Fields: fields}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			e, err := m.planEdit(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			p, err := m.Spaces.SavePage(ctx, c.Person.Spaces, e.space.ID, e.page.ID, spacesvc.PageEdit{Title: e.title, Content: e.content,
				Comment: "Edited through the Copilot", Over: e.page.Version})
			if errors.Is(err, spacesvc.ErrPageChanged) {
				return tool.Result{}, tool.Refuse(e.page.Title + " changed while waiting; read it again and propose the edit anew")
			}
			if err != nil {
				return tool.Result{}, err
			}
			state := "saved as a draft"
			if p.Kind == "wiki" {
				state = "published"
			} else if c.Args.Bool("publish") {
				if p, err = m.Spaces.PublishPage(ctx, c.Person.Spaces, e.space.ID, p.ID, ""); err != nil {
					return tool.Result{}, tool.Partly("the edit is saved as a draft, but it could not be published", err)
				}
				state = "published"
				if p.State == "pending" {
					state = "sent for approval"
				}
			}
			link := pageLink(e.space, p.ID)
			n, err := c.Sources.Number(ctx, "page", fmt.Sprintf("%d:%d", e.space.ID, p.ID), p.Title, link, e.space.Title+" · "+p.Kind)
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Result{Text: fmt.Sprintf("Done: [%d] %s %s (version %s).", n, p.Title, state, p.Version), Note: state, Link: link}, nil
		},
	}
}

// planEdit reads the page as the person (the latest version, as its
// editors see it), checks they may edit it and that it is the version
// the first proposal was made from, and makes the edit on its text
// blocks. A page with no text block gets one from markdown.
func (m module) planEdit(ctx context.Context, c *tool.Call) (pageEdit, error) {
	var e pageEdit
	space, err := m.Spaces.Get(ctx, c.Person.Spaces, c.Args.Num("space"))
	if err != nil {
		return e, err
	}
	p, err := m.Spaces.Page(ctx, c.Person.Spaces, space.ID, c.Args.Num("page"))
	if err != nil {
		return e, err
	}
	if p.Level != "edit" && p.Level != "full" {
		return e, tool.Refuse("you may only read the page " + p.Title)
	}
	if seen := c.Args.Str("version"); seen != "" && seen != p.Version {
		return e, tool.Refuse(p.Title + " changed after this edit was proposed; read it again and propose the edit anew")
	}
	e.space, e.page, e.title = space, p, p.Title
	if t := c.Args.Str("title"); t != "" {
		if len([]rune(t)) > 200 {
			return e, tool.Refuse("the title needs 1 to 200 characters")
		}
		e.title = t
	}
	var texts []int
	for i, b := range p.Content.Blocks {
		if b.Kind == "text" {
			texts = append(texts, i)
		}
	}
	parts := make([]string, len(texts))
	for j, i := range texts {
		parts[j] = p.Content.Blocks[i].Text
	}
	e.content = spacesvc.Content{Blocks: slices.Clone(p.Content.Blocks)}
	_, hasEdits := c.Args["edits"]
	_, hasWhole := c.Args["markdown"]
	switch {
	case !hasEdits && !hasWhole:
		if e.title == p.Title {
			return e, tool.Refuse("give edits, the whole new markdown or a new title")
		}
	case hasWhole && len(texts) > 1:
		return e, tool.Refuse(fmt.Sprintf("%s has %d text parts; change it with edits (find and replace)", p.Title, len(texts)))
	case hasWhole && len(texts) == 0:
		if _, both := c.Args["edits"]; both {
			return e, tool.Refuse("give edits or markdown, not both")
		}
		e.content.Blocks = append(e.content.Blocks, spacesvc.Block{ID: blockID(), Kind: "text", Span: 3, Text: c.Args.Raw("markdown")})
		e.now = c.Args.Raw("markdown")
		// The new block's id is fixed at the first proposal, so the run
		// writes the block the card showed.
		if id := c.Args.Str("block"); id != "" {
			e.content.Blocks[len(e.content.Blocks)-1].ID = id
		}
		c.Args["block"] = e.content.Blocks[len(e.content.Blocks)-1].ID
	default:
		if len(texts) == 0 {
			return e, tool.Refuse(p.Title + " has no text to edit; give the whole new markdown")
		}
		e.old = strings.Join(parts, joint)
		now, err := tool.EditText(e.old, c.Args, "markdown", "the page's text")
		if err != nil {
			return e, err
		}
		if strings.Contains(now, "\x00") {
			return e, tool.Refuse("the text holds a NUL character")
		}
		e.now = now
		next := strings.Split(now, joint)
		if hasWhole {
			next = []string{now}
		}
		if len(next) != len(texts) {
			return e, tool.Refuse("an edit may not join or split the page's text parts")
		}
		for j, i := range texts {
			e.content.Blocks[i].Text = next[j]
		}
	}
	if len([]rune(e.now)) > maxPageText {
		return e, tool.Refuse(fmt.Sprintf("at most %d characters on a page", maxPageText))
	}
	// The card and the model read the text blocks one after another.
	e.old, e.now = strings.ReplaceAll(e.old, joint, "\n\n"), strings.ReplaceAll(e.now, joint, "\n\n")
	if e.now == e.old && e.title == p.Title {
		return e, tool.Refuse("the edit changes nothing")
	}
	c.Args["version"] = p.Version
	return e, nil
}

// itemPlan is an item to add or change, as planned: the list, its
// columns by key, the item before (nil for a new one) and the values.
type itemPlan struct {
	space  spacesvc.Space
	list   spacesvc.ListInfo
	cols   []cols.Column
	before *spacesvc.Item
	values map[string]any
}

func (m module) saveItem() *tool.Tool {
	return &tool.Tool{
		Name:  "save_list_item",
		Areas: tool.Areas{tool.AreaFiles: tool.Never},
		Title: "Add or change a list item",
		Kind:  tool.Action,
		Description: "Add an item to a space list, or change one (item: its number), with values by column (key or title). Only the columns given " +
			"change. Without list, or with an unknown column, the refusal names the space's lists or the list's columns.",
		Params: `{"type":"object","properties":{"space":{"type":"integer"},"list":{"type":"integer"},"item":{"type":"integer"},` +
			`"values":{"type":"object"}},"required":["space","values"]}`,
		Access: actAccess, Cites: []string{"item"}, Needs: m.on,
		Timeout: 30 * time.Second, MaxResult: 4000,
		Label: func(a tool.Args) string {
			if a.Num("item") != 0 {
				return "Changing a list item"
			}
			return "Adding a list item"
		},
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			ip, err := m.planItem(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			fields := []tool.ActionField{{Label: "List", Value: ip.list.Title + " on " + ip.space.Title}}
			for _, col := range ip.cols {
				v, ok := ip.values[col.Key]
				if !ok {
					continue
				}
				val := show(v)
				if ip.before != nil {
					val = show(ip.before.Data[col.Key]) + "\n→ " + val
				}
				fields = append(fields, tool.ActionField{Label: col.Title, Value: val})
			}
			if ip.list.ContentApproval && ip.list.Level != "full" {
				fields = append(fields, tool.ActionField{Label: "Approval", Value: "the list's owners approve it before others see it"})
			}
			if ip.before != nil {
				fields = append(fields, tool.ActionField{Label: "Before", Value: "the old values stay as a version"})
				return tool.Proposal{Summary: "Change " + itemTitle(ip.before.Data, ip.before.ID) + " in " + ip.list.Title, Fields: fields}, nil
			}
			return tool.Proposal{Summary: "Add an item to " + ip.list.Title, Fields: fields}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			ip, err := m.planItem(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			var it spacesvc.Item
			if ip.before != nil {
				it, err = m.Spaces.UpdateItem(ctx, c.Person.Spaces, ip.space.ID, ip.list.ID, ip.before.ID, ip.before.Version, ip.values)
				if f, ok := fault.As(err); ok && f.Code == "item_changed" {
					return tool.Result{}, tool.Refuse("the item changed while waiting; propose the change anew")
				}
			} else {
				it, err = m.Spaces.CreateItem(ctx, c.Person.Spaces, ip.space.ID, ip.list.ID, ip.values)
			}
			if err != nil {
				return tool.Result{}, err
			}
			link := "/spaces/" + ip.space.Slug + "/lists/" + strconv.FormatInt(ip.list.ID, 10) + "?item=" + strconv.FormatInt(it.ID, 10)
			title := itemTitle(it.Data, it.ID)
			n, err := c.Sources.Number(ctx, "item", link, title, link, ip.space.Title+" · "+ip.list.Title)
			if err != nil {
				return tool.Result{}, err
			}
			note := "item added"
			if ip.before != nil {
				note = "item changed"
			}
			if it.Approval == "pending" {
				note += ", waiting for approval"
			}
			return tool.Result{Text: fmt.Sprintf("Done: [%d] %s in %s (item %d), %s.", n, title, ip.list.Title, it.ID, note), Note: note, Link: link}, nil
		},
	}
}

// planItem finds the list (refusing with the space's lists when none or
// an unknown one is named), maps the values' columns by key or title
// (refusing with the columns when one is unknown) and reads the item
// to change, checked to be the version first proposed. The values
// themselves are checked by the list's own rules when the item is saved.
func (m module) planItem(ctx context.Context, c *tool.Call) (itemPlan, error) {
	var ip itemPlan
	space, err := m.Spaces.Get(ctx, c.Person.Spaces, c.Args.Num("space"))
	if err != nil {
		return ip, err
	}
	ip.space = space
	if c.Args.Num("list") == 0 {
		return ip, m.listsRefusal(ctx, c, space, "name the list")
	}
	lp, err := m.Spaces.Items(ctx, c.Person.Spaces, space.ID, c.Args.Num("list"), spacesvc.ItemQuery{Limit: 1})
	if errors.Is(err, fault.NotFound) {
		return ip, m.listsRefusal(ctx, c, space, "no such list")
	}
	if err != nil {
		return ip, err
	}
	ip.list, ip.cols = lp.List, lp.Columns
	raw, _ := c.Args["values"].(map[string]any)
	if len(raw) == 0 {
		return ip, tool.Refuse("values is empty")
	}
	ip.values = map[string]any{}
	for k, v := range raw {
		// By key first: the confirmed run is given the keys, and another
		// column's title may read like one.
		i := slices.IndexFunc(ip.cols, func(col cols.Column) bool { return col.Key == k })
		if i < 0 {
			i = slices.IndexFunc(ip.cols, func(col cols.Column) bool { return strings.EqualFold(col.Title, k) })
		}
		if i < 0 || ip.cols[i].Kind == "calculated" {
			var names []string
			for _, col := range ip.cols {
				if col.Kind != "calculated" {
					names = append(names, fmt.Sprintf("%s (key %s, %s)", col.Title, col.Key, col.Kind))
				}
			}
			return ip, tool.Refuse(fmt.Sprintf("%s has no column %q to set; its columns: %s", ip.list.Title, k, strings.Join(names, "; ")))
		}
		ip.values[ip.cols[i].Key] = v
	}
	if id := c.Args.Num("item"); id != 0 {
		it, err := m.Spaces.Item(ctx, c.Person.Spaces, space.ID, ip.list.ID, id)
		if err != nil {
			return ip, err
		}
		if !it.CanEdit {
			return ip, tool.Refuse("you may not change " + itemTitle(it.Data, it.ID))
		}
		if seen := c.Args.Num("version"); seen != 0 && int32(seen) != it.Version {
			return ip, tool.Refuse(itemTitle(it.Data, it.ID) + " changed after this was proposed; propose the change anew")
		}
		c.Args["version"] = float64(it.Version)
		ip.before = &it
	} else if !lp.CanAdd {
		return ip, tool.Refuse("you may not add items to " + ip.list.Title)
	}
	c.Args["values"] = ip.values
	return ip, nil
}

// listsRefusal is a refusal naming the lists of the space the person may
// read, with their numbers, so the model can call again.
func (m module) listsRefusal(ctx context.Context, c *tool.Call, space spacesvc.Space, why string) error {
	ct, err := m.Spaces.Contents(ctx, c.Person.Spaces, space.ID)
	if err != nil {
		return err
	}
	if len(ct.Lists) == 0 {
		return tool.Refuse(space.Title + " has no lists")
	}
	var names []string
	for _, l := range ct.Lists {
		names = append(names, fmt.Sprintf("%s (list %d)", l.Title, l.ID))
	}
	return tool.Refuse(why + "; the lists on " + space.Title + ": " + strings.Join(names, ", "))
}

// itemTitle is an item as people name it: its title, or its number.
func itemTitle(data map[string]any, id int64) string {
	if t, ok := data["title"].(string); ok && t != "" {
		return strconv.Quote(t)
	}
	return "item " + strconv.FormatInt(id, 10)
}

// show is a value on the card.
func show(v any) string {
	switch x := v.(type) {
	case nil:
		return "(empty)"
	case string:
		if x == "" {
			return "(empty)"
		}
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		if x {
			return "yes"
		}
		return "no"
	}
	return fmt.Sprint(v)
}
