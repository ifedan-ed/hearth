// Package formats writes the evaluation corpus's documents as the files
// people really keep: Word and OpenDocument text, Excel and OpenDocument
// spreadsheets, PDFs with a text layer, scanned pages with none (PDFs and
// photos holding only a picture of the text), HTML pages, Markdown, plain
// text and CSV, mail (.eml), calendars (.ics) and address books (.vcf).
//
// Every writer is deterministic (the same document gives the same bytes),
// so the corpus is rebuilt identically anywhere and nothing binary needs
// to be kept in git. The files are minimal but valid: LibreOffice and
// Word open them, and Hearth's own reader (internal/extract) reads their
// text, which the corpus's test checks for every file.
package formats

import "strings"

// Block is one part of a document's body.
type Block struct {
	// Kind: heading, para or table.
	Kind string
	Text string
	// Rows of a table; the first row is its header.
	Rows [][]string
}

// Heading, Para and Table build blocks.
func Heading(t string) Block      { return Block{Kind: "heading", Text: t} }
func Para(t string) Block         { return Block{Kind: "para", Text: t} }
func Table(rows [][]string) Block { return Block{Kind: "table", Rows: rows} }

// PlainText is the blocks as a person would read them: headings and
// paragraphs on their own lines, table cells separated by tabs. It is
// the text a perfect reader of any of the formats gets, which the
// corpus records for the scorer and the checks.
func PlainText(title string, blocks []Block) string {
	var b strings.Builder
	if title != "" {
		b.WriteString(title + "\n\n")
	}
	for _, bl := range blocks {
		switch bl.Kind {
		case "table":
			for _, r := range bl.Rows {
				b.WriteString(strings.Join(r, "\t") + "\n")
			}
			b.WriteString("\n")
		default:
			b.WriteString(bl.Text + "\n\n")
		}
	}
	return strings.TrimSpace(b.String()) + "\n"
}

// xmlEscape escapes text for an XML element or attribute.
func xmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;").Replace(s)
}

// wrap cuts text into lines of at most width characters at spaces.
func wrap(s string, width int) []string {
	var lines []string
	for _, para := range strings.Split(s, "\n") {
		words := strings.Fields(para)
		if len(words) == 0 {
			lines = append(lines, "")
			continue
		}
		line := words[0]
		for _, w := range words[1:] {
			if len(line)+1+len(w) > width {
				lines = append(lines, line)
				line = w
				continue
			}
			line += " " + w
		}
		lines = append(lines, line)
	}
	return lines
}
