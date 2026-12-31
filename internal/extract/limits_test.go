package extract

import (
	"archive/zip"
	"bytes"
	"fmt"
	"strings"
	"testing"
)

const bookOne = `<workbook xmlns:r="r"><sheets><sheet name="A" r:id="r1"/></sheets></workbook>`
const relsOne = `<Relationships><Relationship Id="r1" Target="worksheets/sheet1.xml"/></Relationships>`

func cells(g []Grid) int {
	n := 0
	for _, s := range g {
		for _, r := range s.Rows {
			n += len(r)
		}
	}
	return n
}

// Small files that name or repeat their content many times over do not
// become gigabytes of cells or text.
func TestSmallFilesStaySmall(t *testing.T) {
	var far strings.Builder
	for i := 1; i <= 20_000; i++ {
		fmt.Fprintf(&far, `<row><c r="ALL%d"><v>1</v></c></row>`, i)
	}
	g, err := Grids("a.xlsx", zipOf(t, map[string]string{"xl/workbook.xml": bookOne, "xl/_rels/workbook.xml.rels": relsOne,
		"xl/worksheets/sheet1.xml": "<worksheet><sheetData>" + far.String() + "</sheetData></worksheet>"}))
	if n := cells(g); err != nil || n == 0 || n > 10_000_000 {
		t.Errorf("xlsx, a value far to the right: %d cells, %v", n, err)
	}

	g, err = Grids("a.ods", zipOf(t, map[string]string{"content.xml": `<d><table name="A"><table-row number-rows-repeated="20000">` +
		`<table-cell number-columns-repeated="1000"><p>x</p></table-cell></table-row></table></d>`}))
	if n := cells(g); err != nil || n == 0 || n > 10_000_000 {
		t.Errorf("ods, a repeated cell: %d cells, %v", n, err)
	}

	var rows strings.Builder
	for i := 1; i <= 100; i++ {
		fmt.Fprintf(&rows, `<row><c r="A%d" t="s"><v>0</v></c></row>`, i)
	}
	text, err := xlsx(zipOf(t, map[string]string{"xl/workbook.xml": bookOne, "xl/_rels/workbook.xml.rels": relsOne,
		"xl/sharedStrings.xml":     "<sst><si><t>" + strings.Repeat("a", 1<<20) + "</t></si></sst>",
		"xl/worksheets/sheet1.xml": "<worksheet><sheetData>" + rows.String() + "</sheetData></worksheet>"}))
	if err != nil || len(text) == 0 || len(text) > 70<<20 {
		t.Errorf("xlsx, one string in many cells: %d bytes, %v", len(text), err)
	}

	slides := map[string]string{}
	for i := 1; i <= 20; i++ {
		slides[fmt.Sprintf("ppt/slides/slide%d.xml", i)] = "<s><p><t>" + strings.Repeat("a", 5<<20) + "</t></p></s>"
	}
	text, err = pptx(zipOf(t, slides))
	if err != nil || len(text) == 0 || len(text) > 70<<20 {
		t.Errorf("pptx: %d bytes, %v", len(text), err)
	}
}

// What a document says it unpacks to, all parts together, has an end.
func TestUnpackedTotal(t *testing.T) {
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for i := range 3 {
		if _, err := w.CreateRaw(&zip.FileHeader{Name: fmt.Sprintf("ppt/slides/slide%d.xml", i+1), UncompressedSize64: 512 << 20}); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := parts(b.Bytes()); err == nil {
		t.Error("1.5 GB unpacked is read")
	}
}
