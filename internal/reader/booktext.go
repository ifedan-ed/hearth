package reader

import (
	"bytes"
	"strconv"
	"strings"
	"unicode/utf16"
)

// maxText is the most of a book's text that is indexed, or kept for
// searching inside it (find.go): the longest novels are a few MB.
const maxText = 64 << 20

// maxUnpacked is the most of a book's chapters that is unpacked for their
// text: a small file may hold any amount of markup with no text in it.
const maxUnpacked = 4 * maxText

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
	var unpacked int64
	for i := range b.Chapters {
		if unpacked += b.Chapters[i].Weight; unpacked > maxUnpacked {
			break
		}
		h, err := b.Chapter(i, func(string) string { return "" })
		if err != nil {
			continue // it cannot be unpacked: the others are found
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
