package books

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"
	"unicode"

	"hearth/internal/copilot/tool"
	"hearth/internal/preview"
	"hearth/internal/reader"
)

// Scanning a PDF's pages for words, for a PDF the content index has not
// read: one too large for the index to hold in memory, or one not read
// yet. The pages are read through PDFium in order, the file opened once
// and streamed in blocks, until the time budget runs out; the result says how far it
// got, so the model never takes a part of the book for all of it.

// scanBudget is the time one search may spend reading pages.
const scanBudget = 20 * time.Second

// scan finds the pages of a PDF from page from on that hold every word
// of q (or the quoted phrase), in order, at most limit of them; read is
// the last page it read and total the PDF's pages (read < total: the
// time ran out first, or max was reached).
func (m module) scan(ctx context.Context, b book, q string, from, limit int) (found []reader.Found, read, total int, err error) {
	terms := scanTerms(q)
	if len(terms) == 0 {
		return nil, 0, 0, nil
	}
	src, err := m.source(ctx, b)
	if err != nil {
		return nil, 0, 0, err
	}
	stop := time.Now().Add(scanBudget)
	read = from - 1
	total, err = m.PDF.PDFEachPage(ctx, src, from, math.MaxInt, func(page int, text string) bool {
		read = page
		if at := matchAll(text, terms); at >= 0 {
			found = append(found, reader.Found{Page: page, Text: around(text, at)})
			if len(found) == limit {
				return false
			}
		}
		return time.Now().Before(stop)
	})
	if errors.Is(err, preview.ErrUnsupported) {
		return nil, 0, 0, tool.Refuse(b.node.Name + " could not be opened as a PDF (broken or protected by a password)")
	}
	return found, read, total, err
}

// scanTerms are what a page must hold: the quoted phrase (as one term)
// and the other words, folded to lower case.
func scanTerms(q string) []string {
	var terms []string
	for i, part := range strings.Split(q, `"`) {
		part = strings.ToLower(strings.Join(strings.Fields(part), " "))
		if part == "" {
			continue
		}
		if i%2 == 1 {
			terms = append(terms, part)
			continue
		}
		terms = append(terms, strings.FieldsFunc(part, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })...)
	}
	return terms
}

// matchAll is where in a page's text the first term is when the page
// holds every term (a phrase with its spaces as any run of white space),
// or -1.
func matchAll(text string, terms []string) int {
	low := strings.ToLower(strings.Join(strings.Fields(text), " "))
	first := -1
	for i, t := range terms {
		at := strings.Index(low, t)
		if at < 0 {
			return -1
		}
		if i == 0 {
			first = at
		}
	}
	return first
}

// around is the words around a place in a page's text.
func around(text string, at int) string {
	flat := strings.Join(strings.Fields(text), " ")
	start := max(at-200, 0)
	for start > 0 && flat[start] != ' ' {
		start--
	}
	end := min(at+300, len(flat))
	for end < len(flat) && flat[end] != ' ' {
		end++
	}
	return strings.TrimSpace(flat[start:end])
}
