package spec

import (
	"fmt"
	"strings"
)

// Guide is what a model is told about a report's blocks: each kind's
// fields with their counts and limits in words, and what makes a section
// good. The same bytes every time, so a prompt that starts with it is
// cached by the provider.
func Guide() string {
	var b strings.Builder
	fmt.Fprintf(&b, `A section is {"heading": ..., "blocks": [...]}: a heading (up to %d words) and 1 to 14 blocks, each one of:
- paragraph: {"kind": "paragraph", "text": ...}, up to %d words of plain prose.
- subheading: {"kind": "subheading", "text": ...}, up to %d words, before the blocks it heads; only in a long section.
- bullets or numbered: {"kind": "bullets", "items": [...]}, 2 to 10 items of up to %d words; numbered for steps in order.
- table: {"kind": "table", "caption": ..., "header": [...], "rows": [[...], ...]}, 2 to 6 columns (names up to %d words), 1 to 20 rows, one cell per column (up to %d words); caption up to %d words saying what it shows. For values to compare across rows; short cells.
- quote: {"kind": "quote", "text": ..., "attribution": ...}, up to %d words, no quotation marks.
- figure: {"kind": "figure", "caption": ..., "figure": {"type", "alt", "spec"}}: a figure Hearth draws (its fields are given when the section is asked for). Only where the outline gives the section one.
- picture: {"kind": "picture", "caption": ..., "alt": ...}: a picture Hearth puts in. Only where the outline gives the section one.

Paragraphs, items, cells and captions cite the material's sources inline by their numbers, as [1] or [1, 3], after the statement they support.

What makes a good section:
- It covers what its outline line lists, in full sentences, as a report reads: paragraphs carry the argument; a list or a table only where the content has that shape.
- Plain text everywhere: no Markdown (no #, **, -, |), no HTML, no emoji.
- Only facts the material supports, each cited.
- It does not repeat what another section covers.
`, words(maxHeading), words(maxParagraph), words(maxSubheading), words(maxItem), words(maxHeaderCell), words(maxCell), words(maxCaption), words(maxQuote))
	return b.String()
}

// Markdown is the report as text: what the Copilot reads back of a
// draft, and what a test compares. Citations stay the chat's numbers.
func Markdown(r Report) string {
	var b strings.Builder
	b.WriteString("# " + r.Title + "\n")
	if r.Subtitle != "" {
		b.WriteString("\n" + r.Subtitle + "\n")
	}
	for i, s := range r.Sections {
		fmt.Fprintf(&b, "\n## %d. %s\n", i+1, s.Heading)
		for _, bl := range s.Blocks {
			b.WriteString("\n")
			switch bl.Kind {
			case KindParagraph:
				b.WriteString(bl.Text + "\n")
			case KindSubheading:
				b.WriteString("### " + bl.Text + "\n")
			case KindBullets, KindNumbered:
				for j, it := range bl.Items {
					if bl.Kind == KindNumbered {
						fmt.Fprintf(&b, "%d. %s\n", j+1, it)
					} else {
						b.WriteString("- " + it + "\n")
					}
				}
			case KindTable:
				b.WriteString("Table: " + bl.Caption + "\n\n| " + strings.Join(bl.Header, " | ") + " |\n|" + strings.Repeat("---|", len(bl.Header)) + "\n")
				for _, row := range bl.Rows {
					b.WriteString("| " + strings.Join(row, " | ") + " |\n")
				}
			case KindQuote:
				b.WriteString("> " + bl.Text + "\n")
				if bl.Attribution != "" {
					b.WriteString(">\n> — " + bl.Attribution + "\n")
				}
			case KindFigure, KindPicture:
				b.WriteString("Figure: " + bl.Caption + "\n")
			}
		}
	}
	if len(r.Sources) > 0 {
		b.WriteString("\n## Sources\n\n")
		for _, s := range r.Sources {
			fmt.Fprintf(&b, "[%d] %s\n", s.Number, s.Title)
		}
	}
	return b.String()
}
