package officegen

import (
	"archive/zip"
	"bytes"
	"io"
	"strings"
	"testing"
)

// TestWorkbookFormulas: Workbook writes each sheet, numbers as numbers,
// a cell starting with "=" as a formula without its result, and the
// workbook set to work every formula out when opened; a header cell
// starting with "=" stays text.
func TestWorkbookFormulas(t *testing.T) {
	data, err := Workbook("Budget", []Sheet{
		{Name: "Months", Rows: [][]string{{"Month", "Cost", "=Total"}, {"Jan", "1200.5", ""}, {"Feb", "800", ""}, {"Total", "=SUM(B2:B3)", ""}}},
		{Name: "", Rows: [][]string{{"Note"}, {"made here"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	read := func(name string) string {
		f, err := z.Open(name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		b, _ := io.ReadAll(f)
		return string(b)
	}
	s1 := read("xl/worksheets/sheet1.xml")
	for _, want := range []string{`<c r="B2"><v>1200.5</v></c>`, `<c r="B4"><f>SUM(B2:B3)</f></c>`, `<t xml:space="preserve">=Total</t>`} {
		if !strings.Contains(s1, want) {
			t.Errorf("sheet lacks %s:\n%s", want, s1)
		}
	}
	wb := read("xl/workbook.xml")
	if !strings.Contains(wb, `name="Months"`) || !strings.Contains(wb, `name="Table 2"`) || !strings.Contains(wb, `fullCalcOnLoad="1"`) {
		t.Errorf("workbook %s", wb)
	}
}
