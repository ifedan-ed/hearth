package doc

import (
	"bytes"

	"github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// The syntax goldmark does not know and Hearth's files use (syntax v2,
// docs/notes-syntax/README.md): wiki links and embeds ([[Page]],
// ![[Page]]), Obsidian comments (%%...%%) and math ($...$, $$...$$). Each
// is recognised only so that it is kept exactly: a wiki link becomes a
// link the editor shows and follows; the rest become pieces the editor
// shows as their source (a "Markdown" block, a source chip), never text
// that the writer would escape on the next save.

// wikiNode is [[target|alias]] or, embedded, ![[target|alias]]. Raw is the
// target exactly as written (escapes kept: the writer writes it back as
// it was); Alias is the shown text, unescaped; Source is the whole span.
type wikiNode struct {
	ast.BaseInline
	Raw, Alias []byte
	HasAlias   bool
	Embed      bool
	Source     []byte
}

// verbatimNode is an inline piece kept as its source: a comment or math.
type verbatimNode struct {
	ast.BaseInline
	Source []byte
}

// verbatimBlock is a block kept as its source: a $$ math block or a %%
// comment block, from its opening line to its closing one.
type verbatimBlock struct {
	ast.BaseBlock
	delim []byte
	// closed: the closing line has been read; the next line is not ours.
	closed bool
}

var (
	kindWiki          = ast.NewNodeKind("HearthWiki")
	kindVerbatim      = ast.NewNodeKind("HearthVerbatim")
	kindVerbatimBlock = ast.NewNodeKind("HearthVerbatimBlock")
)

func (n *wikiNode) Kind() ast.NodeKind                { return kindWiki }
func (n *wikiNode) Dump(src []byte, level int)        { ast.DumpHelper(n, src, level, nil, nil) }
func (n *verbatimNode) Kind() ast.NodeKind            { return kindVerbatim }
func (n *verbatimNode) Dump(src []byte, level int)    { ast.DumpHelper(n, src, level, nil, nil) }
func (n *verbatimBlock) Kind() ast.NodeKind           { return kindVerbatimBlock }
func (n *verbatimBlock) Dump(src []byte, level int)   { ast.DumpHelper(n, src, level, nil, nil) }
func (n *verbatimBlock) IsRaw() bool                  { return true }
func (n *verbatimBlock) HasBlankPreviousLines() bool  { return false }
func (n *verbatimBlock) SetBlankPreviousLines(b bool) {}

// wikiParser reads [[...]] (trigger '[') and ![[...]] (trigger '!').
type wikiParser struct{}

func (wikiParser) Trigger() []byte { return []byte{'[', '!'} }

func (wikiParser) Parse(parent ast.Node, block text.Reader, pc parser.Context) ast.Node {
	line, _ := block.PeekLine()
	embed := false
	open := 2
	if bytes.HasPrefix(line, []byte("![[")) {
		embed, open = true, 3
	} else if !bytes.HasPrefix(line, []byte("[[")) {
		return nil
	}
	// In a table cell the separator is written \| (a bare | ends the
	// cell), as Obsidian writes it there.
	_, inTable := parent.(*east.TableCell)
	sep, end := -1, -1
	for i := open; i+1 < len(line); i++ {
		c := line[i]
		switch {
		case c == '\n' || c == '\r':
			return nil
		case c == '\\' && inTable && line[i+1] == '|' && sep < 0:
			sep = i
			i++
		case c == '\\':
			i++
		case c == '[' && line[i+1] == '[':
			return nil
		case c == '|' && sep < 0 && !inTable:
			sep = i
		case c == ']' && line[i+1] == ']':
			end = i
		}
		if end >= 0 {
			break
		}
	}
	if end < 0 || end == open {
		return nil
	}
	n := &wikiNode{Embed: embed, Source: append([]byte(nil), line[:end+2]...)}
	if sep >= 0 {
		n.Raw = append([]byte(nil), line[open:sep]...)
		skip := 1
		if line[sep] == '\\' {
			skip = 2
		}
		n.Alias, n.HasAlias = unescapeWiki(line[sep+skip:end]), true
	} else {
		n.Raw = append([]byte(nil), line[open:end]...)
	}
	if len(bytes.TrimSpace(n.Raw)) == 0 {
		return nil
	}
	block.Advance(end + 2)
	return n
}

// unescapeWiki removes the backslashes of a wiki link's escapes.
func unescapeWiki(b []byte) []byte {
	if bytes.IndexByte(b, '\\') < 0 {
		return append([]byte(nil), b...)
	}
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); i++ {
		if b[i] == '\\' && i+1 < len(b) && util.IsPunct(b[i+1]) {
			i++
		}
		out = append(out, b[i])
	}
	return out
}

// fieldParser reads a Dataview inline field, [key:: value] or
// (key:: value), which Obsidian's task plugins read on a task's line
// (B2: [due:: 2026-12-01]). Kept as its source: escaped as text, the
// brackets would stop the plugins reading it.
type fieldParser struct{}

// noBracket is the stretch of the source ([2]int) the last field that came
// to nothing was read over without meeting a closing bracket: a field
// starting inside it reads on from its end. noCloser is the end of the
// line (int) a delimiter's last opening found no closing one on: later ones
// there find none either. Without them a line of nothing but openings is
// read once for each.
var (
	noBracket = parser.NewContextKey()
	noCloser  = map[string]parser.ContextKey{"$": parser.NewContextKey(), "$$": parser.NewContextKey(), "%%": parser.NewContextKey()}
)

func (fieldParser) Trigger() []byte { return []byte{'[', '('} }

func (fieldParser) Parse(parent ast.Node, block text.Reader, pc parser.Context) ast.Node {
	line, seg := block.PeekLine()
	closer := byte(']')
	if line[0] == '(' {
		closer = ')'
	}
	// [key:: value]: a key (a letter, then letters, digits, '_', '-' or
	// spaces), "::", then anything but the closing bracket, on one line.
	// Scanned by hand: '[' and '(' are everywhere in text.
	if len(line) < 5 || !isLetter(line[1]) {
		return nil
	}
	i := 2
	for i < len(line) && (isLetter(line[i]) || line[i] >= '0' && line[i] <= '9' || line[i] == '_' || line[i] == '-' || line[i] == ' ') {
		i++
	}
	if i+1 >= len(line) || line[i] != ':' || line[i+1] != ':' {
		return nil
	}
	j := i + 2
	from := seg.Start + j
	if seen, ok := pc.Get(noBracket).([2]int); ok && seen[0] <= from && from < seen[1] {
		from = seen[0]
		j = seen[1] - seg.Start
	}
	defer func() { pc.Set(noBracket, [2]int{from, seg.Start + j}) }()
	for ; j < len(line); j++ {
		switch line[j] {
		case '\n', '\r', ']', ')':
			if line[j] != closer {
				return nil
			}
			n := &verbatimNode{Source: append([]byte(nil), line[:j+1]...)}
			block.Advance(j + 1)
			return n
		}
	}
	return nil
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

// pairParser reads an inline piece between two copies of a delimiter on
// one line: %%comment%% (trigger '%'), and $math$ or $$math$$ (trigger
// '$') by pandoc's rule: no space just inside the dollars, and no digit
// right after the closing one (so "$5 and $6" stays text).
type pairParser struct{ c byte }

func (p pairParser) Trigger() []byte { return []byte{p.c} }

func (p pairParser) Parse(parent ast.Node, block text.Reader, pc parser.Context) ast.Node {
	line, seg := block.PeekLine()
	width := 1
	if p.c == '%' {
		if !bytes.HasPrefix(line, []byte("%%")) {
			return nil
		}
		width = 2
	} else if bytes.HasPrefix(line, []byte("$$")) {
		width = 2
	}
	delim := line[:width]
	rest := line[width:]
	if len(rest) == 0 || (p.c == '$' && (rest[0] == ' ' || rest[0] == '\t')) {
		return nil
	}
	key := noCloser[string(delim)]
	if end, ok := pc.Get(key).(int); ok && end == seg.Stop {
		return nil
	}
	for i := 0; i+width <= len(rest); i++ {
		c := rest[i]
		if c == '\n' || c == '\r' {
			break
		}
		if c == '\\' {
			i++
			continue
		}
		if !bytes.HasPrefix(rest[i:], delim) || i == 0 && p.c == '$' {
			continue
		}
		if p.c == '$' {
			if rest[i-1] == ' ' || rest[i-1] == '\t' {
				continue
			}
			if after := i + width; after < len(rest) && rest[after] >= '0' && rest[after] <= '9' {
				continue
			}
		}
		total := width + i + width
		n := &verbatimNode{Source: append([]byte(nil), line[:total]...)}
		block.Advance(total)
		return n
	}
	pc.Set(key, seg.Stop)
	return nil
}

// verbatimBlockParser reads a $$ or %% block: a line starting with the
// delimiter opens it; it closes on the line that ends with the delimiter
// (the same line, for a one-line block), or at the end of its container.
type verbatimBlockParser struct{}

func (verbatimBlockParser) Trigger() []byte { return []byte{'$', '%'} }

func (verbatimBlockParser) Open(parent ast.Node, reader text.Reader, pc parser.Context) (ast.Node, parser.State) {
	line, seg := reader.PeekLine()
	pos := pc.BlockOffset()
	if pos < 0 || pos+2 > len(line) {
		return nil, parser.NoChildren
	}
	rest := line[pos:]
	var delim []byte
	switch {
	case bytes.HasPrefix(rest, []byte("$$")):
		delim = []byte("$$")
	case bytes.HasPrefix(rest, []byte("%%")):
		delim = []byte("%%")
	default:
		return nil, parser.NoChildren
	}
	// "%%note%% and words": a piece within a line of text, not a block that
	// takes the rest of the page.
	body := bytes.TrimRight(rest[2:], " \t\r\n")
	closed := bytes.HasSuffix(body, delim)
	if !closed && bytes.Contains(body, delim) {
		return nil, parser.NoChildren
	}
	n := &verbatimBlock{delim: delim, closed: closed} // closed: one line, "$$ x $$"
	n.Lines().Append(text.NewSegment(seg.Start+pos, seg.Stop))
	reader.AdvanceToEOL()
	return n, parser.NoChildren
}

func (verbatimBlockParser) Continue(node ast.Node, reader text.Reader, pc parser.Context) parser.State {
	n := node.(*verbatimBlock)
	line, seg := reader.PeekLine()
	if n.closed || line == nil {
		return parser.Close
	}
	n.Lines().Append(seg)
	reader.AdvanceToEOL()
	if bytes.HasSuffix(bytes.TrimRight(line, " \t\r\n"), n.delim) {
		n.closed = true
	}
	return parser.Continue | parser.NoChildren
}

func (verbatimBlockParser) Close(node ast.Node, reader text.Reader, pc parser.Context) {}
func (verbatimBlockParser) CanInterruptParagraph() bool                                { return false }
func (verbatimBlockParser) CanAcceptIndentedLine() bool                                { return false }
