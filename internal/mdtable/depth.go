package mdtable

import (
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// maxBlocks is how deep blocks are opened inside each other; a list is two
// levels, itself and its item. goldmark goes through every open block for
// each new one, so a line of a hundred thousand ">" took hours, and whoever
// writes the document out goes as deep again. (Notes, which keeps what is
// deeper as source, has a bound of its own: notes/doc maxParse.)
const maxBlocks = 64

// NewParser is goldmark's own parser, opening nothing past maxBlocks: the
// marks there stay text. Give it to goldmark.New first, with
// goldmark.WithParser, wherever Markdown of a person's is read.
func NewParser() parser.Parser {
	blocks := parser.DefaultBlockParsers()
	for i, v := range blocks {
		blocks[i] = util.Prioritized(shallow{v.Value.(parser.BlockParser)}, v.Priority)
	}
	return parser.NewParser(parser.WithBlockParsers(blocks...), parser.WithInlineParsers(parser.DefaultInlineParsers()...),
		parser.WithParagraphTransformers(parser.DefaultParagraphTransformers()...))
}

// shallow is one of goldmark's block parsers within maxBlocks. A list always
// gets its item, and text without a mark (no Trigger) always its paragraph.
type shallow struct{ parser.BlockParser }

func (p shallow) Open(parent ast.Node, r text.Reader, pc parser.Context) (ast.Node, parser.State) {
	if _, item := parent.(*ast.List); !item && p.Trigger() != nil {
		depth := 0
		for n := parent; n != nil; n = n.Parent() {
			depth++
		}
		if depth > maxBlocks {
			return nil, parser.NoChildren
		}
	}
	return p.BlockParser.Open(parent, r, pc)
}
