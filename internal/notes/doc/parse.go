package doc

import (
	"bytes"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"

	"hearth/internal/mdtable"
)

// The reader. It turns a page's Markdown into the editor's document and,
// beside it, a source map: for every block of the document, the exact
// bytes of the file it came from. The source map is what lets a save
// keep what the editor did not change (save.go); the document alone is
// what search, links and the editor see.
//
// Blocks are whole lines. A block's span runs from the start of its first
// line to the end of its last (line ending included), and everything
// between two blocks is blank (spaces, tabs, and a quote's ">" lines).
// A line the converter does not place in any block (a footnote's text,
// anything a later goldmark keeps out of its tree) becomes a "Markdown"
// block of its own, so nothing in the file is ever outside the map.

// md is the Markdown reader: CommonMark with GitHub's tables, task lists,
// strikethrough and bare links, footnotes (read so they can be kept, not
// shown), and Hearth's syntax v2 (syntax.go). The block parsers are
// goldmark's own, each wrapped to note where its block starts.
var md = func() goldmark.Markdown {
	var blocks []util.PrioritizedValue
	for _, v := range parser.DefaultBlockParsers() {
		blocks = append(blocks, util.Prioritized(startNoter{v.Value.(parser.BlockParser)}, v.Priority))
	}
	blocks = append(blocks, util.Prioritized(startNoter{verbatimBlockParser{}}, 650))
	inlines := append(parser.DefaultInlineParsers(),
		util.Prioritized(wikiParser{}, 150),
		util.Prioritized(fieldParser{}, 155),
		util.Prioritized(pairParser{'%'}, 160),
		util.Prioritized(pairParser{'$'}, 170))
	p := parser.NewParser(parser.WithBlockParsers(blocks...), parser.WithInlineParsers(inlines...),
		parser.WithParagraphTransformers(parser.DefaultParagraphTransformers()...))
	return goldmark.New(goldmark.WithParser(p),
		goldmark.WithExtensions(mdtable.Table, extension.Strikethrough, extension.TaskList, extension.Linkify, extension.Footnote))
}()

// startKey is the attribute where startNoter puts a block's start.
var startKey = []byte("hs")

// startNoter wraps one of goldmark's block parsers to note the offset of
// the line each block opens on: goldmark keeps the content's position
// but not the fence, marker or underline lines around it.
type startNoter struct{ parser.BlockParser }

func (p startNoter) Open(parent ast.Node, r text.Reader, pc parser.Context) (ast.Node, parser.State) {
	if _, item := parent.(*ast.List); !item && p.Trigger() != nil && deeperThan(parent, maxParse) {
		return nil, parser.NoChildren
	}
	_, seg := r.PeekLine()
	n, st := p.BlockParser.Open(parent, r, pc)
	if n != nil {
		n.SetAttribute(startKey, seg.Start)
	}
	return n, st
}

// maxParse is how deep blocks are opened inside each other: well past
// maxDepth (a list is two levels, itself and its item), from where all is
// kept as source anyway. goldmark goes through every open block for each
// new one, so a line of a hundred thousand ">" took hours.
const maxParse = 4 * maxDepth

func deeperThan(n ast.Node, depth int) bool {
	for ; n != nil; n = n.Parent() {
		if depth--; depth < 0 {
			return true
		}
	}
	return false
}

// span is where a node came from: bytes [start, end) of the body, whole
// lines. Nodes made from one block of the file (a paragraph with a
// picture in it is three nodes) share one group number and one span.
type span struct {
	start, end int
	group      int
	// style is how the block was written, for a rewritten block to keep.
	style style
}

// style is how a block was written where Markdown gives a choice; a
// block rewritten in place of it is written the same way.
type style struct {
	bullet byte // '-', '*' or '+' (lists)
	delim  byte // '.' or ')' (ordered lists)
	fence  string
	setext bool
	em     byte // '*' or '_'
	strong byte
	// marker is what starts a list item's or a quote's first line, as
	// written ("- ", "1) ", "> "), and indent what starts its other lines.
	marker, indent string
	// lead is what comes before a list item's or a quote's marker on its
	// first line (the containers around it, its own indentation, a tab),
	// so a rewritten line starts where the file's did.
	lead string
	// box: a task item written with its box (a task list's other items
	// may have none).
	box bool
	// unclosed: a code block whose fence the file never closes (it runs
	// to the end): anything written after it needs the closing fence.
	unclosed bool
}

// File is a page file read: its front matter, its document, and the
// source map. It is what a save starts from (save.go).
type File struct {
	src  []byte // the whole file
	fm   frontMatter
	body []byte // src from the end of the front matter
	crlf bool
	Meta Meta
	Doc  *Node
	// spans maps the document's nodes, at every level a save aligns (the
	// top, a list's items, an item's and a quote's children), to their
	// source.
	spans map[*Node]span
	// refs are the link reference definitions, and notes the footnotes'
	// lines, so a part of the file read again alone resolves its
	// reference links and footnote marks as the whole did.
	refs  []parser.Reference
	notes []byte
	// fps are the nodes' fingerprints, as a save works them out.
	fpMu sync.Mutex
	fps  map[*Node]fp
}

// Read reads a page file.
func Read(src []byte) *File {
	f := &File{src: src, fm: readFront(src)}
	f.Meta = parseMeta(f.fm.lines)
	f.body = src[f.fm.end:]
	f.crlf = bytes.Contains(src, []byte("\r\n"))
	var r *reader
	f.Doc, f.spans, f.refs, r = readBody(f.body, true, nil)
	f.notes = r.notes
	return f
}

// Source is the file as it was read.
func (f *File) Source() []byte { return f.src }

// Parse reads a page file: its front matter and its Markdown as a
// document.
func Parse(src []byte) (Meta, *Node) {
	f := Read(src)
	return f.Meta, f.Doc
}

// ParseMarkdown reads Markdown (no front matter) into a document.
func ParseMarkdown(body []byte) *Node {
	d, _, _, _ := readBody(body, false, nil)
	return d
}

// ParsePasted reads Markdown that a person pasted into a page (no front
// matter): as ParseMarkdown, but the end of a line inside a paragraph is
// a line break, not a space. Pasted text is seldom wrapped by hand, and
// its lines are what the person saw (an address, the lines under a
// heading in a chat answer); GitHub's comments and Obsidian read typed
// text the same way. A page's own file is never read so: there the end
// of a line is CommonMark's.
func ParsePasted(body []byte) *Node {
	d, _, _, _ := readWith(body, false, nil, true)
	return d
}

// readBody parses Markdown into a document and, when mapped, its source
// map. refs are reference definitions from elsewhere in the file (a part
// read again alone).
func readBody(body []byte, mapped bool, refs []parser.Reference) (*Node, map[*Node]span, []parser.Reference, *reader) {
	return readWith(body, mapped, refs, false)
}

// readWith is readBody; breaks makes a line's end inside a paragraph a
// line break (ParsePasted).
func readWith(body []byte, mapped bool, refs []parser.Reference, breaks bool) (*Node, map[*Node]span, []parser.Reference, *reader) {
	pc := parser.NewContext()
	for _, r := range refs {
		pc.AddReference(r)
	}
	root := md.Parser().Parse(text.NewReader(body), parser.WithContext(pc))
	r := &reader{src: body, lines: lineStarts(body), mapped: mapped, breaks: breaks, footnotes: map[int][]byte{}}
	if mapped {
		r.spans = map[*Node]span{}
	}
	for c := root.LastChild(); c != nil; c = c.PreviousSibling() {
		if fl, ok := c.(*east.FootnoteList); ok {
			for fn := fl.FirstChild(); fn != nil; fn = fn.NextSibling() {
				if f, ok := fn.(*east.Footnote); ok {
					r.footnotes[f.Index] = f.Ref
					if lo, hi, ok := r.extent(f); ok {
						r.notes = append(append(r.notes, r.src[r.lines[lo]:r.lines[min(hi+1, len(r.lines)-1)]]...), '\n')
					}
				}
			}
		}
	}
	d := &Node{Type: "doc", Content: r.region(root, 0, len(r.lines)-2)}
	if r.whole && len(r.lines) > 1 {
		src := r.linesText(0, len(r.lines)-2)
		d.Content = []*Node{markdownBlock(src)}
		if mapped {
			r.spans = map[*Node]span{}
			r.mark(d.Content, 0, len(r.lines)-2, style{})
		}
	}
	if len(d.Content) == 0 {
		d.Content = []*Node{{Type: "paragraph"}}
	}
	if !utf8.Valid(body) {
		validUTF8(d)
	}
	return d, r.spans, pc.References(), r
}

// asJSON is s with U+FFFD for each byte that is not UTF-8, one for one
// as encoding/json writes it (strings.ToValidUTF8 would put one for a
// whole run, and the editor's copy would then differ).
func asJSON(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 8)
	for _, r := range s {
		b.WriteRune(r) // ranging gives utf8.RuneError for each bad byte
	}
	return b.String()
}

// validUTF8 puts U+FFFD for every byte of d's text and string attributes
// that is not UTF-8, in place (the source map keys stay). The document
// then says what the browser gets anyway (JSON carries no invalid bytes),
// so a block the editor did not touch still matches its file's block; and
// the writer writes a character the reader knows, where a stray byte
// beside "~~" or "*" stopped the reader seeing them as formatting
// (FuzzRead). The file's own bytes are kept wherever a save keeps a block.
func validUTF8(d *Node) {
	fix := func(attrs map[string]any) {
		for k, v := range attrs {
			if s, ok := v.(string); ok && !utf8.ValidString(s) {
				attrs[k] = asJSON(s)
			}
		}
	}
	Walk(d, func(n *Node) {
		if !utf8.ValidString(n.Text) {
			n.Text = asJSON(n.Text)
		}
		fix(n.Attrs)
		for _, m := range n.Marks {
			fix(m.Attrs)
		}
	})
}

// lineStarts are the offsets where each line starts, then len(b): line i
// is b[out[i]:out[i+1]].
func lineStarts(b []byte) []int {
	out := []int{0}
	for i, c := range b {
		if c == '\n' && i+1 < len(b) {
			out = append(out, i+1)
		}
	}
	if len(b) > 0 {
		out = append(out, len(b))
	}
	return out
}

// reader is one conversion: the source, its lines and the map it fills.
type reader struct {
	src    []byte
	lines  []int
	mapped bool
	// breaks: a line's end inside a paragraph reads as a line break
	// (pasted text, ParsePasted).
	breaks    bool
	spans     map[*Node]span
	group     int
	footnotes map[int][]byte
	notes     []byte
	// lossy: the text block being read holds something the document
	// cannot carry (a link inside a picture's alt text); the block is
	// then kept as its source.
	lossy bool
	// deep: inline pieces nested past maxInline were not read; the block
	// they are in is kept as its source.
	deep bool
	// whole: blocks overlap in a way the source map cannot follow; the
	// whole body is kept as one Markdown block (rare: FuzzRead).
	whole bool
	// depth is how many blocks deep the reader is (maxDepth).
	depth int
}

// maxDepth is how deep quotes and lists are read as such; deeper is kept
// as source.
const maxDepth = 32

// maxInline is how deep emphasis and links are read inside each other.
// goldmark has no limit, and reading them calls itself for each level: one
// line of a few megabytes used up the stack, which ends the whole server.
const maxInline = 100

// deepInlines: n's inline pieces are nested past maxInline. It goes
// through them without calling itself.
func deepInlines(n ast.Node) bool {
	depth := 0
	for c := n.FirstChild(); c != nil; {
		if in := c.FirstChild(); in != nil {
			if depth++; depth > maxInline {
				return true
			}
			c = in
			continue
		}
		for c.NextSibling() == nil {
			if c = c.Parent(); c == n {
				return false
			}
			depth--
		}
		c = c.NextSibling()
	}
	return false
}

// lineOf is the index of the line holding offset off.
func (r *reader) lineOf(off int) int {
	return max(0, sort.Search(len(r.lines), func(i int) bool { return r.lines[i] > off })-1)
}

// line is line i's bytes, without its line ending.
func (r *reader) line(i int) []byte {
	if i < 0 || i+1 >= len(r.lines) {
		return nil
	}
	return bytes.TrimRight(r.src[r.lines[i]:r.lines[i+1]], "\r\n")
}

// blankLine: a line holding only spaces, tabs and quote markers, which
// may sit between blocks without belonging to either.
func (r *reader) blankLine(i int) bool {
	for _, c := range r.line(i) {
		if c != ' ' && c != '\t' && c != '>' {
			return false
		}
	}
	return true
}

// emptyQuoteLine reports whether line i, from its first quote marker on,
// holds only markers and spaces: whatever stands before that marker (a
// list item's marker, indentation) belongs to the containers around the
// quote.
func (r *reader) emptyQuoteLine(i int) bool {
	l := r.line(i)
	at := bytes.IndexByte(l, '>')
	if at < 0 {
		return false
	}
	return len(bytes.Trim(l[at:], "> \t\r\n")) == 0
}

// child is one block child of a container, with its lines.
type child struct {
	n      ast.Node
	lo, hi int
}

// region converts a container's block children (the document, a quote,
// a list item) into nodes, mapping each to its lines, and turns the lines
// in [lo, hi] that no child covers and that are not blank into
// "Markdown" blocks.
func (r *reader) region(parent ast.Node, lo, hi int) []*Node {
	var kids []child
	for c := parent.FirstChild(); c != nil; c = c.NextSibling() {
		if fl, ok := c.(*east.FootnoteList); ok {
			// Footnotes: goldmark moves them to the end; each is kept as
			// a Markdown block where it stands in the file.
			for fn := fl.FirstChild(); fn != nil; fn = fn.NextSibling() {
				if a, b, ok := r.extent(fn); ok {
					kids = append(kids, child{fn, a, b})
				}
			}
			continue
		}
		if a, b, ok := r.extent(c); ok {
			kids = append(kids, child{c, a, b})
		}
	}
	sort.SliceStable(kids, func(i, j int) bool { return kids[i].lo < kids[j].lo })
	kids = r.foldFootnotes(kids)
	var out []*Node
	next := lo
	if _, quote := parent.(*ast.Blockquote); quote && lo <= hi && r.emptyQuoteLine(lo) {
		// A quote opened on a list item's line ("- >") with nothing after
		// its marker: the item's marker is not the quote's content, and
		// the line is the quote's blank first line (FuzzRead).
		next = lo + 1
	}
	for _, k := range kids {
		if k.lo < next {
			// Two of goldmark's blocks on one line (a container's first
			// child shares its line): the child is mapped by its parent.
			k.lo = next
			if _, def := k.n.(*ast.LinkReferenceDefinition); def && k.lo > k.hi {
				// A definition on a line goldmark gave to the block before
				// (a title over several lines, then another definition):
				// its text would be lost, so the page is read as source.
				r.whole = true
			}
		}
		out = append(out, r.orphans(next, k.lo-1)...)
		out = append(out, r.mapBlock(k)...)
		next = max(next, k.hi+1)
	}
	return append(out, r.orphans(next, hi)...)
}

// foldFootnotes: a footnote's definition that goldmark took out of a
// block it stood inside (a list item, a quote) leaves that block without
// it: the block and the definition become one Markdown block of the
// block's lines, so the editor shows the definition and no edit of the
// block can drop it (FuzzSave).
func (r *reader) foldFootnotes(kids []child) []child {
	isNote := func(k child) bool { _, ok := k.n.(*east.Footnote); return ok }
	within := func(a, b child) bool { return b.lo <= a.lo && a.hi <= b.hi }
	folds := map[int]bool{} // index of a block that holds a definition
	drop := map[int]bool{}  // index of a definition folded into a block
	for i, k := range kids {
		if !isNote(k) {
			continue
		}
		for j, o := range kids {
			if !isNote(o) && within(k, o) {
				folds[j], drop[i] = true, true
			}
		}
	}
	if len(drop) == 0 {
		return kids
	}
	out := make([]child, 0, len(kids))
	for i, k := range kids {
		switch {
		case drop[i]:
		case folds[i]:
			out = append(out, child{n: &sourceBlock{}, lo: k.lo, hi: k.hi})
		default:
			out = append(out, k)
		}
	}
	return out
}

// sourceBlock stands for lines kept as one Markdown block (block()'s
// default: its lines as they are).
type sourceBlock struct{ ast.BaseBlock }

// Kind is sourceBlock's own node kind.
func (*sourceBlock) Kind() ast.NodeKind { return kindSourceBlock }

// Dump is required by ast.Node.
func (b *sourceBlock) Dump(src []byte, level int) { ast.DumpHelper(b, src, level, nil, nil) }

var kindSourceBlock = ast.NewNodeKind("HearthSourceBlock")

// orphans are the non-blank lines in [lo, hi] as Markdown blocks, one per
// run of lines.
func (r *reader) orphans(lo, hi int) []*Node {
	var out []*Node
	for i := lo; i <= hi; i++ {
		if r.blankLine(i) {
			continue
		}
		j := i
		for j+1 <= hi && !r.blankLine(j+1) && !footnoteRe.Match(r.line(j+1)) {
			j++
		}
		if footnoteRe.Match(r.line(i)) {
			// A footnote nobody refers to (goldmark drops it): one block
			// with its indented paragraphs, as when it is referred to.
			for k := j + 1; k <= hi; k++ {
				l := r.line(k)
				if len(bytes.TrimSpace(l)) == 0 {
					continue
				}
				if l[0] != ' ' && l[0] != '\t' {
					break
				}
				j = k
			}
		}
		n := markdownBlock(r.linesText(i, j))
		r.mark([]*Node{n}, i, j, style{})
		out = append(out, n)
		i = j
	}
	return out
}

// footnoteRe is a footnote's first line.
var footnoteRe = regexp.MustCompile(`^ {0,3}\[\^[^\]\s]+\]:`)

// linesText is lines [lo, hi] joined by "\n", without carriage returns.
func (r *reader) linesText(lo, hi int) string {
	var b strings.Builder
	for k := lo; k <= hi; k++ {
		if k > lo {
			b.WriteByte('\n')
		}
		b.Write(r.line(k))
	}
	return b.String()
}

// mapBlock converts one child and maps the nodes it makes to its lines.
func (r *reader) mapBlock(k child) []*Node {
	if r.depth >= maxDepth && k.lo <= k.hi {
		// Containers nested deeper than any note needs (">>>>…" a
		// thousand deep took the reader 18 s): the rest is kept as its
		// source (FuzzRead).
		ns := []*Node{markdownBlock(r.linesText(k.lo, k.hi))}
		r.mark(ns, k.lo, k.hi, style{})
		return ns
	}
	r.depth++
	defer func() { r.depth-- }()
	ns, st := r.block(k.n, k.lo, k.hi)
	switch k.n.Kind() {
	case ast.KindList, ast.KindBlockquote:
		// Containers are where goldmark can take text out of a block (a
		// footnote's definition in an item, referred to or not): one
		// that does not hold every word of its lines is kept as its
		// source, so no edit can drop the text (FuzzRead).
		// Only a footnote's definition ("[^x]:") can do that, so only
		// then is it checked (checking every list cost half again the
		// time of reading a long page).
		if k.lo <= k.hi && bytes.Contains(r.src[r.lines[k.lo]:r.lines[min(k.hi+1, len(r.lines)-1)]], []byte("]:")) && footnoteDefRe.Match(r.src[r.lines[k.lo]:r.lines[min(k.hi+1, len(r.lines)-1)]]) {
			if src := r.linesText(k.lo, k.hi); !holdsWords(&Node{Type: "doc", Content: ns}, src) {
				ns, st = []*Node{markdownBlock(src)}, style{}
			}
		}
	}
	r.mark(ns, k.lo, k.hi, st)
	return ns
}

// mark records that nodes came from lines [lo, hi], as one group.
func (r *reader) mark(ns []*Node, lo, hi int, st style) {
	if !r.mapped || len(ns) == 0 || lo > hi {
		// No lines of its own (two of goldmark's blocks over one line,
		// the other one mapped): left unmapped, so a save writes it anew
		// and reads it back rather than copy bytes it does not own
		// (FuzzSave: a table under a setext heading crashed the save).
		return
	}
	r.group++
	sp := span{start: r.lines[lo], end: r.lines[min(hi+1, len(r.lines)-1)], group: r.group, style: st}
	for _, n := range ns {
		r.spans[n] = sp
	}
}

// extent is the lines a block covers: from the line it opened on (or its
// first content line) to its last content line, with the lines goldmark
// does not keep (a closing fence, a table's delimiter row, a quote's
// trailing ">" lines) added.
func (r *reader) extent(n ast.Node) (lo, hi int, ok bool) {
	lo, hi = len(r.lines), -1
	cover := func(off int) {
		l := r.lineOf(off)
		lo, hi = min(lo, l), max(hi, l)
	}
	if v, ok := n.Attribute(startKey); ok && n.Kind() != ast.KindParagraph {
		// A paragraph's opening line can be a link reference definition
		// goldmark took out of it (a node of its own); a setext heading's
		// is its underline.
		cover(v.(int))
	}
	if n.Type() == ast.TypeBlock {
		ls := n.Lines()
		if k := ls.Len(); k > 0 {
			first, last := ls.At(0), ls.At(k-1)
			cover(first.Start)
			cover(max(last.Stop-1, last.Start))
		}
		if h, ok := n.(*ast.HTMLBlock); ok && h.HasClosure() {
			cover(h.ClosureLine.Start)
		}
		if fc, ok := n.(*ast.FencedCodeBlock); ok {
			if fc.Info != nil {
				cover(fc.Info.Segment.Start)
			}
			// The closing fence, which goldmark reads but does not keep.
			if hi >= 0 && r.closesFence(fc, hi+1) {
				hi++
			}
		}
		if _, ok := n.(*east.Table); ok {
			// A table's rows are one line each, the delimiter row second:
			// its lines follow from any one row's, so its cells need not
			// all be read (a row of empty cells has no position).
			var rows []ast.Node
			for row := n.FirstChild(); row != nil; row = row.NextSibling() {
				rows = append(rows, row)
			}
			lineOfRow := func(k int) int { // the file line of row k, from row k's cells
				for c := rows[k].FirstChild(); c != nil; c = c.NextSibling() {
					if ls := c.Lines(); ls.Len() > 0 {
						return r.lineOf(ls.At(0).Start)
					}
				}
				return -1
			}
			found := false
			for k := range rows {
				if l := lineOfRow(k); l >= 0 {
					first := l - k
					if k > 0 {
						first-- // the delimiter row
					}
					cover(r.lines[max(first, 0)])
					cover(r.lines[min(first+len(rows), len(r.lines)-2)])
					found = true
					break
				}
			}
			p := n.Pos()
			if len(rows) > 0 && rows[0].Pos() >= 0 {
				p = rows[0].Pos() // the table's own can be the paragraph's it came from
			}
			if !found && p >= 0 && p < len(r.src) {
				// No cell has a position (a header of empty cells, no
				// body: "|" then "|-"): the header row's position gives
				// the first line, the delimiter row the next (FuzzRead).
				l := r.lineOf(p)
				cover(r.lines[l])
				cover(r.lines[min(l+len(rows), len(r.lines)-2)])
			}
		} else {
			for g := n.FirstChild(); g != nil; g = g.NextSibling() {
				if glo, ghi, ok := r.extent(g); ok {
					lo, hi = min(lo, glo), max(hi, ghi)
				}
			}
		}
	}
	if hi >= 0 && n.Kind() == ast.KindBlockquote {
		// A quote ends with its last content line; quote markers alone on
		// the lines just after it are still its own, but only lines with
		// at least its own markers: "> > a" then ">" leaves the inner
		// quote and is the outer one's blank line.
		l := r.line(lo)
		depth := bytes.Count(l[:len(l)-len(bytes.TrimLeft(l, "> \t"))], []byte(">"))
		for hi+2 < len(r.lines) && quoteOnly(r.line(hi+1)) && bytes.Count(r.line(hi+1), []byte(">")) >= depth {
			hi++
		}
	}
	return lo, hi, hi >= 0
}

// quoteOnly: a line of quote markers alone ("> >", ">").
func quoteOnly(l []byte) bool {
	t := bytes.TrimSpace(l)
	return len(t) > 0 && len(bytes.Trim(t, "> \t")) == 0
}

// closesFence reports whether line i is the closing fence of fc: after
// any container markers, a run of the opening fence's character at least
// as long, then nothing.
func (r *reader) closesFence(fc *ast.FencedCodeBlock, i int) bool {
	v, ok := fc.Attribute(startKey)
	if !ok || i+1 >= len(r.lines) {
		return false
	}
	char, n := fenceAt(r.src, v.(int))
	if n < 3 {
		return false
	}
	t := bytes.TrimRight(bytes.TrimLeft(r.line(i), " \t>"), " \t")
	if len(t) < n {
		return false
	}
	for _, c := range t {
		if c != char {
			return false
		}
	}
	return true
}

// fenceAt is the fence character and length at off (after indentation).
func fenceAt(src []byte, off int) (byte, int) {
	for off < len(src) && (src[off] == ' ' || src[off] == '\t') {
		off++
	}
	if off >= len(src) || (src[off] != '`' && src[off] != '~') {
		return 0, 0
	}
	c, n := src[off], 0
	for off+n < len(src) && src[off+n] == c {
		n++
	}
	return c, n
}

// block converts one block node; lo and hi are its lines.
func (r *reader) block(n ast.Node, lo, hi int) ([]*Node, style) {
	st := style{}
	r.deep = false
	switch n := n.(type) {
	case *ast.Paragraph, *ast.TextBlock:
		r.lossy = false
		ns := r.paragraph(n, &st)
		if r.deep {
			return []*Node{markdownBlock(r.ownText(n, lo, hi))}, style{}
		}
		if r.lossy && lo <= hi {
			// Something in it the editor cannot hold (FuzzRead): its
			// lines as they are, so no edit drops it.
			return []*Node{markdownBlock(r.linesText(lo, hi))}, style{}
		}
		return ns, st
	case *ast.Heading:
		if v, ok := n.Attribute(startKey); ok && n.Lines().Len() > 0 && r.lineOf(v.(int)) != r.lineOf(n.Lines().At(0).Start) {
			st.setext = true
		}
		r.lossy = false
		in := r.inlines(n, &st)
		if r.deep || r.lossy {
			return []*Node{markdownBlock(strings.Repeat("#", n.Level) + " " + strings.ReplaceAll(r.ownText(n, lo, hi), "\n", " "))}, style{}
		}
		return []*Node{{Type: "heading", Attrs: map[string]any{"level": float64(n.Level)}, Content: in}}, st
	case *ast.ThematicBreak:
		return []*Node{{Type: "horizontalRule"}}, st
	case *ast.FencedCodeBlock:
		lang := ""
		if n.Info != nil {
			// The whole info string ("js title=x"): only its first word
			// is the language, but an edit must not drop the rest
			// (FuzzRead). White space alone ("\f") is none.
			lang = strings.TrimSpace(string(n.Info.Value(r.src)))
		}
		if v, ok := n.Attribute(startKey); ok && n.Info == nil {
			// A fence that ends the file with no line ending: goldmark
			// keeps no info string, so the language is read from the line
			// (FuzzRead: "```0" lost its "0").
			c, _ := fenceAt(r.src, v.(int))
			rest := r.src[v.(int):]
			if i := bytes.IndexByte(rest, '\n'); i >= 0 {
				rest = rest[:i]
			}
			rest = bytes.TrimLeft(bytes.TrimLeft(rest, " \t"), string(c))
			lang = strings.TrimSpace(string(rest))
		}
		if v, ok := n.Attribute(startKey); ok {
			c, k := fenceAt(r.src, v.(int))
			st.fence = strings.Repeat(string(c), k)
			st.unclosed = !r.closesFence(n, hi)
		}
		return []*Node{codeBlock(lang, r.lineText(n))}, st
	case *ast.CodeBlock:
		return []*Node{codeBlock("", r.lineText(n))}, st
	case *ast.Blockquote:
		c := r.region(n, lo, hi)
		if len(c) == 0 {
			c = []*Node{{Type: "paragraph"}}
		}
		st.marker = r.marker(n)
		st.indent = st.marker
		st.lead = r.lead(n)
		return []*Node{{Type: "blockquote", Content: c}}, st
	case *ast.List:
		return r.list(n, lo, hi)
	case *ast.HTMLBlock:
		var b strings.Builder
		b.WriteString(r.lineText(n))
		if n.HasClosure() {
			b.WriteString(strings.ReplaceAll(string(n.ClosureLine.Value(r.src)), "\r\n", "\n"))
		}
		t := strings.TrimRight(b.String(), "\r\n")
		if brRe.MatchString(t) {
			// The editor's empty line, written as <br> (render.go).
			return []*Node{{Type: "paragraph"}}, st
		}
		// Raw HTML is kept as its source, never drawn.
		return []*Node{markdownBlock(t)}, st
	case *east.Table:
		r.lossy = false
		t := r.table(n)
		if r.deep || r.lossy {
			return []*Node{markdownBlock(r.linesText(lo, hi))}, style{}
		}
		if r.morePipes(lo, hi) && !holdsWords(t, r.linesText(lo, hi)) {
			// A row with more cells than the header (a "|" in code
			// splits a cell): GitHub's tables drop the extra cells, so the
			// editor could not show them and an edit would drop them. The
			// table is kept as its source (FuzzRead's word check).
			return []*Node{markdownBlock(r.linesText(lo, hi))}, st
		}
		return []*Node{t}, st
	}
	// Anything else (a link reference definition, a $$ block, a %%
	// comment, a kind goldmark adds later): kept as its source.
	return []*Node{markdownBlock(r.ownText(n, lo, hi))}, st
}

// ownText is a block's source for a Markdown block: its content lines
// when goldmark kept them (without a container's markers), else its
// lines as they are.
func (r *reader) ownText(n ast.Node, lo, hi int) string {
	if n.Lines().Len() > 0 {
		if _, ok := n.(*ast.LinkReferenceDefinition); !ok {
			return strings.TrimRight(r.lineText(n), "\n")
		}
	}
	return r.linesText(lo, hi)
}

// markdownBlock is a block the editor shows as its Markdown source.
func markdownBlock(src string) *Node {
	n := &Node{Type: "markdown"}
	if src != "" {
		n.Content = []*Node{{Type: "text", Text: src}}
	}
	return n
}

func codeBlock(lang, body string) *Node {
	body = strings.TrimSuffix(body, "\n")
	n := &Node{Type: "codeBlock", Attrs: map[string]any{"language": nil}}
	if lang != "" {
		n.Attrs["language"] = lang
	}
	if body != "" {
		n.Content = []*Node{{Type: "text", Text: body}}
	}
	return n
}

// lineText is a leaf block's content lines, joined, without carriage
// returns.
func (r *reader) lineText(n ast.Node) string {
	var b bytes.Buffer
	l := n.Lines()
	for i := 0; i < l.Len(); i++ {
		s := l.At(i)
		b.Write(s.Value(r.src))
	}
	return strings.ReplaceAll(b.String(), "\r\n", "\n")
}

// paragraph is a paragraph's inlines, with images (and ink, sketches,
// lone resource links) taken out as blocks of their own: the editor's
// pictures are blocks.
func (r *reader) paragraph(n ast.Node, st *style) []*Node {
	in := r.sourcePieces(n, r.inlines(n, st))
	if src, ok := onlySource(in); ok {
		// A line of raw HTML only, which goldmark took for a paragraph
		// (a tag after a vertical tab): written as it stands it would be
		// an HTML block, so it is one, kept as its source (FuzzRead).
		root := md.Parser().Parse(text.NewReader([]byte(src)))
		if c := root.FirstChild(); c != nil && c.NextSibling() == nil && c.Kind() == ast.KindHTMLBlock {
			return []*Node{markdownBlock(src)}
		}
	}
	// A paragraph that is one link into the page's resources is a file.
	if len(in) > 0 {
		if href, label, ok := loneLink(in); ok && IsLocal(href) && strings.Contains(href, ResourceDir+"/") {
			return []*Node{{Type: "attachment", Attrs: map[string]any{"src": href, "name": label}}}
		}
	}
	var out []*Node
	var cur []*Node
	split := false
	for _, x := range in {
		split = split || x.Type == "image" || x.Type == "ink" || x.Type == "sketch"
	}
	flush := func() {
		// Trim the spaces left around a picture taken out (spaces with a
		// mark are the person's own: "` `", a link "[ ](x)" are kept).
		blank := func(x *Node) bool {
			return x.Type == "text" && strings.TrimSpace(x.Text) == "" && len(x.Marks) == 0
		}
		for len(cur) > 0 && blank(cur[0]) {
			cur = cur[1:]
		}
		for len(cur) > 0 && (cur[len(cur)-1].Type == "hardBreak" || blank(cur[len(cur)-1])) {
			cur = cur[:len(cur)-1]
		}
		if len(out) > 0 && len(cur) > 0 && cur[0].Type == "text" {
			// Text after a picture: the space between them goes.
			// Spaces alone here have a mark and stay: a text with
			// nothing in it is one the editor cannot open.
			if t := strings.TrimLeft(cur[0].Text, " "); t != "" {
				c := *cur[0]
				c.Text = t
				cur[0] = &c
			}
		}
		if href, label, ok := loneLink(cur); ok && split && IsLocal(href) && strings.Contains(href, ResourceDir+"/") {
			// A file link left alone beside a picture is a file, as it
			// reads once the two are written as blocks of their own.
			out = append(out, &Node{Type: "attachment", Attrs: map[string]any{"src": href, "name": label}})
		} else if len(cur) > 0 {
			out = append(out, &Node{Type: "paragraph", Content: cur})
		}
		cur = nil
	}
	for _, x := range in {
		if x.Type == "image" || x.Type == "ink" || x.Type == "sketch" {
			flush()
			out = append(out, x)
			continue
		}
		cur = append(cur, x)
	}
	flush()
	if len(out) == 0 {
		out = []*Node{{Type: "paragraph"}}
	}
	return out
}

// calloutRe and blockIDRe find two pieces of Obsidian syntax that are
// plain text to goldmark: a callout's marker at the start of a quote
// ("[!note]", "[!tip]-") and a block id at the end of a paragraph
// (" ^a1b2").
var (
	calloutRe = regexp.MustCompile(`^\[![A-Za-z][A-Za-z0-9-]*\][+-]?`)
	blockIDRe = regexp.MustCompile(`[ \t]\^([A-Za-z0-9-]+)$`)
)

// sourcePieces turns the callout marker and the block id of a paragraph,
// where the file has them written as such, into source chips, so that
// rewriting the paragraph never escapes them into text.
func (r *reader) sourcePieces(n ast.Node, in []*Node) []*Node {
	ls := n.Lines()
	if len(in) == 0 || ls.Len() == 0 {
		return in
	}
	firstSeg := ls.At(0)
	first := firstSeg.Value(r.src)
	if _, inQuote := n.Parent().(*ast.Blockquote); inQuote && len(first) > 1 && first[0] == '[' && first[1] == '!' && n.PreviousSibling() == nil && in[0].Type == "text" && len(in[0].Marks) == 0 {
		if m := calloutRe.Find(first); m != nil && strings.HasPrefix(in[0].Text, string(m)) {
			rest := in[0].Text[len(m):]
			out := []*Node{chip(string(m), nil)}
			if rest != "" {
				out = append(out, &Node{Type: "text", Text: rest})
			}
			in = append(out, in[1:]...)
		}
	}
	lastSeg := ls.At(ls.Len() - 1)
	last := bytes.TrimRight(lastSeg.Value(r.src), " \t\r\n")
	if bytes.IndexByte(last, '^') < 0 {
		return in
	}
	if m := blockIDRe.FindSubmatch(last); m != nil {
		t := in[len(in)-1]
		id := "^" + string(m[1])
		if t.Type == "text" && len(t.Marks) == 0 && strings.HasSuffix(t.Text, id) && t.Text != id {
			in[len(in)-1] = &Node{Type: "text", Text: strings.TrimSuffix(t.Text, id)}
			in = append(in, chip(id, nil))
		}
	}
	return in
}

// loneLink reports whether inlines are a single link (one or more text
// nodes all carrying the same link mark).
func loneLink(in []*Node) (href, label string, ok bool) {
	var b strings.Builder
	for _, x := range in {
		if x.Type != "text" {
			return "", "", false
		}
		h := ""
		for _, m := range x.Marks {
			if m.Type == "link" {
				h, _ = m.Attrs["href"].(string)
			}
		}
		if h == "" || (href != "" && h != href) {
			return "", "", false
		}
		href = h
		b.WriteString(x.Text)
	}
	return href, b.String(), href != ""
}

// list converts a list: its items are mapped one by one, and each item's
// children too, so a save can keep every item it did not change.
func (r *reader) list(l *ast.List, lo, hi int) ([]*Node, style) {
	// A task list is a bullet list whose first item has a box (the
	// editor's task lists are bullet lists; a numbered one with boxes
	// keeps them as source chips).
	task := false
	if first := l.FirstChild(); first != nil && !l.IsOrdered() {
		task = checkbox(first) != nil
	}
	out := &Node{Type: "bulletList"}
	item := "listItem"
	st := style{bullet: l.Marker}
	switch {
	case task:
		out.Type, item = "taskList", "taskItem"
	case l.IsOrdered():
		out.Type = "orderedList"
		out.Attrs = map[string]any{"start": float64(l.Start)}
		st = style{delim: l.Marker}
	}
	var kids []child
	for it := l.FirstChild(); it != nil; it = it.NextSibling() {
		if a, b, ok := r.extent(it); ok {
			kids = append(kids, child{it, a, b})
		}
	}
	for i, k := range kids {
		// An item ends where the next begins, less the blank lines between.
		end := hi
		if i+1 < len(kids) {
			end = kids[i+1].lo - 1
		}
		for end > k.hi && r.blankLine(end) {
			end--
		}
		it := k.n
		// An item's first line is its marker and, usually, the start of
		// its text; when the text starts on the next line (or there is
		// none), the marker alone is not a block of its own.
		from := k.lo + 1
		if c := it.FirstChild(); c != nil {
			if clo, _, ok := r.extent(c); ok && clo == k.lo {
				from = k.lo
			}
		}
		li := &Node{Type: item, Content: r.region(it, from, end)}
		if task {
			cb := checkbox(it)
			li.Attrs = map[string]any{"checked": cb != nil && cb.IsChecked}
		}
		if len(li.Content) == 0 || li.Content[0].Type != "paragraph" {
			// A list item starts with a paragraph in the editor (this one
			// is not in the file: it has no source).
			li.Content = append([]*Node{{Type: "paragraph"}}, li.Content...)
		}
		m := r.marker(it)
		r.mark([]*Node{li}, k.lo, end, style{marker: m, indent: r.itemIndent(k.lo, end, m), lead: r.lead(it), box: task && checkbox(it) != nil})
		out.Content = append(out.Content, li)
	}
	return []*Node{out}, st
}

// marker is the text between a container's start and its first child's
// on the container's first line ("- ", "12. ", "> "): what a rewritten
// first child is written after. "" when it cannot be told.
func (r *reader) marker(n ast.Node) string {
	v, ok := n.Attribute(startKey)
	if !ok {
		return ""
	}
	start := v.(int)
	// Indentation before the marker belongs to the container around.
	for start < len(r.src) && (r.src[start] == ' ' || r.src[start] == '\t') {
		start++
	}
	eol := bytes.IndexByte(r.src[start:], '\n')
	if eol < 0 {
		eol = len(r.src) - start
	}
	end := start + eol
	if c := n.FirstChild(); c != nil {
		// Where the first child starts: noted when it opened, else its
		// first line (a tight list's text, which goldmark turns from a
		// paragraph into a text block after parsing).
		cs := -1
		if cv, ok := c.Attribute(startKey); ok {
			cs = cv.(int)
		} else if c.Type() == ast.TypeBlock && c.Lines().Len() > 0 {
			cs = c.Lines().At(0).Start
		}
		if cs >= start && cs <= end {
			return string(r.src[start:cs])
		}
	}
	// The first child starts on a later line ("-" alone, its text below).
	return strings.TrimRight(string(r.src[start:end]), " \t\r") + " "
}

// lead is the bytes of n's first line before n starts (its marker).
func (r *reader) lead(n ast.Node) string {
	v, ok := n.Attribute(startKey)
	if !ok {
		return ""
	}
	start := v.(int)
	ls := r.lines[r.lineOf(start)]
	return string(r.src[ls:start])
}

// itemIndent is what starts a list item's other lines as the file has
// it, relative to the item's own first line (a tab, where an outliner
// indents with tabs), or its marker made spaces when no line says.
func (r *reader) itemIndent(lo, hi int, marker string) string {
	ws := func(l []byte) string { return string(l[:len(l)-len(bytes.TrimLeft(l, " \t"))]) }
	first := ws(r.line(lo))
	for i := lo + 1; i <= hi; i++ {
		if r.blankLine(i) {
			continue
		}
		if w := ws(r.line(i)); strings.HasPrefix(w, first) && len(w) > len(first) {
			return w[len(first):]
		}
		break
	}
	return indentOf(marker)
}

// indentOf is what starts an item's other lines: its marker with every
// character but a tab made a space, so the text lines up the same.
func indentOf(marker string) string {
	b := []byte(marker)
	for i, c := range b {
		if c != '\t' {
			b[i] = ' '
		}
	}
	return string(b)
}

// shownBox: the box at the start of block n is drawn by the editor (n
// is the first paragraph of an item of a task list as list() reads it);
// any other box is kept as its source.
func shownBox(n ast.Node) bool {
	it, ok := n.Parent().(*ast.ListItem)
	if !ok || it.FirstChild() != n {
		return false
	}
	l, ok := it.Parent().(*ast.List)
	return ok && !l.IsOrdered() && l.FirstChild() != nil && checkbox(l.FirstChild()) != nil && checkbox(it) != nil
}

// checkbox is a list item's task box, if it has one.
func checkbox(item ast.Node) *east.TaskCheckBox {
	tb := item.FirstChild()
	// Only a paragraph starts with a box the editor can show ("- [x]"
	// over a setext underline is a heading in a list).
	if tb == nil || tb.Kind() != ast.KindParagraph && tb.Kind() != ast.KindTextBlock {
		return nil
	}
	if cb, ok := tb.FirstChild().(*east.TaskCheckBox); ok {
		return cb
	}
	return nil
}

func (r *reader) table(t *east.Table) *Node {
	out := &Node{Type: "table"}
	st := style{}
	for row := t.FirstChild(); row != nil; row = row.NextSibling() {
		cellType := "tableCell"
		if _, ok := row.(*east.TableHeader); ok {
			cellType = "tableHeader"
		}
		rn := &Node{Type: "tableRow"}
		for c := row.FirstChild(); c != nil; c = c.NextSibling() {
			para := &Node{Type: "paragraph", Content: r.inlines(c, &st)}
			attrs := map[string]any{"colspan": float64(1), "rowspan": float64(1), "colwidth": nil}
			// Every cell carries its column's alignment, as the editor's
			// cells do (its align attribute); none is left out.
			if tc, ok := c.(*east.TableCell); ok && tc.Alignment != east.AlignNone {
				attrs["align"] = tc.Alignment.String()
			}
			rn.Content = append(rn.Content, &Node{Type: cellType, Attrs: attrs, Content: []*Node{para}})
		}
		out.Content = append(out.Content, rn)
	}
	return out
}

// inlines converts a block's inline children, carrying marks down. Nested
// too deep they are not read: r.deep then says to keep the block's source.
func (r *reader) inlines(n ast.Node, st *style) []*Node {
	if deepInlines(n) {
		r.deep = true
		return nil
	}
	is := &inlineState{st: st, in: n.Kind()}
	r.inline(n, nil, is)
	// Tags left open over nothing (from the first such one on, all are):
	// kept as their source, in order, none formatting the others (dropped,
	// the line could read as something else: "<a><mark>" alone would be
	// an HTML block).
	for k, h := range is.html {
		if h.at != len(is.out) {
			continue
		}
		rest := is.html[k:]
		for _, t := range rest {
			marks := t.marks
			for _, o := range rest {
				marks = withoutMark(marks, o.mark)
			}
			is.out = append(is.out, chip(t.raw, marks))
		}
		break
	}
	return mergeText(is.out)
}

type inlineState struct {
	out []*Node
	// html holds marks opened by raw tags (<u>, <mark>, <b>...), with
	// the tag as written and where the output stood when it opened.
	html []openTag
	st   *style
	// in is the kind of block the line is: a heading and a table's cell
	// hold no blocks, so a picture there is a chip.
	in ast.NodeKind
}

// openTag is a raw formatting tag still open: a tag that ends up over no
// content is kept as its source, so nothing in the line is lost.
type openTag struct {
	mark, raw string
	at        int
	marks     []Mark
}

var (
	tagRe = regexp.MustCompile(`(?i)^<\s*(/?)\s*(u|mark|ins|br|b|strong|i|em|s|del)\s*/?\s*>$`)
	brRe  = regexp.MustCompile(`(?i)^\s*<br\s*/?>\s*$`)
)

// withoutMark is marks with none of type t.
func withoutMark(marks []Mark, t string) []Mark {
	var out []Mark
	for _, x := range marks {
		if x.Type != t {
			out = append(out, x)
		}
	}
	return out
}

func withMark(marks []Mark, m Mark) []Mark {
	out := make([]Mark, 0, len(marks)+1)
	for _, x := range marks {
		if x.Type != m.Type {
			out = append(out, x)
		}
	}
	return append(out, m)
}

// chip is an inline piece shown as its source.
func chip(src string, marks []Mark) *Node {
	n := &Node{Type: "markdownInline", Attrs: map[string]any{"source": src}}
	if len(marks) > 0 {
		n.Marks = sortMarks(marks)
	}
	return n
}

func (r *reader) inline(n ast.Node, marks []Mark, st *inlineState) {
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		cur := marks
		for _, h := range st.html {
			cur = withMark(cur, Mark{Type: h.mark})
		}
		switch c := c.(type) {
		case *ast.Text:
			t := c.Segment.Value(r.src)
			if !c.IsRaw() {
				t = unescape(t)
			}
			st.text(string(t), cur)
			if c.HardLineBreak() || (c.SoftLineBreak() && r.breaks) {
				st.out = append(st.out, &Node{Type: "hardBreak"})
			} else if c.SoftLineBreak() {
				st.text(" ", cur)
			}
		case *ast.String:
			st.text(string(c.Value), cur)
		case *ast.CodeSpan:
			var b strings.Builder
			for t := c.FirstChild(); t != nil; t = t.NextSibling() {
				if tx, ok := t.(*ast.Text); ok {
					b.Write(tx.Segment.Value(r.src))
				} else if s, ok := t.(*ast.String); ok {
					b.Write(s.Value)
				}
			}
			// A line ending inside a code span reads as a space
			// (CommonMark 6.1); goldmark keeps it in the segments.
			code := b.String()
			if strings.IndexByte(code, '\n') >= 0 {
				code = strings.ReplaceAll(strings.ReplaceAll(code, "\r\n", " "), "\n", " ")
			}
			st.text(code, withMark(cur, Mark{Type: "code"}))
		case *ast.Emphasis:
			kind := "italic"
			if c.Level >= 2 {
				kind = "bold"
			}
			if d := r.delimiter(c); d != 0 && st.st != nil {
				if kind == "bold" && st.st.strong == 0 {
					st.st.strong = d
				} else if kind == "italic" && st.st.em == 0 {
					st.st.em = d
				}
			}
			r.inline(c, withMark(marks, Mark{Type: kind}), st)
		case *east.Strikethrough:
			r.inline(c, withMark(marks, Mark{Type: "strike"}), st)
		case *ast.Link:
			if img, ok := c.FirstChild().(*ast.Image); ok && c.ChildCount() == 1 {
				if !plainOnly(img) {
					r.lossy = true // alt text with markup: the chip would drop it
				}
				// A linked picture (a badge): the editor's pictures are
				// blocks with no link, so it is kept as its source.
				st.out = append(st.out, chip("["+image(plain(img, r.src), string(img.Destination), string(img.Title))+"]("+dest(string(c.Destination))+")", cur))
				continue
			}
			if c.ChildCount() > 1 {
				for k := c.FirstChild(); k != nil; k = k.NextSibling() {
					if _, ok := k.(*ast.Image); ok {
						// Pictures among a link's text (a lone one is a
						// badge, kept as a chip above): the link would be
						// lost, so the paragraph is kept as its source.
						r.lossy = true
					}
				}
			}
			_ = ast.Walk(c, func(k ast.Node, entering bool) (ast.WalkStatus, error) {
				if _, ok := k.(*ast.AutoLink); ok && entering {
					// A link in a link's text: one href would be lost.
					r.lossy = true
				}
				return ast.WalkContinue, nil
			})
			if c.ChildCount() == 0 && c.Reference != nil {
				// "[][label]": no text to find its source by, so the
				// paragraph is kept as its source (FuzzRead).
				r.lossy = true
			}
			if c.ChildCount() == 0 {
				// A link with no text ("[](x)") has nothing for the editor
				// to show: kept as its source, not dropped (FuzzRead).
				src := "[]("
				if len(c.Destination) > 0 {
					src += dest(string(c.Destination))
				}
				if len(c.Title) > 0 {
					src += titled(string(c.Title))
				}
				st.out = append(st.out, chip(src+")", cur))
				continue
			}
			if len(c.Title) > 0 && c.Reference == nil {
				// A link with a title: the editor's links have none, so it
				// is kept as its source rather than lose the title on the
				// block's next edit (FuzzRead's word check).
				if src, ok := r.linkSource(c); ok {
					st.out = append(st.out, chip(src+"("+dest(string(c.Destination))+titled(string(c.Title))+")", cur))
					continue
				}
			}
			if c.Reference != nil {
				if src, ok := r.linkSource(c); ok {
					st.out = append(st.out, chip(src, cur))
					continue
				}
			}
			r.inline(c, withMark(marks, Mark{Type: "link", Attrs: map[string]any{"href": string(c.Destination)}}), st)
		case *wikiNode:
			if c.Embed {
				st.out = append(st.out, chip(string(c.Source), cur))
				continue
			}
			label := string(unescapeWiki(c.Raw))
			if c.HasAlias {
				label = string(c.Alias)
			}
			if strings.TrimSpace(label) == "" {
				// No text to show ("[[Page|]]"): kept as its source, or
				// the link would vanish from the editor and an edit would
				// drop it (FuzzRead).
				st.out = append(st.out, chip(string(c.Source), cur))
				continue
			}
			st.text(label, withMark(cur, Mark{Type: "link", Attrs: map[string]any{"href": WikiScheme + string(c.Raw)}}))
		case *verbatimNode:
			st.out = append(st.out, chip(strings.ReplaceAll(string(c.Source), "\r\n", "\n"), cur))
		case *east.FootnoteLink:
			src := "[^" + string(r.footnotes[c.Index]) + "]"
			if !bytes.Contains(r.blockText(c), []byte(src)) {
				// goldmark found a reference where the line has none as
				// written ("!0^1]" read as "!" and [^1]): the paragraph is
				// kept as its source (FuzzRead).
				r.lossy = true
			}
			st.out = append(st.out, chip(src, cur))
		case *ast.AutoLink:
			url := string(c.URL(r.src))
			href := url
			if c.AutoLinkType == ast.AutoLinkEmail && !strings.HasPrefix(href, "mailto:") {
				href = "mailto:" + href
			} else if c.Protocol == nil && !strings.Contains(href, "://") && !strings.HasPrefix(href, "mailto:") {
				href = "https://" + href
			}
			st.text(string(c.Label(r.src)), withMark(cur, Mark{Type: "link", Attrs: map[string]any{"href": href}}))
		case *ast.Image:
			if c.Reference != nil {
				if src, ok := r.linkSource(c); ok {
					st.out = append(st.out, chip("!"+src, cur))
					continue
				}
			}
			if !plainOnly(c) {
				r.lossy = true // alt text with a link, code, math, a picture
			}
			if st.in == ast.KindHeading || st.in == east.KindTableCell {
				// The editor's pictures are blocks: one in a heading or a
				// cell is refused by its schema, and the whole heading or
				// cell deleted as the page opens. Kept as its source.
				src := image(plain(c, r.src), string(c.Destination), string(c.Title))
				if st.in == east.KindTableCell {
					src = escapePipes(src)
				}
				st.out = append(st.out, chip(src, cur))
				continue
			}
			st.out = append(st.out, imageNode(string(c.Destination), plain(c, r.src), string(c.Title)))
		case *ast.RawHTML:
			raw := string(c.Segments.Value(r.src))
			m := tagRe.FindStringSubmatch(strings.TrimSpace(raw))
			if m == nil {
				// Other inline HTML is kept as its source.
				st.out = append(st.out, chip(strings.ReplaceAll(raw, "\r\n", "\n"), cur))
				continue
			}
			tag := strings.ToLower(m[2])
			switch {
			case tag == "br":
				st.out = append(st.out, &Node{Type: "hardBreak"})
			case m[1] == "/":
				mark := htmlMark(tag)
				open := false
				for _, h := range st.html {
					open = open || h.mark == mark
				}
				if !open {
					// A closing tag nothing opened: kept as its source.
					st.out = append(st.out, chip(strings.ReplaceAll(raw, "\r\n", "\n"), cur))
				}
				for i := len(st.html) - 1; i >= 0; i-- {
					if h := st.html[i]; h.mark == mark {
						if h.at == len(st.out) {
							// A pair over nothing ("<mark></mark>"): kept
							// as written.
							st.out = append(st.out, chip(h.raw, h.marks), chip(strings.ReplaceAll(raw, "\r\n", "\n"), h.marks))
						}
						st.html = append(st.html[:i], st.html[i+1:]...)
						break
					}
				}
			case len(st.html) >= maxInline:
				// More open at once than anyone writes: read one by one
				// against all the others, a line of them takes for ever.
				st.out = append(st.out, chip(strings.ReplaceAll(raw, "\r\n", "\n"), cur))
			default:
				st.html = append(st.html, openTag{mark: htmlMark(tag), raw: strings.ReplaceAll(raw, "\r\n", "\n"), at: len(st.out), marks: cur})
			}
		case *east.TaskCheckBox:
			// Read by list(); the editor draws its own box. In a numbered
			// list (no task list in the editor) it is kept as its source.
			if !shownBox(n) {
				box := "[ ]"
				if c.IsChecked {
					box = "[x]"
				}
				if n.Kind() == ast.KindHeading {
					// "- [x]" over a setext underline: a heading whose
					// text starts with the brackets (written as an ATX
					// heading they read as text, never as a box).
					if c.NextSibling() != nil {
						box += " " // the space the box took with it
					}
					st.text(box, cur)
				} else {
					st.out = append(st.out, chip(box, cur))
				}
			}
		default:
			r.inline(c, marks, st)
		}
	}
}

// delimiter is the character an emphasis was written with ('*' or '_').
func (r *reader) delimiter(e *ast.Emphasis) byte {
	t := firstText(e)
	if t == nil || t.Segment.Start == 0 {
		return 0
	}
	if c := r.src[t.Segment.Start-1]; c == '*' || c == '_' {
		return c
	}
	return 0
}

// firstText and lastText are a node's first and last text descendants.
func firstText(n ast.Node) *ast.Text {
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		if t, ok := c.(*ast.Text); ok {
			return t
		}
		if t := firstText(c); t != nil {
			return t
		}
	}
	return nil
}

func lastText(n ast.Node) *ast.Text {
	for c := n.LastChild(); c != nil; c = c.PreviousSibling() {
		if t, ok := c.(*ast.Text); ok {
			return t
		}
		if t := lastText(c); t != nil {
			return t
		}
	}
	return nil
}

// linkSource is a reference link's source, "[text][label]", "[text][]"
// or "[text]": from the bracket before its first text to the bracket
// after its last (and its label's brackets). ok is false when the text
// cannot be found (an empty label): the link is then read as a link.
func (r *reader) linkSource(n ast.Node) (string, bool) {
	ft, lt := firstText(n), lastText(n)
	if ft == nil || lt == nil {
		return "", false
	}
	start := ft.Segment.Start - 1
	for start >= 0 && strings.IndexByte("*_~`", r.src[start]) >= 0 {
		start--
	}
	end := lt.Segment.Stop
	for end < len(r.src) && strings.IndexByte("*_~`", r.src[end]) >= 0 {
		end++
	}
	if start < 0 || end >= len(r.src) || r.src[start] != '[' || r.src[end] != ']' {
		return "", false
	}
	end++
	if end < len(r.src) && r.src[end] == '[' {
		// A full or collapsed reference's label ("[text][label]",
		// "[text][]"): it closes before any other "[" and any blank line,
		// or there is none and the "[" is the text after a shortcut
		// reference (FuzzRead: "[this][" then a paragraph further on).
		for i := end + 1; i < len(r.src); i++ {
			c := r.src[i]
			if c == '\\' {
				i++
				continue
			}
			if c == '[' || c == '\n' && blankAfter(r.src, i+1) {
				break
			}
			if c == ']' {
				end = i + 1
				break
			}
		}
	}
	return strings.ReplaceAll(string(r.src[start:end]), "\r\n", "\n"), true
}

// onlySource is the source of inline nodes that are all unformatted
// Markdown chips starting with "<" (raw HTML), joined; blank text between
// at the ends is passed over (the paragraph drops it too).
func onlySource(in []*Node) (string, bool) {
	if len(in) == 0 {
		return "", false
	}
	var b strings.Builder
	blank := func(x *Node) bool { return x.Type == "text" && len(x.Marks) == 0 && strings.TrimSpace(x.Text) == "" }
	for len(in) > 0 && blank(in[0]) {
		in = in[1:] // the spaces a paragraph drops at its ends
	}
	for len(in) > 0 && blank(in[len(in)-1]) {
		in = in[:len(in)-1]
	}
	if len(in) == 0 {
		return "", false
	}
	for _, x := range in {
		if x.Type != "markdownInline" || len(x.Marks) > 0 {
			return "", false
		}
		b.WriteString(x.attr("source"))
	}
	src := b.String()
	return src, strings.HasPrefix(src, "<")
}

// formatTagsRe are the HTML tags the reader reads as marks or breaks.
var formatTagsRe = regexp.MustCompile(`(?i)<\s*/?\s*(u|mark|ins|br|b|strong|i|em|s|del)\s*/?\s*>`)

// morePipes reports whether a row of a table (lines lo to hi) has more
// cells than its columns, counted by unescaped "|" with the optional
// outer ones left out: only then can a row hold cells the table drops (a
// cheap test before holdsWords).
func (r *reader) morePipes(lo, hi int) bool {
	cells := func(l []byte) int {
		l = bytes.TrimSpace(l)
		n, last := 0, -1
		for i := 0; i < len(l); i++ {
			switch l[i] {
			case '\\':
				i++
			case '|':
				n, last = n+1, i
			}
		}
		if len(l) > 0 && l[0] == '|' {
			n--
		}
		if last > 0 && last == len(l)-1 {
			n--
		}
		return n + 1
	}
	head := cells(r.line(lo)) // the columns: the header's, or the delimiter row's when fewer
	if lo+1 <= hi {
		head = min(head, cells(r.line(lo+1)))
	}
	for i := lo; i <= hi; i++ {
		if cells(r.line(i)) > head {
			return true
		}
	}
	return false
}

// plainOnly: n's children are all plain text (what plain reads).
func plainOnly(n ast.Node) bool {
	for k := n.FirstChild(); k != nil; k = k.NextSibling() {
		switch k.(type) {
		case *ast.Text, *ast.String:
		default:
			return false
		}
	}
	return true
}

// blockText is the source lines of the text block an inline node is in.
func (r *reader) blockText(n ast.Node) []byte {
	for p := n.Parent(); p != nil; p = p.Parent() {
		if p.Type() == ast.TypeBlock {
			ls := p.Lines()
			if ls.Len() == 0 {
				return nil
			}
			return r.src[ls.At(0).Start:ls.At(ls.Len()-1).Stop]
		}
	}
	return nil
}

// footnoteDefRe finds a footnote's definition anywhere in some lines.
var footnoteDefRe = regexp.MustCompile(`\[\^[^\]]*\]:`)

// boxesRe and itemNumbersRe are a to-do's box and an ordered item's
// number: syntax, not text.
var (
	boxesRe       = regexp.MustCompile(`\[[ xX]\]`)
	itemNumbersRe = regexp.MustCompile(`(?m)(^|[ \t>])[0-9]{1,9}[.)]([ \t]|$)`)
)

// holdsWords reports whether every word (letters and digits) of src is
// somewhere in n's text or attributes: n shows all the text its source
// has. Used where the reader can drop text (a table's extra cells).
func holdsWords(n *Node, src string) bool {
	var b strings.Builder
	Walk(n, func(c *Node) {
		b.WriteString(c.Text)
		b.WriteByte(' ')
		for _, v := range c.Attrs {
			if s, ok := v.(string); ok {
				b.WriteString(s)
				b.WriteByte(' ')
			}
		}
		for _, m := range c.Marks {
			if h, ok := m.Attrs["href"].(string); ok {
				b.WriteString(h)
				b.WriteByte(' ')
			}
		}
	})
	all := b.String()
	// Most words are looked up; only one that is part of another is
	// searched for, which takes as long as the block is.
	words := map[string]bool{}
	eachWord(all, func(w string) bool { words[w] = true; return true })
	src = formatTagsRe.ReplaceAllString(src, " ") // tags read as marks or breaks
	src = boxesRe.ReplaceAllString(src, " ")      // to-do boxes, read as "checked"
	for {                                         // list numbers (again where markers touch: "1. 2)")
		next := itemNumbersRe.ReplaceAllString(src, "$1 ")
		if next == src {
			break
		}
		src = next
	}
	return eachWord(src, func(w string) bool {
		if !words[w] && !strings.Contains(all, w) {
			return false
		}
		words[w] = true
		return true
	})
}

// eachWord calls f for each run of letters and digits in s until it says
// no, and reports whether it never did.
func eachWord(s string, f func(w string) bool) bool {
	start := -1
	for i, ch := range s + " " {
		word := unicode.IsLetter(ch) || unicode.IsDigit(ch)
		switch {
		case word && start < 0:
			start = i
		case !word && start >= 0:
			if !f(s[start:i]) {
				return false
			}
			start = -1
		}
	}
	return true
}

// blankAfter reports whether the line starting at src[i] is blank.
func blankAfter(src []byte, i int) bool {
	for ; i < len(src) && src[i] != '\n'; i++ {
		if src[i] != ' ' && src[i] != '\t' && src[i] != '\r' {
			return false
		}
	}
	return true
}

// htmlMark is the mark an inline HTML tag stands for (the writer uses
// <b>, <i> and <s> where Markdown's delimiters would run together).
func htmlMark(tag string) string {
	switch tag {
	case "mark":
		return "highlight"
	case "b", "strong":
		return "bold"
	case "i", "em":
		return "italic"
	case "s", "del":
		return "strike"
	}
	return "underline"
}

// unescape turns Markdown's backslash escapes and character references
// into the characters they stand for, in one pass (so "\\&amp;" stays
// "&amp;").
func unescape(b []byte) []byte {
	if bytes.IndexByte(b, '\\') < 0 && bytes.IndexByte(b, '&') < 0 {
		return b
	}
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); i++ {
		c := b[i]
		if c == '\\' && i+1 < len(b) && util.IsPunct(b[i+1]) {
			out = append(out, b[i+1])
			i++
			continue
		}
		if c == '&' {
			if m := refRe.Find(b[i:]); m != nil {
				r := util.ResolveNumericReferences(util.ResolveEntityNames(m))
				out = append(out, r...)
				i += len(m) - 1
				continue
			}
		}
		out = append(out, c)
	}
	return out
}

var refRe = regexp.MustCompile(`^&(#[0-9]{1,7}|#[xX][0-9a-fA-F]{1,6}|[A-Za-z][A-Za-z0-9]{1,31});`)

// imageNode is an image, or ink or a sketch by its file's suffix.
func imageNode(src, alt, title string) *Node {
	lower := strings.ToLower(src)
	// Ink and sketches are written with their label as alt text; one
	// with other alt text (or a title) stays a picture, so no edit drops
	// it (FuzzRead's word check).
	switch {
	case strings.HasSuffix(lower, InkSuffix) && (alt == "" || alt == "Ink") && title == "":
		return &Node{Type: "ink", Attrs: map[string]any{"src": src}}
	case strings.HasSuffix(lower, SketchSuffix) && (alt == "" || alt == "Sketch") && title == "":
		return &Node{Type: "sketch", Attrs: map[string]any{"src": src}}
	}
	n := &Node{Type: "image", Attrs: map[string]any{"src": src, "alt": nil, "title": nil}}
	if alt != "" {
		n.Attrs["alt"] = alt
	}
	if title != "" {
		n.Attrs["title"] = title
	}
	return n
}

// plain is a node's text without formatting (an image's alt text).
func plain(n ast.Node, src []byte) string {
	var b strings.Builder
	_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch t := c.(type) {
		case *ast.Text:
			// As the text of a line reads (inline): escapes resolved, so
			// "![\\*]" has the alt text "*", which image() escapes again.
			v := t.Segment.Value(src)
			if !t.IsRaw() {
				v = unescape(v)
			}
			b.Write(v)
		case *ast.String:
			b.Write(t.Value)
		}
		return ast.WalkContinue, nil
	})
	return b.String()
}

func (st *inlineState) text(t string, marks []Mark) {
	if t == "" {
		return
	}
	n := &Node{Type: "text", Text: t}
	if len(marks) > 0 {
		n.Marks = sortMarks(marks)
	}
	st.out = append(st.out, n)
}

// mergeText joins neighbouring text nodes with the same marks (all of a
// run at once: a long line is thousands of pieces).
func mergeText(in []*Node) []*Node {
	var out []*Node
	for i := 0; i < len(in); {
		j := i + 1
		for in[i].Type == "text" && j < len(in) && in[j].Type == "text" && sameMarks(in[i].Marks, in[j].Marks) {
			j++
		}
		if j == i+1 {
			out = append(out, in[i])
		} else {
			var t strings.Builder
			for _, n := range in[i:j] {
				t.WriteString(n.Text)
			}
			out = append(out, &Node{Type: "text", Text: t.String(), Marks: in[j-1].Marks})
		}
		i = j
	}
	return out
}

func sameMarks(a, b []Mark) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Type != b[i].Type || markHref(a[i]) != markHref(b[i]) {
			return false
		}
	}
	return true
}

func markHref(m Mark) string {
	h, _ := m.Attrs["href"].(string)
	return h
}

// markOrder is the order marks nest in when written, outermost first;
// ProseMirror's own order for a span is the schema's, so both sides sort.
var markOrder = map[string]int{"link": 0, "bold": 1, "italic": 2, "strike": 3, "underline": 4, "highlight": 5, "code": 6}

func sortMarks(ms []Mark) []Mark {
	out := append([]Mark(nil), ms...)
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && markOrder[out[j].Type] < markOrder[out[j-1].Type]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}
