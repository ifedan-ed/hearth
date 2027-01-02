package pictures

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"hearth/internal/copilot/tool"
	"hearth/internal/extract"
)

// chart_data: a chart drawn from a table in the person's files (CSV or
// TSV), with its numbers read by Hearth, never copied by the model. The
// model names the file, the chart type and the columns (and, for
// categories, how rows are combined); Hearth reads the table as the
// person, sums or averages it, and draws through the same figures-go
// path as draw_figure. So a chart of 5,000 rows costs the model a few
// hundred tokens instead of the rows, and no number on it can be
// mistyped or invented.

// Bounds of a table read for a chart: 10 MB of text and 100,000 rows are
// far above a spreadsheet exported by hand, small enough to read whole.
const (
	maxTableBytes = 10 << 20
	maxTableRows  = 100_000
	// maxCategories is the most bars a bar chart shows legibly;
	// maxPoints the most points a line keeps (longer series are
	// thinned evenly, the last point always kept).
	maxCategories = 40
	maxPoints     = 400
	maxSeries     = 6
	// maxListed is the most bars whose values the model is told one by one.
	maxListed = 20
)

// dataCharts are the figure types drawn from a table.
var dataCharts = []string{"bar_chart", "line_chart", "area_chart", "scatter_chart"}

var chartDataParams = `{"type":"object","properties":{"path":{"type":"string","description":"A .csv, .tsv, .xlsx or .ods file"},"sheet":{"type":"string","description":"A workbook's sheet, by name or number (the first with data by default)"},` +
	`"type":{"type":"string","enum":["bar_chart","line_chart","area_chart","scatter_chart"]},` +
	`"x":{"type":"string","description":"The column along the bottom: categories for a bar chart, numbers otherwise"},` +
	`"y":{"type":"array","items":{"type":"string"},"maxItems":` + strconv.Itoa(maxSeries) + `,"description":"The columns of numbers drawn (not needed to count rows)"},` +
	`"combine":{"type":"string","enum":["none","sum","mean","count"],"description":"Rows with the same x: none (each x once), sum, mean, or count (bars)"},` +
	`"top":{"type":"integer","minimum":1,"maximum":` + strconv.Itoa(maxCategories) + `,"description":"Bar charts: only the largest N"},` +
	`"title":{"type":"string"},"alt":{"type":"string"},"caption":{"type":"string"}},"required":["path","type","x","title"]}`

func (m module) chartData() *tool.Tool {
	return &tool.Tool{
		Name:  "chart_data",
		Areas: tool.Areas{tool.AreaFiles: tool.Whole},
		Title: "Chart a table",
		Description: "Draw a chart from a table in the person's files (CSV, TSV, or an Excel or OpenDocument spreadsheet's sheet): Hearth reads the numbers itself, so give columns, never values. " +
			"Bar charts take categories in x; line, area and scatter charts numbers. Rows with the same x are combined (sum, mean; count for bars). " +
			"read_file first if the column names are not known.",
		Params: chartDataParams,
		Access: tool.Access{Area: "files", Check: "files.Service as the person: read on the table; end-to-end folders refused; the chart kept with the person's chat"},
		Cites:  []string{"file"}, Parallel: true, Needs: m.filesOn,
		Timeout: 30 * time.Second, MaxResult: 4000,
		Label: func(a tool.Args) string { return "Charting " + path.Base(clean(a.Str("path"))) },
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			if c.Pictures == nil {
				return tool.Result{}, tool.Refuse("this chat keeps no pictures")
			}
			kind := c.Args.Str("type")
			if !slices.Contains(dataCharts, kind) {
				return tool.Result{}, tool.Refuse("type is one of " + strings.Join(dataCharts, ", "))
			}
			n, err := m.open(ctx, c.Person.Files, clean(c.Args.Str("path")))
			if err != nil {
				return tool.Result{}, err
			}
			if n.IsDir {
				return tool.Result{}, tool.Refuse(n.Path + " is a folder")
			}
			ext := strings.ToLower(path.Ext(n.Name))
			if !slices.Contains(tableExts, ext) {
				return tool.Result{}, tool.Refuse(n.Name + " is not a table this reads (CSV, TSV, .xlsx, .xlsm, .ods); for another file, read_file it and give its values to draw_figure")
			}
			if n.Size > maxTableBytes {
				return tool.Result{}, tool.Refuse(fmt.Sprintf("%s is larger than the %d MB a chart reads", n.Name, maxTableBytes>>20))
			}
			rc, _, err := m.Files.Read(ctx, c.Person.Files, n.Path, 0, -1)
			if err != nil {
				return tool.Result{}, err
			}
			data, err := io.ReadAll(io.LimitReader(rc, maxTableBytes+1))
			rc.Close()
			if err != nil {
				return tool.Result{}, err
			}
			t, err := tableOf(n.Name, ext, c.Args.Str("sheet"), data)
			if err != nil {
				return tool.Result{}, tool.Refuse(n.Name + ": " + err.Error())
			}
			ch, err := t.chart(kind, c.Args.Str("x"), c.Args.Strs("y"), c.Args.Str("combine"), int(c.Args.Num("top")))
			if err != nil {
				return tool.Result{}, tool.Refuse(err.Error())
			}
			line, err := cite(ctx, c, n)
			if err != nil {
				return tool.Result{}, err
			}
			alt := c.Args.Str("alt")
			if alt == "" {
				alt = ch.describe(c.Args.Str("title"))
			}
			raw, err := json.Marshal(map[string]any{"type": kind, "title": c.Args.Str("title"), "alt": alt, "caption": c.Args.Str("caption"), "spec": ch.spec})
			if err != nil {
				return tool.Result{}, err
			}
			p, f, err := m.render(ctx, c, raw, kind)
			if err != nil {
				return tool.Result{}, err
			}
			v, saved, err := m.deliverFigure(ctx, c, p, f)
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Result{
				Text: fmt.Sprintf("Drew picture %d, %q, from %s, shown to the person beside your answer (do not repeat it as text). %s %s",
					p.ID, f.Title, line, ch.summary, saved),
				Note: "drawn", View: v}, nil
		},
	}
}

// tableExts are the files chart_data reads: text tables, and workbooks
// read through extract.Grids (each value in its column).
var tableExts = []string{".csv", ".tsv", ".txt", ".xlsx", ".xlsm", ".ods"}

// tableOf reads a file's table: a workbook's sheet (by name or number,
// else the first with a header and a row), or a CSV or TSV.
func tableOf(name, ext, sheet string, data []byte) (table, error) {
	switch ext {
	case ".xlsx", ".xlsm", ".ods":
	default:
		return readTable(data, ext)
	}
	grids, err := extract.Grids(name, data)
	if err != nil {
		return table{}, errors.New("the workbook could not be read")
	}
	var names []string
	for i, g := range grids {
		names = append(names, g.Name)
		match := sheet == "" || strings.EqualFold(strings.TrimSpace(sheet), g.Name) || sheet == strconv.Itoa(i+1)
		if !match {
			continue
		}
		if t, ok := gridTable(g.Rows); ok {
			return t, nil
		}
		if sheet != "" {
			return table{}, fmt.Errorf("the sheet %q has no header with rows under it", g.Name)
		}
	}
	if sheet != "" {
		return table{}, fmt.Errorf("there is no sheet %q; the sheets are: %s", sheet, strings.Join(names, ", "))
	}
	return table{}, errors.New("no sheet has a header with rows under it")
}

// gridTable is a sheet's table: its first row with anything in it is the
// header, the rows after it (empty ones left out) the data.
func gridTable(rows [][]string) (table, bool) {
	var t table
	for _, r := range rows {
		if strings.TrimSpace(strings.Join(r, "")) == "" {
			continue
		}
		if t.head == nil {
			for _, c := range r {
				t.head = append(t.head, strings.TrimSpace(c))
			}
			continue
		}
		t.rows = append(t.rows, r)
	}
	return t, t.head != nil && len(t.rows) > 0
}

// table is a table read from a file: its header and its rows, each as
// long as the file has it (a short row padded to a wide header costs far
// more memory than the file); cell reads one.
type table struct {
	head []string
	rows [][]string
	// comma is the decimal comma's table (a ; separated file from a
	// spreadsheet set to a European language writes 1,5).
	comma bool
	// points: with the decimal comma, a point between groups of three
	// digits separates thousands (1.250 is 1250), which a table that also
	// writes a number like 0.980 or 1.2 does not mean.
	points bool
}

// cell is a row's cell in column i: empty where the row ends before it.
func cell(row []string, i int) string {
	if i < len(row) {
		return row[i]
	}
	return ""
}

// readTable reads CSV or TSV text: the separator is the tab for .tsv,
// else whichever of , ; and tab the header line holds most of.
func readTable(data []byte, ext string) (table, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if !utf8.Valid(data) {
		return table{}, errors.New("the table is not UTF-8 text")
	}
	first, _, _ := bytes.Cut(data, []byte("\n"))
	sep := '\t'
	if ext != ".tsv" {
		best := -1
		for _, r := range []rune{',', ';', '\t'} {
			if k := bytes.Count(first, []byte(string(r))); k > best {
				sep, best = r, k
			}
		}
	}
	rd := csv.NewReader(bytes.NewReader(data))
	rd.Comma, rd.FieldsPerRecord, rd.LazyQuotes, rd.ReuseRecord = sep, -1, true, false
	var t table
	t.comma, t.points = sep == ';', sep == ';'
	for {
		rec, err := rd.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return table{}, fmt.Errorf("the table could not be read: %v", err)
		}
		if t.head == nil {
			for i := range rec {
				rec[i] = strings.TrimSpace(rec[i])
			}
			t.head = rec
			continue
		}
		if len(t.rows) == maxTableRows {
			return table{}, fmt.Errorf("the table has more than %d rows", maxTableRows)
		}
		t.points = t.points && !slices.ContainsFunc(rec, func(c string) bool {
			c = strings.TrimSpace(c)
			return pointed.MatchString(c) && !pointThousands.MatchString(c)
		})
		t.rows = append(t.rows, rec)
	}
	if len(t.head) == 0 || len(t.rows) == 0 {
		return table{}, errors.New("the table has no rows under its header")
	}
	return t, nil
}

// column is the index of a column by its name (case and spaces aside).
func (t table) column(name string) (int, error) {
	want := strings.ToLower(strings.TrimSpace(name))
	for i, h := range t.head {
		if strings.ToLower(h) == want {
			return i, nil
		}
	}
	return 0, fmt.Errorf("there is no column %q; the columns are: %s", name, strings.Join(t.head, ", "))
}

var (
	thousands = regexp.MustCompile(`^-?\d{1,3}(,\d{3})+(\.\d+)?$`)
	// pointThousands are thousands separated by points, with a decimal
	// comma or none; pointed is a number with one point.
	pointThousands = regexp.MustCompile(`^-?[1-9]\d{0,2}(\.\d{3})+(,\d+)?$`)
	pointed        = regexp.MustCompile(`^-?\d+\.\d+$`)
)

// number reads a cell as a number: spaces, a currency sign before and a
// per cent sign after are left out, thousands separators understood, and
// a decimal comma in a ; separated table.
func (t table) number(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	s = strings.TrimLeft(s, "$€£¥")
	s = strings.TrimSuffix(s, "%")
	s = strings.ReplaceAll(s, " ", "")
	switch {
	case t.points && pointThousands.MatchString(s):
		s = strings.Replace(strings.ReplaceAll(s, ".", ""), ",", ".", 1)
	// The decimal comma first: there 3,250 is 3.25, as 3,2 is 3.2.
	case t.comma && strings.Count(s, ",") == 1 && !strings.Contains(s, "."):
		s = strings.Replace(s, ",", ".", 1)
	case thousands.MatchString(s):
		s = strings.ReplaceAll(s, ",", "")
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

// drawnChart is a chart's spec for figures-go and what the model is told
// of the numbers it holds.
type drawnChart struct {
	spec    map[string]any
	summary string
	what    string
}

func (d drawnChart) describe(title string) string { return title + ": " + d.what }

// chart builds a figure's spec from the table: kind is one of dataCharts.
func (t table) chart(kind, xName string, yNames []string, combine string, top int) (drawnChart, error) {
	xi, err := t.column(xName)
	if err != nil {
		return drawnChart{}, err
	}
	if combine == "" {
		combine = "none"
	}
	if combine == "count" {
		if kind != "bar_chart" {
			return drawnChart{}, errors.New("count is for bar charts")
		}
		yNames = []string{"Count"}
	}
	if len(yNames) == 0 {
		return drawnChart{}, errors.New("give y, the columns of numbers to draw (or combine count)")
	}
	if len(yNames) > maxSeries {
		return drawnChart{}, fmt.Errorf("at most %d columns at once", maxSeries)
	}
	ys := make([]int, len(yNames))
	if combine != "count" {
		for i, n := range yNames {
			if ys[i], err = t.column(n); err != nil {
				return drawnChart{}, err
			}
			yNames[i] = t.head[ys[i]]
		}
	}
	if kind == "bar_chart" {
		return t.bars(xi, ys, yNames, combine, top)
	}
	if combine != "none" && kind == "scatter_chart" {
		return drawnChart{}, errors.New("a scatter chart draws each row; combine is for bar, line and area charts")
	}
	return t.lines(kind, xi, ys, yNames, combine)
}

// bars groups rows by their x (in the table's order), combining each
// group's numbers as asked.
func (t table) bars(xi int, ys []int, names []string, combine string, top int) (drawnChart, error) {
	type group struct {
		sum   []float64
		count []int
		rows  int
	}
	var order []string
	groups := map[string]*group{}
	skipped := 0
	for _, r := range t.rows {
		x := strings.TrimSpace(cell(r, xi))
		if x == "" {
			skipped++
			continue
		}
		vals := make([]float64, len(ys))
		ok := true
		if combine != "count" {
			for i, yi := range ys {
				if vals[i], ok = t.number(cell(r, yi)); !ok {
					break
				}
			}
		}
		if !ok {
			skipped++
			continue
		}
		g := groups[x]
		if g == nil {
			g = &group{sum: make([]float64, len(ys)), count: make([]int, len(ys))}
			groups[x] = g
			order = append(order, x)
		} else if combine == "none" {
			return drawnChart{}, fmt.Errorf("%q appears in %s more than once; give combine sum, mean or count", x, t.head[xi])
		}
		g.rows++
		for i := range ys {
			g.sum[i] += vals[i]
			g.count[i]++
		}
	}
	if len(order) == 0 {
		return drawnChart{}, errors.New("no row has numbers in those columns")
	}
	value := func(g *group, i int) float64 {
		switch combine {
		case "mean":
			return g.sum[i] / float64(g.count[i])
		case "count":
			return float64(g.rows)
		}
		return g.sum[i]
	}
	if top > 0 && top < len(order) {
		slices.SortStableFunc(order, func(a, b string) int {
			va, vb := value(groups[a], 0), value(groups[b], 0)
			switch {
			case va > vb:
				return -1
			case va < vb:
				return 1
			}
			return 0
		})
		order = order[:top]
	}
	if len(order) > maxCategories {
		return drawnChart{}, fmt.Errorf("%s has %d different values, more than the %d bars a chart shows; give top, or chart another column", t.head[xi], len(order), maxCategories)
	}
	series := make([]map[string]any, len(ys))
	var sums []string
	for i := range ys {
		vs := make([]float64, len(order))
		for j, x := range order {
			vs[j] = round(value(groups[x], i))
		}
		series[i] = map[string]any{"label": names[i], "values": vs}
		// Up to maxListed bars, every value is told, so the answer can
		// name them exactly; past that, the range.
		if len(order) <= maxListed {
			each := make([]string, len(order))
			for j, x := range order {
				each[j] = x + " " + num(vs[j])
			}
			sums = append(sums, names[i]+": "+strings.Join(each, ", "))
			continue
		}
		lo, hi := slices.Min(vs), slices.Max(vs)
		sums = append(sums, fmt.Sprintf("%s from %s to %s", names[i], num(lo), num(hi)))
	}
	spec := map[string]any{"categories": order, "series": series, "value_axis": map[string]any{"label": label(names, combine)}}
	how := map[string]string{"none": "", "sum": " (summed)", "mean": " (averaged)", "count": " (rows counted)"}[combine]
	summary := fmt.Sprintf("It shows %d bars of %s%s by %s: %s.", len(order), strings.Join(names, ", "), how, t.head[xi], strings.Join(sums, "; "))
	if skipped > 0 {
		summary += fmt.Sprintf(" %d rows without a number there were left out.", skipped)
	}
	return drawnChart{spec: spec, summary: summary, what: fmt.Sprintf("bars of %s%s by %s, %s", strings.Join(names, ", "), how, t.head[xi], strings.Join(sums, "; "))}, nil
}

// lines draws each row as a point of each column, sorted by x (a line or
// area: rows with the same x combined by sum or mean, refused when not
// asked); a series longer than maxPoints is thinned evenly, its last
// point kept.
func (t table) lines(kind string, xi int, ys []int, names []string, combine string) (drawnChart, error) {
	series := make([]map[string]any, len(ys))
	var sums []string
	var err error
	skipped, xlo, xhi := 0, math.Inf(1), math.Inf(-1)
	for i, yi := range ys {
		var pts [][2]float64
		for _, r := range t.rows {
			x, okx := t.number(cell(r, xi))
			y, oky := t.number(cell(r, yi))
			if !okx || !oky {
				if i == 0 {
					skipped++
				}
				continue
			}
			pts = append(pts, [2]float64{x, y})
		}
		if len(pts) == 0 {
			x := cell(t.rows[0], xi)
			if _, ok := t.number(x); !ok {
				return drawnChart{}, fmt.Errorf("%s holds no numbers (%q); a bar chart shows categories", t.head[xi], x)
			}
			return drawnChart{}, fmt.Errorf("%s holds no numbers", names[i])
		}
		if kind != "scatter_chart" {
			slices.SortStableFunc(pts, func(a, b [2]float64) int {
				switch {
				case a[0] < b[0]:
					return -1
				case a[0] > b[0]:
					return 1
				}
				return 0
			})
			if pts, err = merge(pts, combine); err != nil {
				return drawnChart{}, fmt.Errorf("%s: %v", t.head[xi], err)
			}
		}
		// The range told is the whole series', also where its peak is not
		// among the points drawn.
		lo, hi := math.Inf(1), math.Inf(-1)
		for _, p := range pts {
			lo, hi = min(lo, p[1]), max(hi, p[1])
			xlo, xhi = min(xlo, p[0]), max(xhi, p[0])
		}
		pts = thin(pts, maxPoints)
		out := make([][]float64, len(pts))
		for j, p := range pts {
			out[j] = []float64{round(p[0]), round(p[1])}
		}
		series[i] = map[string]any{"label": names[i], "points": out}
		sums = append(sums, fmt.Sprintf("%s from %s to %s (%d points)", names[i], num(lo), num(hi), len(out)))
	}
	spec := map[string]any{"x_axis": map[string]any{"label": t.head[xi]}, "y_axis": map[string]any{"label": label(names, "none")}, "series": series}
	summary := fmt.Sprintf("It shows %s against %s from %s to %s: %s.", strings.Join(names, ", "), t.head[xi], num(xlo), num(xhi), strings.Join(sums, "; "))
	if skipped > 0 {
		summary += fmt.Sprintf(" %d rows without numbers there were left out.", skipped)
	}
	return drawnChart{spec: spec, summary: summary, what: fmt.Sprintf("%s against %s, %s", strings.Join(names, ", "), t.head[xi], strings.Join(sums, "; "))}, nil
}

// merge combines sorted points of the same x by sum or mean; with
// combine none a repeated x is refused (a line cannot go back on itself).
func merge(pts [][2]float64, combine string) ([][2]float64, error) {
	out := pts[:0:0]
	for i := 0; i < len(pts); {
		j, sum := i, 0.0
		for ; j < len(pts) && pts[j][0] == pts[i][0]; j++ {
			sum += pts[j][1]
		}
		if j-i > 1 {
			switch combine {
			case "sum":
			case "mean":
				sum /= float64(j - i)
			default:
				return nil, fmt.Errorf("%s appears more than once; give combine sum or mean, or draw a scatter chart", num(pts[i][0]))
			}
		}
		out = append(out, [2]float64{pts[i][0], sum})
		i = j
	}
	return out, nil
}

// thin keeps at most n points, evenly spread, the first and last always.
func thin(pts [][2]float64, n int) [][2]float64 {
	if len(pts) <= n {
		return pts
	}
	out := make([][2]float64, 0, n)
	step := float64(len(pts)-1) / float64(n-1)
	for i := range n {
		out = append(out, pts[int(math.Round(float64(i)*step))])
	}
	return out
}

// label is the value axis's label: the one column's name, or nothing
// for several (the legend names them).
func label(names []string, combine string) string {
	if combine == "count" {
		return "Rows"
	}
	if len(names) == 1 {
		return names[0]
	}
	return ""
}

// round keeps six significant digits, and never fewer than two decimals,
// so the figure's spec (and the chat's stored copy) does not carry a
// float's noise and a date, a time or a large total stays whole.
func round(v float64) float64 {
	if v == 0 {
		return 0
	}
	form, digits := byte('g'), 6
	if math.Abs(v) >= 1e4 {
		form, digits = 'f', 2
	}
	f, _ := strconv.ParseFloat(strconv.FormatFloat(v, form, digits, 64), 64)
	return f
}

// num is a number as the model is told it: written out, but for the very
// large and the very small.
func num(v float64) string {
	form := byte('f')
	if a := math.Abs(v); a >= 1e15 || a < 1e-4 && a > 0 {
		form = 'g'
	}
	return strconv.FormatFloat(round(v), form, -1, 64)
}
