package preview

import (
	"fmt"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/references"

	"hearth/internal/pdflayout"
	"hearth/internal/pdfpage"
)

// A page's text two ways, both of the text the page shows
// (internal/pdfpage, the one reader of a page's text). Plain is PDFium's
// text as it reads it, in the order the file draws it: the content index
// and the book search match words in it. Laid out is the same characters
// for a reader who cannot see the page (the Copilot's model,
// internal/pdflayout): tables as Markdown tables, columns read one after
// the other, words broken at a line's end joined.

// pages reads the pages from w.From on of a document of count pages, hands
// each to send and stops where that says so. It gives where to go on when
// the reader's handles are spent first (pdfpage.Reader.Spent: pages that
// draw far more than they show cost the instance memory it only gives back
// when it is handed in); 0: done.
func (e *pdfEngine) pages(inst pdfium.Pdfium, doc references.FPDF_DOCUMENT, count int, w *pdfWork, send func(pdfPage) (pageReply, error)) (next int, err error) {
	r := pdfpage.On(inst, doc)
	for p := w.From; p <= min(w.To, count); p++ {
		if r.Spent() {
			return p, nil
		}
		page := pdfPage{Page: p}
		if !w.Laid {
			if page.Text, err = r.Text(p - 1); err != nil {
				return 0, fmt.Errorf("preview: pdf text: %w", err)
			}
		} else {
			chars, err := r.Chars(p - 1)
			if err != nil {
				return 0, fmt.Errorf("preview: pdf text: %w", err)
			}
			page.Text = pdflayout.Text(chars)
			if w.Figures {
				page.Figures, err = pageFigures(inst, doc, p-1, func() ([]pdflayout.Char, error) { return chars, nil })
				if err != nil {
					return 0, fmt.Errorf("preview: pictures of page %d: %w", p, err)
				}
			}
		}
		reply, err := send(page)
		if err != nil || reply.Stop {
			return 0, err
		}
		w.Figures = reply.Figures
	}
	return 0, nil
}

// figures is pages for the pictures alone, of the pages w.Pages names from
// its w.From-th on.
func (e *pdfEngine) figures(inst pdfium.Pdfium, doc references.FPDF_DOCUMENT, count int, w *pdfWork, send func(pdfPage) (pageReply, error)) (next int, err error) {
	r := pdfpage.On(inst, doc)
	for at := w.From; at < len(w.Pages); at++ {
		p := w.Pages[at]
		if p < 1 || p > count {
			continue
		}
		if r.Spent() {
			return at, nil
		}
		figs, err := pageFigures(inst, doc, p-1, func() ([]pdflayout.Char, error) { return r.Chars(p - 1) })
		if err != nil {
			return 0, fmt.Errorf("preview: pictures of page %d: %w", p, err)
		}
		if _, err := send(pdfPage{Page: p, Figures: figs}); err != nil {
			return 0, err
		}
	}
	return 0, nil
}
