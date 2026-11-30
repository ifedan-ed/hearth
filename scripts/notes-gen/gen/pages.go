package gen

import (
	"fmt"
	"strings"
	"time"

	"hearth/internal/notes/doc"
)

// editorPage is a page in the exact form Notes' editor saves: its body
// read and written by Hearth's converter, with hearth-id and created in
// the front matter (and any extra lines, such as onenote-level).
func (g *gen) editorPage(id, title string, body []string, extra ...string) Page {
	d := doc.ParseMarkdown([]byte(strings.Join(body, "\n\n")))
	content := doc.Render(doc.Meta{ID: id, Created: g.created(), Extra: extra}, d)
	return Page{ID: id, Title: title, Content: content, Origin: "editor", Blocks: blockCount(d), Links: doc.NoteIDs(d)}
}

// outsidePage is a page as another tool wrote it: raw is the whole file
// (front matter included or not); the traits crlf and bom turn its line
// endings to CRLF and put a byte-order mark first.
func outsidePage(id, title, raw string, traits ...string) Page {
	for _, t := range traits {
		switch t {
		case "crlf":
			raw = strings.ReplaceAll(raw, "\n", "\r\n")
		case "bom":
			raw = "\ufeff" + raw
		}
	}
	_, d := doc.Parse([]byte(raw))
	return Page{ID: id, Title: title, Content: []byte(raw), Origin: "outside", Blocks: blockCount(d), Links: doc.NoteIDs(d), Traits: traits}
}

// blockCount is the number of top-level blocks, not counting the empty
// paragraph an empty document holds.
func blockCount(d *doc.Node) int {
	n := len(d.Content)
	if n == 1 && d.Content[0].Type == "paragraph" && len(d.Content[0].Content) == 0 {
		return 0
	}
	return n
}

// link is a link to another page in today's form.
func link(text, id string) string { return "[" + text + "](note:" + id + ")" }

// front is front matter as another tool might write it around Hearth's id.
func front(id string, created time.Time, lines ...string) string {
	var b strings.Builder
	b.WriteString("---\n")
	if id != "" {
		b.WriteString("hearth-id: " + id + "\n")
	}
	b.WriteString("created: " + created.UTC().Format(time.RFC3339) + "\n")
	for _, l := range lines {
		b.WriteString(l + "\n")
	}
	b.WriteString("---\n\n")
	return b.String()
}

// standard is the three notebooks of every shape (see the package
// comment).
func (g *gen) standard() []Notebook {
	return []Notebook{g.medicine(), g.unicode(), g.projects()}
}

// medicine: every block kind, a ring and a star of links, OneNote
// subpage levels, an order that is not the order of making.
func (g *gen) medicine() Notebook {
	res, m := g.media(3)
	nb := Notebook{Name: "Medicine", Color: "#0082c9", Resources: res}
	ids := map[string]string{}
	for _, t := range []string{"Ward round", "Discharge plan", "Murmurs"} {
		ids[t] = g.id()
	}

	general := Section{Name: "General"}
	general.Pages = append(general.Pages,
		g.editorPage(ids["Ward round"], "Ward round", []string{
			"## Bed 4",
			"Fever settled on **amoxicillin** day 3. " + g.styled(),
			"- [ ] Repeat FBC\n- [x] Chest X-ray\n  - reported normal",
			"1. Wean oxygen\n2. Feeds to full\n   - check weight daily",
			"- Plan\n  - nested\n    - deeper\n      - deepest " + g.word(),
			"> " + g.paragraph() + "\n>\n> > " + g.sentence(),
			g.table(),
			g.code(),
			"---",
			fmt.Sprintf("![rash](../_resources/%s)", m.pictures[0]),
			fmt.Sprintf("![Ink](../_resources/%s)", m.ink[0]),
			fmt.Sprintf("![Sketch](../_resources/%s)", m.sketches[0]),
			fmt.Sprintf("[lab-results.pdf](../_resources/%s)", m.attachments[0]),
			"Line one with a break  \nline two, then " + link("Murmurs", ids["Murmurs"]) + ".",
			"See https://example.org/guideline for the " + g.word() + " guideline.",
		}),
		g.editorPage(ids["Discharge plan"], "Discharge plan", []string{
			"Follow up after " + link("Ward round", ids["Ward round"]) + " in clinic.",
			g.paragraph(),
		}),
		g.editorPage(g.id(), "Empty page", nil),
		g.editorPage(g.id(), "Formatting", []string{
			"**bold** *italic* ~~strike~~ `code` <u>underline</u> <mark>highlight</mark> ***both*** [web](https://example.org)",
			"# Heading one", "## Heading two", "### Heading three",
			g.paragraph(),
		}),
		g.editorPage(g.id(), "Pictures and files", []string{
			fmt.Sprintf("![%s](../_resources/%s)", g.word(), m.pictures[1]),
			fmt.Sprintf("![Ink](../_resources/%s)", m.ink[1]),
			fmt.Sprintf("![Ink](../_resources/%s)", m.ink[2]),
			fmt.Sprintf("![Sketch](../_resources/%s)", m.sketches[1]),
			fmt.Sprintf("[dataset.zip](../_resources/%s)", m.attachments[1]),
			fmt.Sprintf("[readme.txt](../_resources/%s)", m.attachments[2]),
			"![remote](https://example.org/picture.png)",
		}),
	)

	// Cardiology: a ring of five pages, and a star (eight pages linking
	// one hub, "Murmurs", which Ward round links to as well).
	cardio := Section{Name: "Cardiology", Color: "#e9322d"}
	ring := make([]string, 5)
	for i := range ring {
		ring[i] = g.id()
	}
	for i, id := range ring {
		next := ring[(i+1)%len(ring)]
		cardio.Pages = append(cardio.Pages, g.editorPage(id, fmt.Sprintf("Ring %d", i+1), []string{
			g.paragraph(), "Next: " + link(fmt.Sprintf("Ring %d", (i+1)%len(ring)+1), next) + ".",
		}))
	}
	cardio.Pages = append(cardio.Pages, g.editorPage(ids["Murmurs"], "Murmurs", []string{"Systolic murmurs first. " + g.paragraph()}))
	for i := range 8 {
		cardio.Pages = append(cardio.Pages, g.editorPage(g.id(), fmt.Sprintf("Case %d", i+1), []string{
			g.paragraph(), "Compare " + link("murmurs", ids["Murmurs"]) + ". " + g.sentence(),
		}))
	}

	// OneNote-style levels: parents and subpages in reading order, as the
	// importer leaves them (positions in that order; the level in the
	// front matter, which today's Notes does not read).
	onenote := Section{Name: "From OneNote", Color: "#7a3cc4"}
	for i, level := range []int{1, 2, 2, 3, 3, 1, 2, 3, 1} {
		p := g.editorPage(g.id(), fmt.Sprintf("%s %d", strings.Repeat("Sub ", level-1)+"Topic", i+1),
			[]string{g.heading(), g.paragraph()}, fmt.Sprintf("onenote-level: %d", level))
		p.Level, p.Position = level, float64(i+1)
		onenote.Pages = append(onenote.Pages, p)
	}

	// An order that is the reverse of the order of making.
	ordered := Section{Name: "Ordered"}
	for i := range 12 {
		p := g.editorPage(g.id(), fmt.Sprintf("Step %02d", i+1), []string{g.paragraph()})
		p.Position = float64(12 - i)
		ordered.Pages = append(ordered.Pages, p)
	}
	nb.Sections = []Section{general, cardio, onenote, ordered}
	return nb
}

// unicode: awkward names, and the pages other tools write.
func (g *gen) unicode() Notebook {
	res, m := g.media(1)
	nb := Notebook{Name: "Café & Crème — 日本語 ✓", Resources: res}
	general := Section{Name: "General"}
	for _, t := range []string{
		"O'Brien's plan", "Résumé: final?", "100% + ½ (draft)", "Ünïcödé 🫀 heart", "日本語のノート",
		"a #hash & ampersand", "[brackets] and {braces}", "Ends with a dot.",
		strings.Repeat("Long title ", 10) + "end",
	} {
		general.Pages = append(general.Pages, g.editorPage(g.id(), t, []string{g.paragraph(), "Ünïcödé: " + "Ελληνικά, עברית, العربية, 中文, 🚑."}))
	}

	outside := Section{Name: "Outside tools"}
	day := g.created()
	add := func(title, raw string, traits ...string) {
		outside.Pages = append(outside.Pages, outsidePage(idOf(raw), title, raw, traits...))
	}
	add("CRLF page", front(g.id(), day)+"# Written on Windows\n\n"+g.paragraph()+"\n\n- one\n- two\n", "crlf")
	add("BOM page", front(g.id(), day)+g.paragraph()+"\n", "bom")
	add("BOM and CRLF", front(g.id(), day)+"## Both\n\n"+g.paragraph()+"\n", "bom", "crlf")
	add("No front matter", "# Plain file\n\nMade by a sync client, with no id yet. "+g.paragraph()+"\n", "no-front-matter")
	add("Footnotes", front(g.id(), day)+"A claim.[^1] Another.[^note]\n\n[^1]: The source.\n[^note]: A longer note.\n", "footnotes")
	add("Reference links", front(g.id(), day)+"See [the guide][g] and [this][].\n\n[g]: https://example.org/guide \"Guide\"\n[this]: https://example.org/this\n", "reference-links")
	add("Raw HTML", front(g.id(), day)+"<div class=\"box\">\n<p>Inside <b>HTML</b>.</p>\n</div>\n\nText with <kbd>Ctrl</kbd> and <sup>2</sup>.\n", "html")
	add("Setext and spacing", front(g.id(), day)+"Title\n=====\n\nSub\n---\n\n*   star bullet\n*   another\n\n\n\n1) paren list\n2) second\n", "setext", "odd-spacing")
	add("Tabs", front(g.id(), day)+"-\tTabbed item\n\t-\tTabbed child\n\n\tindented code\n", "tabs")
	add("Obsidian syntax", front(g.id(), day, "tags: [handover, cardiology]", "aliases: [Obs]")+
		"Links [[Ward round]] and [[Medicine/Cardiology/Murmurs|murmurs]], a block ^abc123\n\n> [!note] Callout\n> Body.\n\n#tag and #area/topic. %%hidden%%\n\n![[Embedded page]]\n", "obsidian")
	add("Logseq outline", "title:: Logseq outline\n\n- Top\n  id:: 64f1c2a0-0000-4000-8000-000000000001\n\t- Child ((64f1c2a0-0000-4000-8000-000000000001))\n- DONE finished\n- TODO open\n", "logseq", "no-front-matter")
	add("Math and comments", front(g.id(), day)+"Inline $e^{i\\pi}+1=0$ and\n\n$$\n\\int_0^1 x\\,dx\n$$\n\n<!-- a comment -->\n", "math", "html")
	add("Joplin export", "# Joplin export\n\n"+g.paragraph()+"\n\nid: 0123456789abcdef0123456789abcdef\nparent_id: fedcba9876543210fedcba9876543210\ncreated_time: 2024-05-01T08:00:00.000Z\ntype_: 1", "joplin", "no-front-matter")
	add("Empty file", "", "empty", "no-front-matter")
	add("Front matter only", front(g.id(), day), "front-matter-only")
	add("Picture beside", front(g.id(), day)+fmt.Sprintf("![picture](../_resources/%s)\n\n![Ink](../_resources/%s)\n", m.pictures[0], m.ink[0]), "resources")

	odd := Section{Name: "Ünïcödé 🫀 section", Color: "#ffcc00"}
	odd.Pages = append(odd.Pages, g.editorPage(g.id(), "Inside", []string{g.paragraph()}))
	nb.Sections = []Section{general, outside, odd}
	return nb
}

// idOf reads a raw page's hearth-id ("" when it has none).
func idOf(raw string) string {
	m, _ := doc.SplitMeta([]byte(raw))
	return m.ID
}

// projects: wide (many sections), placements across sections and
// notebooks, a chain of links into Medicine, a link to a missing page
// and a page linking itself.
func (g *gen) projects() Notebook {
	res, _ := g.media(1)
	nb := Notebook{Name: "Projects (2026) #1", Color: "#46ba61", Resources: res}
	general := Section{Name: "General"}
	self := g.id()
	general.Pages = append(general.Pages,
		g.editorPage(self, "Self link", []string{"This page: " + link("here", self) + "."}),
		g.editorPage(g.id(), "Broken link", []string{"Gone: " + link("deleted page", "00000000-0000-4000-8000-000000000000") + "."}),
	)
	filed := g.editorPage(g.id(), "Filed twice", []string{g.paragraph()})
	filed.AlsoIn = []string{"Projects (2026) #1/Section 03", "Medicine/Cardiology"}
	general.Pages = append(general.Pages, filed)
	// A chain: each page links the next; the last into Medicine's hub
	// by title only (its id is set in medicine(); the chain ends in text).
	chain := make([]string, 6)
	for i := range chain {
		chain[i] = g.id()
	}
	for i, id := range chain {
		body := []string{g.paragraph()}
		if i+1 < len(chain) {
			body = append(body, "Then "+link(fmt.Sprintf("Chain %d", i+2), chain[i+1])+".")
		}
		general.Pages = append(general.Pages, g.editorPage(id, fmt.Sprintf("Chain %d", i+1), body))
	}
	nb.Sections = []Section{general}
	colors := []string{"#0082c9", "#e9322d", "#46ba61", "#ffcc00", "#7a3cc4", ""}
	for i := range 12 {
		s := Section{Name: fmt.Sprintf("Section %02d", i+1), Color: colors[i%len(colors)]}
		for j := range 1 + i%3 {
			p := g.editorPage(g.id(), fmt.Sprintf("Item %d.%d", i+1, j+1), []string{g.paragraph()})
			if j == 0 && i%4 == 1 {
				p.AlsoIn = []string{"Projects (2026) #1/General"}
			}
			s.Pages = append(s.Pages, p)
		}
		nb.Sections = append(nb.Sections, s)
	}
	return nb
}

// long is the notebook "Long pages": one page per block count, named
// "Long <n> blocks", all in its General section.
func (g *gen) long(counts []int) Notebook {
	res, m := g.media(4)
	nb := Notebook{Name: "Long pages", Resources: res}
	sec := Section{Name: "General"}
	for _, n := range counts {
		p := g.editorPage(g.id(), fmt.Sprintf("Long %d blocks", n), g.blocks(n, m))
		sec.Pages = append(sec.Pages, p)
	}
	nb.Sections = []Section{sec}
	return nb
}

// big is the notebook "Archive": pages in sections that halve in size
// (the first holds half the pages). Pages are short and ordinary; the
// needle words mark known pages for search.
func (g *gen) big(pages, sections int) Notebook {
	res, m := g.media(2)
	nb := Notebook{Name: "Archive", Color: "#0082c9", Resources: res}
	sizes := make([]int, sections)
	left := pages
	for i := range sizes {
		if i == sections-1 {
			sizes[i] = left
		} else {
			sizes[i] = (left + 1) / 2
		}
		left -= sizes[i]
	}
	n := 0
	for i, size := range sizes {
		name := "General"
		if i > 0 {
			name = fmt.Sprintf("Archive %d", i+1)
		}
		s := Section{Name: name, Pages: make([]Page, 0, size)}
		for range size {
			n++
			body := g.blocks(3+g.r.IntN(20), m)
			if n%1000 == 0 {
				body = append(body, "Seen: a "+NeedleRare+" by the "+g.word()+".")
			}
			if n%97 == 0 {
				body = append(body, "The "+NeedleCommon+" "+g.sentence())
			}
			s.Pages = append(s.Pages, g.editorPage(g.id(), fmt.Sprintf("%s %05d", pick(g, topics), n), body))
		}
		nb.Sections = append(nb.Sections, s)
	}
	return nb
}
