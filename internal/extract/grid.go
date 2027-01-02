package extract

import (
	"bytes"
	"encoding/xml"
	"path"
	"strconv"
	"strings"
)

// Grids: a spreadsheet's cells where they stand. The text of a sheet
// (read_file, the content index) and a chart from a sheet (the Copilot's
// chart_data) both need a cell's column, not only its order in the row:
// a row with an empty cell in the middle has the next value one column
// left, otherwise, and a chart's column of numbers takes its neighbour's.
// Excel and LibreOffice leave empty cells out of the file (xlsx names each
// cell's place, "C5", which Workbook in cells.go keeps; ODS counts
// repeats), so the grid puts each value back in its place.

// Grid is one sheet of a workbook: its name and its rows, every row as
// long as its last value (empty cells are "").
type Grid struct {
	Name string
	Rows [][]string
}

// Bounds of a grid: what a person's spreadsheet holds by hand is far
// smaller; a file past these (a sheet of a million formatted but empty
// rows, a cell reference out of range) is read up to them.
const (
	maxGridRows = 100_000
	maxGridCols = 1_000
	// maxGridCells is the most cells kept from one workbook, the empty ones
	// before a value too: one value at the end of every row, or one repeated
	// over a whole table, is a small file and gigabytes of cells.
	maxGridCells = 10_000_000
)

// Grids reads a workbook (.xlsx, .xlsm, .ods) into its sheets; another
// kind is ErrUnsupported.
func Grids(name string, data []byte) ([]Grid, error) {
	switch strings.ToLower(strings.TrimPrefix(path.Ext(name), ".")) {
	case "xlsx", "xlsm":
		return xlsxGrids(data)
	case "ods":
		return odsGrids(data)
	}
	return nil, ErrUnsupported
}

// put sets a cell, growing the grid to hold it by as many cells as left
// still allows (a row added counts as one too: a value at the foot of an
// empty sheet makes all the rows above it). Once it does not fit, left is
// 0: the caller reads no further.
func put(rows [][]string, r, c int, v string, left *int) [][]string {
	if r < 0 || c < 0 || r >= maxGridRows || c >= maxGridCols || v == "" {
		return rows
	}
	have := 0
	if r < len(rows) {
		have = len(rows[r])
	}
	if more := max(c+1-have, 0) + max(r+1-len(rows), 0); more > 0 {
		if more > *left {
			*left = 0
			return rows
		}
		*left -= more
	}
	for len(rows) <= r {
		rows = append(rows, nil)
	}
	for len(rows[r]) <= c {
		rows[r] = append(rows[r], "")
	}
	rows[r][c] = v
	return rows
}

// cellPlace reads an A1 reference ("C5" is row 4, column 2, from zero);
// ok is false for anything else.
func cellPlace(ref string) (row, col int, ok bool) {
	i := 0
	for i < len(ref) && ref[i] >= 'A' && ref[i] <= 'Z' {
		col = col*26 + int(ref[i]-'A'+1)
		i++
	}
	n, err := strconv.Atoi(ref[i:])
	if i == 0 || err != nil || n < 1 {
		return 0, 0, false
	}
	return n - 1, col - 1, true
}

// cellRef is the A1 reference of a place, from zero (row 4, column 2 is
// "C5"): cellPlace's inverse.
func cellRef(row, col int) string {
	letters := ""
	for c := col + 1; c > 0; c = (c - 1) / 26 {
		letters = string(rune('A'+(c-1)%26)) + letters
	}
	return letters + strconv.Itoa(row+1)
}

// xlsxGrids reads each worksheet of an xlsx through Workbook (cells.go:
// the sheets in workbook order, each cell with its reference), each cell
// put at its reference.
func xlsxGrids(data []byte) ([]Grid, error) {
	sheets, err := workbook(data, open)
	if err != nil {
		return nil, err
	}
	out := make([]Grid, 0, len(sheets))
	left := maxGridCells
	for _, sh := range sheets {
		g := Grid{Name: sh.Name}
		for _, c := range sh.Cells {
			if r, col, ok := cellPlace(c.Ref); ok {
				g.Rows = put(g.Rows, r, col, c.Value, &left)
			}
			if left == 0 {
				return append(out, g), nil
			}
		}
		out = append(out, g)
	}
	return out, nil
}

// odsGrids reads each table of an OpenDocument spreadsheet: a number
// cell's value from office:value (the number, not its formatting), any
// other its paragraphs' text; repeated rows and cells counted, but an
// empty repeat (LibreOffice ends a sheet with a million empty rows) only
// moves the place.
func odsGrids(data []byte) ([]Grid, error) {
	z, err := parts(data)
	if err != nil {
		return nil, err
	}
	x, err := open(z, "content.xml")
	if err != nil {
		return nil, err
	}
	if x == nil {
		return nil, errNotOffice
	}
	d := xml.NewDecoder(bytes.NewReader(x))
	d.Strict = false
	var out []Grid
	var cur *Grid
	left := maxGridCells
	row, col, rowRepeat, cellRepeat := 0, 0, 1, 1
	var text strings.Builder
	value, inCell, paras := "", false, 0
	note := 0 // inside a cell's comment, which is not its text
	attr := func(t xml.StartElement, name string) string {
		for _, a := range t.Attr {
			if a.Name.Local == name {
				return a.Value
			}
		}
		return ""
	}
	repeat := func(s string) int {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 {
			return 1
		}
		return min(n, maxGridRows)
	}
	for {
		tok, err := d.Token()
		if err != nil {
			return out, nil
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "table":
				out = append(out, Grid{Name: attr(t, "name")})
				cur, row = &out[len(out)-1], 0
			case "table-row":
				col, rowRepeat = 0, repeat(attr(t, "number-rows-repeated"))
			case "table-cell", "covered-table-cell":
				inCell, paras = true, 0
				cellRepeat = repeat(attr(t, "number-columns-repeated"))
				text.Reset()
				value = attr(t, "value")
				if value == "" {
					// Dates and times: their ISO form.
					value = attr(t, "date-value") + attr(t, "time-value")
				}
			case "annotation":
				note++
			case "p":
				if note > 0 {
					break
				}
				if inCell && paras > 0 {
					text.WriteByte('\n')
				}
				paras++
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "table-cell", "covered-table-cell":
				inCell = false
				v := value
				if v == "" {
					v = text.String()
				}
				if cur != nil && v != "" {
					for k := 0; k < cellRepeat && col+k < maxGridCols; k++ {
						for r := 0; r < rowRepeat && row+r < maxGridRows; r++ {
							cur.Rows = put(cur.Rows, row+r, col+k, v, &left)
							if left == 0 {
								return out, nil
							}
						}
					}
				}
				col += cellRepeat
			case "annotation":
				note--
			case "table-row":
				row += rowRepeat
			case "table":
				cur = nil
			}
		case xml.CharData:
			if inCell && note == 0 {
				text.Write(t)
			}
		}
	}
}
