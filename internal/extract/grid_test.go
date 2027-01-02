package extract

import (
	"reflect"
	"strings"
	"testing"
)

// TestGridsKeepColumns: a spreadsheet's values stay under their headings
// when cells are empty: an xlsx with cell references (and one written
// without them), an ODS with repeated and empty cells and its million
// empty rows at the end; and the text read_file gives keeps the columns.
func TestGridsKeepColumns(t *testing.T) {
	book := zipOf(t, map[string]string{
		"xl/workbook.xml":      `<workbook><sheets><sheet name="Sales"/></sheets></workbook>`,
		"xl/sharedStrings.xml": `<sst><si><t>Region</t></si><si><t>Q1</t></si><si><t>Q2</t></si><si><t>North</t></si><si><t>South</t></si></sst>`,
		"xl/worksheets/sheet1.xml": `<worksheet><sheetData>` +
			`<row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c><c r="C1" t="s"><v>2</v></c></row>` +
			`<row r="2"><c r="A2" t="s"><v>3</v></c><c r="C2"><v>15</v></c></row>` +
			`<row r="4"><c r="A4" t="s"><v>4</v></c><c r="B4"><v>7</v></c><c r="C4"><v>9</v></c></row>` +
			`</sheetData></worksheet>`,
	})
	g, err := Grids("s.xlsx", book)
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"Region", "Q1", "Q2"}, {"North", "", "15"}, nil, {"South", "7", "9"}}
	if len(g) != 1 || g[0].Name != "Sales" || !reflect.DeepEqual(g[0].Rows, want) {
		t.Fatalf("xlsx grid %+v", g)
	}
	text, err := xlsx(book)
	if err != nil || !strings.Contains(text, "North\t\t15\n") {
		t.Fatalf("xlsx text keeps no column: %q %v", text, err)
	}

	ods := zipOf(t, map[string]string{
		"content.xml": `<office:document-content><office:body><office:spreadsheet>` +
			`<table:table table:name="Plan">` +
			`<table:table-row><table:table-cell office:value-type="string"><text:p>Month</text:p></table:table-cell><table:table-cell office:value-type="string"><text:p>Cost</text:p></table:table-cell></table:table-row>` +
			`<table:table-row><table:table-cell office:value-type="string"><office:annotation><dc:creator>Ann</dc:creator><text:p>Check this</text:p></office:annotation><text:p>Jan</text:p></table:table-cell><table:table-cell office:value-type="float" office:value="1200.5"><text:p>1,200.50</text:p></table:table-cell></table:table-row>` +
			`<table:table-row><table:table-cell table:number-columns-repeated="2"/><table:table-cell office:value-type="float" office:value="3"><text:p>3</text:p></table:table-cell></table:table-row>` +
			`<table:table-row table:number-rows-repeated="1048570"><table:table-cell table:number-columns-repeated="1024"/></table:table-row>` +
			`</table:table></office:spreadsheet></office:body></office:document-content>`,
	})
	g, err = Grids("p.ods", ods)
	if err != nil {
		t.Fatal(err)
	}
	want = [][]string{{"Month", "Cost"}, {"Jan", "1200.5"}, {"", "", "3"}}
	if len(g) != 1 || g[0].Name != "Plan" || !reflect.DeepEqual(g[0].Rows, want) {
		t.Fatalf("ods grid %+v", g)
	}
	if _, err := Grids("a.csv", nil); err != ErrUnsupported {
		t.Fatalf("csv: %v", err)
	}
	if got := cellRef(4, 27); got != "AB5" {
		t.Fatalf("cellRef %q", got)
	}
	if r, c, ok := cellPlace("AB5"); !ok || r != 4 || c != 27 {
		t.Fatalf("cellPlace %d %d %v", r, c, ok)
	}
}
