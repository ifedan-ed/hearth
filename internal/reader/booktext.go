package reader

import (
	"bytes"
	"strconv"
	"strings"
	"unicode/utf16"
)

// maxText is where a book's text ends for the index: the longest novels
// are a few MB.
const maxText = 64 << 20

// BookText is an EPUB's whole text for the content index (internal/extract
// takes it through extract.EPUB, so Library's search finds words inside
// books as it does inside PDFs): each chapter of the spine in order,
// headed "--- Chapter N ---" (1-based, the reader's chapter numbers), so
// a passage found is opened at its chapter, and its blocks (paragraphs,
// headings, list items) on lines of their own. The text is the reader's
// own (chapterText): what a search finds is what the reading view shows.
func BookText(data []byte) (string, error) {
	b, err := Open(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", err
	}
	var out strings.Builder
	for i := range b.Chapters {
		h, err := b.Chapter(i, func(string) string { return "" })
		if err != nil {
			return "", err
		}
		cw := chapterText(h)
		out.WriteString("--- Chapter " + strconv.Itoa(i+1) + " ---\n")
		from := 0
		for _, at := range append(cw.breaks, len(cw.t)) {
			if at > from {
				if line := strings.TrimSpace(string(utf16.Decode(cw.t[from:at]))); line != "" {
					out.WriteString(line + "\n")
				}
			}
			from = at
		}
		out.WriteString("\n")
		// A small book may unpack to a great many chapters (epub.go).
		if out.Len() > maxText {
			break
		}
	}
	return out.String(), nil
}
