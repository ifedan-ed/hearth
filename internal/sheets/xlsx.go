// Package sheets writes and reads plain spreadsheets: one sheet of rows,
// as Tables exports a view and imports a file (docs/plans/phase-8a.md,
// step T3). The .xlsx writer streams: rows go out as they are written,
// never held whole, so a 50,000-row export starts at once and holds one
// row in memory. Cells are typed (text, number, yes/no, date, date and
// time) so a spreadsheet sums, sorts and filters them as their kinds.
package sheets

import (
	"archive/zip"
	"bufio"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
)

// Kind is a cell's kind.
type Kind uint8

const (
	Text Kind = iota
	Number
	Bool
	Date     // a day: Time's date
	DateTime // Time as it is (the writer's caller puts it in the reader's zone)
)

// Cell is one value of a row.
type Cell struct {
	Kind Kind
	Text string
	Num  float64
	Bool bool
	Time time.Time
}

// The workbook's fixed parts. styles.xml's cell formats, by index: 0
// plain, 1 a date, 2 a date and time, 3 the header row (semibold).
const (
	xmlHead      = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"
	contentTypes = xmlHead + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
		`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
		`<Default Extension="xml" ContentType="application/xml"/>` +
		`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>` +
		`<Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>` +
		`<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>` +
		`</Types>`
	rootRels = xmlHead + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>` +
		`</Relationships>`
	workbookRels = xmlHead + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>` +
		`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>` +
		`</Relationships>`
	styles = xmlHead + `<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">` +
		`<numFmts count="1"><numFmt numFmtId="164" formatCode="yyyy\-mm\-dd\ hh:mm"/></numFmts>` +
		`<fonts count="2"><font><sz val="11"/><name val="Calibri"/></font><font><b/><sz val="11"/><name val="Calibri"/></font></fonts>` +
		`<fills count="2"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill></fills>` +
		`<borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders>` +
		`<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>` +
		`<cellXfs count="4"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/>` +
		`<xf numFmtId="14" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/>` +
		`<xf numFmtId="164" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/>` +
		`<xf numFmtId="0" fontId="1" fillId="0" borderId="0" xfId="0" applyFont="1"/></cellXfs>` +
		`<cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles>` +
		`</styleSheet>`
)

// XLSX writes one sheet, row by row. Close finishes the file; until then
// it is not a workbook.
type XLSX struct {
	z    *zip.Writer
	w    *bufio.Writer
	refs []string // column letters, by column
	row  int
}

// NewXLSX starts a workbook of one sheet named name (made fit for a sheet
// name), with its columns about widths characters wide, the first row
// (written with Header) frozen.
func NewXLSX(out io.Writer, name string, widths []int) (*XLSX, error) {
	z := zip.NewWriter(out)
	for _, p := range [][2]string{
		{"[Content_Types].xml", contentTypes},
		{"_rels/.rels", rootRels},
		{"xl/workbook.xml", xmlHead + `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" ` +
			`xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="` +
			escape(Name(name, "Sheet 1", map[string]bool{})) + `" sheetId="1" r:id="rId1"/></sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", workbookRels},
		{"xl/styles.xml", styles},
	} {
		f, err := z.Create(p[0])
		if err != nil {
			return nil, err
		}
		if _, err := io.WriteString(f, p[1]); err != nil {
			return nil, err
		}
	}
	f, err := z.Create("xl/worksheets/sheet1.xml")
	if err != nil {
		return nil, err
	}
	x := &XLSX{z: z, w: bufio.NewWriterSize(f, 64<<10)}
	x.w.WriteString(xmlHead + `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">` +
		`<sheetViews><sheetView workbookViewId="0"><pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/></sheetView></sheetViews>`)
	if len(widths) > 0 {
		x.w.WriteString(`<cols>`)
		for i, wd := range widths {
			n := strconv.Itoa(i + 1)
			x.w.WriteString(`<col min="` + n + `" max="` + n + `" width="` + strconv.Itoa(min(max(wd, 8), 60)) + `" customWidth="1"/>`)
		}
		x.w.WriteString(`</cols>`)
	}
	x.w.WriteString(`<sheetData>`)
	return x, nil
}

// Header writes the first row: titles, in the header's style.
func (x *XLSX) Header(titles []string) error {
	cells := make([]Cell, len(titles))
	for i, t := range titles {
		cells[i] = Cell{Text: t}
	}
	return x.row1(cells, 3)
}

// Row writes the next row.
func (x *XLSX) Row(cells []Cell) error { return x.row1(cells, 0) }

func (x *XLSX) row1(cells []Cell, style int) error {
	x.row++
	r := strconv.Itoa(x.row)
	x.w.WriteString(`<row r="` + r + `">`)
	for i, c := range cells {
		ref := x.ref(i) + r
		s := ""
		if style != 0 {
			s = ` s="` + strconv.Itoa(style) + `"`
		}
		if (c.Kind == Date || c.Kind == DateTime) && !c.Time.IsZero() && Serial(c.Time) < 61 {
			// Before March 1900 a spreadsheet has no such day, or counts it
			// one off (epoch): written out.
			layout := time.DateOnly
			if c.Kind == DateTime {
				layout = time.DateTime
			}
			c = Cell{Text: c.Time.Format(layout)}
		}
		switch c.Kind {
		case Number:
			if math.IsNaN(c.Num) || math.IsInf(c.Num, 0) {
				continue
			}
			x.w.WriteString(`<c r="` + ref + `"` + s + `><v>` + strconv.FormatFloat(c.Num, 'g', -1, 64) + `</v></c>`)
		case Bool:
			v := "0"
			if c.Bool {
				v = "1"
			}
			x.w.WriteString(`<c r="` + ref + `"` + s + ` t="b"><v>` + v + `</v></c>`)
		case Date, DateTime:
			if c.Time.IsZero() {
				continue
			}
			st, v := "1", Serial(c.Time)
			if c.Kind == Date {
				v = math.Floor(v)
			} else {
				st = "2"
			}
			x.w.WriteString(`<c r="` + ref + `" s="` + st + `"><v>` + strconv.FormatFloat(v, 'f', -1, 64) + `</v></c>`)
		default:
			if c.Text == "" {
				continue
			}
			x.w.WriteString(`<c r="` + ref + `"` + s + ` t="inlineStr"><is><t xml:space="preserve">` + escape(c.Text) + `</t></is></c>`)
		}
	}
	_, err := x.w.WriteString(`</row>`)
	return err
}

// ref is column i's letters (A, B, ... Z, AA ...), made once each.
func (x *XLSX) ref(i int) string {
	for len(x.refs) <= i {
		x.refs = append(x.refs, Letters(len(x.refs)))
	}
	return x.refs[i]
}

// Close ends the sheet and the file.
func (x *XLSX) Close() error {
	x.w.WriteString(`</sheetData></worksheet>`)
	if err := x.w.Flush(); err != nil {
		return err
	}
	return x.z.Close()
}

// Letters is a column's name in a sheet: 0 is A, 25 Z, 26 AA.
func Letters(i int) string {
	s := ""
	for i++; i > 0; i = (i - 1) / 26 {
		s = string(rune('A'+(i-1)%26)) + s
	}
	return s
}

// The day spreadsheets count from (the 1900 date system, as Excel and
// LibreOffice write it: day 1 is 1900-01-01, counting Excel's 29 February
// 1900, so days from 1 March 1900 on are days since 30 December 1899).
var epoch = time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)

// Serial is a time as a spreadsheet's number: days and the fraction of a
// day since the epoch, in the time's own zone's wall clock.
func Serial(t time.Time) float64 {
	wall := time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC)
	return (float64(wall.Unix()-epoch.Unix()) + float64(wall.Nanosecond())/1e9) / (24 * 3600)
}

// FromSerial is a spreadsheet's number as a wall-clock time (UTC holds
// the wall clock; a sheet has no zone). The days are counted as days: a
// Duration holds only 292 years, and "no end" is often written 9999-12-31.
func FromSerial(v float64) time.Time {
	days := math.Floor(v)
	ms := math.Round((v - days) * 24 * 3600 * 1000)
	return epoch.AddDate(0, 0, int(days)).Add(time.Duration(ms) * time.Millisecond)
}

// Name is s made fit for a sheet's name: at most 31 characters, none of
// []:*?/\, not empty (fallback then), and not one already in used (any
// case; the name is added to used).
func Name(s, fallback string, used map[string]bool) string {
	s = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`[]:*?/\`, r) {
			return ' '
		}
		return r
	}, s)
	s = strings.Trim(strings.Join(strings.Fields(s), " "), "'")
	if s == "" {
		s = fallback
	}
	if r := []rune(s); len(r) > 31 {
		s = strings.TrimSpace(string(r[:31]))
	}
	base := s
	for i := 2; used[strings.ToLower(s)]; i++ {
		suffix := " (" + strconv.Itoa(i) + ")"
		r := []rune(base)
		s = string(r[:min(len(r), 31-len(suffix))]) + suffix
	}
	used[strings.ToLower(s)] = true
	return s
}

// escape is text as XML takes it: the five escapes, and the characters
// XML 1.0 forbids (control characters other than tab and line breaks)
// left out, so any value makes a readable file.
func escape(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '&':
			b.WriteString("&amp;")
		case r == '<':
			b.WriteString("&lt;")
		case r == '>':
			b.WriteString("&gt;")
		case r == '"':
			b.WriteString("&quot;")
		case r == '\t' || r == '\n' || r == '\r':
			b.WriteRune(r)
		case r < 0x20 || r == 0xfffe || r == 0xffff || (r >= 0xd800 && r <= 0xdfff):
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
