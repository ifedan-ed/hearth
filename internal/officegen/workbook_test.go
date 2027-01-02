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

// A cell is a number only when nothing of it would change.
func TestNumber(t *testing.T) {
	for in, want := range map[string]string{
		"12": "12", "-3.5": "-3.5", " 1,234.5 ": "1234.5", "12,345,678": "12345678", "0": "0", "0.25": "0.25", ".5": "0.5",
		"123456789012345": "123456789012345", "0.3333333333333333": "0.3333333333333333",
		"1,5": "", "3,45": "", "1,2345": "", "1234,567": "", "0,123": "", "+4915112345678": "", "1234567890123456": "",
		"007": "", "-07": "", "1e5": "", "NaN": "", "Inf": "", "": "", "-": "", ".": "", "2026-01-02": "",
	} {
		got, ok := number(in)
		if got != want || ok != (want != "") {
			t.Errorf("%q is %q, %v; want %q", in, got, ok, want)
		}
	}
}
