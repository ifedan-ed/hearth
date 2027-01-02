package pictures

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"runtime"
	"strings"
	"testing"

	figures "github.com/ifedan-ed/figures-go"
)

// draws renders a chart's spec through figures-go as chart_data does,
// so a spec the library would refuse fails here, not in a chat.
func draws(t *testing.T, kind string, ch drawnChart) {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"type": kind, "title": "T", "alt": ch.describe("T"), "spec": ch.spec})
	f, err := figures.Render(raw)
	if err != nil {
		t.Fatalf("%s not drawn: %v\nspec %s", kind, err, raw)
	}
	if !strings.Contains(f.SVG, "<svg") {
		t.Fatalf("%s: no SVG", kind)
	}
}

const sales = "Region,Month,Sales,Units\nNorth,1,\"1,200\",10\nSouth,1,800,8\nNorth,2,1500,12\nSouth,2,$900,9\nEast,2,n/a,3\n"

// TestChartFromTable: bars combine rows by their category (sum, mean,
// count, the largest few), lines draw numbers against numbers in order,
// and the numbers come from the table, read as a spreadsheet writes them.
func TestChartFromTable(t *testing.T) {
	tb, err := readTable([]byte(sales), ".csv")
	if err != nil {
		t.Fatal(err)
	}
	ch, err := tb.chart("bar_chart", "region", []string{"Sales"}, "sum", 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := ch.spec["categories"]; !equalJSON(got, []string{"North", "South"}) {
		t.Errorf("categories %v", got)
	}
	if got := ch.spec["series"].([]map[string]any)[0]["values"]; !equalJSON(got, []float64{2700, 1700}) {
		t.Errorf("summed %v", got)
	}
	if !strings.Contains(ch.summary, "1 rows without a number") {
		t.Errorf("summary %q", ch.summary)
	}
	draws(t, "bar_chart", ch)

	if ch, err = tb.chart("bar_chart", "Region", nil, "count", 0); err != nil || !equalJSON(ch.spec["series"].([]map[string]any)[0]["values"], []float64{2, 2, 1}) {
		t.Errorf("count: %v %v", ch.spec, err)
	}
	if ch, err = tb.chart("bar_chart", "Region", []string{"Units"}, "mean", 1); err != nil || !equalJSON(ch.spec["categories"], []string{"North"}) {
		t.Errorf("top 1 by mean: %v %v", ch.spec, err)
	}
	if _, err = tb.chart("bar_chart", "Region", []string{"Sales"}, "none", 0); err == nil || !strings.Contains(err.Error(), "more than once") {
		t.Errorf("repeated categories without combine: %v", err)
	}
	if _, err = tb.chart("bar_chart", "Country", []string{"Sales"}, "sum", 0); err == nil || !strings.Contains(err.Error(), "Region, Month, Sales, Units") {
		t.Errorf("unknown column: %v", err)
	}
	if _, err = tb.chart("line_chart", "Region", []string{"Sales"}, "none", 0); err == nil || !strings.Contains(err.Error(), "bar chart") {
		t.Errorf("a line over categories: %v", err)
	}

	ch, err = tb.chart("scatter_chart", "Units", []string{"Sales"}, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	draws(t, "scatter_chart", ch)
	if _, err = tb.chart("line_chart", "Month", []string{"Sales"}, "", 0); err == nil || !strings.Contains(err.Error(), "more than once") {
		t.Errorf("a line with repeated x: %v", err)
	}
	ch, err = tb.chart("line_chart", "Month", []string{"Sales", "Units"}, "sum", 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := ch.spec["series"].([]map[string]any)[1]["points"]; !equalJSON(got, [][]float64{{1, 18}, {2, 24}}) {
		t.Errorf("units summed by month: %v", got)
	}
	draws(t, "line_chart", ch)
	draws(t, "area_chart", ch)
}

// TestTableForms: ; separated tables with decimal commas, tabs, a BOM.
func TestTableForms(t *testing.T) {
	tb, err := readTable([]byte("\xef\xbb\xbfx;y\n1;2,5\n2;3,25\n"), ".csv")
	if err != nil {
		t.Fatal(err)
	}
	ch, err := tb.chart("line_chart", "x", []string{"y"}, "", 0)
	if err != nil || !equalJSON(ch.spec["series"].([]map[string]any)[0]["points"], [][]float64{{1, 2.5}, {2, 3.25}}) {
		t.Errorf("decimal comma: %v %v", ch.spec, err)
	}
	tb, err = readTable([]byte("a\tb\n1\t2\n"), ".tsv")
	if err != nil || tb.head[1] != "b" {
		t.Errorf("tsv: %v %v", tb, err)
	}
	if _, err := readTable([]byte("only,a,header\n"), ".csv"); err == nil {
		t.Error("a header alone read as a table")
	}
}

// TestShortRowsUnderAWideHeader: rows shorter than the header take no more
// memory than they hold, and their missing cells are empty.
func TestShortRowsUnderAWideHeader(t *testing.T) {
	wide := "a" + strings.Repeat(",", 20_000) + "z\n"
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	tb, err := readTable([]byte(wide+strings.Repeat("1\n", 500)), ".csv")
	if err != nil {
		t.Fatal(err)
	}
	grid := [][]string{strings.Split(strings.TrimSpace(wide), ",")}
	for range 500 {
		grid = append(grid, []string{"1"})
	}
	if _, ok := gridTable(grid); !ok {
		t.Fatal("no table in the grid")
	}
	runtime.ReadMemStats(&after)
	if used := after.TotalAlloc - before.TotalAlloc; used > 40<<20 {
		t.Errorf("%d MB for a table of %d KB", used>>20, (len(wide)+1000)>>10)
	}
	ch, err := tb.chart("bar_chart", "a", nil, "count", 0)
	if err != nil || !equalJSON(ch.spec["series"].([]map[string]any)[0]["values"], []float64{500}) {
		t.Errorf("counted: %v %v", ch.spec, err)
	}
	if _, err := tb.chart("line_chart", "a", []string{"z"}, "", 0); err == nil || !strings.Contains(err.Error(), "z holds no numbers") {
		t.Errorf("a column the rows do not reach: %v", err)
	}
}

// TestLongSeriesThinned: a long series keeps its ends and maxPoints.
func TestLongSeriesThinned(t *testing.T) {
	var b strings.Builder
	b.WriteString("t,v\n")
	for i := range 5000 {
		b.WriteString(itoa(5000-i) + "," + itoa(i) + "\n")
	}
	tb, err := readTable([]byte(b.String()), ".csv")
	if err != nil {
		t.Fatal(err)
	}
	ch, err := tb.chart("line_chart", "t", []string{"v"}, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	pts := ch.spec["series"].([]map[string]any)[0]["points"].([][]float64)
	if len(pts) != maxPoints || pts[0][0] != 1 || pts[len(pts)-1][0] != 5000 {
		t.Errorf("%d points from %v to %v", len(pts), pts[0], pts[len(pts)-1])
	}
	draws(t, "line_chart", ch)
}

func itoa(i int) string { b, _ := json.Marshal(i); return string(b) }

func equalJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// workbook is a small .xlsx: one sheet, its cells at their references.
func workbook(t *testing.T, sheet string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for name, body := range map[string]string{
		"xl/workbook.xml":          `<workbook><sheets><sheet name="Notes"/><sheet name="Sales"/></sheets></workbook>`,
		"xl/sharedStrings.xml":     `<sst><si><t>Region</t></si><si><t>Sales</t></si><si><t>North</t></si><si><t>South</t></si><si><t>Units</t></si></sst>`,
		"xl/worksheets/sheet1.xml": `<worksheet><sheetData></sheetData></worksheet>`,
		"xl/worksheets/sheet2.xml": sheet,
	} {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write([]byte(body))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// TestChartFromWorkbook: a sheet of an .xlsx is a table with its values
// in their columns (an empty cell in the middle does not move the rest),
// the first sheet with data by default, a sheet named or numbered, and
// one that is not there refused with the sheets' names.
func TestChartFromWorkbook(t *testing.T) {
	book := workbook(t, `<worksheet><sheetData>`+
		`<row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>4</v></c><c r="C1" t="s"><v>1</v></c></row>`+
		`<row r="2"><c r="A2" t="s"><v>2</v></c><c r="C2"><v>1200</v></c></row>`+
		`<row r="3"><c r="A3" t="s"><v>3</v></c><c r="B3"><v>8</v></c><c r="C3"><v>800</v></c></row>`+
		`<row r="5"><c r="A5" t="s"><v>2</v></c><c r="B5"><v>5</v></c><c r="C5"><v>1500</v></c></row>`+
		`</sheetData></worksheet>`)
	for _, sheet := range []string{"", "Sales", "sales", "2"} {
		tb, err := tableOf("s.xlsx", ".xlsx", sheet, book)
		if err != nil {
			t.Fatalf("sheet %q: %v", sheet, err)
		}
		ch, err := tb.chart("bar_chart", "Region", []string{"Sales"}, "sum", 0)
		if err != nil {
			t.Fatal(err)
		}
		if got := ch.spec["series"].([]map[string]any)[0]["values"]; !equalJSON(got, []float64{2700, 800}) {
			t.Fatalf("sheet %q: sales %v (a value took its neighbour's column?)", sheet, got)
		}
		draws(t, "bar_chart", ch)
	}
	if _, err := tableOf("s.xlsx", ".xlsx", "Costs", book); err == nil || !strings.Contains(err.Error(), "Notes, Sales") {
		t.Fatalf("missing sheet: %v", err)
	}
	if _, err := tableOf("s.xlsx", ".xlsx", "Notes", book); err == nil {
		t.Fatal("an empty sheet read as a table")
	}
}

// TestDecimalCommaThreeDigits: in a table with decimal commas 3,250 is
// 3.25, as the 3,2 beside it is 3.2; in any other it is 3250.
func TestDecimalCommaThreeDigits(t *testing.T) {
	for _, c := range []struct {
		comma bool
		cell  string
		want  float64
	}{{true, "3,2", 3.2}, {true, "3,250", 3.25}, {true, "1,234,567", 1234567}, {false, "3,250", 3250}} {
		if got, ok := (table{comma: c.comma}).number(c.cell); !ok || got != c.want {
			t.Errorf("%q (decimal comma %v): %v", c.cell, c.comma, got)
		}
	}
}

// TestPointThousands: with decimal commas, points between groups of three
// digits separate thousands, unless the table writes decimal points too.
func TestPointThousands(t *testing.T) {
	for _, c := range []struct {
		table string
		want  []float64
	}{
		{"x;y\na;1.250\nb;2.300,5\nc;1.250.000\nd;12,5\n", []float64{1250, 2300.5, 1250000, 12.5}},
		{"x;y\na;1.250\nb;0.980\n", []float64{1.25, 0.98}},
		{"x,y\na,1.250\n", []float64{1.25}},
	} {
		tb, err := readTable([]byte(c.table), ".csv")
		if err != nil {
			t.Fatal(err)
		}
		for i, r := range tb.rows {
			if got, ok := tb.number(r[1]); !ok || got != c.want[i] {
				t.Errorf("%q: %v, want %v", r[1], got, c.want[i])
			}
		}
	}
}

// TestLargeNumbersStayWhole: dates written as numbers and totals keep all
// their digits, in the chart and in what is told of it.
func TestLargeNumbersStayWhole(t *testing.T) {
	tb, err := readTable([]byte("day,total\n20240115,1234567.89\n20240116,333.33333333\n"), ".csv")
	if err != nil {
		t.Fatal(err)
	}
	ch, err := tb.chart("line_chart", "day", []string{"total"}, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := ch.spec["series"].([]map[string]any)[0]["points"]; !equalJSON(got, [][]float64{{20240115, 1234567.89}, {20240116, 333.333}}) {
		t.Errorf("points %v", got)
	}
	if !strings.Contains(ch.summary, "from 20240115 to 20240116: total from 333.333 to 1234567.89") {
		t.Errorf("summary %q", ch.summary)
	}
	if got := num(1.5e-7); got != "1.5e-07" {
		t.Errorf("a very small number: %s", got)
	}
}

// TestPeakOfALongSeriesIsTold: the range told of a thinned series is the
// whole series', with a peak that is not among the points drawn.
func TestPeakOfALongSeriesIsTold(t *testing.T) {
	var b strings.Builder
	b.WriteString("t,v\n")
	for i := range 5000 {
		v := 1
		if i == 2501 {
			v = 77777
		}
		b.WriteString(itoa(i) + "," + itoa(v) + "\n")
	}
	tb, err := readTable([]byte(b.String()), ".csv")
	if err != nil {
		t.Fatal(err)
	}
	ch, err := tb.chart("line_chart", "t", []string{"v"}, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ch.summary, "v from 1 to 77777") {
		t.Errorf("summary %q", ch.summary)
	}
}
