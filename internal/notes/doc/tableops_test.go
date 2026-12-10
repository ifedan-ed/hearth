package doc_test

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"

	"hearth/internal/notes/doc"
)

// tableCase is one case of web/src/screens/notes/tableops.cases.json: a
// page's Markdown, its table's size, an action of Notes' table bar at a
// cell, the table the action leaves (each cell named "r c" by where it
// came from, "" for a new one; nil when the table is gone), the columns'
// alignment before and after ("" for none) and the file saved. The
// browser's tableops.test.ts checks the action leaves that table; this
// checks the save writes it as said.
type tableCase struct {
	Name       string     `json:"name"`
	Markdown   string     `json:"markdown"`
	Size       [2]int     `json:"size"`
	Align      []string   `json:"align"`
	After      [][]string `json:"after"`
	AlignAfter []string   `json:"alignAfter"`
	Saved      string     `json:"saved"`
}

// TestTableActions: every action of the table bar, from the Markdown in
// to the Markdown saved. The save is exact (never refused), only the
// table's lines change, the file reads back as the editor's document, and
// a second save with nothing changed keeps every byte.
func TestTableActions(t *testing.T) {
	b, err := os.ReadFile("../../../web/src/screens/notes/tableops.cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Cases []tableCase `json:"cases"`
	}
	if err := json.Unmarshal(b, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Cases) < 10 {
		t.Fatalf("%d cases", len(file.Cases))
	}
	for _, c := range file.Cases {
		t.Run(c.Name, func(t *testing.T) {
			f := doc.Read([]byte(c.Markdown))
			// The document as the browser sends it back, and the table in it.
			d := viaJSON(t, f.Doc)
			at := -1
			for i, n := range d.Content {
				if n.Type == "table" {
					at = i
				}
			}
			if at < 0 {
				t.Fatal("no table read")
			}
			table := d.Content[at]
			if rows := len(table.Content); rows != c.Size[0] || len(table.Content[0].Content) != c.Size[1] {
				t.Fatalf("read %d rows of %d, the case says %v", rows, len(table.Content[0].Content), c.Size)
			}
			// Every cell read carries its column's alignment.
			for _, row := range table.Content {
				for j, cell := range row.Content {
					if got, want := alignOf(cell), alignAt(c.Align, j); got != want {
						t.Fatalf("column %d read as aligned %q, the case says %q", j, got, want)
					}
				}
			}
			if c.After == nil {
				d.Content = append(d.Content[:at], d.Content[at+1:]...)
			} else {
				d.Content[at] = actedTable(t, table, c.After, c.AlignAfter)
			}
			s := f.Save(d, doc.SaveOptions{})
			if s.Refused != nil {
				t.Fatalf("refused: %v\ntried:\n%s", s.Refused, doc.Tried(s))
			}
			if got := string(s.Bytes); got != c.Saved {
				t.Fatalf("saved\n%q\nwant\n%q", got, c.Saved)
			}
			if !doc.SameDocument(doc.Read(s.Bytes).Doc, d) {
				t.Fatal("the saved file does not read as the editor's document")
			}
			again := doc.Read(s.Bytes)
			if s2 := again.Save(viaJSON(t, again.Doc), doc.SaveOptions{}); string(s2.Bytes) != c.Saved {
				t.Fatalf("a second save changed the file:\n%q", s2.Bytes)
			}
		})
	}
}

// actedTable is the table the case's action leaves: the original's cells
// where named, a new empty cell (as the editor makes one) elsewhere; the
// first row headings, the others cells, and every cell its column's
// alignment, as the bar leaves them.
func actedTable(t *testing.T, from *doc.Node, after [][]string, aligns []string) *doc.Node {
	t.Helper()
	out := &doc.Node{Type: "table"}
	for r, row := range after {
		kind := "tableCell"
		if r == 0 {
			kind = "tableHeader"
		}
		tr := &doc.Node{Type: "tableRow"}
		for j, name := range row {
			// The editor sends null for no alignment.
			var align any
			if a := alignAt(aligns, j); a != "" {
				align = a
			}
			cell := &doc.Node{Type: kind, Attrs: map[string]any{"colspan": float64(1), "rowspan": float64(1), "colwidth": nil, "align": align}, Content: []*doc.Node{{Type: "paragraph"}}}
			if name != "" {
				rc := strings.Fields(name)
				i, _ := strconv.Atoi(rc[0])
				j, _ := strconv.Atoi(rc[1])
				if i >= len(from.Content) || j >= len(from.Content[i].Content) {
					t.Fatalf("no cell %q", name)
				}
				cell.Content = from.Content[i].Content[j].Content
			}
			tr.Content = append(tr.Content, cell)
		}
		out.Content = append(out.Content, tr)
	}
	return out
}

// alignAt is a case's alignment of column j: "" when the case gives none.
func alignAt(aligns []string, j int) string {
	if j < len(aligns) {
		return aligns[j]
	}
	return ""
}

// alignOf is a cell's align attribute, "" when it has none.
func alignOf(n *doc.Node) string {
	a, _ := n.Attrs["align"].(string)
	return a
}

// TestTableAlignmentKept: an aligned table read and saved with nothing
// changed keeps its bytes, however its delimiter row is spaced; written
// anew (Markdown), each column's colons are the writer's and read back
// as the same alignment, so a second write is identical.
func TestTableAlignmentKept(t *testing.T) {
	for _, src := range []string{
		"| A | B | C | D |\n| :--- | :---: | ---: | --- |\n| 1 | 2 | 3 | 4 |\n",
		"|A|B|C|D|\n|:-|:-:|-:|-|\n|1|2|3|4|\n",
		"A | B | C | D\n:-- | :--: | --: | --\n1 | 2 | 3 | 4\n",
	} {
		f := doc.Read([]byte(src))
		if s := f.Save(viaJSON(t, f.Doc), doc.SaveOptions{}); string(s.Bytes) != src {
			t.Fatalf("an unchanged save changed\n%q\nto\n%q", src, s.Bytes)
		}
		want := "| A | B | C | D |\n| :--- | :---: | ---: | --- |\n| 1 | 2 | 3 | 4 |\n"
		md := doc.Markdown(f.Doc)
		if md != want {
			t.Fatalf("written\n%q\nwant\n%q", md, want)
		}
		if again := doc.Markdown(doc.Read([]byte(md)).Doc); again != md {
			t.Fatalf("a second write changed it:\n%q", again)
		}
	}
}
