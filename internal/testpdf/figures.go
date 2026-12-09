package testpdf

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"strings"
)

// PDFs with pictures on their pages, for the tests of the pictures the
// Copilot sees beside a page's text (internal/preview pdffigures.go,
// internal/pagefigures, the book tools): made from scratch, the same
// bytes every time.

// Illustrated is a six-page A4 PDF, a 40 x 40 pixel logo (too small to
// be a figure) in the top margin of every page:
//
//  1. text, an embedded picture with "Figure 1-1 The river delta at
//     dawn, seen from the north bank." right under it;
//  2. text and a bar chart drawn with vector shapes (no picture);
//  3. a scan: one picture over the whole page, no text layer;
//  4. text only;
//  5. text and a table drawn with lines;
//  6. text, an embedded picture with "Fig. 6 A heron in the reeds."
//     right above it.
func Illustrated() []byte {
	b := newBuilder()
	logo := b.picture(40, 40, 7)
	for p := 1; p <= 6; p++ {
		var c strings.Builder
		xo := map[string]int{"Logo": logo}
		c.WriteString("q 36 0 0 36 40 790 cm /Logo Do Q\n")
		switch p {
		case 1:
			text(&c, 760, 7, 11, "The delta")
			xo["Im1"] = b.picture(480, 360, 1)
			c.WriteString("q 300 0 0 225 72 420 cm /Im1 Do Q\n")
			line(&c, 72, 405, 9, "Figure 1-1 The river delta at dawn, seen from the north bank.")
			text(&c, 380, 20, 11, "After the delta")
		case 2:
			text(&c, 760, 5, 11, "Rain")
			line(&c, 100, 672, 9, "Figure 1-2 Rainfall by month, in millimetres.")
			chart(&c, 100, 450, 8)
			text(&c, 400, 20, 11, "After the chart")
		case 3:
			xo["Scan"] = b.picture(600, 850, 3)
			c.WriteString("q 595 0 0 842 0 0 cm /Scan Do Q\n")
		case 4:
			text(&c, 760, 50, 11, "Only words")
		case 5:
			text(&c, 760, 10, 11, "Before the table")
			table(&c, 72, 450)
			text(&c, 400, 20, 11, "After the table")
		case 6:
			text(&c, 760, 8, 11, "The heron")
			xo["Im1"] = b.picture(320, 240, 6)
			line(&c, 100, 486, 9, "Fig. 6 A heron in the reeds.")
			c.WriteString("q 250 0 0 180 100 300 cm /Im1 Do Q\n")
			text(&c, 260, 15, 11, "After the heron")
		}
		b.page(c.String(), xo)
	}
	return b.done()
}

// DenseIllustrated is an n-page PDF of pages as full as a textbook's:
// about 6 000 characters of small type each, an embedded 800 x 600
// picture with its caption, a vector chart of 120 bars, and the margin
// logo. For timing how long the pictures of a page take.
func DenseIllustrated(n int) []byte {
	b := newBuilder()
	logo := b.picture(40, 40, 7)
	pic := b.picture(800, 600, 2)
	for p := 1; p <= n; p++ {
		var c strings.Builder
		c.WriteString("q 36 0 0 36 40 790 cm /Logo Do Q\n")
		text(&c, 770, 22, 8, fmt.Sprintf("Page %d", p))
		c.WriteString("q 220 0 0 165 40 340 cm /Im1 Do Q\n")
		line(&c, 40, 328, 7, fmt.Sprintf("Figure %d-1 A field of barley under a summer storm.", p))
		chart(&c, 300, 345, 120)
		line(&c, 300, 530, 7, fmt.Sprintf("Figure %d-2 Yield by plot.", p))
		text(&c, 312, 26, 8, "Body")
		b.page(c.String(), map[string]int{"Logo": logo, "Im1": pic})
	}
	return b.done()
}

// builder writes a PDF's objects: 1 the catalog, 2 the pages, 3 the font
// are fixed; pages and pictures are added as made.
type builder struct {
	objs  []string
	pages []int
}

func newBuilder() *builder {
	return &builder{objs: []string{"", "", "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"}}
}

// add puts an object in and gives its number.
func (b *builder) add(body string) int {
	b.objs = append(b.objs, body)
	return len(b.objs)
}

// page adds an A4 page drawing contents with the named pictures and forms.
func (b *builder) page(contents string, xobjects map[string]int) {
	var xo strings.Builder
	for name, n := range xobjects {
		fmt.Fprintf(&xo, " /%s %d 0 R", name, n)
	}
	c := b.add(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(contents), contents))
	b.pages = append(b.pages, b.add(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 3 0 R >> /XObject <<%s >> >> /Contents %d 0 R >>", xo.String(), c)))
}

// picture adds a w x h colour picture, compressed, its pattern chosen by
// seed (stripes and a disc: something to see, not noise).
func (b *builder) picture(w, h, seed int) int {
	px := make([]byte, 0, w*h*3)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			dx, dy := x-w/2, y-h/2
			in := dx*dx+dy*dy < (h/3)*(h/3)
			r, g, bl := byte(x*255/w), byte(y*255/h), byte((x+y)*seed%256)
			if in {
				r, g, bl = 250-r/4, 200, 40
			}
			if (y/12)%seed == 0 {
				g /= 2
			}
			px = append(px, r, g, bl)
		}
	}
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	_, _ = zw.Write(px)
	_ = zw.Close()
	return b.add(fmt.Sprintf("<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /FlateDecode /Length %d >>\nstream\n%s\nendstream",
		w, h, z.Len(), z.String()))
}

// done writes the PDF.
func (b *builder) done() []byte {
	kids := make([]string, len(b.pages))
	for i, p := range b.pages {
		kids[i] = fmt.Sprintf("%d 0 R", p)
	}
	b.objs[0] = "<< /Type /Catalog /Pages 2 0 R >>"
	b.objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(b.pages))
	var out bytes.Buffer
	out.WriteString("%PDF-1.7\n")
	offs := make([]int, len(b.objs))
	for i, o := range b.objs {
		offs[i] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	x := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(b.objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&out, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(b.objs)+1, x)
	return out.Bytes()
}

// prose is the body text's words.
const prose = "Rivers carry silt to the sea and lay it down where the current slows, building the land out year by year across the shallows."

// text writes n lines of body text from y down, size+3 points apart and
// size points high, headed by head.
func text(c *strings.Builder, y, n int, size int, head string) {
	for i := 0; i < n; i++ {
		s := prose
		if i == 0 {
			s = head + ". " + prose
		}
		line(c, 40, y-i*(size+3), size, s)
	}
}

// line writes one line of text at x, y.
func line(c *strings.Builder, x, y, size int, s string) {
	fmt.Fprintf(c, "BT /F1 %d Tf %d %d Td (%s) Tj ET\n", size, x, y, s)
}

// chart draws a bar chart of n bars from (x, y): two axes (thin lines),
// filled bars, a line over them and a letter under every eighth bar.
func chart(c *strings.Builder, x, y, n int) {
	w := 240
	bw := float64(w) / float64(n)
	fmt.Fprintf(c, "0.5 w 0 0 0 RG %d %d m %d %d l S %d %d m %d %d l S\n", x, y, x+w+10, y, x, y, x, y+180)
	for i := 0; i < n; i++ {
		h := 30 + (i*37)%140
		fmt.Fprintf(c, "0.2 0.4 0.8 rg %.2f %d %.2f %d re f\n", float64(x)+4+float64(i)*bw, y, bw*0.7, h)
	}
	fmt.Fprintf(c, "1 0 0 RG 1.5 w %d %d m", x+4, y+40)
	for i := 1; i <= 8; i++ {
		fmt.Fprintf(c, " %d %d l", x+4+i*w/8, y+40+(i*53)%120)
	}
	c.WriteString(" S\n")
	months := "JFMAMJJASOND"
	for i := 0; i < n; i += max(n/8, 1) {
		line(c, x+4+int(float64(i)*bw), y-12, 7, string(months[i%12]))
	}
}

// table draws a five-row table at (x, y) (its top): a shaded header row,
// the grid in thin lines and a few words in every cell.
func table(c *strings.Builder, x, y int) {
	const rows, cols, rh, cw = 5, 4, 20, 110
	fmt.Fprintf(c, "0.85 g %d %d %d %d re f 0 g\n", x, y-rh, cols*cw, rh)
	c.WriteString("0.5 w 0 0 0 RG\n")
	for r := 0; r <= rows; r++ {
		fmt.Fprintf(c, "%d %d m %d %d l S\n", x, y-r*rh, x+cols*cw, y-r*rh)
	}
	for k := 0; k <= cols; k++ {
		fmt.Fprintf(c, "%d %d m %d %d l S\n", x+k*cw, y, x+k*cw, y-rows*rh)
	}
	cells := []string{"Northern region", "Southern region", "Eastern hills", "Western plain"}
	for r := 0; r < rows; r++ {
		for k := 0; k < cols; k++ {
			line(c, x+k*cw+4, y-r*rh-14, 9, fmt.Sprintf("%s %d", cells[k], r*7+k))
		}
	}
}
