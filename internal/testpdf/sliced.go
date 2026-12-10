package testpdf

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"strings"
)

// PDFs whose pages draw more text than they show, for the tests of the
// one reader of a page's text (internal/pdfpage): made from scratch, the
// same bytes every time.

// Where a sliced page shows its chapter: the window (in points) and the
// scale the chapter is drawn at, as the HTML-to-PDF converter writes
// them whose books first showed the fault.
const (
	sliceScale             = 0.558594
	sliceLeft, sliceBottom = 20, 65
	sliceWide, sliceHigh   = 572, 662
	sliceTop               = sliceBottom + sliceHigh
)

// Sliced is a book of pages US Letter pages shaped as that converter
// shapes one: each chapter of per pages is a single compressed form
// 1,024 units wide and per pages tall, and every page of the chapter
// draws the whole form, scaled and moved up so that its own part lies in
// the page's window, through a clip rectangle of the window. Beside it
// each page draws a header (a small form of the chapter's, clipped to
// the band above the window) and its page number (plain text in the band
// below). A page shows:
//
//   - "Chapter C of the sliced book." (the header);
//   - lines-1 lines "Sliced page P line J: ..." with words other on every
//     line, and words[P], when given, in place of the middle line;
//   - "Note for page P." (the last line, drawn by a form inside the
//     chapter's form);
//   - "Folio P" (the page number).
//
// Everything else the page draws (the other pages of its chapter) lies
// outside the clip: above and below the page, and in the two bands.
func Sliced(pages, per, lines int, words map[int]string) []byte {
	b := newBuilder()
	slice := sliceHigh / sliceScale // a page's part of the form, in the form's units
	pitch := slice / float64(lines)
	size := 0.55 * pitch
	seed := uint64(0x6a09e667f3bcc909)
	for first := 1; first <= pages; first += per {
		n := min(per, pages-first+1)
		chapter := (first-1)/per + 1
		high := float64(n) * slice
		var c, notes strings.Builder
		for k := 0; k < n; k++ {
			p := first + k
			for j := 0; j < lines; j++ {
				y := high - float64(k)*slice - (float64(j)+0.75)*pitch
				if j == lines-1 {
					// The last line through a form of its own.
					note := b.stream("/Type /XObject /Subtype /Form /BBox [0 0 1000 40] /Resources << /Font << /F1 3 0 R >> >>",
						fmt.Sprintf("BT /F1 %.2f Tf 0 0 Td (Note for page %d.) Tj ET\n", size, p))
					fmt.Fprintf(&notes, " /N%d %d 0 R", k, note)
					fmt.Fprintf(&c, "q 1 0 0 1 10 %.2f cm /N%d Do Q\n", y, k)
					continue
				}
				s := fmt.Sprintf("Sliced page %d line %d:", p, j+1)
				if w := words[p]; w != "" && j == lines/2 {
					s = w
				} else {
					for len(s) < 90 {
						seed ^= seed << 13
						seed ^= seed >> 7
						seed ^= seed << 17
						s += " " + vocabulary[seed%uint64(len(vocabulary))]
					}
				}
				fmt.Fprintf(&c, "BT /F1 %.2f Tf 10 %.2f Td (%s) Tj ET\n", size, y, escape(s))
			}
		}
		form := b.stream(fmt.Sprintf("/Type /XObject /Subtype /Form /BBox [0 0 1024 %.2f] /Resources << /Font << /F1 3 0 R >> /XObject <<%s >> >>", high, notes.String()), c.String())
		head := b.stream("/Type /XObject /Subtype /Form /BBox [0 0 572 60] /Resources << /Font << /F1 3 0 R >> >>",
			fmt.Sprintf("BT /F1 10 Tf 10 25 Td (Chapter %d of the sliced book.) Tj ET\n", chapter))
		for k := 0; k < n; k++ {
			var pc strings.Builder
			pc.WriteString("20 5 572 782 re W n\n")
			fmt.Fprintf(&pc, "q %d %d %d %d re W n %g 0 0 %g %d %.3f cm /Ch Do Q\n", sliceLeft, sliceBottom, sliceWide, sliceHigh,
				sliceScale, sliceScale, sliceLeft, sliceTop-sliceScale*(high-float64(k)*slice))
			fmt.Fprintf(&pc, "q %d %d 612 60 re W n 1 0 0 1 %d %d cm /Hd Do Q\n", sliceLeft, sliceTop, sliceLeft, sliceTop)
			fmt.Fprintf(&pc, "q q BT /F1 8 Tf 536 42 Td (Folio %d) Tj ET Q Q\n", first+k)
			contents := b.stream("", pc.String())
			b.pages = append(b.pages, b.add(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> /XObject << /Ch %d 0 R /Hd %d 0 R >> >> /Contents %d 0 R >>",
				form, head, contents)))
		}
	}
	return b.done()
}

// Windows is a PDF of pages pages that all draw one compressed content
// stream, a column of text pages pages tall (lines lines a page), and
// show their own part of it through their CropBox: page P shows "Window
// page P line J: ..." for each of its lines and nothing of the others'.
func Windows(pages, lines int) []byte {
	const wide, tall = 595, 842
	high := pages * tall
	var c strings.Builder
	seed := uint64(0xbb67ae8584caa73b)
	for p := 1; p <= pages; p++ {
		for j := 0; j < lines; j++ {
			s := fmt.Sprintf("Window page %d line %d:", p, j+1)
			for len(s) < 80 {
				seed ^= seed << 13
				seed ^= seed >> 7
				seed ^= seed << 17
				s += " " + vocabulary[seed%uint64(len(vocabulary))]
			}
			fmt.Fprintf(&c, "BT /F1 9 Tf 50 %d Td (%s) Tj ET\n", high-(p-1)*tall-60-j*12, s)
		}
	}
	b := newBuilder()
	contents := b.stream("", c.String())
	for p := 1; p <= pages; p++ {
		b.pages = append(b.pages, b.add(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %d %d] /CropBox [0 %d %d %d] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>",
			wide, high, high-p*tall, wide, high-(p-1)*tall, contents)))
	}
	return b.done()
}

// BoxedPage is a page with boxes of its own: its MediaBox, its CropBox
// (none when all zero), how it is turned (/Rotate: 0, 90, 180 or 270)
// and the text it draws, in the page's own unturned space.
type BoxedPage struct {
	Media, Crop [4]float64
	Rotate      int
	Runs        []Run
}

// Boxed is a PDF of the given pages, each run one text object in
// Helvetica: for reading pages that are cropped, turned, or draw text
// off their edge.
func Boxed(pages ...BoxedPage) []byte {
	b := newBuilder()
	for _, p := range pages {
		var c strings.Builder
		for _, r := range p.Runs {
			size := r.Size
			if size == 0 {
				size = 12
			}
			fmt.Fprintf(&c, "BT /F1 %g Tf %g %g Td (%s) Tj ET\n", size, r.X, r.Y, escape(r.S))
		}
		boxes := fmt.Sprintf("/MediaBox [%g %g %g %g]", p.Media[0], p.Media[1], p.Media[2], p.Media[3])
		if p.Crop != [4]float64{} {
			boxes += fmt.Sprintf(" /CropBox [%g %g %g %g]", p.Crop[0], p.Crop[1], p.Crop[2], p.Crop[3])
		}
		if p.Rotate != 0 {
			boxes += fmt.Sprintf(" /Rotate %d", p.Rotate)
		}
		contents := b.stream("", c.String())
		b.pages = append(b.pages, b.add(fmt.Sprintf("<< /Type /Page /Parent 2 0 R %s /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", boxes, contents)))
	}
	return b.done()
}

// stream adds a compressed stream object whose dictionary also holds
// entries, and gives its number.
func (b *builder) stream(entries, content string) int {
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	_, _ = zw.Write([]byte(content))
	_ = zw.Close()
	return b.add(fmt.Sprintf("<< %s /Filter /FlateDecode /Length %d >>\nstream\n%s\nendstream", entries, z.Len(), z.String()))
}
