package extract

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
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

// Once the cells a workbook may hold are used up, the rest of it is not
// gone through: many tables of repeated cells are a small file and hours.
func TestRepeatedTablesEnd(t *testing.T) {
	full := strings.Repeat(`<table name="A"><table-row number-rows-repeated="100000"><table-cell number-columns-repeated="1000"><p>x</p></table-cell></table-row></table>`, 2000)
	// A value at the foot of each of many sheets makes the rows above it.
	foot := strings.Repeat(`<table name="A"><table-row number-rows-repeated="99999"/><table-row><table-cell><p>x</p></table-cell></table-row></table>`, 2000)
	for name, tables := range map[string]string{"full": full, "foot": foot} {
		data := zipOf(t, map[string]string{"content.xml": "<d>" + tables + "</d>"})
		done := make(chan struct{})
		go func() {
			defer close(done)
			g, err := Grids("a.ods", data)
			rows := 0
			for _, s := range g {
				rows += len(s.Rows)
			}
			if n := cells(g); err != nil || n == 0 || n+rows > maxGridCells {
				t.Errorf("%s: %d cells, %d rows, %v", name, n, rows, err)
			}
		}()
		select {
		case <-done:
		case <-time.After(time.Minute):
			t.Fatalf("%s: still reading after a minute", name)
		}
	}
}

// An OpenDocument text of repeated blanks stops at the longest text.
func TestRepeatedBlanksEnd(t *testing.T) {
	text, err := odf(zipOf(t, map[string]string{"content.xml": "<d><p>" + strings.Repeat(`<s c="99"/>`, 1_000_000) + "</p></d>"}))
	if err != nil || len(text) == 0 || len(text) > maxText+100 {
		t.Errorf("%d bytes, %v", len(text), err)
	}
}

// A comparison of two workbooks never passes over the end of a sheet.
func TestWorkbookPartTooLarge(t *testing.T) {
	data := zipOf(t, map[string]string{"xl/workbook.xml": bookOne, "xl/_rels/workbook.xml.rels": relsOne,
		"xl/worksheets/sheet1.xml": `<worksheet><sheetData><row><c r="A1"><v>1</v></c></row>` + strings.Repeat(" ", maxPart) +
			`<row><c r="A2"><v>2</v></c></row></sheetData></worksheet>`})
	if _, err := Workbook(data); !errors.Is(err, errPartSize) {
		t.Errorf("read in part: %v", err)
	}
	if g, err := Grids("a.xlsx", data); err != nil || cells(g) != 1 {
		t.Errorf("its text: %d cells, %v", cells(g), err)
	}
}
