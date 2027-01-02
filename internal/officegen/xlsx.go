package officegen

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"
	xsheets "hearth/internal/sheets"
)

// A workbook: one sheet per Markdown table (Save as, Excel), or the
// sheets the Copilot's make_workbook gives (Workbook): each named (a
// table after the heading above it, or "Table N"), the header row bold
// and frozen, numbers stored as numbers (so they sum and sort), a cell
// starting with "=" as a formula the spreadsheet works out when opened,
// every other cell as text written in the cell itself (inline strings:
// no shared-string table to keep in step).

// Sheet is one sheet: its name and its rows, the first the header.
type Sheet struct {
	Name string
	Rows [][]string
}

func xlsx(title string, doc ast.Node, src []byte) ([]byte, error) {
	var sheets []Sheet
	heading := ""
	for n := doc.FirstChild(); n != nil; n = n.NextSibling() {
		switch v := n.(type) {
		case *ast.Heading:
			heading = plain(v, src)
		case *east.Table:
			var rows [][]string
			for r := v.FirstChild(); r != nil; r = r.NextSibling() {
				var row []string
				for c := r.FirstChild(); c != nil; c = c.NextSibling() {
					row = append(row, plain(c, src))
				}
				rows = append(rows, row)
			}
			sheets = append(sheets, Sheet{Name: heading, Rows: rows})
			heading = ""
		}
	}
	if len(sheets) == 0 {
		return nil, ErrNoTable
	}
	return Workbook(title, sheets)
}

// Workbook writes sheets as an .xlsx titled title; names are made valid
// and unique ("Table N" for an empty one).
func Workbook(title string, sheets []Sheet) ([]byte, error) {
	sheets = append([]Sheet(nil), sheets...)
	names := map[string]bool{}
	for i := range sheets {
		sheets[i].Name = xsheets.Name(sheets[i].Name, "Table "+strconv.Itoa(i+1), names)
	}
	var books, rels, types strings.Builder
	parts := [][2]string{{"[Content_Types].xml", ""}, {"_rels/.rels", rootRels(officeDocRel, "xl/workbook.xml")}, {"docProps/core.xml", core(title)}}
	for i, s := range sheets {
		n := strconv.Itoa(i + 1)
		books.WriteString(`<sheet name="` + attr(s.Name) + `" sheetId="` + n + `" r:id="rId` + n + `"/>`)
		rels.WriteString(`<Relationship Id="rId` + n + `" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet` + n + `.xml"/>`)
		types.WriteString(`<Override PartName="/xl/worksheets/sheet` + n + `.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`)
		parts = append(parts, [2]string{"xl/worksheets/sheet" + n + ".xml", s.xml()})
	}
	parts[0][1] = xmlHead + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
		`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
		`<Default Extension="xml" ContentType="application/xml"/>` +
		`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>` +
		`<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>` +
		`<Override PartName="/docProps/core.xml" ContentType="application/vnd.openxmlformats-package.core-properties+xml"/>` + types.String() + `</Types>`
	k := strconv.Itoa(len(sheets) + 1)
	parts = append(parts,
		[2]string{"xl/workbook.xml", xmlHead + `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" ` +
			`xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets>` + books.String() + `</sheets>` +
			// Formulas are written without their results: the
			// spreadsheet works them all out as it opens the file.
			`<calcPr fullCalcOnLoad="1"/></workbook>`},
		[2]string{"xl/_rels/workbook.xml.rels", xmlHead + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` + rels.String() +
			`<Relationship Id="rId` + k + `" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/></Relationships>`},
		[2]string{"xl/styles.xml", xlsxStyles})
	return pack(parts)
}

// numeral is a number as written: commas only between thousands.
var numeral = regexp.MustCompile(`^-?(0|[1-9]\d*|[1-9]\d{0,2}(,\d{3})+)?(\.\d*)?$`)

// number reads a cell as a number when it is one as written ("12",
// "-3.5", "1,234.5"), never what would be another value or lose
// something: a code with leading zeros ("007"), a decimal comma ("1,5"),
// a telephone number with its plus, more whole digits than a spreadsheet
// keeps (15), or a date.
func number(s string) (string, bool) {
	t := strings.TrimSpace(s)
	if !numeral.MatchString(t) {
		return "", false
	}
	t = strings.ReplaceAll(t, ",", "")
	if whole, _, _ := strings.Cut(strings.TrimPrefix(t, "-"), "."); len(whole) > 15 {
		return "", false
	}
	f, err := strconv.ParseFloat(t, 64)
	if err != nil {
		return "", false
	}
	return strconv.FormatFloat(f, 'f', -1, 64), true
}

// xml is the sheet's part: the header row frozen, columns as wide as
// their longest cell (within bounds).
func (s Sheet) xml() string {
	cols := 0
	for _, r := range s.Rows {
		cols = max(cols, len(r))
	}
	var b strings.Builder
	b.WriteString(xmlHead + `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">`)
	b.WriteString(`<sheetViews><sheetView workbookViewId="0"><pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/></sheetView></sheetViews>`)
	if cols > 0 {
		b.WriteString(`<cols>`)
		for c := range cols {
			w := 8
			for _, r := range s.Rows {
				if c < len(r) {
					w = max(w, len([]rune(r[c]))+2)
				}
			}
			fmt.Fprintf(&b, `<col min="%d" max="%d" width="%d" customWidth="1"/>`, c+1, c+1, min(w, 60))
		}
		b.WriteString(`</cols>`)
	}
	b.WriteString(`<sheetData>`)
	for i, r := range s.Rows {
		fmt.Fprintf(&b, `<row r="%d">`, i+1)
		for j, v := range r {
			ref := column(j) + strconv.Itoa(i+1)
			style := ""
			if i == 0 {
				style = ` s="1"`
			}
			if f, ok := strings.CutPrefix(v, "="); ok && i > 0 && f != "" {
				fmt.Fprintf(&b, `<c r="%s"><f>%s</f></c>`, ref, esc(f))
				continue
			}
			if n, ok := number(v); ok && i > 0 {
				fmt.Fprintf(&b, `<c r="%s"><v>%s</v></c>`, ref, n)
				continue
			}
			if v == "" {
				continue
			}
			fmt.Fprintf(&b, `<c r="%s"%s t="inlineStr"><is><t xml:space="preserve">%s</t></is></c>`, ref, style, esc(v))
		}
		b.WriteString(`</row>`)
	}
	b.WriteString(`</sheetData></worksheet>`)
	return b.String()
}

// column is a column's letters (0: A, 26: AA).
func column(i int) string {
	s := ""
	for i++; i > 0; i = (i - 1) / 26 {
		s = string(rune('A'+(i-1)%26)) + s
	}
	return s
}

// xlsxStyles: the default cell (0) and a bold one (1) for headers.
const xlsxStyles = xmlHead + `<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">` +
	`<fonts count="2"><font><sz val="11"/><name val="Calibri"/></font><font><b/><sz val="11"/><name val="Calibri"/></font></fonts>` +
	`<fills count="2"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill></fills>` +
	`<borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders>` +
	`<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>` +
	`<cellXfs count="2"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/><xf numFmtId="0" fontId="1" fillId="0" borderId="0" xfId="0" applyFont="1"/></cellXfs>` +
	`<cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles></styleSheet>`
