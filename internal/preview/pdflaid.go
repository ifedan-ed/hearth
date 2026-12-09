package preview

import (
	"unicode/utf8"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"

	"hearth/internal/pdflayout"
)

// A page's text two ways. plainPage is PDFium's text as it reads it, in
// the order the file draws it: the content index and the book search
// match words in it, so it stays exactly as it was. laidPage is the same
// characters laid out for a reader who cannot see the page (the
// Copilot's model, internal/pdflayout): tables as Markdown tables,
// columns read one after the other, words broken at a line's end joined.

// pageReader reads page i (0-based) of a document open on inst.
type pageReader func(inst pdfium.Pdfium, doc references.FPDF_DOCUMENT, i int) (string, error)

// plainPage is page i's text as PDFium gives it.
func plainPage(inst pdfium.Pdfium, doc references.FPDF_DOCUMENT, i int) (string, error) {
	t, err := inst.GetPageText(&requests.GetPageText{Page: requests.Page{ByIndex: &requests.PageByIndex{Document: doc, Index: i}}})
	if err != nil {
		return "", err
	}
	return t.Text, nil
}

// laidPage is page i's text laid out by internal/pdflayout, from each
// character and its box (pageChars).
func laidPage(inst pdfium.Pdfium, doc references.FPDF_DOCUMENT, i int) (string, error) {
	chars, err := pageChars(inst, doc, i)
	if err != nil {
		return "", err
	}
	return pdflayout.Text(chars), nil
}

// pageChars are page i's characters with their boxes, as pdflayout and
// the figures' captions (pdffigures.go) read them. GetPageTextStructured
// reads them in one pass with its buffers made once per page; asking
// FPDFText_GetCharBox for each character instead costs several times as
// much (go-pdfium makes and frees four buffers in PDFium's memory on
// every call).
func pageChars(inst pdfium.Pdfium, doc references.FPDF_DOCUMENT, i int) ([]pdflayout.Char, error) {
	st, err := inst.GetPageTextStructured(&requests.GetPageTextStructured{
		Page: requests.Page{ByIndex: &requests.PageByIndex{Document: doc, Index: i}},
		Mode: requests.GetPageTextStructuredModeChars,
	})
	if err != nil {
		return nil, err
	}
	chars := make([]pdflayout.Char, len(st.Chars))
	for c, ch := range st.Chars {
		r, _ := utf8.DecodeRuneInString(ch.Text)
		if ch.Text == "" {
			r = 0
		}
		b := ch.PointPosition
		chars[c] = pdflayout.Char{R: r, Left: b.Left, Bottom: b.Bottom, Right: b.Right, Top: b.Top}
	}
	return chars, nil
}
