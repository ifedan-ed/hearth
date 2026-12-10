package index

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// Cutting a document's text into parts (docs/copilot-v2.md C1, "Tables":
// about 2 000 characters, cut at paragraphs).
//
// Why parts at all, when the model can read whole documents: the finders
// rank parts, so a match deep inside a handbook is found by the passage
// that holds it, and the meaning of one passage is not averaged away by a
// hundred others. Why about 2 000 characters: a few paragraphs, enough
// for a passage to mean something on its own (about 500 tokens, well
// inside the embedding model's window), small enough that a snippet
// shows where the match is.
//
// The cut is lossless: the parts are consecutive pieces of the text, so
// joined in order they are the text again, byte for byte. Reading the
// whole document (step S2d) is reading its parts, with no extraction at
// question time.

const (
	// partTarget is where a part is cut at the next paragraph.
	partTarget = 2000
	// partMax is the most a part may hold; a paragraph longer than this
	// is cut at a sentence, or, failing that, a space.
	partMax = 2600
	// partMin: a heading starts a new part only when the current one
	// holds at least this much, so short sections stay together.
	partMin = 400
	// MaxChars is the most text kept of a document that is not paged
	// (a PDF is kept whole, every page, read and stored a chunk at a
	// time: stream.go, partWriter; Maintainer, 2026-12-09, after a 4,534-page
	// textbook was cut at page 1,258). Every word kept is found by the
	// word index; only a paged document's first EmbedPages pages are
	// embedded for meaning. The rest is cut and the document marked so.
	MaxChars = 8_000_000
	// BookChars bounds the text kept of one paged document, far past any
	// book: extract.BookPages pages of 13,000 characters each, where a
	// dense page holds 5,000 (the 4,534-page textbook is 28 million in
	// all). It is there for the file made to have no end: pages that all
	// draw one compressed stream give a megabyte of text each from a few
	// bytes, 20,000 times over, and without a bound the index stored
	// whatever ten minutes could read, and the Copilot's book search then
	// held all of it in memory. Reading stops at the last whole page
	// under the bound; the pages after it are not indexed, as pages past
	// BookPages are not (a search inside the book says so).
	BookChars = 256 << 20
	// EmbedPages is how many pages of a paged document (a PDF) are
	// embedded for search by meaning: what a long book costs in vectors
	// stays as it was when only its first 200 pages were read. The parts
	// after it are found by their words only.
	EmbedPages = 200
)

// Part is one piece of a document's text.
type Part struct {
	N       int
	Heading string
	Body    string
}

// headingLine is a line that heads what follows: a Markdown heading, or
// the "--- Page 3 ---", "--- Slide 2 ---", "--- Budget ---" lines the
// reader writes for pages, slides and sheets.
var headingLine = regexp.MustCompile(`^(?:#{1,6}\s+(.+?)\s*#*|---\s+(.+?)\s+---)$`)

// headingOf is a line's heading, or "".
func headingOf(line string) string {
	m := headingLine.FindStringSubmatch(strings.TrimSpace(line))
	if m == nil {
		return ""
	}
	if m[1] != "" {
		return m[1]
	}
	return m[2]
}

// Cut cuts text into parts.
func Cut(text string) []Part {
	var (
		parts   []Part
		start   int    // where the open part begins
		heading string // the heading the open part sits under
		current string // the last heading seen
	)
	close := func(end int) {
		if end <= start {
			return
		}
		parts = append(parts, Part{N: len(parts), Heading: heading, Body: text[start:end]})
		start, heading = end, current
	}
	for _, b := range blocks(text) {
		if h := firstHeading(text[b[0]:b[1]]); h != "" {
			// A new section: cut before it when the open part is big
			// enough, so a part rarely spans two sections.
			if b[0]-start >= partMin {
				close(b[0])
			}
			current = h
			if b[0] == start {
				heading = h
			}
		}
		switch {
		case b[1]-start <= partTarget:
			// Still room: the block joins the open part.
		case b[1]-start <= partMax:
			close(b[1])
		default:
			// The block does not fit: close what is open before it, then
			// cut the block itself into pieces of at most partMax.
			if b[0] > start {
				close(b[0])
			}
			for b[1]-start > partMax {
				close(cutAt(text, start, start+partTarget, start+partMax))
			}
			if b[1]-start >= partTarget {
				close(b[1])
			}
		}
	}
	close(len(text))
	return parts
}

// blocks are the text's paragraphs as [start, end) offsets, each with the
// blank line after it, so they tile the text.
func blocks(text string) [][2]int {
	var out [][2]int
	start := 0
	for start < len(text) {
		i := strings.Index(text[start:], "\n\n")
		if i < 0 {
			out = append(out, [2]int{start, len(text)})
			break
		}
		end := start + i + 2
		for end < len(text) && text[end] == '\n' {
			end++
		}
		out = append(out, [2]int{start, end})
		start = end
	}
	return out
}

// firstHeading is the heading a block starts with, if any.
func firstHeading(block string) string {
	line, _, _ := strings.Cut(block, "\n")
	return headingOf(line)
}

// cutAt is where to cut a long run of text between from and to (at most
// limit): after the last sentence end, else the last line break or
// space, else at limit on a character boundary.
func cutAt(text string, start, from, limit int) int {
	limit = min(limit, len(text))
	from = min(from, limit)
	window := text[start:limit]
	for _, sep := range []string{". ", "? ", "! ", "\n", " "} {
		if i := strings.LastIndex(window, sep); i >= from-start {
			return start + i + len(sep)
		}
	}
	end := limit
	for end > start && end < len(text) && !utf8.RuneStart(text[end]) {
		end--
	}
	if end <= start {
		return limit
	}
	return end
}

// frontMatter is a Markdown file's leading YAML block (Notes keeps a
// page's id there): metadata, not words to find.
var frontMatter = regexp.MustCompile(`\A---\n(?s:.*?)\n---\n+`)

// stripFrontMatter drops a Markdown file's front matter.
func stripFrontMatter(name, text string) string {
	lower := strings.ToLower(name)
	if !strings.HasSuffix(lower, ".md") && !strings.HasSuffix(lower, ".markdown") {
		return text
	}
	return frontMatter.ReplaceAllString(text, "")
}

// keep cuts text to MaxChars on a character boundary; cut says it was.
func keep(text string) (out string, cut bool) {
	if len(text) <= MaxChars {
		return text, false
	}
	end := MaxChars
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end], true
}
