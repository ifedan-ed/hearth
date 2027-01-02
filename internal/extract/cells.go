package extract

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"path"
	"strconv"
	"strings"
)

// A workbook's cells by their addresses, for comparing two versions of a
// spreadsheet cell by cell (internal/versiondiff). The text reader above
// (xlsx) writes rows as lines for a model to read and so loses where a
// cell is; this keeps each cell's reference ("B7"), its value as stored
// and its formula.

// MaxCells bounds the cells read from one workbook: past it the workbook
// is refused rather than compared in part.
const MaxCells = 2_000_000

// ErrTooManyCells is a workbook past MaxCells.
var ErrTooManyCells = errors.New("the workbook has too many cells to compare")

// Sheet is one worksheet's cells that hold something, in the order the
// file lists them (row by row).
type Sheet struct {
	Name  string
	Cells []Cell
}

// Cell is one cell: its reference, its value as text (a shared string
// looked up, a number as stored, TRUE or FALSE) and its formula without
// the "=" ("" for a plain value).
type Cell struct {
	Ref     string
	Value   string
	Formula string
}

// Workbook reads an .xlsx or .xlsm file's sheets in workbook order, whole:
// one with a part past maxPart is refused.
func Workbook(data []byte) ([]Sheet, error) { return workbook(data, openWhole) }

// workbook reads a workbook's parts with open: cut at maxPart for its
// text, whole for its cells.
func workbook(data []byte, open func(*zip.Reader, string) ([]byte, error)) ([]Sheet, error) {
	z, err := parts(data)
	if err != nil {
		return nil, err
	}
	wb, err := open(z, "xl/workbook.xml")
	if err != nil {
		return nil, err
	}
	if wb == nil {
		return nil, errNotOffice
	}
	rels, err := open(z, "xl/_rels/workbook.xml.rels")
	if err != nil {
		return nil, err
	}
	targets := relTargets(rels)
	var shared []string
	if x, err := open(z, "xl/sharedStrings.xml"); err != nil {
		return nil, err
	} else if x != nil {
		shared = sharedStrings(x)
	}
	var out []Sheet
	total := 0
	read := map[string]bool{}
	numberedParts := numbered(z, "xl/worksheets/sheet")
	for i, s := range sheetRefs(wb) {
		t, ok := targets[s.rel]
		// Targets are relative to xl/, or absolute from the package root.
		name := path.Join("xl", t)
		switch {
		case !ok && i < len(numberedParts):
			// A workbook without its relationships part (some writers
			// leave it out): the sheets are sheet1.xml, sheet2.xml and on
			// in workbook order, as every writer names them.
			name = numberedParts[i]
		case !ok:
			continue
		case strings.HasPrefix(t, "/"):
			name = strings.TrimPrefix(t, "/")
		}
		// A sheet has a part of its own; one part named by many sheets
		// would be read as often as it is named.
		if read[name] {
			continue
		}
		read[name] = true
		x, err := open(z, name)
		if err != nil {
			return nil, err
		}
		if x == nil {
			continue
		}
		cells, err := sheetCells(x, shared, MaxCells-total)
		if err != nil {
			return nil, err
		}
		total += len(cells)
		out = append(out, Sheet{Name: s.name, Cells: cells})
	}
	if len(out) == 0 {
		return nil, errNotOffice
	}
	return out, nil
}

// sheetRef is a <sheet> of workbook.xml: its name and the relationship
// that names its part.
type sheetRef struct{ name, rel string }

func sheetRefs(wb []byte) []sheetRef {
	d := xml.NewDecoder(bytes.NewReader(wb))
	d.Strict = false
	var out []sheetRef
	for {
		tok, err := d.Token()
		if err != nil {
			return out
		}
		if t, ok := tok.(xml.StartElement); ok && t.Name.Local == "sheet" {
			var s sheetRef
			for _, a := range t.Attr {
				switch {
				case a.Name.Local == "name":
					s.name = a.Value
				case a.Name.Local == "id" && a.Name.Space != "":
					// r:id; the sheet's own sheetId has no namespace.
					s.rel = a.Value
				}
			}
			out = append(out, s)
		}
	}
}

// relTargets maps a relationships part's ids to their targets.
func relTargets(rels []byte) map[string]string {
	out := map[string]string{}
	d := xml.NewDecoder(bytes.NewReader(rels))
	d.Strict = false
	for {
		tok, err := d.Token()
		if err != nil {
			return out
		}
		if t, ok := tok.(xml.StartElement); ok && t.Name.Local == "Relationship" {
			var id, target string
			for _, a := range t.Attr {
				switch a.Name.Local {
				case "Id":
					id = a.Value
				case "Target":
					target = a.Value
				}
			}
			out[id] = target
		}
	}
}

// sheetCells reads one worksheet's cells that hold a value or a formula,
// at most limit of them.
func sheetCells(data []byte, shared []string, limit int) ([]Cell, error) {
	d := xml.NewDecoder(bytes.NewReader(data))
	d.Strict = false
	var out []Cell
	var cur Cell
	var val, formula strings.Builder
	kind := ""
	in := "" // the element whose text is being read: v, f or t
	// row and col are the place of the cell being read, from zero: a
	// cell or row without its r attribute follows the one before.
	row, col := -1, -1
	for {
		tok, err := d.Token()
		if err != nil {
			return out, nil
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				row, col = row+1, -1
				for _, a := range t.Attr {
					if n, err := strconv.Atoi(a.Value); a.Name.Local == "r" && err == nil && n >= 1 {
						row = n - 1
					}
				}
			case "c":
				cur, kind = Cell{}, ""
				val.Reset()
				formula.Reset()
				col++
				for _, a := range t.Attr {
					switch a.Name.Local {
					case "r":
						cur.Ref = a.Value
						if r, c, ok := cellPlace(a.Value); ok {
							row, col = r, c
						}
					case "t":
						kind = a.Value
					}
				}
				if cur.Ref == "" && row >= 0 {
					cur.Ref = cellRef(row, col)
				}
			case "v", "f", "t":
				in = t.Name.Local
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "v", "f", "t":
				in = ""
			case "c":
				cur.Value, cur.Formula = cellValue(kind, val.String(), shared), formula.String()
				if cur.Value == "" && cur.Formula == "" {
					continue
				}
				if len(out) >= limit {
					return nil, ErrTooManyCells
				}
				out = append(out, cur)
			}
		case xml.CharData:
			switch in {
			case "v", "t":
				val.Write(t)
			case "f":
				formula.Write(t)
			}
		}
	}
}

// cellValue is a cell's value as a person reads it in the sheet's own
// terms: shared strings looked up, booleans as TRUE and FALSE, anything
// else as stored.
func cellValue(kind, v string, shared []string) string {
	switch kind {
	case "s":
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n >= 0 && n < len(shared) {
			return shared[n]
		}
	case "b":
		if strings.TrimSpace(v) == "1" {
			return "TRUE"
		}
		return "FALSE"
	}
	return v
}
