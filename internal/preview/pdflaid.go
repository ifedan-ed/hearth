package preview

import (
	"hearth/internal/pdflayout"
	"hearth/internal/pdfpage"
)

// A page's text two ways, both of the text the page shows
// (internal/pdfpage, the one reader of a page's text). plainPage is
// PDFium's text as it reads it, in the order the file draws it: the
// content index and the book search match words in it. laidPage is the
// same characters laid out for a reader who cannot see the page (the
// Copilot's model, internal/pdflayout): tables as Markdown tables,
// columns read one after the other, words broken at a line's end joined.

// pageReader reads page i (0-based) of the document r is on.
type pageReader func(r *pdfpage.Reader, i int) (string, error)

// plainPage is page i's text as PDFium gives it.
func plainPage(r *pdfpage.Reader, i int) (string, error) { return r.Text(i) }

// laidPage is page i's text laid out by internal/pdflayout, from each
// character and its box.
func laidPage(r *pdfpage.Reader, i int) (string, error) {
	chars, err := r.Chars(i)
	if err != nil {
		return "", err
	}
	return pdflayout.Text(chars), nil
}
