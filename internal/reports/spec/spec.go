// Package spec is what a model writes when the Copilot makes a report: a
// report's sections as structured blocks (paragraphs, lists, tables,
// figures, pictures, quotes), never Word's markup and never Markdown.
// Trusted code writes the .docx (package docx), so headings are real
// headings, lists real lists and tables real tables, and every part is
// checked before it is kept.
//
// The package decides what a valid section is (CheckSection) and what a
// report says as text (Markdown). It writes nothing.
//
// Written for Hearth after its presentations (internal/slides/spec, whose
// Source and Image it shares): a report is outlined first and its sections
// written side by side, each checked the moment it arrives
// (docs/plans/copilot-decks.md, step P6).
package spec

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	slidespec "hearth/internal/slides/spec"
)

// Source is one of the chat's numbered sources a section may cite.
type Source = slidespec.Source

// Image is a picture placed in a report (a figure's PNG, a picture of the
// person's or one the image model made), resolved by its Ref when the file
// is written.
type Image = slidespec.Image

// Kind is a block's kind.
type Kind string

// The block kinds: what a report's body is made of.
const (
	KindParagraph  Kind = "paragraph"
	KindSubheading Kind = "subheading"
	KindBullets    Kind = "bullets"
	KindNumbered   Kind = "numbered"
	KindTable      Kind = "table"
	KindQuote      Kind = "quote"
	// KindFigure is a figure drawn by figures-go from the model's checked
	// arguments (Block.Figure); KindPicture a picture Hearth puts in (the
	// person's or a made one). Both have a caption.
	KindFigure  Kind = "figure"
	KindPicture Kind = "picture"
)

// Kinds is every block kind, in the order the guide gives them.
var Kinds = []Kind{KindParagraph, KindSubheading, KindBullets, KindNumbered, KindTable, KindQuote, KindFigure, KindPicture}

// Report is a whole report.
type Report struct {
	Title    string    `json:"title"`
	Subtitle string    `json:"subtitle,omitempty"`
	Sections []Section `json:"sections"`
	// Sources are the chat's sources the sections may cite; the report
	// ends with a list of those cited, numbered in order of first citation.
	Sources []Source `json:"sources,omitempty"`
}

// Section is one numbered part of a report: a heading and its blocks.
type Section struct {
	Heading string  `json:"heading"`
	Blocks  []Block `json:"blocks"`
}

// Block is one block of a section. Which fields it has is decided by its
// kind (CheckSection says so field by field).
type Block struct {
	Kind Kind `json:"kind"`
	// Text is a paragraph's, a subheading's or a quote's. A paragraph or a
	// list item cites its sources inline as [n] or [n, m], the chat's
	// numbers; the written report numbers them in order of first citation.
	Text string `json:"text,omitempty"`
	// Items are a list's.
	Items []string `json:"items,omitempty"`
	// Header and Rows are a table's: the column names, and a row of cells
	// per line.
	Header []string   `json:"header,omitempty"`
	Rows   [][]string `json:"rows,omitempty"`
	// Caption is a table's, a figure's or a picture's (written "Table 2."
	// or "Figure 1." before it).
	Caption string `json:"caption,omitempty"`
	// Attribution is a quote's.
	Attribution string `json:"attribution,omitempty"`
	// Figure is a figure's arguments (type, alt, spec), drawn by package
	// figures; Alt is a picture's or a figure's description.
	Figure json.RawMessage `json:"figure,omitempty"`
	Alt    string          `json:"alt,omitempty"`
	// Image is the picture Hearth placed (never the model's: decoding
	// clears it); nil on a figure or picture not yet drawn, or failed.
	Image *Image `json:"image,omitempty"`
}

// The limits, in characters (told to the model in words, seven
// characters a word: a model cannot count characters). They keep a
// report readable and its tables inside the page; how wide a table's
// words may be is measured by package docx.
const (
	maxTitle       = 120
	maxSubtitle    = 200
	maxHeading     = 90
	maxSubheading  = 90
	maxParagraph   = 1600
	maxItem        = 350
	maxCell        = 200
	maxHeaderCell  = 60
	maxCaption     = 220
	maxQuote       = 500
	maxAttribution = 120
	maxAlt         = 250
	charsPerWord   = 7
)

// counts are the ranges of a section's parts.
var counts = map[string][2]int{
	"blocks":  {1, 14},
	"items":   {2, 10},
	"columns": {2, 6},
	"rows":    {1, 20},
}

// Problems is everything wrong with a section, worded for the model that
// wrote it, which fixes them and sends it again.
type Problems []string

func (p Problems) Error() string { return strings.Join(p, "; ") }

func (p *Problems) add(format string, args ...any) { *p = append(*p, fmt.Sprintf(format, args...)) }

// DecodeSection reads a section as a model wrote it, refusing fields it
// does not have (a misspelt field is text that would silently vanish).
// A placed picture is never the model's to set.
func DecodeSection(raw []byte) (Section, error) {
	var s Section
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&s); err != nil {
		return Section{}, fmt.Errorf("the section is not valid JSON of a section: %v", err)
	}
	for i := range s.Blocks {
		s.Blocks[i].Image = nil
	}
	return s, nil
}

// cite is an inline citation: [1] or [1, 3].
var cite = regexp.MustCompile(`\[(\d+(?:\s*,\s*\d+)*)\]`)

// markup is Markdown or HTML a model left in plain text: Word would show
// its characters as they are.
var markup = regexp.MustCompile("(\\*\\*|__|^#{1,6}\\s|^\\s*[-*•]\\s|^\\s*\\d+[.)]\\s|</?[a-zA-Z][^>]*>|`|^\\|)")

// CheckSection checks section number n (from 1) and returns it in its
// canonical form (spaces folded) with every problem. sources are what it
// may cite. A figure's arguments are package figures' to check, when it
// is drawn.
func CheckSection(s Section, n int, sources []Source) (Section, Problems) {
	var p Problems
	at := fmt.Sprintf("section %d", n)
	s.Heading = line(&p, at+"'s heading", s.Heading, maxHeading, true)
	if r := counts["blocks"]; len(s.Blocks) < r[0] || len(s.Blocks) > r[1] {
		p.add("%s needs %d to %d blocks; it has %d", at, r[0], r[1], len(s.Blocks))
	}
	known := map[int]bool{}
	for _, src := range sources {
		known[src.Number] = true
	}
	text := func(what, v string, limit int, required bool) string {
		v = line(&p, what, v, limit, required)
		for _, m := range cite.FindAllStringSubmatch(v, -1) {
			for _, part := range strings.Split(m[1], ",") {
				if k, _ := strconv.Atoi(strings.TrimSpace(part)); !known[k] {
					if len(sources) == 0 {
						p.add("%s cites [%d], but there are no sources to cite; leave citations out", what, k)
					} else {
						p.add("%s cites [%d], which is not one of the sources (%s)", what, k, numbers(sources))
					}
				}
			}
		}
		if markup.MatchString(v) {
			p.add("%s has Markdown or HTML in it; write plain text (lists are a bullets or numbered block, emphasis is left out)", what)
		}
		return v
	}
	for i := range s.Blocks {
		b := &s.Blocks[i]
		where := fmt.Sprintf("%s block %d (%s)", at, i+1, b.Kind)
		unused := func(allowed ...string) {
			has := map[string]bool{"text": b.Text != "", "items": len(b.Items) > 0, "header": len(b.Header) > 0, "rows": len(b.Rows) > 0,
				"caption": b.Caption != "", "attribution": b.Attribution != "", "figure": len(b.Figure) > 0, "alt": b.Alt != ""}
			for _, name := range []string{"text", "items", "header", "rows", "caption", "attribution", "figure", "alt"} {
				if has[name] && !slices.Contains(allowed, name) {
					p.add("%s has %s, which a %s block does not have", where, name, b.Kind)
				}
			}
		}
		count := func(name string, got int) bool {
			r := counts[name]
			if got < r[0] || got > r[1] {
				p.add("%s needs %d to %d %s; it has %d", where, r[0], r[1], name, got)
				return false
			}
			return true
		}
		switch b.Kind {
		case KindParagraph:
			unused("text")
			b.Text = text(where+"'s text", b.Text, maxParagraph, true)
		case KindSubheading:
			unused("text")
			b.Text = line(&p, where+"'s text", b.Text, maxSubheading, true)
			if i == len(s.Blocks)-1 {
				p.add("%s ends the section; a subheading goes before the blocks it heads", where)
			}
		case KindBullets, KindNumbered:
			unused("items")
			if count("items", len(b.Items)) {
				for j := range b.Items {
					b.Items[j] = text(fmt.Sprintf("%s item %d", where, j+1), b.Items[j], maxItem, true)
				}
			}
		case KindTable:
			unused("header", "rows", "caption")
			b.Caption = text(where+"'s caption", b.Caption, maxCaption, true)
			if count("columns", len(b.Header)) {
				for j := range b.Header {
					b.Header[j] = line(&p, fmt.Sprintf("%s column %d's name", where, j+1), b.Header[j], maxHeaderCell, true)
				}
			}
			if count("rows", len(b.Rows)) {
				for r := range b.Rows {
					if len(b.Rows[r]) != len(b.Header) {
						p.add("%s row %d has %d cells and the table %d columns; give one cell per column", where, r+1, len(b.Rows[r]), len(b.Header))
					}
					for c := range b.Rows[r] {
						b.Rows[r][c] = text(fmt.Sprintf("%s row %d cell %d", where, r+1, c+1), b.Rows[r][c], maxCell, false)
					}
				}
			}
		case KindQuote:
			unused("text", "attribution")
			b.Text = strings.Trim(text(where+"'s text", b.Text, maxQuote, true), `"“”`)
			b.Attribution = line(&p, where+"'s attribution", b.Attribution, maxAttribution, false)
		case KindFigure:
			unused("figure", "caption")
			b.Caption = text(where+"'s caption", b.Caption, maxCaption, true)
			if len(b.Figure) == 0 {
				p.add("%s needs figure: {\"type\", \"alt\", \"spec\"}", where)
			}
		case KindPicture:
			unused("caption", "alt")
			b.Caption = text(where+"'s caption", b.Caption, maxCaption, true)
			b.Alt = line(&p, where+"'s alt", b.Alt, maxAlt, true)
		default:
			p.add("%s: kind must be one of %s", where, kindList())
		}
	}
	return s, p
}

// line is a one-line text checked against its limit, its spaces folded.
func line(p *Problems, what, v string, limit int, required bool) string {
	v = strings.Join(strings.Fields(v), " ")
	switch n := utf8.RuneCountInString(v); {
	case v == "" && required:
		p.add("%s is missing", what)
	case n > limit:
		p.add("%s is too long: at most %d words, it has about %d", what, words(limit), words(n))
	}
	return v
}

func words(chars int) int { return (chars + charsPerWord - 1) / charsPerWord }

func numbers(sources []Source) string {
	out := make([]string, len(sources))
	for i, s := range sources {
		out[i] = strconv.Itoa(s.Number)
	}
	return strings.Join(out, ", ")
}

func kindList() string {
	out := make([]string, len(Kinds))
	for i, k := range Kinds {
		out[i] = string(k)
	}
	return strings.Join(out, ", ")
}

// Cites are the chat's source numbers a text cites, in order, each once.
func Cites(text string) []int {
	var out []int
	for _, m := range cite.FindAllStringSubmatch(text, -1) {
		for _, part := range strings.Split(m[1], ",") {
			if k, err := strconv.Atoi(strings.TrimSpace(part)); err == nil && !slices.Contains(out, k) {
				out = append(out, k)
			}
		}
	}
	return out
}

// Texts are every text of a block a reader reads, for citations and
// repetition: a paragraph, each item, each row, a caption, a quote.
func (b Block) Texts() []string {
	var out []string
	if b.Text != "" {
		out = append(out, b.Text)
	}
	out = append(out, b.Items...)
	for _, r := range b.Rows {
		out = append(out, strings.Join(r, " "))
	}
	if b.Caption != "" {
		out = append(out, b.Caption)
	}
	return out
}

// Numbering is the reference list's order: each cited source's chat
// number to its number in the report, in order of first citation
// (headings and captions read in place), as numbered references are.
func Numbering(r Report) (order []int, number map[int]int) {
	number = map[int]int{}
	known := map[int]bool{}
	for _, s := range r.Sources {
		known[s.Number] = true
	}
	for _, s := range r.Sections {
		for _, b := range s.Blocks {
			for _, t := range b.Texts() {
				for _, k := range Cites(t) {
					if known[k] && number[k] == 0 {
						order = append(order, k)
						number[k] = len(order)
					}
				}
			}
		}
	}
	return order, number
}

// Renumber is text with its citations in the report's numbers.
func Renumber(text string, number map[int]int) string {
	return cite.ReplaceAllStringFunc(text, func(m string) string {
		var parts []string
		for _, k := range Cites(m) {
			if n := number[k]; n > 0 {
				parts = append(parts, strconv.Itoa(n))
			}
		}
		if len(parts) == 0 {
			return ""
		}
		return "[" + strings.Join(parts, ", ") + "]"
	})
}
