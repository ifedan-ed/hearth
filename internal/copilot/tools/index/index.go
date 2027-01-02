// Package index is the Copilot's content search (internal/index): one
// tool, search, that finds everything the index holds for the person
// (files, Notes pages, mail, events, tasks, contacts, space pages and
// rows: docs/plans/one-index.md) by words and by meaning at once and
// returns numbered sources with the passages that match, so the model
// can cite them and read them whole. A passage on a PDF's page is
// numbered as that page (pageCite), so its citation opens the PDF there.
//
// It sits beside search_files (names only), which stays: a name is the
// cheapest thing to find, and the content search finds names too (its
// title finder), so the two agree.
//
// Every call goes through index.Service as the person: the search's
// filter is built from their areas now and every hit is checked through
// Files before any text of it is read (internal/index, search.go), so the
// tool holds no rights of its own.
package index

import (
	"context"
	"fmt"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"hearth/internal/copilot/tool"
	filesvc "hearth/internal/files"
	indexsvc "hearth/internal/index"
	"hearth/internal/index/spacesrc"
	"hearth/internal/reader"
)

// Deps is what the module works with.
type Deps struct {
	Index *indexsvc.Service
}

var access = tool.Access{Area: "index", Check: "index.Service as the person: their areas in every source now (files' mounts, their mailboxes, the calendars and address books they read, the spaces they read), every hit checked through its own module as the person before its text is read; end-to-end encrypted folders are never indexed"}

type module struct{ Deps }

// Module is the content search.
func Module(d Deps) tool.Module {
	m := module{d}
	return tool.Module{Name: "index", Tools: []*tool.Tool{m.search()}}
}

// kinds are the source kinds the tool cites: the index's kinds, a Notes
// page as the file it is (its link opens Notes), as before, and a row
// as the item Spaces' tools call it (the kinds copilot.ChatSource names).
var kinds = []string{"file", "mail", "event", "task", "contact", "page", "item"}

// citeKind is the kind a hit is numbered under, the same its module's
// own tools use, so one thing found by two tools is one source.
func citeKind(kind string) string {
	switch kind {
	case "note":
		return "file"
	case "row":
		// Spaces' own tools cite a list's row as an item.
		return "item"
	}
	return kind
}

// passageChars is how much of each passage the model is given: enough to
// judge the hit, not the document (read_file reads it).
const passageChars = 600

func (m module) search() *tool.Tool {
	return &tool.Tool{
		Name:  "search",
		Areas: tool.Areas{tool.AreaMail: tool.Part, tool.AreaFiles: tool.Part, tool.AreaCalendar: tool.Part, tool.AreaNotes: tool.Part},
		Title: "Search contents",
		Description: "Search everything the person can read (files, Notes pages, mail, calendar events, tasks, contacts, space pages and rows; " +
			"their own and what is shared with them) by exact words (codes, numbers, names) and by meaning at once. " +
			"Returns numbered sources with the passages that match; read a source whole before answering from it. " +
			"Only for a question about their own things, never for general knowledge.",
		Params: `{"type":"object","properties":{` +
			`"query":{"type":"string","description":"What to find: words, a code, or a question"},` +
			`"kind":{"type":"string","enum":["file","note","mail","event","task","contact","page","row"],"description":"Only this kind of thing"},` +
			`"person":{"type":"string","description":"Only what involves this person: a mail's sender or recipient, an event's attendee (an address), a file's owner (a user name)"},` +
			`"folder":{"type":"string","description":"Only inside this folder, e.g. /Projects"},` +
			`"after":{"type":"string","description":"Only documents dated on or after this day (YYYY-MM-DD)"},` +
			`"before":{"type":"string","description":"Only documents dated before this day (YYYY-MM-DD)"},` +
			`"match":{"type":"string","enum":["both","words","meaning"],"description":"both (default); words for exact codes; meaning for paraphrase"},` +
			`"limit":{"type":"integer","minimum":1,"maximum":20,"description":"How many documents (default 10)"}},"required":["query"]}`,
		Access: access, Cites: kinds, Parallel: true,
		Timeout: 20 * time.Second, MaxResult: 16000,
		Needs: func() bool { return m.Index != nil },
		Label: func(a tool.Args) string { return "Searching contents for " + a.Str("query") },
		Run:   m.run,
	}
}

func (m module) run(ctx context.Context, c *tool.Call) (tool.Result, error) {
	q := indexsvc.Query{Text: c.Args.Str("query"), Folder: c.Args.Str("folder"), Person: c.Args.Str("person"), Match: c.Args.Str("match"), Limit: int(c.Args.Num("limit"))}
	if q.Text == "" {
		return tool.Result{}, tool.Refuse("query is empty")
	}
	if k := c.Args.Str("kind"); k != "" {
		q.Kinds = []string{k}
	}
	// The kinds the person (Settings, Copilot) or their organisation's
	// policy (Administration, Security) keeps the Copilot out of.
	asked, all := q.Kinds, m.Index.Kinds()
	var ok bool
	if q.Kinds, ok = allowedKinds(asked, all, c.Settings); !ok {
		if len(asked) == 0 {
			asked = all
		}
		return tool.Result{}, tool.Refuse("the Copilot is kept out of " + offWords(asked, c.Settings) + "; do not search it")
	}
	q.Without = scopesOff(c.Settings)
	var err error
	if q.After, err = day(c.Args.Str("after"), c.Person.Location()); err != nil {
		return tool.Result{}, err
	}
	if q.Before, err = day(c.Args.Str("before"), c.Person.Location()); err != nil {
		return tool.Result{}, err
	}
	switch q.Match {
	case "", indexsvc.MatchBoth, indexsvc.MatchWords, indexsvc.MatchMeaning:
	default:
		return tool.Result{}, tool.Refuse("match is both, words or meaning")
	}
	if !m.Index.Enabled(ctx) {
		return tool.Result{Text: "Searching contents is switched off on this server; search_files finds files by name.", Note: "off"}, nil
	}
	res, err := m.Index.Search(ctx, indexsvc.Viewer{ID: c.Person.ID, Files: c.Person.Files}, q)
	if err != nil {
		return tool.Result{}, err
	}
	// Said with every answer, so "nothing found" is never taken for
	// "nothing in their mail": it names the switch, never what is behind it.
	left := leftOut(asked, all, c.Settings)
	if len(res.Hits) == 0 {
		return tool.Result{Text: "Nothing the person can read matches " + strconv.Quote(q.Text) + "." + left, Note: "nothing found"}, nil
	}
	var b strings.Builder
	b.WriteString(strings.TrimPrefix(left, " "))
	if left != "" {
		b.WriteString("\n\n")
	}
	for _, h := range res.Hits {
		detail := strings.TrimPrefix(filesvc.ShownPath(path.Dir(h.Path)), "/")
		num, err := c.Sources.Number(ctx, citeKind(h.Kind), h.Cite, h.Title, h.Link, detail)
		if err != nil {
			return tool.Result{}, err
		}
		fmt.Fprintf(&b, "[%d] %s (%s, %s, dated %s, about %d words", num, h.Title, h.Kind, h.Path,
			h.Date.In(c.Person.Location()).Format("2006-01-02"), h.Words)
		// What read_mail takes; a hit in a message's file names the message.
		if acct, id, ok := strings.Cut(h.Cite, ":"); ok && h.Kind == "mail" {
			b.WriteString(", account " + acct + ", id " + id)
		}
		if h.Owner != "" {
			b.WriteString(", owned by " + h.Owner)
		}
		if h.Shared {
			b.WriteString(", shared with them, not in their files")
		}
		b.WriteString(")\n")
		for _, p := range h.Passages {
			where := ""
			switch {
			case p.Page > 0:
				where = "page " + strconv.Itoa(p.Page) + ": "
			case p.Title != "":
				where = p.Title + ": "
			case p.Heading != "":
				where = p.Heading + ": "
			}
			// A passage on a PDF's page is a source of its own, so the
			// answer can cite the page and its number opens there.
			if ref, title, link, ok := pageCite(h, p, q.Text); ok {
				pn, err := c.Sources.Number(ctx, "file", ref, title, link, detail)
				if err != nil {
					return tool.Result{}, err
				}
				where = "[" + strconv.Itoa(pn) + "] " + where
			}
			b.WriteString("    " + where + clip(p.Text) + "\n")
		}
	}
	if res.Meaning == "unavailable" {
		b.WriteString("(Search by meaning did not answer; these are found by their words.)\n")
	}
	return tool.Result{Text: b.String(), Note: tool.Count(len(res.Hits), "found")}, nil
}

// pageCite is the source a passage on a PDF's page is cited as: the
// page itself, under the ref and title the book tools give it
// (internal/copilot/tools/books: "<id>#p<page>", "Page N · name"), so a
// page found both here and by the book tools is one source with one
// number. Its link opens the reader at that page with the words searched
// for marked there (/reader/<id>?page=N&q=..., the reader's link to a
// place: screens/reader/Reader.tsx, linked), so a number in the answer
// shows the passage rather than the file's first page. ok is false for a
// passage that is not on a page of a PDF file; it is cited by its
// document's number. A book's chapter is cited the same way ("<id>#c<n>",
// "The Storm · name"), its link opening at the passage itself.
func pageCite(h indexsvc.Hit, p indexsvc.Passage, query string) (ref, title, link string, ok bool) {
	if book := reader.PlaceLink(h.Cite, p); book != "" && citeKind(h.Kind) == "file" {
		if title = p.Title; title == "" {
			title = "Section " + strconv.Itoa(p.Chapter)
		}
		return h.Cite + "#c" + strconv.Itoa(p.Chapter-1), title + " · " + h.Title, book, true
	}
	if p.Page <= 0 || citeKind(h.Kind) != "file" || h.Mime != "application/pdf" || h.Cite == "" || strings.Trim(h.Cite, "0123456789") != "" {
		return "", "", "", false
	}
	page := strconv.Itoa(p.Page)
	link = "/reader/" + h.Cite + "?page=" + page
	if query = strings.TrimSpace(query); query != "" {
		link += "&q=" + url.QueryEscape(query)
	}
	return h.Cite + "#p" + page, "Page " + page + " · " + h.Title, link, true
}

// day reads a YYYY-MM-DD argument as the start of that day in the
// person's zone.
func day(s string, loc *time.Location) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	t, err := time.ParseInLocation("2006-01-02", s, loc)
	if err != nil {
		return time.Time{}, tool.Refuse("dates are YYYY-MM-DD")
	}
	return t, nil
}

// clip keeps a passage short, on a word boundary, on one line.
func clip(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= passageChars {
		return s
	}
	cut := strings.LastIndex(s[:passageChars], " ")
	if cut < passageChars/2 {
		// No space there (Chinese, Japanese, Thai): between characters.
		for cut = passageChars; !utf8.RuneStart(s[cut]); cut-- {
		}
	}
	return s[:cut] + " …"
}

// areaOf is the area of a person's Access switches (Settings, Copilot;
// tool.AreaMail and the rest) each kind of the index belongs to. Calendar holds
// events, tasks and contacts, as its switch is named ("Calendar, contacts
// and tasks") and as it keeps the pim tools out.
var areaOf = map[string]string{
	"file": "files", "note": "notes", "mail": "mail",
	"event": "calendar", "task": "calendar", "contact": "calendar",
}

// scopeAreas are the parts of the index a switch covers that are not a
// kind of their own, by the start of their scope: a person's own tables
// (their rows are of the kind "row", as a space's list's are) are theirs
// as their files are, and go with the Files switch (the owner,
// 2026-12-05). A space's lists stay under no switch, as its pages do.
var scopeAreas = map[string]string{spacesrc.TableScopes: tool.AreaFiles}

// scopesOff are the scope starts the search leaves out under these
// settings (index.Query.Without): nil, and nothing to check, while no
// such area is off.
func scopesOff(settings map[string]string) []string {
	var out []string
	for prefix, area := range scopeAreas {
		if settings[tool.PersonOff(area)] != "" {
			out = append(out, prefix)
		}
	}
	return out
}

// noSwitch are the kinds no switch covers: space pages and rows, which
// are what spaces share (a person's own tables' rows are taken out by
// their scope, scopeAreas). Every kind of the index is in areaOf or here
// (Placed, asked by TestCopilotSearchKeepsAreasOut); one in neither, a source added later and
// not yet placed, is left out as soon as any area is off, so a new kind
// can never be the way round a switch.
var noSwitch = map[string]bool{"page": true, "row": true}

// allowedKinds narrows a search's kinds to those the person lets the
// Copilot reach. kinds empty asks for all of them: nil is kept (the
// query's own "all", which costs nothing to filter) while no area is
// off, and becomes the index's kinds less the switched-off ones
// otherwise. false when nothing is left.
//
// Before mail and the calendar joined the index (2026-11-28) only files
// and notes were narrowed here, so a person who kept the Copilot out of
// their mail still had it found by this tool; every area is narrowed now.
func allowedKinds(kinds, all []string, settings map[string]string) ([]string, bool) {
	anyOff := false
	for _, a := range areaOf {
		anyOff = anyOff || settings[tool.PersonOff(a)] != ""
	}
	off := func(k string) bool {
		if a, ok := areaOf[k]; ok {
			return settings[tool.PersonOff(a)] != ""
		}
		return anyOff && !noSwitch[k]
	}
	if len(kinds) == 0 {
		if !anyOff {
			return nil, true
		}
		kinds = all
	}
	out := slices.DeleteFunc(slices.Clone(kinds), off)
	return out, len(out) > 0
}

// leftOut is the line a search's answer carries when an area the asked
// kinds fall in (none asked: all of them) was not searched; "" when
// everything asked was.
func leftOut(asked, all []string, settings map[string]string) string {
	if len(asked) == 0 {
		asked = all
	}
	areas := offAreas(asked, settings)
	if len(areas) == 0 {
		return ""
	}
	return " (Not searched: their " + strings.Join(areas, " and ") + "; the Copilot is kept out of it. Say so rather than that nothing is there.)"
}

// Placed reports whether a kind of the index is under one of the Access
// switches or named as under none. The suite's test asks it of every kind
// the running index registers, so a source cannot be added undecided.
func Placed(kind string) bool {
	_, under := areaOf[kind]
	return under || noSwitch[kind]
}

// offWords names, for the refusal, the areas the asked kinds fall in that
// the person switched off ("their mail", "their files and notes").
func offWords(kinds []string, settings map[string]string) string {
	areas := offAreas(kinds, settings)
	if len(areas) == 0 {
		return "these things"
	}
	return "their " + strings.Join(areas, " and ")
}

// offAreas are the switched-off areas the kinds fall in, each once, in
// the kinds' order.
func offAreas(kinds []string, settings map[string]string) []string {
	var areas []string
	for _, k := range kinds {
		if a := areaOf[k]; a != "" && settings[tool.PersonOff(a)] != "" && !slices.Contains(areas, a) {
			areas = append(areas, a)
		}
	}
	return areas
}
