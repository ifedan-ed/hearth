package sheets

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/charmap"
)

// readAll reads every row of r.
func readAll(t *testing.T, r Reader) []Row {
	t.Helper()
	var out []Row
	for {
		row, err := r.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, row)
	}
}

func texts(r Row) string {
	parts := make([]string, len(r.Cells))
	for i, c := range r.Cells {
		parts[i] = c.Text
	}
	return strings.Join(parts, "|")
}

// Delimited text: each separator found from the first lines, a byte
// order mark dropped, Windows-1252 read as such, quoted fields with
// commas and line breaks, a record's line number, the export's formula
// guard taken off, ragged rows kept, and the limits refused.
func TestDelimited(t *testing.T) {
	for _, c := range []struct {
		name, in string
		sep      rune
		want     []string
	}{
		{"comma", "Name,Amount\nOak chair,12.5\n", ',', []string{"Name|Amount", "Oak chair|12.5"}},
		{"semicolon", "Name;Amount\nOak chair;12,5\n", ';', []string{"Name|Amount", "Oak chair|12,5"}},
		{"tab", "Name\tAmount\nOak, chair\t3\n", '\t', []string{"Name|Amount", "Oak, chair|3"}},
		{"bar", "a|b|c\n1|2|3\n", '|', []string{"a|b|c", "1|2|3"}},
		{"bom and quotes", "\ufeffName,Note\n\"Desk, pine\",\"two\nlines\"\n", ',', []string{"Name|Note", "Desk, pine|two\nlines"}},
		{"guard", "Title\n'=SUM(A1)\n'-5 apples\n'plain\n", ',', []string{"Title", "=SUM(A1)", "-5 apples", "'plain"}},
		{"ragged", "a,b,c\n1\n1,2,3,4\n", ',', []string{"a|b|c", "1", "1|2|3|4"}},
	} {
		d, err := NewDelimited(strings.NewReader(c.in))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if d.Sep != c.sep {
			t.Errorf("%s: separator %q, want %q", c.name, d.Sep, c.sep)
		}
		if d.DecimalComma != (c.sep == ';') {
			t.Errorf("%s: decimal comma %v", c.name, d.DecimalComma)
		}
		rows := readAll(t, d)
		var got []string
		for _, r := range rows {
			got = append(got, texts(r))
		}
		if strings.Join(got, "/") != strings.Join(c.want, "/") {
			t.Errorf("%s: rows %q, want %q", c.name, got, c.want)
		}
	}

	// Line numbers: a record's first line, a quoted line break counted.
	d, _ := NewDelimited(strings.NewReader("a,b\n\"x\ny\",1\nz,2\n"))
	rows := readAll(t, d)
	if rows[0].N != 1 || rows[1].N != 2 || rows[2].N != 4 {
		t.Errorf("lines %d %d %d, want 1 2 4", rows[0].N, rows[1].N, rows[2].N)
	}

	// Windows-1252, as Excel writes "CSV" outside UTF-8.
	ansi, _ := charmap.Windows1252.NewEncoder().String("Name;Price\nCafé crème;3,50 €\n")
	d, err := NewDelimited(strings.NewReader(ansi))
	if err != nil {
		t.Fatal(err)
	}
	if rows := readAll(t, d); texts(rows[1]) != "Café crème|3,50 €" {
		t.Errorf("Windows-1252: %q", texts(rows[1]))
	}

	// UTF-8 cut inside a character at the end of the first 64 KiB is
	// still UTF-8.
	long := strings.Repeat("a", sniffSize-1) + "é,b\n"
	d, _ = NewDelimited(strings.NewReader("x\n" + long))
	if rows := readAll(t, d); !strings.HasSuffix(rows[1].Cells[0].Text, "é") {
		t.Error("a character cut at the sniffed part's end was read as Windows-1252")
	}

	// A binary file is not a sheet; too many columns, or an open quote,
	// are refused.
	if _, err := NewDelimited(bytes.NewReader([]byte{0xd0, 0xcf, 0x11, 0xe0, 0, 0, 0})); !errors.Is(err, ErrNotSheet) {
		t.Errorf("a binary file: %v", err)
	}
	d, _ = NewDelimited(strings.NewReader(strings.Repeat("x,", MaxColumns) + "x\n"))
	if _, err := d.Next(); !errors.Is(err, ErrTooBig) {
		t.Errorf("%d columns: %v", MaxColumns+1, err)
	}
	d, _ = NewDelimited(strings.NewReader("a,b\n1,2\n\"open,3\nx\"y,4\n"))
	d.Next()
	d.Next()
	var le *LineError
	if _, err := d.Next(); !errors.As(err, &le) || le.Line != 3 {
		t.Errorf("an open quote: %v", err)
	}
}

// A stray quote that would take the rows after it into its cell is said
// with its line; one that stays on its line is read as it is.
func TestDelimitedStrayQuote(t *testing.T) {
	for _, src := range []string{"item,size\npipe,\"5\" wide\ntap,3\nrod,4", "item,size\npipe,\"5\" wide\ntap,\"3\",x\n"} {
		d, err := NewDelimited(strings.NewReader(src))
		if err != nil {
			t.Fatal(err)
		}
		var le *LineError
		if _, err := d.Next(); err != nil {
			t.Fatal(err)
		}
		if row, err := d.Next(); !errors.As(err, &le) || le.Line != 2 {
			t.Errorf("%q: %+v, %v", src, row, err)
		}
	}
	d, err := NewDelimited(strings.NewReader("pipe,5\" wide\r\n\r\n\"a \"\"b\"\"\r\nc\",2\r\nlast,\"1\"\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range readAll(t, d) {
		got = append(got, texts(r))
	}
	if strings.Join(got, "/") != "pipe|5\" wide/a \"b\"\nc|2/last|1" {
		t.Errorf("%q", got)
	}
}

// A length of time over a day is read whole, and a day before March 1900 is
// written as its date in words, which reads back.
func TestWorkbookLengthsAndOldDays(t *testing.T) {
	w := &Workbook{}
	for v, want := range map[string]string{"1.25": "30:00:00", "0.5": "12:00:00", "1.6666666666666667": "40:00:00"} {
		w.d = decoder(strings.NewReader("<c><v>" + v + "</v></c>"))
		if _, err := w.d.Token(); err != nil {
			t.Fatal(err)
		}
		if c, err := w.cell("", elapsedStyle); err != nil || c.Text != want {
			t.Errorf("%s: %+v, %v", v, c, err)
		}
	}
	var buf bytes.Buffer
	x, err := NewXLSX(&buf, "Old", nil)
	if err != nil {
		t.Fatal(err)
	}
	day := func(y int, m time.Month, d int) Cell {
		return Cell{Kind: Date, Time: time.Date(y, m, d, 0, 0, 0, 0, time.UTC)}
	}
	x.Row([]Cell{day(1885, 7, 6), day(1900, 2, 28), day(1900, 3, 1), {Kind: DateTime, Time: time.Date(1885, 7, 6, 9, 30, 0, 0, time.UTC)}})
	if err := x.Close(); err != nil {
		t.Fatal(err)
	}
	wb, err := OpenWorkbook(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	defer wb.Close()
	c := readAll(t, wb)[0].Cells
	if c[0].Text != "1885-07-06" || c[1].Text != "1900-02-28" || c[2].Kind != Date || c[2].Time.Format(time.DateOnly) != "1900-03-01" || c[3].Text != "1885-07-06 09:30:00" {
		t.Errorf("%+v", c)
	}
}

// commas is a file of one endless row.
type commas struct{ read int }

func (c *commas) Read(p []byte) (int, error) {
	if c.read >= 64<<20 {
		return 0, io.EOF
	}
	for i := range p {
		p[i] = ','
	}
	c.read += len(p)
	return len(p), nil
}

// A row that never ends is refused long before it is all in memory; many
// rows that come to more than one may are read.
func TestDelimitedEndlessRow(t *testing.T) {
	in := &commas{}
	d, err := NewDelimited(in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Next(); !errors.Is(err, ErrTooBig) || in.read > 2*maxRecord {
		t.Errorf("%v after %d MB", err, in.read>>20)
	}
	d, err = NewDelimited(strings.NewReader(strings.Repeat(strings.Repeat("a", 1000)+",b\n", 3*maxRecord/1000)))
	if err != nil {
		t.Fatal(err)
	}
	if rows := readAll(t, d); len(rows) != 3*maxRecord/1000 {
		t.Errorf("%d rows", len(rows))
	}
}

// A workbook written by the export's writer reads back cell for cell:
// text, numbers, yes/no, dates and date-times by their styles, the header
// row, and empty cells keeping their columns.
func TestWorkbookRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	x, err := NewXLSX(&buf, "Orders", nil)
	if err != nil {
		t.Fatal(err)
	}
	day := time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC)
	at := time.Date(2026, 11, 20, 9, 30, 15, 0, time.UTC)
	x.Header([]string{"Title", "Amount", "Paid", "Due", "Shipped"})
	x.Row([]Cell{{Text: "Oak & pine <chair>"}, {Kind: Number, Num: -1234.5}, {Kind: Bool, Bool: true}, {Kind: Date, Time: day}, {Kind: DateTime, Time: at}})
	x.Row([]Cell{{Text: "=SUM(A1)"}, {}, {Kind: Bool}, {}, {Kind: DateTime, Time: day}})
	if err := x.Close(); err != nil {
		t.Fatal(err)
	}
	wb, err := OpenWorkbook(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	defer wb.Close()
	rows := readAll(t, wb)
	if len(rows) != 3 || texts(rows[0]) != "Title|Amount|Paid|Due|Shipped" {
		t.Fatalf("rows %v", rows)
	}
	r := rows[1].Cells
	if r[0].Text != "Oak & pine <chair>" || r[1].Kind != Number || r[1].Num != -1234.5 || r[2].Kind != Bool || !r[2].Bool {
		t.Errorf("row 2: %+v", r)
	}
	if r[3].Kind != Date || !r[3].Time.Equal(day) || r[4].Kind != DateTime || !r[4].Time.Equal(at) {
		t.Errorf("row 2's times: %+v %+v", r[3], r[4])
	}
	r = rows[2].Cells
	if r[0].Text != "=SUM(A1)" || r[1] != (Cell{}) || r[2].Kind != Bool || r[2].Bool || r[3] != (Cell{}) {
		t.Errorf("row 3: %+v", r)
	}
	// A date and time at midnight stays a date and time (its style says so).
	if r[4].Kind != DateTime || !r[4].Time.Equal(day) {
		t.Errorf("midnight: %+v", r[4])
	}
	if rows[2].N != 3 {
		t.Errorf("row number %d", rows[2].N)
	}
}

// A workbook as other spreadsheets write it: the first sheet found
// through the relationships (not named sheet1), shared strings with rich
// runs and phonetic text, custom date formats, the 1904 date system, a
// time of day, sparse cells and rows, an error value.
func TestWorkbookOtherWriters(t *testing.T) {
	files := map[string]string{
		"xl/workbook.xml": `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">` +
			`<workbookPr date1904="1"/><sheets><sheet name="Data" sheetId="7" r:id="rId9"/><sheet name="Other" sheetId="1" r:id="rId1"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" Target="worksheets/sheet1.xml"/><Relationship Id="rId9" Target="/xl/worksheets/data.xml"/></Relationships>`,
		"xl/sharedStrings.xml": `<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">` +
			`<si><t>Name</t></si><si><r><t>Bold </t></r><r><t>and plain</t></r><rPh><t>ignored</t></rPh></si></sst>`,
		"xl/styles.xml": `<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><numFmts>` +
			`<numFmt numFmtId="170" formatCode="dd/mm/yyyy"/><numFmt numFmtId="171" formatCode="[$-409]h:mm AM/PM"/>` +
			`<numFmt numFmtId="172" formatCode="#,##0.00 &quot;days&quot;"/></numFmts>` +
			`<cellXfs><xf numFmtId="0"/><xf numFmtId="170"/><xf numFmtId="171"/><xf numFmtId="172"/><xf numFmtId="22"/></cellXfs></styleSheet>`,
		"xl/worksheets/sheet1.xml": `<worksheet><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>wrong sheet</t></is></c></row></sheetData></worksheet>`,
		"xl/worksheets/data.xml": `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` +
			`<row r="1"><c r="A1" t="s"><v>0</v></c><c r="C1" t="s"><v>1</v></c></row>` +
			`<row r="4"><c r="A4" s="1"><v>0</v></c><c r="B4" s="2"><v>0.75</v></c><c r="C4" s="3"><v>12.5</v></c>` +
			`<c r="D4" t="e"><v>#DIV/0!</v></c><c r="E4" s="4"><v>1.5</v></c><c r="F4" t="str"><f>A1</f><v>Name</v></c></row>` +
			`<row r="5"/></sheetData></worksheet>`,
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for name, body := range files {
		w, _ := z.Create(name)
		io.WriteString(w, body)
	}
	z.Close()
	wb, err := OpenWorkbook(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	rows := readAll(t, wb)
	if len(rows) != 2 {
		t.Fatalf("%d rows (the empty one left out): %+v", len(rows), rows)
	}
	if texts(rows[0]) != "Name||Bold and plain" {
		t.Errorf("shared strings: %q", texts(rows[0]))
	}
	r := rows[1]
	if r.N != 4 {
		t.Errorf("row number %d", r.N)
	}
	c := r.Cells
	if c[0].Kind != Date || c[0].Time.Format("2006-01-02") != "1904-01-01" {
		t.Errorf("the 1904 system's day 0: %+v", c[0])
	}
	if c[1].Text != "18:00:00" {
		t.Errorf("a time of day: %+v", c[1])
	}
	if c[2].Kind != Number || c[2].Num != 12.5 {
		t.Errorf("a number with a quoted word in its format: %+v", c[2])
	}
	if c[3] != (Cell{}) || c[5].Text != "Name" {
		t.Errorf("an error value, a formula's text: %+v %+v", c[3], c[5])
	}
	if c[4].Kind != DateTime || c[4].Time.Format("2006-01-02 15:04") != "1904-01-02 12:00" {
		t.Errorf("a date and time: %+v", c[4])
	}

	for code, want := range map[string]style{"General": plain, "0.00%": plain, "yyyy-mm-dd": dateStyle, "mmm d": dateStyle,
		"h:mm": timeStyle, "[h]:mm:ss": elapsedStyle, "[mm]:ss": elapsedStyle, "[Magenta]0.00": plain, "[Magenta]h:mm": timeStyle, "d/m/yy h:mm": dateTimeStyle, `"Due "dd`: dateStyle, `#,##0 "hrs"`: plain,
		"[Red]0.00": plain, `yyyy\-mm\-dd\ hh:mm`: dateTimeStyle} {
		if got := formatStyle(code); got != want {
			t.Errorf("formatStyle(%q) = %d, want %d", code, got, want)
		}
	}
	if _, err := OpenWorkbook(bytes.NewReader([]byte("PK\x03\x04 not really")), 16); !errors.Is(err, ErrNotSheet) {
		t.Errorf("a broken zip: %v", err)
	}
}

// A workbook that packs to little and unpacks to much is refused before
// it is gathered in memory: one endless text, one endless attribute,
// elements without end inside each other.
func TestWorkbookBombs(t *testing.T) {
	const size = 64 << 20
	for name, c := range map[string]struct{ before, fill, after string }{
		"text":      {`<worksheet><sheetData><row r="1"><c r="A1" t="str"><v>`, strings.Repeat("a", 64<<10), `</v></c></row></sheetData></worksheet>`},
		"attribute": {`<worksheet><sheetData><row r="1"><c r="`, strings.Repeat("a", 64<<10), `"><v>1</v></c></row></sheetData></worksheet>`},
		"outside":   {`<worksheet>`, strings.Repeat("a", 64<<10), `<sheetData/></worksheet>`},
		"nested":    {`<worksheet><sheetData><row r="1">`, strings.Repeat("<a>", 20<<10), ``},
	} {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			z := zip.NewWriter(&buf)
			w, _ := z.Create("xl/workbook.xml")
			io.WriteString(w, `<workbook/>`)
			w, _ = z.Create("xl/worksheets/sheet1.xml")
			io.WriteString(w, c.before)
			for n := 0; n < size; n += len(c.fill) {
				io.WriteString(w, c.fill)
			}
			io.WriteString(w, c.after)
			z.Close()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			wb, err := OpenWorkbook(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
			if err != nil {
				t.Fatal(err)
			}
			defer wb.Close()
			_, err = wb.Next()
			runtime.ReadMemStats(&after)
			if !errors.Is(err, ErrTooBig) {
				t.Errorf("read: %v", err)
			}
			if used := after.TotalAlloc - before.TotalAlloc; used > 16<<20 {
				t.Errorf("%d MB taken to refuse it", used>>20)
			}
		})
	}
}

// The encoding is judged on a file's start: a Windows-1252 letter far
// below is still read as one.
func TestDelimitedLateLetter(t *testing.T) {
	d, err := NewDelimited(strings.NewReader("name,city\n" + strings.Repeat("Ann,Rome\n", 10_000) + "Ren\xe9,Paris\n"))
	if err != nil {
		t.Fatal(err)
	}
	rows := readAll(t, d)
	if got := texts(rows[len(rows)-1]); got != "René|Paris" {
		t.Errorf("the last row: %q", got)
	}
}

// A cell at the longest text Excel holds is read, every character written
// as an entity.
func TestWorkbookLongestCell(t *testing.T) {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	w, _ := z.Create("xl/workbook.xml")
	io.WriteString(w, `<workbook/>`)
	w, _ = z.Create("xl/worksheets/sheet1.xml")
	io.WriteString(w, `<worksheet><sheetData><row r="1"><c r="A1" t="str"><v>`+strings.Repeat("&#x1F600;", MaxCell)+`</v></c></row></sheetData></worksheet>`)
	z.Close()
	wb, err := OpenWorkbook(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if rows := readAll(t, wb); len(rows) != 1 || rows[0].Cells[0].Text != strings.Repeat("😀", MaxCell) {
		t.Errorf("%d rows, or the text is not whole", len(rows))
	}
}
