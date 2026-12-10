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
// of its own (several lines when it holds "\n").
func Book(n, per int, words map[int]string) []byte {
	var b bytes.Buffer
	_, _ = writeBook(&b, n, per, words, 0, 0) // a bytes.Buffer does not fail
	return b.Bytes()
}

// Dense is Book with lines more lines of words on every page (about 90
// characters each, drawn from a list of ordinary words, other on every
// page), as a textbook's dense pages: 60 lines make a page of about
// 5,500 characters, as the 4,534-page textbook of run 1579 has.
func Dense(n, per, lines int, words map[int]string) []byte {
	var b bytes.Buffer
	_, _ = writeBook(&b, n, per, words, 0, lines)
	return b.Bytes()
}

// vocabulary are Dense's words: none of them is a word tests search for.
var vocabulary = strings.Fields(`account across action after again against almost along already also although always
among amount animal answer appear around arrive because become before begin behind believe below between beyond
billion border bottom branch bridge bright broad brother build business button camera capital career carry centre
certain chance change chapter charge choice church circle clear climate close coast collect colour common company
compare complete concern consider contain control corner council country couple course cover create current
damage danger decide degree depend design detail develop direct discover distance divide doctor double during
early earth east economy edge effect effort either eleven energy engine enough entire equal escape evening event
evidence exact example expect explain factor family farmer father feature field figure final finger flight floor
follow forest formal forward friend future garden general gentle glass global golden govern ground group growth
handle happen harbour health heart heavy height history holiday honest horizon hotel hundred island journey
kitchen labour language large later leader learn level light limit listen little local machine manage market
master matter measure meeting member memory method middle minute modern moment morning mother motion mountain
music narrow nation nature nearly neither network normal north notice number object ocean office open order
other output owner paper parent party passage pattern people period person picture place plain planet plant
pocket point police policy pound power present press pretty private problem process produce program project
proper public purpose quarter question quick quiet railway rather reach reason record region remain report
result return river round route rural season second secret section select sense series service settle seven
shape share shore short signal silver simple single sister small social soft solid south space speak special
spring square stage standard station steady stone story street strong study subject summer supply surface
system table teacher theory thing thought thousand through ticket timber today together total toward trade
travel twelve under union until upper useful valley value village visit voice volume water weather welcome
western window winter within without wonder wooden worker world writer yellow young`)

// WriteBook writes Book's PDF to w as it is made, never holding it whole.
// With pad > 0 each page also draws a grey picture of about pad bytes
// (uncompressed, its pixels pseudo-random), as a scanned or illustrated
// book carries, so n pages make a file of about n*pad bytes. It gives the
// bytes written.
func WriteBook(w io.Writer, n, per int, words map[int]string, pad int) (int64, error) {
	return writeBook(w, n, per, words, pad, 0)
}

// writeBook writes the PDF of Book, WriteBook and Dense (dense: the
// lines of words more on every page).
func writeBook(w io.Writer, n, per int, words map[int]string, pad, dense int) (int64, error) {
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
	wordSeed := uint64(0x2545f4914f6cdd1d)
	size, step, left, top := 11, 14, 50, 780
	if dense > 0 {
		size, step, left, top = 7, 10, 40, 800
	}
	for p := 1; p <= n; p++ {
		lines := []string{fmt.Sprintf("This is page %d of the long book.", p), filler, filler, filler, filler, filler}
		for range dense {
			var l strings.Builder
			for l.Len() < 90 {
				wordSeed ^= wordSeed << 13
				wordSeed ^= wordSeed >> 7
				wordSeed ^= wordSeed << 17
				if l.Len() > 0 {
					l.WriteByte(' ')
				}
				l.WriteString(vocabulary[wordSeed%uint64(len(vocabulary))])
			}
			lines = append(lines, l.String())
		}
		if w := words[p]; w != "" {
			lines = append(lines, strings.Split(w, "\n")...)
		}
		var body strings.Builder
		for j, l := range lines {
			fmt.Fprintf(&body, "BT /F1 %d Tf %d %d Td (%s) Tj ET\n", size, left, top-j*step, l)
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
