// Package testpdf makes PDFs for tests: plain text on numbered pages,
// with an outline, so tests of long documents (the Copilot's book tools,
// the PDFium readers) have a 1,000-page book without a file in the
// repository, and tests of large files a 300 MB one written straight to
// disk. The bytes are the same for the same arguments.
package testpdf

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"strings"
)

// Book is a PDF of n pages of plain text with an outline: a chapter
// every per pages ("Chapter 1" opens page 1). Page p reads "This is page
// p of the long book." with filler (over 400 characters, as a printed
// page: the index gives such a page a part of its own), and words[p], when given, on a line
// of its own.
func Book(n, per int, words map[int]string) []byte {
	var b bytes.Buffer
	_, _ = WriteBook(&b, n, per, words, 0) // a bytes.Buffer does not fail
	return b.Bytes()
}

// WriteBook writes Book's PDF to w as it is made, never holding it whole.
// With pad > 0 each page also draws a grey picture of about pad bytes
// (uncompressed, its pixels pseudo-random), as a scanned or illustrated
// book carries, so n pages make a file of about n*pad bytes. It gives the
// bytes written.
func WriteBook(w io.Writer, n, per int, words map[int]string, pad int) (int64, error) {
	filler := "Scheduling shared laboratory instruments by hand leaves many of them idle for long stretches."
	chapters := (n + per - 1) / per
	// Objects: 1 catalog, 2 pages, 3 font, 4 outlines, 5..4+chapters
	// outline items, then for each page the page, its contents and (with
	// pad) its picture.
	first, each := 5+chapters, 2
	if pad > 0 {
		each = 3
	}
	pageObj := func(p int) int { return first + (p-1)*each }
	out := &counter{w: bufio.NewWriterSize(w, 1<<20)}
	offs := make([]int64, 0, first+n*each)
	obj := func(body string) {
		offs = append(offs, out.n)
		fmt.Fprintf(out, "%d 0 obj\n%s\nendobj\n", len(offs), body)
	}
	out.WriteString("%PDF-1.7\n")
	kids := make([]string, n)
	for p := 1; p <= n; p++ {
		kids[p-1] = fmt.Sprintf("%d 0 R", pageObj(p))
	}
	obj("<< /Type /Catalog /Pages 2 0 R /Outlines 4 0 R /PageMode /UseOutlines >>")
	obj("<< /Type /Pages /Kids [" + strings.Join(kids, " ") + fmt.Sprintf("] /Count %d >>", n))
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	obj(fmt.Sprintf("<< /Type /Outlines /First 5 0 R /Last %d 0 R /Count %d >>", 4+chapters, chapters))
	for c := 1; c <= chapters; c++ {
		item := fmt.Sprintf("<< /Title (Chapter %d) /Parent 4 0 R /Dest [%d 0 R /Fit]", c, pageObj((c-1)*per+1))
		if c > 1 {
			item += fmt.Sprintf(" /Prev %d 0 R", 4+c-1)
		}
		if c < chapters {
			item += fmt.Sprintf(" /Next %d 0 R", 4+c+1)
		}
		obj(item + " >>")
	}
	// The picture: rows of picW grey pixels, pad bytes in all.
	const picW = 1000
	picH := (pad + picW - 1) / picW
	pixels := make([]byte, picW*picH)
	seed := uint64(0x9e3779b97f4a7c15)
	for p := 1; p <= n; p++ {
		lines := []string{fmt.Sprintf("This is page %d of the long book.", p), filler, filler, filler, filler, filler}
		if w := words[p]; w != "" {
			lines = append(lines, w)
		}
		var body strings.Builder
		for j, l := range lines {
			fmt.Fprintf(&body, "BT /F1 11 Tf 50 %d Td (%s) Tj ET\n", 780-j*14, l)
		}
		res := "<< /Font << /F1 3 0 R >> >>"
		if pad > 0 {
			res = fmt.Sprintf("<< /Font << /F1 3 0 R >> /XObject << /Im1 %d 0 R >> >>", pageObj(p)+2)
			body.WriteString("q 300 0 0 200 150 80 cm /Im1 Do Q\n")
		}
		obj(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources %s /Contents %d 0 R >>", res, pageObj(p)+1))
		obj(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", body.Len(), body.String()))
		if pad > 0 {
			// xorshift: other pixels on every page, the same file every
			// time.
			for i := range pixels {
				seed ^= seed << 13
				seed ^= seed >> 7
				seed ^= seed << 17
				pixels[i] = byte(seed)
			}
			offs = append(offs, out.n)
			fmt.Fprintf(out, "%d 0 obj\n<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceGray /BitsPerComponent 8 /Length %d >>\nstream\n",
				len(offs), picW, picH, len(pixels))
			_, _ = out.Write(pixels)
			out.WriteString("\nendstream\nendobj\n")
		}
	}
	x := out.n
	fmt.Fprintf(out, "xref\n0 %d\n0000000000 65535 f \n", len(offs)+1)
	for _, o := range offs {
		fmt.Fprintf(out, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offs)+1, x)
	if out.err == nil {
		out.err = out.w.Flush()
	}
	return out.n, out.err
}

// counter counts what is written (the objects' offsets) and keeps the
// first error, so the writing above reads straight through.
type counter struct {
	w   *bufio.Writer
	n   int64
	err error
}

func (c *counter) Write(p []byte) (int, error) {
	if c.err != nil {
		return 0, c.err
	}
	k, err := c.w.Write(p)
	c.n += int64(k)
	c.err = err
	return k, err
}

// WriteString writes s.
func (c *counter) WriteString(s string) { _, _ = c.Write([]byte(s)) }
