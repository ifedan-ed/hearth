package extract

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Office documents are zips of XML. Each format's text is in known parts;
// the XML is walked as a stream (never loaded as a tree), and a part is
// read only up to maxPart, so a hostile document cannot take the memory.

const maxPart = 64 << 20

// maxUnpacked is the most a document's parts may unpack to together, and
// maxText the longest text made of one: a workbook may name one long string
// in a million cells, and a small presentation hold a thousand slides of
// blanks. Past maxUnpacked a document is not read, past maxText its text
// ends there.
const (
	maxUnpacked = 1 << 30
	maxText     = 64 << 20
)

var errNotOffice = errors.New("not a readable office document")

// parts opens the zip.
func parts(data []byte) (*zip.Reader, error) {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, errNotOffice
	}
	left := uint64(maxUnpacked)
	for _, f := range z.File {
		// (archive/zip gives no more than an entry says it holds.)
		if f.UncompressedSize64 > left {
			return nil, errNotOffice
		}
		left -= f.UncompressedSize64
	}
	return z, nil
}

// open reads one part of the zip, or nil when it is absent.
func open(z *zip.Reader, name string) ([]byte, error) {
	f, err := z.Open(name)
	if err != nil {
		return nil, nil
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxPart))
}

// errPartSize is a part that open would cut.
var errPartSize = errors.New("a part of the document is too large to read whole")

// openWhole is open for a reader that may not miss the end of a part.
func openWhole(z *zip.Reader, name string) ([]byte, error) {
	f, err := z.Open(name)
	if err != nil {
		return nil, nil
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxPart+1))
	if err == nil && len(b) > maxPart {
		return nil, errPartSize
	}
	return b, err
}

// rules say how an XML part becomes text: elements whose text is kept,
// elements that end a line or a cell, and elements that stand for a tab,
// a line break or spaces.
type rules struct {
	text  map[string]bool // character data inside these is text
	lines map[string]bool // a new line after these
	cells map[string]bool // a tab after these
	tabs  map[string]bool // these are a tab
	brs   map[string]bool // these are a line break
	// spaces: an element whose "c" attribute counts spaces (ODF's text:s).
	spaces string
}

func set(names ...string) map[string]bool {
	m := map[string]bool{}
	for _, n := range names {
		m[n] = true
	}
	return m
}

// walk applies rules to one XML part. Names are local names (no prefix):
// the formats' namespaces do not clash in the elements read. It ends once
// the text is past maxText: a blank repeated is a few bytes of the part.
func walk(data []byte, r rules) string {
	d := xml.NewDecoder(bytes.NewReader(data))
	d.Strict = false
	var b strings.Builder
	depth := 0     // inside a text element
	cell := 0      // inside a table cell: its paragraphs join with spaces
	space := false // a cell's paragraph ended: a space before more text
	for {
		tok, err := d.Token()
		if err != nil || b.Len() > maxText {
			return b.String()
		}
		switch t := tok.(type) {
		case xml.StartElement:
			n := t.Name.Local
			switch {
			case r.text[n]:
				depth++
			case r.cells[n]:
				cell++
			case r.tabs[n]:
				b.WriteByte('\t')
			case r.brs[n]:
				b.WriteByte('\n')
			case n == r.spaces:
				c := 1
				for _, a := range t.Attr {
					if a.Name.Local == "c" {
						if v, err := strconv.Atoi(a.Value); err == nil && v > 0 && v < 100 {
							c = v
						}
					}
				}
				b.WriteString(strings.Repeat(" ", c))
			}
		case xml.EndElement:
			n := t.Name.Local
			if r.text[n] && depth > 0 {
				depth--
			}
			if r.cells[n] {
				if cell > 0 {
					cell--
				}
				space = false
				b.WriteByte('\t')
			} else if r.lines[n] {
				if cell > 0 {
					space = true
				} else {
					b.WriteByte('\n')
				}
			}
		case xml.CharData:
			if depth > 0 {
				if space {
					b.WriteByte(' ')
					space = false
				}
				b.Write(t)
			}
		}
	}
}

// docx: the body, then footnotes and comments when there are any.
func docx(data []byte) (string, error) {
	z, err := parts(data)
	if err != nil {
		return "", err
	}
	r := rules{text: set("t"), lines: set("p", "tr"), cells: set("tc"), tabs: set("tab"), brs: set("br", "cr")}
	var b strings.Builder
	for _, p := range []string{"word/document.xml", "word/footnotes.xml", "word/endnotes.xml", "word/comments.xml"} {
		x, err := open(z, p)
		if err != nil {
			return "", err
		}
		if x == nil {
			if p == "word/document.xml" {
				return "", errNotOffice
			}
			continue
		}
		if p != "word/document.xml" {
			if t := strings.TrimSpace(walk(x, r)); t != "" {
				b.WriteString("\n--- " + strings.TrimSuffix(strings.TrimPrefix(p, "word/"), ".xml") + " ---\n" + t + "\n")
			}
			continue
		}
		b.WriteString(walk(x, r))
	}
	return b.String(), nil
}

// numbered sorts parts named like ppt/slides/slide12.xml by their number.
var numRe = regexp.MustCompile(`(\d+)\.xml$`)

func numbered(z *zip.Reader, prefix string) []string {
	var names []string
	for _, f := range z.File {
		if strings.HasPrefix(f.Name, prefix) && numRe.MatchString(f.Name) && !strings.Contains(strings.TrimPrefix(f.Name, prefix), "/") {
			names = append(names, f.Name)
		}
	}
	num := func(s string) int { n, _ := strconv.Atoi(numRe.FindStringSubmatch(s)[1]); return n }
	sort.Slice(names, func(i, j int) bool { return num(names[i]) < num(names[j]) })
	return names
}

// pptx: each slide's text under its number, then its notes.
func pptx(data []byte) (string, error) {
	z, err := parts(data)
	if err != nil {
		return "", err
	}
	r := rules{text: set("t"), lines: set("p", "tr"), cells: set("tc"), brs: set("br")}
	slides := numbered(z, "ppt/slides/slide")
	if len(slides) == 0 {
		return "", errNotOffice
	}
	var b strings.Builder
	for i, s := range slides {
		x, err := open(z, s)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "--- Slide %d ---\n%s\n", i+1, strings.TrimSpace(walk(x, r)))
		if notes := slideNotes(z, s); notes != nil {
			if t := strings.TrimSpace(walk(notes, r)); t != "" && !isSlideNumber(t) {
				b.WriteString("Notes: " + t + "\n")
			}
		}
		b.WriteByte('\n')
		if b.Len() > maxText {
			break
		}
	}
	return b.String(), nil
}

// slideNotes is a slide's notes page, nil for none. PowerPoint numbers the
// notes pages by themselves, so only the slide's relationships say which is
// its own.
func slideNotes(z *zip.Reader, slide string) []byte {
	dir, name := path.Split(slide)
	rels, _ := open(z, dir+"_rels/"+name+".rels")
	for _, to := range relTargets(rels) {
		if strings.Contains(to, "notesSlides/") {
			if !strings.HasPrefix(to, "/") {
				to = path.Join(dir, to)
			}
			notes, _ := open(z, strings.TrimPrefix(to, "/"))
			return notes
		}
	}
	return nil
}

// isSlideNumber: notes pages often hold only the slide's number.
func isSlideNumber(s string) bool { _, err := strconv.Atoi(strings.TrimSpace(s)); return err == nil }

// xlsx: each sheet by name, one row a line, cells by tabs in their
// columns (grid.go: an empty cell keeps its tab, so a value stays under
// its heading). Shared strings are looked up; numbers are written as
// stored; empty rows are left out.
func xlsx(data []byte) (string, error) {
	sheets, err := xlsxGrids(data)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	left := maxText
	for _, sh := range sheets {
		b.WriteString("--- " + sh.Name + " ---\n")
		for _, row := range sh.Rows {
			for _, v := range row {
				left -= len(v) + 1
			}
			if left < 0 {
				return b.String(), nil
			}
			line := strings.Join(row, "\t")
			if strings.TrimSpace(line) != "" {
				b.WriteString(line + "\n")
			}
		}
		b.WriteString("\n")
	}
	return b.String(), nil
}

// sharedStrings reads xl/sharedStrings.xml: one string per <si>, its runs
// joined.
func sharedStrings(data []byte) []string {
	d := xml.NewDecoder(bytes.NewReader(data))
	d.Strict = false
	var out []string
	var cur strings.Builder
	inT := false
	for {
		tok, err := d.Token()
		if err != nil {
			return out
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "si":
				cur.Reset()
			case "t":
				inT = true
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "si":
				out = append(out, cur.String())
			case "t":
				inT = false
			}
		case xml.CharData:
			if inT {
				cur.Write(t)
			}
		}
	}
}

// sheetNames are the sheets' names in workbook order (which is the
// sheetN.xml order for files Excel and LibreOffice write).
func sheetNames(z *zip.Reader) []string {
	x, _ := open(z, "xl/workbook.xml")
	if x == nil {
		return nil
	}
	d := xml.NewDecoder(bytes.NewReader(x))
	d.Strict = false
	var out []string
	for {
		tok, err := d.Token()
		if err != nil {
			return out
		}
		if t, ok := tok.(xml.StartElement); ok && t.Name.Local == "sheet" {
			for _, a := range t.Attr {
				if a.Name.Local == "name" {
					out = append(out, a.Value)
				}
			}
		}
	}
}

// odf: OpenDocument text, spreadsheets and presentations keep their text
// in content.xml (paragraphs, headings, table rows and cells, drawing
// pages for slides).
func odf(data []byte) (string, error) {
	z, err := parts(data)
	if err != nil {
		return "", err
	}
	x, err := open(z, "content.xml")
	if err != nil {
		return "", err
	}
	if x == nil {
		return "", errNotOffice
	}
	r := rules{
		text:   set("p", "h", "span", "a"),
		lines:  set("p", "h", "table-row", "page"),
		cells:  set("table-cell"),
		tabs:   set("tab"),
		brs:    set("line-break"),
		spaces: "s",
	}
	return walk(x, r), nil
}
