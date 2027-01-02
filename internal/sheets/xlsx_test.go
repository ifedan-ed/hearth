package sheets

import (
	"archive/zip"
	"bytes"
	"io"
	"strings"
	"testing"
	"time"
)

// Column letters, date serials both ways (Excel's own figures), sheet
// names, and a written workbook: every part a reader needs, text escaped
// and characters XML forbids left out, empty cells not written.
func TestXLSX(t *testing.T) {
	for i, want := range map[int]string{0: "A", 25: "Z", 26: "AA", 701: "ZZ", 702: "AAA"} {
		if got := Letters(i); got != want {
			t.Errorf("Letters(%d) = %s, want %s", i, got, want)
		}
	}
	// 1 March 1900 is 61 and 1 January 2026 46023, as Excel shows them.
	for d, want := range map[string]float64{"1900-03-01": 61, "2026-01-01": 46023, "2200-01-01": 109575, "9999-12-31": 2958465} {
		tm, _ := time.Parse("2006-01-02", d)
		if got := Serial(tm); got != want {
			t.Errorf("Serial(%s) = %v, want %v", d, got, want)
		}
		if got := FromSerial(want); !got.Equal(tm) {
			t.Errorf("FromSerial(%v) = %v, want %s", want, got, d)
		}
	}
	noon := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	if got := Serial(noon); got != 46023.5 || !FromSerial(46023.5).Equal(noon) {
		t.Errorf("noon: %v, back %v", got, FromSerial(46023.5))
	}
	used := map[string]bool{}
	if a, b, c := Name("Q1: [plan]/costs", "Sheet 1", used), Name("q1  plan  costs", "Sheet 1", used), Name("", "Sheet 1", used); a != "Q1 plan costs" || b != "q1 plan costs (2)" || c != "Sheet 1" {
		t.Errorf("names %q %q %q", a, b, c)
	}

	var buf bytes.Buffer
	x, err := NewXLSX(&buf, "Orders", []int{20, 10})
	if err != nil {
		t.Fatal(err)
	}
	if err := x.Header([]string{"Title", "Amount"}); err != nil {
		t.Fatal(err)
	}
	if err := x.Row([]Cell{{Text: "a < b & \"c\"\x01"}, {Kind: Number, Num: 2.5}}); err != nil {
		t.Fatal(err)
	}
	if err := x.Row([]Cell{{}, {Kind: Bool, Bool: true}}); err != nil {
		t.Fatal(err)
	}
	if err := x.Close(); err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, f := range z.File {
		r, _ := f.Open()
		b, _ := io.ReadAll(r)
		files[f.Name] = string(b)
	}
	for _, n := range []string{"[Content_Types].xml", "_rels/.rels", "xl/workbook.xml", "xl/_rels/workbook.xml.rels", "xl/styles.xml", "xl/worksheets/sheet1.xml"} {
		if files[n] == "" {
			t.Errorf("no %s", n)
		}
	}
	s := files["xl/worksheets/sheet1.xml"]
	for _, want := range []string{
		`<c r="A1" s="3" t="inlineStr"><is><t xml:space="preserve">Title</t></is></c>`,
		`<t xml:space="preserve">a &lt; b &amp; &quot;c&quot;</t>`,
		`<c r="B2"><v>2.5</v></c>`,
		`<row r="3"><c r="B3" t="b"><v>1</v></c></row>`,
		`<col min="1" max="1" width="20" customWidth="1"/>`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("sheet lacks %s", want)
		}
	}
	if !strings.Contains(files["xl/workbook.xml"], `<sheet name="Orders"`) {
		t.Errorf("workbook: %s", files["xl/workbook.xml"])
	}
}
