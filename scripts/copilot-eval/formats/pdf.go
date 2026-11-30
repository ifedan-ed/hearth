package formats

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"strings"
)

// A small PDF writer: A4 pages of Helvetica text (bold headings, tables
// as aligned columns), or pages that are only a picture (a scan). The
// standard fonts need no embedding, and text in WinAnsi covers the
// corpus (which is ASCII), so a few hundred bytes of structure per page
// give a real PDF with a real text layer.

const (
	pageW, pageH = 595, 842 // A4 in points
	margin       = 56
	lineH        = 14
	fontSize     = 10.5
	// charsPerLine is about what fits Helvetica at fontSize in the text
	// width.
	charsPerLine = 92
)

// pdfDoc collects numbered objects and writes them with their xref table.
type pdfDoc struct {
	objs []string
}

// add puts an object in and gives its number.
func (d *pdfDoc) add(body string) int {
	d.objs = append(d.objs, body)
	return len(d.objs)
}

// set replaces object n (written before its children were known).
func (d *pdfDoc) set(n int, body string) { d.objs[n-1] = body }

func (d *pdfDoc) bytes(root int, info int) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
	offsets := make([]int, len(d.objs))
	for i, o := range d.objs {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(d.objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root %d 0 R /Info %d 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(d.objs)+1, root, info, xref)
	return b.Bytes()
}

// pdfString is a PDF string in WinAnsi (Latin-1 for the characters the
// corpus uses, the pound sign among them); anything else becomes "?".
func pdfString(s string) string {
	var b strings.Builder
	b.WriteByte('(')
	for _, r := range s {
		switch {
		case r == '\\' || r == '(' || r == ')':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 256:
			b.WriteByte(byte(r))
		default:
			b.WriteByte('?')
		}
	}
	b.WriteByte(')')
	return b.String()
}

func stream(dict, data string) string {
	return fmt.Sprintf("<< %s /Length %d >>\nstream\n%s\nendstream", dict, len(data), data)
}

func info(m Meta) string {
	return fmt.Sprintf("<< /Title %s /Author %s /CreationDate %s /Producer (Hearth evaluation corpus) >>",
		pdfString(m.Title), pdfString(m.Author), pdfString("D:"+m.Date.UTC().Format("20060102150405")+"Z"))
}

// textLine is one line of a text page: bold or not.
type textLine struct {
	text string
	bold bool
}

// layout turns blocks into lines: headings bold with a gap, paragraphs
// wrapped, tables as columns padded to their widest cell.
func layout(title string, blocks []Block) []textLine {
	var lines []textLine
	if title != "" {
		lines = append(lines, textLine{title, true}, textLine{"", false})
	}
	for _, b := range blocks {
		switch b.Kind {
		case "heading":
			lines = append(lines, textLine{"", false}, textLine{b.Text, true})
		case "table":
			widths := map[int]int{}
			for _, r := range b.Rows {
				for i, c := range r {
					widths[i] = max(widths[i], len(c))
				}
			}
			for _, r := range b.Rows {
				var cells []string
				for i, c := range r {
					cells = append(cells, c+strings.Repeat(" ", widths[i]-len(c)))
				}
				for _, l := range wrap(strings.Join(cells, "   "), charsPerLine) {
					lines = append(lines, textLine{l, false})
				}
			}
			lines = append(lines, textLine{"", false})
		default:
			for _, l := range wrap(b.Text, charsPerLine) {
				lines = append(lines, textLine{l, false})
			}
			lines = append(lines, textLine{"", false})
		}
	}
	return lines
}

// PDF is a text PDF of the blocks.
func PDF(m Meta, blocks []Block) []byte {
	lines := layout(m.Title, blocks)
	perPage := (pageH - 2*margin) / lineH
	d := &pdfDoc{}
	catalog := d.add("")
	pages := d.add("")
	regular := d.add("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>")
	bold := d.add("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold /Encoding /WinAnsiEncoding >>")
	var kids []string
	for start := 0; start < len(lines) || start == 0; start += perPage {
		end := min(start+perPage, len(lines))
		var c strings.Builder
		fmt.Fprintf(&c, "BT %d TL %d %d Td\n", lineH, margin, pageH-margin)
		for _, l := range lines[start:end] {
			f := "F1"
			if l.bold {
				f = "F2"
			}
			fmt.Fprintf(&c, "/%s %.1f Tf %s Tj T*\n", f, fontSize, pdfString(l.text))
		}
		c.WriteString("ET")
		content := d.add(stream("", c.String()))
		page := d.add(fmt.Sprintf("<< /Type /Page /Parent %d 0 R /MediaBox [0 0 %d %d] /Resources << /Font << /F1 %d 0 R /F2 %d 0 R >> >> /Contents %d 0 R >>",
			pages, pageW, pageH, regular, bold, content))
		kids = append(kids, fmt.Sprintf("%d 0 R", page))
		if end == len(lines) {
			break
		}
	}
	d.set(catalog, fmt.Sprintf("<< /Type /Catalog /Pages %d 0 R >>", pages))
	d.set(pages, fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(kids)))
	in := d.add(info(m))
	return d.bytes(catalog, in)
}

// ScanPDF is a PDF whose pages are only pictures (DeviceGray, Flate): a
// scanner's output, with no text layer at all.
func ScanPDF(m Meta, pages []*Gray) []byte {
	d := &pdfDoc{}
	catalog := d.add("")
	root := d.add("")
	var kids []string
	for _, img := range pages {
		var z bytes.Buffer
		w, _ := zlib.NewWriterLevel(&z, zlib.BestCompression)
		_, _ = w.Write(img.Pix)
		_ = w.Close()
		im := d.add(stream(fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /FlateDecode",
			img.W, img.H), z.String()))
		content := d.add(stream("", fmt.Sprintf("q %d 0 0 %d 0 0 cm /Im0 Do Q", pageW, pageH)))
		page := d.add(fmt.Sprintf("<< /Type /Page /Parent %d 0 R /MediaBox [0 0 %d %d] /Resources << /XObject << /Im0 %d 0 R >> >> /Contents %d 0 R >>",
			root, pageW, pageH, im, content))
		kids = append(kids, fmt.Sprintf("%d 0 R", page))
	}
	d.set(catalog, fmt.Sprintf("<< /Type /Catalog /Pages %d 0 R >>", root))
	d.set(root, fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(kids)))
	in := d.add(info(m))
	return d.bytes(catalog, in)
}
