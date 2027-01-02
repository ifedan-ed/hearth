// Package mdtable is Markdown's tables for every parser Hearth builds:
// goldmark's own extension with a bound on the cells of one document.
//
// goldmark fills every row up to the header's number of columns, so a
// table costs its columns times its rows, whatever the text holds: a few
// kilobytes can ask for more memory than the server has. A table that
// would take a document past MaxCells stays the text it was written as;
// nothing of it is lost, and the tables before it are still tables. So
// does one with more escaped pipes in code than maxPipeWork allows, which
// goldmark compares with every piece of code in the document's tables.
//
// Use Table wherever extension.Table would go (and not extension.GFM,
// which brings goldmark's unbounded one), and NewParser (depth.go) for
// goldmark's parser, which has no bound on blocks inside each other.
package mdtable

import (
	"bytes"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// MaxCells is how many cells all tables of one document may have: 20
// columns of 25,000 rows, far past what anybody writes in Markdown, and
// about 100 MB while it is parsed.
const MaxCells = 500_000

// Table is the extension: what extension.Table adds, bounded.
var Table goldmark.Extender = table{}

type table struct{}

// Extend adds what extension.Table does, at its priorities.
func (table) Extend(m goldmark.Markdown) {
	m.Parser().AddOptions(
		parser.WithParagraphTransformers(util.Prioritized(bounded{extension.NewTableParagraphTransformer()}, 200)),
		parser.WithASTTransformers(util.Prioritized(extension.NewTableASTTransformer(), 0)),
	)
	m.Renderer().AddOptions(renderer.WithNodeRenderers(util.Prioritized(extension.NewTableHTMLRenderer(), 500)))
}

// maxPipeWork bounds the escaped pipes in a document's tables times the
// backticks there: about a second's work. Tens of thousands of each pass.
const maxPipeWork = 1_000_000_000

// spentKey is where a document's spent is kept while it is parsed.
var spentKey = parser.NewContextKey()

// spent is what the tables of a document came to so far.
type spent struct{ cells, pipes, ticks int }

// bounded lets goldmark make tables of a paragraph while the document has
// room left.
type bounded struct{ parser.ParagraphTransformer }

func (b bounded) Transform(p *ast.Paragraph, r text.Reader, pc parser.Context) {
	n := cells(p.Lines(), r.Source())
	if n == 0 {
		return // no table
	}
	used, _ := pc.Get(spentKey).(spent)
	used.cells += n
	for i := range p.Lines().Len() {
		seg := p.Lines().At(i)
		line := seg.Value(r.Source())
		used.pipes += bytes.Count(line, []byte(`\|`))
		used.ticks += bytes.Count(line, []byte("`"))
	}
	if used.cells > MaxCells || used.pipes*used.ticks > maxPipeWork {
		return
	}
	pc.Set(spentKey, used)
	b.ParagraphTransformer.Transform(p, r, pc)
}

// cells is the most cells a paragraph's table can have: a line that may
// be the one under the header, its columns times the lines from the
// header on. 0 without such a line.
func cells(lines *text.Segments, src []byte) int {
	most := 0
	for i := 1; i < lines.Len(); i++ {
		seg := lines.At(i)
		line := seg.Value(src)
		if len(bytes.Trim(line, " \t\r\n\v\f-|:")) > 0 || bytes.IndexByte(line, '-') < 0 {
			continue
		}
		most = max(most, (bytes.Count(line, []byte{'|'})+1)*(lines.Len()-i+1))
	}
	return most
}
