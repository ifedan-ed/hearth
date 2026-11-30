package gen

import (
	"fmt"
	"strings"
)

// The words pages are made of: ordinary clinical and study vocabulary, so
// search has realistic words to find, and nothing from a real note.
var (
	nouns = []string{"ward", "round", "fever", "rash", "murmur", "valve", "dose", "plan", "review", "clinic",
		"chart", "lesson", "chapter", "method", "result", "sample", "budget", "meeting", "draft", "outline",
		"patient", "parent", "school", "report", "lecture", "protocol", "table", "figure", "summary", "question",
		"answer", "follow-up", "referral", "infusion", "antibiotic", "culture", "heart", "lung", "kidney", "growth"}
	verbs = []string{"checked", "noted", "started", "stopped", "reviewed", "planned", "repeated", "measured",
		"discussed", "agreed", "booked", "wrote", "read", "changed", "kept", "sent", "asked", "found"}
	adjs = []string{"stable", "mild", "severe", "new", "old", "weekly", "daily", "normal", "raised", "low",
		"clear", "short", "long", "early", "late", "careful", "simple", "final", "first", "second"}
	topics = []string{"Ward round", "Clinic", "Lecture", "Reading", "Meeting", "Handover", "Protocol",
		"Journal club", "Teaching", "Audit", "Budget", "Trip", "Recipe", "Project", "Review"}
	langs = []string{"go", "ts", "sql", "bash", "python", ""}
)

// Needle words appear in known pages of the big notebook only, so search
// benchmarks look for a word whose hits are known: NeedleRare in every
// 1,000th page, NeedleCommon in every 97th.
const (
	NeedleRare   = "quokka"
	NeedleCommon = "zebrafish"
)

// word is one word of the vocabulary.
func (g *gen) word() string {
	switch g.r.IntN(3) {
	case 0:
		return pick(g, verbs)
	case 1:
		return pick(g, adjs)
	}
	return pick(g, nouns)
}

// sentence is a capitalised sentence of 5 to 16 words.
func (g *gen) sentence() string {
	n := 5 + g.r.IntN(12)
	ws := make([]string, n)
	for i := range ws {
		ws[i] = g.word()
	}
	if g.r.IntN(4) == 0 {
		ws[g.r.IntN(n)] = fmt.Sprint(1 + g.r.IntN(500))
	}
	s := strings.Join(ws, " ")
	return strings.ToUpper(s[:1]) + s[1:] + "."
}

// sentences is n sentences joined.
func (g *gen) sentences(n int) string {
	out := make([]string, n)
	for i := range out {
		out[i] = g.sentence()
	}
	return strings.Join(out, " ")
}

// styled is a sentence with one inline mark in it (Hearth's marks: bold,
// italic, strike, code, underline, highlight, a web link).
func (g *gen) styled() string {
	w := g.word()
	var m string
	switch g.r.IntN(7) {
	case 0:
		m = "**" + w + "**"
	case 1:
		m = "*" + w + "*"
	case 2:
		m = "~~" + w + "~~"
	case 3:
		m = "`" + w + "`"
	case 4:
		m = "<u>" + w + "</u>"
	case 5:
		m = "<mark>" + w + "</mark>"
	default:
		m = fmt.Sprintf("[%s](https://example.org/%s/%d)", w, w, g.r.IntN(1000))
	}
	return strings.TrimSuffix(g.sentence(), ".") + " " + m + " " + g.word() + "."
}

// paragraph is one to four sentences, sometimes with a mark.
func (g *gen) paragraph() string {
	if g.r.IntN(3) == 0 {
		return g.styled() + " " + g.sentences(g.r.IntN(3))
	}
	return g.sentences(1 + g.r.IntN(4))
}

// heading is a heading of level 1 to 3.
func (g *gen) heading() string {
	return strings.Repeat("#", 1+g.r.IntN(3)) + " " + strings.TrimSuffix(g.sentence(), ".")
}

// list is a bullet, numbered or to-do list of 2 to 6 items, with a nested
// level now and then.
func (g *gen) list() string {
	kind := g.r.IntN(3)
	n := 2 + g.r.IntN(5)
	var b strings.Builder
	for i := range n {
		var mark string
		switch kind {
		case 0:
			mark = "- "
		case 1:
			mark = fmt.Sprintf("%d. ", i+1)
		default:
			mark = pick(g, []string{"- [ ] ", "- [x] "})
		}
		b.WriteString(mark + strings.TrimSuffix(g.sentence(), ".") + "\n")
		if g.r.IntN(5) == 0 {
			indent := strings.Repeat(" ", len(mark))
			if kind == 2 {
				indent = "  "
			}
			b.WriteString(indent + "- " + strings.TrimSuffix(g.sentence(), ".") + "\n")
		}
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// table is a GitHub table of 2 to 5 columns and 2 to 8 rows.
func (g *gen) table() string {
	cols, rows := 2+g.r.IntN(4), 2+g.r.IntN(7)
	var b strings.Builder
	line := func(cells []string) { b.WriteString("| " + strings.Join(cells, " | ") + " |\n") }
	head := make([]string, cols)
	sep := make([]string, cols)
	for i := range head {
		w := g.word()
		head[i] = strings.ToUpper(w[:1]) + w[1:]
		sep[i] = "---"
	}
	line(head)
	line(sep)
	for range rows {
		cells := make([]string, cols)
		for i := range cells {
			if g.r.IntN(2) == 0 {
				cells[i] = fmt.Sprint(g.r.IntN(1000))
			} else {
				cells[i] = g.word() + " " + g.word()
			}
		}
		line(cells)
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// code is a fenced code block.
func (g *gen) code() string {
	var b strings.Builder
	b.WriteString("```" + pick(g, langs) + "\n")
	for i := range 2 + g.r.IntN(6) {
		fmt.Fprintf(&b, "%s%s := %s(%d)\n", strings.Repeat("\t", i%3), g.word(), strings.ReplaceAll(g.word(), "-", "_"), g.r.IntN(100))
	}
	b.WriteString("```")
	return b.String()
}

// quote is a block quote of one or two paragraphs.
func (g *gen) quote() string {
	q := "> " + g.paragraph()
	if g.r.IntN(3) == 0 {
		q += "\n>\n> " + g.paragraph()
	}
	return q
}

// block is one top-level block of a long or big page: mostly text, as
// people write, with every other kind mixed in. res names the notebook's
// pictures and drawings a block may show.
func (g *gen) block(res mediaSet) string {
	switch x := g.r.IntN(100); {
	case x < 55:
		return g.paragraph()
	case x < 65:
		return g.heading()
	case x < 80:
		return g.list()
	case x < 85:
		return g.table()
	case x < 89:
		return g.code()
	case x < 93:
		return g.quote()
	case x < 95:
		return "---"
	case x < 97:
		return fmt.Sprintf("![%s](../_resources/%s)", g.word(), pick(g, res.pictures))
	case x < 99:
		return fmt.Sprintf("![Ink](../_resources/%s)", pick(g, res.ink))
	}
	return fmt.Sprintf("![Sketch](../_resources/%s)", pick(g, res.sketches))
}

// blocks is n top-level blocks. Two lists in a row would read as one
// list (Markdown joins them), so a list never follows a list: a
// paragraph goes between.
func (g *gen) blocks(n int, res mediaSet) []string {
	out := make([]string, 0, n)
	prevList := false
	for range n {
		b := g.block(res)
		isList := strings.HasPrefix(b, "- ") || strings.HasPrefix(b, "1. ")
		if isList && prevList {
			b, isList = g.paragraph(), false
		}
		out = append(out, b)
		prevList = isList
	}
	return out
}
