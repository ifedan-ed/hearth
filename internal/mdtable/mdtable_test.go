package mdtable

import (
	"strings"
	"testing"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
)

// count parses src and counts its tables and their cells.
func count(src string) (tables, cells int) {
	md := goldmark.New(goldmark.WithExtensions(Table))
	doc := md.Parser().Parse(text.NewReader([]byte(src)))
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			switch n.Kind() {
			case east.KindTable:
				tables++
			case east.KindTableCell:
				cells++
			}
		}
		return ast.WalkContinue, nil
	})
	return tables, cells
}

// wide is a table of cols columns whose rows name only the first.
func wide(cols, rows int) string {
	return strings.Repeat("a|", cols) + "\n" + strings.Repeat("-|", cols) + "\n" + strings.Repeat("a\n", rows) + "\n"
}

func TestTables(t *testing.T) {
	for _, c := range []struct {
		what, src     string
		tables, cells int
	}{
		{"an ordinary one", "| a | b |\n| :- | -: |\n| 1 | 2 |\n| 3 |\n", 1, 6},
		{"text before it", "words\na | b\n-- | --\n1 | 2\n", 1, 4},
		{"a long one", wide(4, 20000), 1, 4 * 20001},
		{"no table", "a | b\nc | d\n", 0, 0},
		// The bound: columns times rows, and all tables of a document.
		{"too many cells", wide(1000, 600), 0, 0},
		{"too many in a quote", "> " + strings.ReplaceAll(strings.TrimSpace(wide(1000, 600)), "\n", "\n> "), 0, 0},
		{"a line that looks like the one under a header first", "x\n-:-\n" + wide(1000, 600), 0, 0},
		{"escaped pipes in code", "a | b\n-- | --\n" + strings.Repeat("`x\\|y` | 2\n", 2000), 1, 2 * 2001},
		{"too many escaped pipes in code", "a | b\n-- | --\n" + strings.Repeat("`x\\|y` | 2\n", 40000), 0, 0},
		{"many tables together", strings.Repeat(wide(400, 399), 5), 3, 3 * 400 * 400},
	} {
		if tables, cells := count(c.src); tables != c.tables || cells != c.cells {
			t.Errorf("%s: %d tables with %d cells, want %d with %d", c.what, tables, cells, c.tables, c.cells)
		}
	}
}

// What is too large for a table is still there, as text.
func TestTooLargeKeepsItsWords(t *testing.T) {
	var b strings.Builder
	src := wide(1000, 600) + "\nafter\n"
	if err := goldmark.New(goldmark.WithExtensions(Table)).Convert([]byte(src), &b); err != nil {
		t.Fatal(err)
	}
	if out := b.String(); !strings.Contains(out, "<p>a|a|") || !strings.Contains(out, "<p>after</p>") || strings.Contains(out, "<table>") {
		t.Fatalf("%.200s", out)
	}
}
