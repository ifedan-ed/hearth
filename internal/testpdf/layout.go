package testpdf

import (
	"bytes"
	"fmt"
	"strings"
)

// Run is a piece of text drawn on a page: its left edge and baseline in
// points from the page's lower left, in Helvetica at Size points (12
// when 0).
type Run struct {
	X, Y, Size float64
	S          string
}

// Layout is a PDF of US Letter pages (612 by 792 points) drawing each
// page's runs in the order given, one text object each: the order in
// which a PDF draws its text is the order PDFium reads it in, so a test
// can draw a two-column page line by line across both columns, or a
// table row by row, as real files do. Only printable ASCII is drawn.
func Layout(pages ...[]Run) []byte {
	var b bytes.Buffer
	var offs []int
	obj := func(body string) {
		offs = append(offs, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", len(offs), body)
	}
	b.WriteString("%PDF-1.7\n")
	// Objects: 1 catalog, 2 pages, 3 font, then each page and its
	// contents.
	kids := make([]string, len(pages))
	for i := range pages {
		kids[i] = fmt.Sprintf("%d 0 R", 4+2*i)
	}
	obj("<< /Type /Catalog /Pages 2 0 R >>")
	obj(fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(pages)))
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>")
	for i, runs := range pages {
		var body strings.Builder
		for _, r := range runs {
			size := r.Size
			if size == 0 {
				size = 12
			}
			fmt.Fprintf(&body, "BT /F1 %g Tf %g %g Td (%s) Tj ET\n", size, r.X, r.Y, escape(r.S))
		}
		obj(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", 5+2*i))
		obj(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", body.Len(), body.String()))
	}
	x := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(offs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offs)+1, x)
	return b.Bytes()
}

// escape writes s as a PDF literal string's contents.
func escape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `(`, `\(`, `)`, `\)`).Replace(s)
}
