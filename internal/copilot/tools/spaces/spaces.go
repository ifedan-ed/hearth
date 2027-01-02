// Package spaces is the Copilot's Spaces module: search the pages, list
// items and library files of the spaces the person may read, and read
// one page's words.
//
// Every call goes through spaces.Service as the person (spaces.Search
// applies page, list, item and library permissions and content
// approval), so a page they could not open in the web app is never
// found or read. Without a spaces service the tools are not offered.
package spaces

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"hearth/internal/copilot/tool"
	spacesvc "hearth/internal/spaces"
)

// Deps is what the module works with (Spaces nil: no spaces tools).
type Deps struct {
	Spaces *spacesvc.Service
}

const (
	// maxSpaceHits bounds a search over every space.
	maxSpaceHits = 20
	// pageSize bounds a page's words for the model, as a file's part.
	pageSize = 12000
)

var access = tool.Access{Area: "spaces", Check: "spaces.Service as the person: their role on each space, page, list, item and library permissions, content approval"}

type module struct{ Deps }

// Module is the Spaces tools.
func Module(d Deps) tool.Module {
	m := module{d}
	return tool.Module{Name: "spaces", Tools: []*tool.Tool{m.search(), m.read()}}
}

func (m module) on() bool { return m.Spaces != nil }

func (m module) search() *tool.Tool {
	return &tool.Tool{
		Name:        "search_spaces",
		Areas:       tool.Areas{tool.AreaFiles: tool.Part},
		Title:       "Search spaces",
		Description: "Search the team and communication spaces the person may read: pages (title and words), list items and library files. Returns numbered sources; pages have a space and page number for read_space_page.",
		Params:      `{"type":"object","properties":{"query":{"type":"string"}},"required":["query"]}`,
		Access:      access, Cites: []string{"page", "item"}, Parallel: true, Needs: m.on,
		// Every space the person may read is searched in turn.
		Timeout: 30 * time.Second, MaxResult: 12000,
		Label: func(a tool.Args) string { return "Searching spaces for " + a.Str("query") },
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			q := c.Args.Str("query")
			if len([]rune(q)) < 2 {
				return tool.Result{}, tool.Refuse("query needs two letters or more")
			}
			list, err := m.Spaces.Mine(ctx, c.Person.Spaces)
			if err != nil {
				return tool.Result{}, err
			}
			var lines []string
			for _, space := range list {
				hits, err := m.Spaces.Search(ctx, c.Person.Spaces, space.ID, q)
				if _, gone := tool.Refusal(err); gone {
					continue // it became unreadable meanwhile
				}
				if err != nil {
					return tool.Result{}, err
				}
				for _, h := range hits {
					if len(lines) == maxSpaceHits {
						break
					}
					// A library's files are files: left out while the person
					// keeps the Copilot out of theirs. Pages and list items
					// are under no switch.
					if h.Kind == "file" && c.Off(tool.AreaFiles) {
						continue
					}
					kind, ref := h.Kind, h.Link
					extra := ""
					if h.Kind == "page" {
						if id, ok := pageID(h.Link); ok {
							ref = fmt.Sprintf("%d:%d", space.ID, id)
							extra = fmt.Sprintf("; space %d, page %d", space.ID, id)
						}
					}
					if kind == "file" {
						kind = "item"
					}
					if h.Kind == "item" {
						// The numbers save_list_item takes.
						if list, item, ok := itemIDs(h.Link); ok {
							extra = fmt.Sprintf("; space %d, list %d, item %d", space.ID, list, item)
						}
					}
					detail := space.Title + " · " + h.Where
					n, err := c.Sources.Number(ctx, kind, ref, h.Title, h.Link, detail)
					if err != nil {
						return tool.Result{}, err
					}
					line := fmt.Sprintf("[%d] %s (%s in %s, %s%s)", n, h.Title, h.Kind, space.Title, h.Where, extra)
					if h.Snippet != "" {
						line += "\n    " + tool.OneLine(h.Snippet, 200)
					}
					lines = append(lines, line)
				}
			}
			if len(lines) == 0 {
				return tool.Result{Text: "Nothing on the spaces matches " + strconv.Quote(q) + ".", Note: "nothing found"}, nil
			}
			return tool.Result{Text: strings.Join(lines, "\n"), Note: tool.Count(len(lines), "found")}, nil
		},
	}
}

func (m module) read() *tool.Tool {
	return &tool.Tool{
		Name:        "read_space_page",
		Areas:       tool.Areas{tool.AreaFiles: tool.Never},
		Title:       "Read a space page",
		Description: "Read the words of one space page, by the space and page numbers a search gave.",
		Params:      `{"type":"object","properties":{"space":{"type":"integer"},"page":{"type":"integer"}},"required":["space","page"]}`,
		Access:      access, Cites: []string{"page"}, Parallel: true, Needs: m.on,
		Timeout: 20 * time.Second, MaxResult: pageSize + 1000,
		Label: func(tool.Args) string { return "Reading a space page" },
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			spaceID, pageID := c.Args.Num("space"), c.Args.Num("page")
			p, err := m.Spaces.Page(ctx, c.Person.Spaces, spaceID, pageID)
			if err != nil {
				return tool.Result{}, err
			}
			space, err := m.Spaces.Get(ctx, c.Person.Spaces, spaceID)
			if err != nil {
				return tool.Result{}, err
			}
			link := "/spaces/" + space.Slug + "/pages/" + strconv.FormatInt(p.ID, 10)
			n, err := c.Sources.Number(ctx, "page", fmt.Sprintf("%d:%d", spaceID, p.ID), p.Title, link, space.Title+" · "+p.Kind)
			if err != nil {
				return tool.Result{}, err
			}
			var b strings.Builder
			fmt.Fprintf(&b, "[%d] %s (%s in %s, changed %s)\n\n", n, p.Title, p.Kind, space.Title, p.ModifiedAt.In(c.Person.Location()).Format("2006-01-02"))
			for _, bl := range p.Content.Blocks {
				if bl.Title != "" {
					b.WriteString("## " + bl.Title + "\n")
				}
				if bl.Text != "" {
					b.WriteString(bl.Text + "\n")
				}
				if bl.Caption != "" {
					b.WriteString(bl.Caption + "\n")
				}
				for _, l := range bl.Links {
					b.WriteString("- " + l.Title + ": " + l.URL + "\n")
				}
				b.WriteString("\n")
			}
			return tool.Result{Text: tool.Clip(b.String(), pageSize), Note: p.Title}, nil
		},
	}
}

// itemIDs reads the list and item numbers from an item's link
// (/spaces/x/lists/3?item=12).
func itemIDs(link string) (int64, int64, bool) {
	i := strings.LastIndex(link, "/lists/")
	if i < 0 {
		return 0, 0, false
	}
	l, it, ok := strings.Cut(link[i+len("/lists/"):], "?item=")
	list, err1 := strconv.ParseInt(l, 10, 64)
	item, err2 := strconv.ParseInt(it, 10, 64)
	return list, item, ok && err1 == nil && err2 == nil
}

// pageID reads the page number from a page's link (/spaces/x/pages/12).
func pageID(link string) (int64, bool) {
	i := strings.LastIndex(link, "/pages/")
	if i < 0 {
		return 0, false
	}
	id, err := strconv.ParseInt(link[i+len("/pages/"):], 10, 64)
	return id, err == nil
}
