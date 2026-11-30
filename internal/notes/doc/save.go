package doc

import (
	"bytes"
	"errors"
	"strconv"
	"strings"
)

// The source-preserving save (docs/notes-v2.md, B3): a page's file
// written from the editor's document so that everything the editor did
// not change keeps its bytes.
//
//  1. The blocks of the file as read (the base) and the blocks of the new
//     document are aligned by their fingerprints (fingerprint.go), longest
//     common subsequence.
//  2. A block of the base whose nodes all match, in order and together,
//     is written as its own bytes; so is the space between two such
//     blocks, and the space beside a block written in place of the one
//     that was there.
//  3. A block that does not match is written by the writer (render.go),
//     in the style of the block it replaces when there is one (its
//     bullet, fence, underline, emphasis marks).
//  4. Inside a list, a quote or a list item that did not match as a
//     whole, the same is done one level down, item by item and child by
//     child, to any depth. A ticked box changes by its one character.
//  5. The front matter: Hearth's keys set in place, every other line as
//     it was (front.go). The byte-order mark and the line endings are the
//     file's.
//  6. Every run of rewritten blocks is read again with its kept
//     neighbours: it must read as the editor's document. If not (a
//     construct the writer cannot yet express in place), the save is
//     refused (ErrNotExact) and the file keeps its bytes: a person's file
//     is never written with something other than what the editor shows,
//     and never rewritten whole behind their back. The tests hold that
//     this never happens on the corpus, the vectors and the generated
//     pages; FuzzSave holds it to "exact or refused".
//
// Nothing here writes the file: the service does, with If-Match (P5).

// SaveOptions are what a save sets besides the document: front matter
// keys, and how link addresses are written in rewritten blocks (the
// service turns note:<id> into the page's name; nil keeps them). Rewrite
// must leave the addresses it makes as they are.
type SaveOptions struct {
	Meta    MetaChange
	Rewrite func(href string) string
}

// Saved is a save's result.
type Saved struct {
	Bytes []byte
	// Changed: the bytes differ from the file read.
	Changed bool
	// Rewritten is how many blocks (at any depth) the writer wrote.
	Rewritten int
	// Refused is ErrNotExact when a rewritten run did not read back as
	// the editor's document: Bytes are then the file's own and Changed is
	// false. The service tells the person; the tests hold it at none on
	// ordinary pages.
	Refused error
	// Doc is the document as the file now says it: the one saved, its
	// link addresses mapped (SaveOptions.Rewrite) in the blocks written
	// anew only, since kept blocks keep what they said. The index reads
	// this, so it agrees with the file without reading it again.
	Doc *Node
	// File is the saved file as read, built from the save itself (its
	// source map is where the save put each block), so the next save
	// starts from it without parsing the file again: a 5,000-block page
	// takes far longer to read than to save. nil when the save cannot
	// vouch for it (a refusal; a Markdown block written anew, whose
	// source may say anything): the file is then read again.
	File *File
	// tried is the body built before a refusal (the tests show it).
	tried []byte
}

// ErrNotExact: a save could not write the change so that the file reads
// as the editor's document; the file is left as it was. The message is
// the person's (the service passes it on).
var ErrNotExact = errors.New("this change could not be written to the page's file exactly as made, so it was not saved and the file is unchanged; undo it and try another way")

// Save writes d into the file, keeping what d did not change, or refuses
// (Saved.Refused) and keeps every byte.
func (f *File) Save(d *Node, opt SaveOptions) Saved {
	s := &saver{f: f, rewrite: opt.Rewrite, nl: "\n"}
	if f.crlf {
		s.nl = "\r\n"
	}
	body := s.body(d)
	if s.refused {
		// Nothing is written: the file keeps every byte.
		return Saved{Bytes: f.src, Doc: f.Doc, File: f, Refused: ErrNotExact, tried: s.tried}
	}
	front, frontChanged := applyFront(f.fm, f.src, opt.Meta, s.nl)
	bom := f.src[:bomLen(f.src)]
	if front == "" {
		// The body opens the file: it must not read as front matter.
		body = unfenced(bom, body)
	}
	written := s.writtenDoc(d)
	if !frontChanged && bytes.Equal(body, f.body) {
		return Saved{Bytes: f.src, Doc: written, File: f}
	}
	out := make([]byte, 0, len(bom)+len(front)+len(body))
	out = append(append(append(out, bom...), front...), body...)
	saved := Saved{Bytes: out, Changed: !bytes.Equal(out, f.src), Rewritten: s.rewritten, Doc: written}
	if !s.freshSource {
		// The next save's base is the document as the file now holds it:
		// the editor's blank paragraphs at the end, which the save did not
		// write, are not part of it (else the next save, unedited, would
		// treat the end of the file differently: FuzzSave).
		base := written
		if c := written.Content; len(c) > 0 {
			k := len(c)
			for k > 0 && blankParagraph(c[k-1]) {
				if _, ok := s.spans[c[k-1]]; ok {
					break
				}
				k--
			}
			if k < len(c) {
				base = &Node{Type: written.Type, Attrs: written.Attrs, Content: c[:k:k]}
			}
		}
		nf := &File{src: out, fm: readFront(out), crlf: f.crlf, Doc: base, spans: s.spans, refs: f.refs, notes: f.notes}
		nf.Meta = parseMeta(nf.fm.lines)
		nf.body = out[nf.fm.end:]
		saved.File = nf
	}
	return saved
}

// saver is one save in progress.
type saver struct {
	f         *File
	rewrite   func(string) string
	nl        string
	e         emitter
	rewritten int
	// refused: a rewritten run did not read back (Saved.Refused).
	refused bool
	buf     []byte
	tried   []byte
	// fresh are the new document's nodes the writer wrote (their links
	// mapped); every node not in it, nor under one, kept its bytes.
	fresh map[*Node]bool
	// freshSource: a Markdown block was written anew.
	freshSource bool
	// spans is the new file's source map, made as the save writes it;
	// group numbers its blocks.
	spans map[*Node]span
	group int
}

// put records where a new node now is in the body: bytes [start, end),
// whole lines, one block of its own (or of the group given).
func (s *saver) put(n *Node, start, end int, st style, group int) {
	if s.spans == nil {
		s.spans = map[*Node]span{}
	}
	if group == 0 {
		s.group++
		group = s.group
	}
	s.spans[n] = span{start: start, end: end, group: group, style: st}
}

// carry records the descendants of a kept node where they now are: the
// base node's mapped children, moved by delta, onto the new node's (the
// two have the same shape: they matched).
func (s *saver) carry(b, n *Node, delta int) {
	if len(b.Content) != len(n.Content) {
		return
	}
	for i, bc := range b.Content {
		if sp, ok := s.f.spans[bc]; ok {
			s.put(n.Content[i], sp.start+delta, sp.end+delta, sp.style, 0)
			s.carry(bc, n.Content[i], delta)
		}
	}
}

// begin is where the next block's bytes start (after any unfinished
// line is ended).
func (s *saver) begin() int {
	s.e.newline()
	return len(s.e.b)
}

// writtenDoc is d with link addresses mapped where the writer wrote
// anew.
func (s *saver) writtenDoc(d *Node) *Node {
	if s.rewrite == nil {
		return d
	}
	var walk func(n *Node) *Node
	walk = func(n *Node) *Node {
		var c *Node
		switch {
		case s.fresh[n]:
			c = rewritten(n, s.rewrite)
		case len(n.Content) == 0:
			return n
		default:
			cc := *n
			cc.Content = make([]*Node, len(n.Content))
			for i, k := range n.Content {
				cc.Content[i] = walk(k)
			}
			c = &cc
		}
		// The copy is where the node is in the new file's map.
		if sp, ok := s.spans[n]; ok {
			s.spans[c] = sp
		}
		return c
	}
	return walk(d)
}

// emitter builds the output: the file's own bytes, and the writer's
// lines with the markers of the containers they sit in (a quote's "> ",
// a list item's marker on its first line and its indent on the others).
type emitter struct {
	b      []byte
	nl     string
	frames []frame
	// ended is told when newline ends a line the last block left open
	// (a kept file end without a line ending): that line ending is now
	// the block's.
	ended func(from, to int)
}

// frame is one container's line prefix, whole (the containers around it
// included): first goes before its first line (an item's marker), rest
// before the others.
type frame struct {
	first, rest string
	started     bool
}

// newline ends an unfinished last line (a kept file end without one,
// with more after it).
func (e *emitter) newline() {
	if len(e.b) > 0 && e.b[len(e.b)-1] != '\n' {
		from := len(e.b)
		e.b = append(e.b, e.nl...)
		if e.ended != nil {
			e.ended(from, len(e.b))
		}
	}
}

// raw adds the file's own bytes: whole lines, prefixes and all.
func (e *emitter) raw(p []byte) {
	if len(p) == 0 {
		return
	}
	e.newline()
	e.b = append(e.b, p...)
	for i := range e.frames {
		e.frames[i].started = true
	}
}

// text adds the writer's lines, each with the containers' prefixes.
func (e *emitter) text(s string) {
	e.newline()
	for _, line := range strings.Split(s, "\n") {
		// The innermost container's prefix is the whole line's: it was
		// made from the file's own line (the reader's lead), the markers of
		// every container around included.
		pre := ""
		if k := len(e.frames) - 1; k >= 0 {
			if e.frames[k].started {
				pre = e.frames[k].rest
			} else {
				pre = e.frames[k].first
			}
			for i := range e.frames {
				e.frames[i].started = true
			}
		}
		if line == "" {
			pre = strings.TrimRight(pre, " \t")
		}
		e.b = append(e.b, pre...)
		e.b = append(e.b, line...)
		e.b = append(e.b, e.nl...)
	}
}

// body writes the document's top level, then reads each rewritten run
// again (step 6).
func (s *saver) body(d *Node) []byte {
	// The new body is about the old one's size, with about its blocks.
	s.e = emitter{nl: s.nl, b: make([]byte, 0, len(s.f.body)+len(s.f.body)/16+256)}
	s.spans = make(map[*Node]span, len(s.f.spans)+16)
	s.e.ended = func(from, to int) {
		for n, sp := range s.spans {
			if sp.end == from {
				sp.end = to
				s.spans[n] = sp
			}
		}
	}
	base := s.f.Doc.Content
	next := s.keepTail(d.Content, base)
	if len(next) == 0 && len(s.f.spans) == 0 {
		return s.f.body // nothing then, nothing now: blank lines stay
	}
	if len(base) > 0 {
		// The blank lines between the front matter and the first block.
		if sp, ok := s.f.spans[base[0]]; ok {
			s.e.raw(s.f.body[:sp.start])
		}
	}
	var runs []run
	s.region(nil, nil, base, next, regionTop, &runs)
	out := s.e.b
	for _, w := range windows(runs) {
		if w.last == len(next) {
			// The last window takes the file's end with it: lines after
			// the last block (a ">>" no block owns) can join it.
			w.to = len(out)
		}
		if !w.source && !s.readsAs(out[w.from:w.to], next[w.first:w.last]) {
			s.refused = true
			s.tried = out
			return nil
		}
	}
	if len(s.f.notes) > 0 && !s.freshSource && !s.readsAsWhole(out, next) {
		// Footnotes tie blocks far apart (a definition reads as one only
		// while something refers to it): a page with them is read again
		// whole (FuzzSave: the reference deleted, its definition became
		// text and code).
		s.refused = true
		s.tried = out
		return nil
	}
	return out
}

// readsAs reports whether Markdown reads as the given blocks (reference
// definitions from the whole file apply; link addresses are compared as
// the rewrite makes them, since kept bytes keep the old form).
// readsAsWhole: the whole body md reads as want, as the file will: its
// own footnote definitions, none added (readsAs adds them for a part).
func (s *saver) readsAsWhole(md []byte, want []*Node) bool {
	got, _, _, _ := readBody(md, false, nil)
	return SameDocument(got, &Node{Type: "doc", Content: want})
}

func (s *saver) readsAs(md []byte, want []*Node) bool {
	if len(s.f.notes) > 0 {
		// The footnotes' text, after, so footnote marks read as marks.
		md = append(append(append([]byte(nil), md...), "\n\n"...), s.f.notes...)
	}
	got, _, _, _ := readBody(md, false, s.f.refs)
	gc := got.Content
	if len(gc) == 1 && gc[0].Type == "paragraph" && len(gc[0].Content) == 0 && len(bytes.TrimSpace(md)) == 0 {
		gc = nil // nothing at all reads as one empty paragraph
	}
	if len(s.f.notes) > 0 && len(gc) >= len(want) {
		gc = gc[:len(want)]
	}
	if len(gc) != len(want) {
		return false
	}
	for i := range want {
		a, b := gc[i], want[i]
		if s.rewrite != nil {
			a, b = rewritten(a, s.rewrite), rewritten(b, s.rewrite)
		}
		if !sameMeaning(a, b) {
			return false
		}
	}
	return true
}

// rewritten is a copy of n with its links' addresses mapped.
func rewritten(n *Node, f func(string) string) *Node {
	c := *n
	if len(n.Marks) > 0 {
		c.Marks = make([]Mark, len(n.Marks))
		for i, m := range n.Marks {
			if m.Type == "link" {
				m = Mark{Type: "link", Attrs: map[string]any{"href": f(markHref(m))}}
			}
			c.Marks[i] = m
		}
	}
	if len(n.Content) > 0 {
		c.Content = make([]*Node, len(n.Content))
		for i, k := range n.Content {
			c.Content[i] = rewritten(k, f)
		}
	}
	return &c
}

// run is one top-level block in the output: its bytes, the new nodes it
// holds, and whether it is the file's own.
type run struct {
	from, to    int
	first, last int
	kept        bool
	// source: the run holds a Markdown block written as the person typed
	// its source, which reads as whatever that source says.
	source bool
}

// window is a stretch of rewritten runs with a kept neighbour each side,
// to read again.
type window struct {
	from, to, first, last int
	source                bool
}

func windows(runs []run) []window {
	var out []window
	for i := 0; i < len(runs); i++ {
		if runs[i].kept {
			continue
		}
		a, b := i, i
		for b+1 < len(runs) && !runs[b+1].kept {
			b++
		}
		if a > 0 {
			a--
		}
		if b+1 < len(runs) {
			b++
		}
		w := window{from: runs[a].from, to: runs[b].to, first: runs[a].first, last: runs[b].last}
		for _, r := range runs[a : b+1] {
			w.source = w.source || r.source
		}
		out = append(out, w)
		i = b
	}
	return out
}

// regionKind says what holds a region: separators and the space around
// its children differ.
type regionKind int

const (
	regionTop regionKind = iota
	regionQuote
	regionList
	regionItem
)

// emitted is what was last written in a region: its base index (-1 for a
// new block), whether it is the file's own bytes, and its list family
// and style, for the next separator and list marker.
type emitted struct {
	base   int
	kept   bool
	family string
	st     style
	any    bool
	// node is the new node written (its span may grow: a fence closed).
	node *Node
}

// region writes a container's children, the base's (with their spans)
// against the new document's. baseOwner and nextOwner are the container
// on each side (nil at the top). runs, at the top, collects the output's
// runs for step 6.
func (s *saver) region(baseOwner, nextOwner *Node, base, next []*Node, kind regionKind, runs *[]run) {
	fpB := s.f.fingerprints(base, &s.buf)
	fpN := fingerprints(next, &s.buf)
	match := align(fpB, fpN)
	back := make([]int, len(base))
	for i := range back {
		back[i] = -1
	}
	for j, i := range match {
		if i >= 0 {
			back[i] = j
		}
	}
	// Each base node's group, looked up once (the loops below ask often).
	groups := make([]int, len(base))
	for i, b := range base {
		if sp, ok := s.f.spans[b]; ok {
			groups[i] = sp.group
		} else {
			groups[i] = -1 - i
		}
	}
	groupOf := func(i int) int { return groups[i] }
	groupEnd := func(i int) int {
		k := i
		for k+1 < len(base) && groupOf(k+1) == groupOf(i) {
			k++
		}
		return k
	}
	// A group is kept when every node of it matched, in order, to
	// consecutive new nodes.
	kept := map[int]bool{}
	for i := 0; i < len(base); {
		g, k := groupOf(i), groupEnd(i)
		ok := g >= 0
		for x := i; x <= k && ok; x++ {
			ok = back[x] >= 0 && back[x] == back[i]+(x-i)
		}
		kept[g] = ok
		i = k + 1
	}
	keptAt := func(j int) (int, bool) {
		if j < 0 || j >= len(next) {
			return 0, false
		}
		i := match[j]
		return i, i >= 0 && kept[groupOf(i)]
	}
	// A Markdown block gone or written anew may define what others mean
	// (a reference, a footnote): the save then vouches for no map.
	for i := range base {
		if !kept[groupOf(i)] && holdsSource(base[i]) {
			s.freshSource = true
		}
	}
	sub := substitutes(match, len(base))
	tight := s.tight(baseOwner, nextOwner, kind)
	var last emitted
	for j := 0; j < len(next); j++ {
		from := len(s.e.b)
		// A kept list right after a list of its family with the same
		// marker, which it did not follow in the file (a block between was
		// deleted), would join it: it is written again with another marker.
		clash := false
		if i, ok := keptAt(j); ok && family(base[i]) != "" && last.any && last.family == family(base[i]) &&
			last.base != i-1 && sameMarker(last.st, s.f.spans[base[i]].style, family(base[i])) {
			clash = true
		}
		// A task list's first item must have its box, or the list reads as
		// a plain one: a kept item without one, now first, is written anew.
		if i, ok := keptAt(j); ok && kind == regionList && !last.any && nextOwner != nil && nextOwner.Type == "taskList" && !s.f.spans[base[i]].style.box {
			clash = true
		}
		if i, ok := keptAt(j); ok && !clash && (i == 0 || groupOf(i-1) != groupOf(i)) {
			sp := s.f.spans[base[i]]
			k := groupEnd(i)
			// Kept, but next to a kept block it did not stand beside (the
			// blocks between were deleted): the two now join, which can
			// change how they read ("  1" under a list joins the list), so
			// the join is read again like a rewritten run (FuzzSave).
			// So is a block left first by the deletion of those before it
			// (a "<A>" line that sat under a paragraph is an HTML block on
			// its own).
			joined := last.any && last.kept && last.base != i-1 || !last.any && i > 0
			s.separate(base, last, i, true, tight, base[i], kind)
			chunk := s.f.body[sp.start:sp.end]
			if kind == regionList && !last.any {
				chunk = renumber(chunk, baseOwner, nextOwner)
			}
			start := s.begin()
			s.e.raw(chunk)
			s.group++
			g := s.group
			for x := i; x <= k; x++ {
				s.put(next[j+x-i], start, len(s.e.b), sp.style, g)
				// A renumbered item's number changed its length: its
				// children's places are not carried (they are read again
				// the next time).
				if len(chunk) == sp.end-sp.start {
					s.carry(base[x], next[j+x-i], start-sp.start)
				}
			}
			last = emitted{base: k, kept: true, family: family(base[k]), st: sp.style, any: true, node: next[j+k-i]}
			end := j + (k - i)
			if runs != nil {
				*runs = append(*runs, run{from: from, to: len(s.e.b), first: j, last: end + 1, kept: !joined})
			}
			j = end
			continue
		}
		bi := sub[j]
		if bi < 0 {
			bi = match[j]
		}
		var after *style
		if i, ok := keptAt(j + 1); ok {
			st := s.f.spans[base[i]].style
			if family(base[i]) != "" {
				after = &st
			}
		}
		if out := s.rewrite1(baseOwner, nextOwner, base, next, j, bi, kind, last, tight, after, clash); out.any {
			out.node = next[j]
			last = out
		}
		if runs != nil {
			// Even a block that wrote nothing has its run: what it should
			// say is read back too (FuzzSave: a paragraph of a link over a
			// space wrote nothing and went unchecked).
			*runs = append(*runs, run{from: from, to: len(s.e.b), first: j, last: j + 1, source: s.freshSourceUnder(next[j])})
		}
	}
	if runs != nil && len(*runs) > 0 && last.kept && last.base != len(base)-1 {
		// Kept, and now last: the blocks after it were deleted, and what
		// stood between (a quote's ">" line) may now read as part of it.
		// Read again like a rewritten run (FuzzSave).
		(*runs)[len(*runs)-1].kept = false
	}
	// The space after the last child: at the top, the file's own end
	// (blank lines, or no final line ending) whatever came before it;
	// inside a container, the lines after its last child that are still
	// its own (a quote's last ">"), when that child is the base's last.
	if kind == regionTop && len(base) > 0 {
		if sp, ok := s.f.spans[base[len(base)-1]]; ok && (last.base == len(base)-1 || allBlank(s.f.body[sp.end:])) {
			s.e.raw(s.f.body[sp.end:])
		}
	} else if osp, ok := s.f.spans[baseOwner]; ok && last.any {
		// The owner's own lines after its last child (a quote's closing
		// ">" lines), whatever became of that child.
		for i := len(base) - 1; i >= 0; i-- {
			if sp, ok := s.f.spans[base[i]]; ok {
				if osp.end > sp.end && quoteBlank(s.f.body[sp.end:osp.end]) {
					s.e.raw(s.f.body[sp.end:osp.end])
				}
				break
			}
		}
	}
	// An item that ends up with nothing written still needs its marker.
	if kind == regionItem && len(s.e.frames) > 0 && !s.e.frames[len(s.e.frames)-1].started {
		s.e.text("")
	}
}

// tight: a region whose children are written with no blank line between
// them (a tight list's items, a tight item's children).
func (s *saver) tight(baseOwner, nextOwner *Node, kind regionKind) bool {
	switch kind {
	case regionList, regionItem:
	default:
		return false
	}
	if baseOwner == nil {
		return nextOwner == nil || kind != regionList || tightList(nextOwner)
	}
	kids := baseOwner.Content
	mapped := 0
	for _, k := range kids {
		if _, ok := s.f.spans[k]; ok {
			mapped++
		}
	}
	if mapped == 0 && nextOwner != nil && kind == regionList {
		// Written by the writer last time (no map below it): its rule.
		return tightList(nextOwner)
	}
	for i := 1; i < len(kids); i++ {
		a, aok := s.f.spans[kids[i-1]]
		b, bok := s.f.spans[kids[i]]
		if aok && bok && b.start > a.end && hasBlankLine(s.f.body[a.end:b.start]) {
			return false
		}
	}
	if kind == regionList && len(kids) < 2 {
		return tightList(nextOwner)
	}
	return true
}

// hasBlankLine: the space holds a whole blank line.
func hasBlankLine(gap []byte) bool {
	return bytes.Count(gap, []byte("\n")) >= 1
}

// rewrite1 writes one new node that is not kept: inside the base node it
// replaces, one level down, when both are the same kind of container;
// else by the writer in that node's style. after is the list style of a
// kept list just after it (two lists must not touch with one marker).
func (s *saver) rewrite1(baseOwner, nextOwner *Node, base, next []*Node, j, bi int, kind regionKind, last emitted, tight bool, after *style, whole bool) emitted {
	n := next[j]
	var sp span
	hasSpan := false
	if bi >= 0 {
		sp, hasSpan = s.f.spans[base[bi]]
	}
	single := hasSpan && s.singleGroup(base, bi) && base[bi].Type == n.Type && !whole
	if single && family(n) != "" && last.any && last.family == family(n) && last.base != bi-1 && sameMarker(last.st, sp.style, family(n)) {
		// Item by item, the list would keep a marker that joins it to the
		// list before: it is written whole, with another.
		single = false
	}
	switch {
	case single && n.Type == "blockquote" && sp.style.marker != "":
		s.separate(base, last, bi, false, tight, n, kind)
		start := s.begin()
		s.e.frames = append(s.e.frames, s.frameFor(sp.style.lead, sp.style.marker, sp.style.indent))
		for _, k := range base[bi].Content {
			// The quote's own blank lines above its first block (">"
			// alone) are kept, whole lines only (FuzzSave).
			if csp, ok := s.f.spans[k]; ok {
				if ls := bytes.LastIndexByte(s.f.body[:csp.start], '\n') + 1; ls > sp.start {
					s.e.raw(s.f.body[sp.start:ls])
				}
				break
			}
		}
		s.region(base[bi], n, base[bi].Content, n.Content, regionQuote, nil)
		s.e.frames = s.e.frames[:len(s.e.frames)-1]
		s.put(n, start, len(s.e.b), sp.style, 0)
		return emitted{base: bi, any: true}
	case single && family(n) != "":
		s.separate(base, last, bi, false, tight, n, kind)
		start := s.begin()
		s.region(base[bi], n, base[bi].Content, n.Content, regionList, nil)
		s.put(n, start, len(s.e.b), sp.style, 0)
		return emitted{base: bi, family: family(n), st: sp.style, any: true}
	case single && kind == regionList && sp.style.marker != "" && (n.Type == "listItem" ||
		n.Type == "taskItem" && base[bi].boolAttr("checked") == n.boolAttr("checked") && (sp.style.box || !n.boolAttr("checked"))):
		s.separate(base, last, bi, false, tight, n, kind)
		first := sp.style.marker
		if n.Type == "taskItem" && sp.style.box {
			// The box is the start of the item's text in the file.
			first += "[ ] "
			if n.boolAttr("checked") {
				first = sp.style.marker + "[x] "
			}
		}
		start := s.begin()
		s.e.frames = append(s.e.frames, s.frameFor(sp.style.lead, first, sp.style.indent))
		if c := base[bi].Content; len(c) > 0 {
			// An item whose text starts on the line after its marker: the
			// marker's line is the item's own, kept.
			for _, k := range c {
				if csp, ok := s.f.spans[k]; ok {
					if csp.start > sp.start {
						s.e.raw(s.f.body[sp.start:csp.start])
					}
					break
				}
			}
		}
		s.region(base[bi], n, base[bi].Content, n.Content, regionItem, nil)
		s.e.frames = s.e.frames[:len(s.e.frames)-1]
		s.put(n, start, len(s.e.b), sp.style, 0)
		return emitted{base: bi, any: true}
	case single && kind == regionList && n.Type == "taskItem" && sp.style.box && s.tickOnly(base[bi], n):
		s.separate(base, last, bi, false, tight, n, kind)
		start := s.begin()
		s.e.raw(tick(s.f.body[sp.start:sp.end], n.boolAttr("checked")))
		s.put(n, start, len(s.e.b), sp.style, 0)
		s.carry(base[bi], n, start-sp.start)
		return emitted{base: bi, any: true}
	}
	w := writer{st: sp.style, rewrite: s.rewrite}
	var text string
	switch {
	case kind == regionList && nextOwner != nil:
		if osp, ok := s.f.spans[baseOwner]; ok {
			w.st = osp.style
		}
		// An item of several blocks needs blank lines between them,
		// whatever its list's other items have.
		text = w.item(nextOwner, n, j, tight && (len(n.Content) < 2 || len(n.Content) == 2 && isList(n.Content[1])))
	case n.Type == "paragraph" && len(n.Content) == 0 && kind != regionItem && len(next) > 1:
		text = "<br>"
	default:
		if f := family(n); f != "" {
			w.st = s.distinct(w.st, n, last, after)
		}
		text = w.block(n)
		if w.st.em != 0 || w.st.strong != 0 || w.st.setext {
			// The file's emphasis marks or underline do not suit every
			// text (an underscore inside a word is not emphasis): kept
			// only when the block reads back the same with them.
			if !s.readsAs([]byte(text), []*Node{n}) {
				w.st.em, w.st.strong, w.st.setext = 0, 0, false
				text = w.block(n)
			}
		}
	}
	if text == "" {
		return emitted{}
	}
	s.separate(base, last, bi, false, tight, n, kind)
	start := s.begin()
	s.e.text(text)
	s.put(n, start, len(s.e.b), w.st, 0)
	s.rewritten++
	if s.fresh == nil {
		s.fresh = map[*Node]bool{}
	}
	s.fresh[n] = true
	s.freshSource = s.freshSource || holdsSource(n)
	return emitted{base: bi, family: family(n), st: w.st, any: true}
}

// distinct is a list style whose marker differs from the lists of the
// same family just before and after (CommonMark joins touching lists
// that share a marker).
func (s *saver) distinct(st style, n *Node, last emitted, after *style) style {
	f := family(n)
	clash := func(c style) bool {
		if f == "ordered" {
			return orDot(c.delim) == orDot(st.delim)
		}
		return orDash(c.bullet) == orDash(st.bullet)
	}
	prev := last.family == f
	for _, try := range []byte{0, '*', '+', '-', ')', '.'} {
		c := st
		if try != 0 {
			if f == "ordered" {
				if try != ')' && try != '.' {
					continue
				}
				c.delim = try
			} else {
				if try == ')' || try == '.' {
					continue
				}
				c.bullet = try
			}
		}
		st0 := st
		st = c
		ok := !(prev && clash(last.st)) && !(after != nil && clash(*after))
		st = st0
		if ok {
			return c
		}
	}
	return st
}

func orDot(c byte) byte {
	if c == ')' {
		return ')'
	}
	return '.'
}

func orDash(c byte) byte {
	if c == '*' || c == '+' {
		return c
	}
	return '-'
}

// singleGroup: base[i] is the only node made from its block.
func (s *saver) singleGroup(base []*Node, i int) bool {
	g := s.f.spans[base[i]].group
	return (i == 0 || s.f.spans[base[i-1]].group != g) && (i+1 >= len(base) || s.f.spans[base[i+1]].group != g)
}

// separate writes the space before a block: the file's own when the
// block before it is the one before it in the file (kept, or written in
// its place); otherwise Hearth's: a blank line, none in a tight region.
func (s *saver) separate(base []*Node, last emitted, bi int, keptNext, tight bool, n *Node, kind regionKind) {
	if !last.any {
		return
	}
	if last.st.unclosed {
		// The code block before ran to the end of the file: closed now,
		// and in the new file's map the fence is its own.
		s.e.text(last.st.fence)
		if sp, ok := s.spans[last.node]; ok {
			sp.end, sp.style.unclosed = len(s.e.b), false
			s.spans[last.node] = sp
		}
	}
	if last.base >= 0 && bi >= 0 && bi == last.base+1 {
		a, aok := s.f.spans[base[last.base]]
		b, bok := s.f.spans[base[bi]]
		if aok && bok && b.start >= a.end {
			// The file had these two side by side: whatever was between
			// them still is, unless one of them is rewritten and nothing
			// separates them: a paragraph after a rewritten block would
			// run into it (a quote's or a list's last line), and gets a
			// blank line. (Any other join is caught by step 6.)
			gap := s.f.body[a.end:b.start]
			if last.kept && keptNext || hasBlankLine(gap) || n.Type != "paragraph" || tight {
				s.e.raw(gap)
				return
			}
		}
	}
	// Inside a tight item, only a list may follow a block with no blank
	// line between (anything else would run into the text above).
	if !tight || kind == regionItem && !isList(n) {
		s.e.text("")
	}
}

// tickOnly: the item differs from the base's only in its box.
func (s *saver) tickOnly(b, n *Node) bool {
	if b.boolAttr("checked") == n.boolAttr("checked") {
		return false
	}
	flip := &Node{Type: n.Type, Attrs: map[string]any{"checked": b.boolAttr("checked")}, Content: n.Content}
	return sameMeaning(b, flip)
}

// tick is an item's bytes with its box's character set.
func tick(chunk []byte, checked bool) []byte {
	out := append([]byte(nil), chunk...)
	i := bytes.IndexByte(out, '[')
	if i < 0 || i+2 >= len(out) || out[i+2] != ']' {
		return out
	}
	if checked {
		out[i+1] = 'x'
	} else {
		out[i+1] = ' '
	}
	return out
}

// renumber gives a kept first item of an ordered list the list's start
// number, when it has another (its first item deleted, or the start
// changed); later items' numbers mean nothing in Markdown and are left.
func renumber(chunk []byte, baseList, nextList *Node) []byte {
	if nextList == nil || nextList.Type != "orderedList" {
		return chunk
	}
	want := nextList.intAttr("start", 1)
	i := 0
	for i < len(chunk) && (chunk[i] < '0' || chunk[i] > '9') && chunk[i] != '\n' {
		i++
	}
	k := i
	for k < len(chunk) && chunk[k] >= '0' && chunk[k] <= '9' {
		k++
	}
	if i == k {
		return chunk
	}
	if n, err := strconv.Atoi(string(chunk[i:k])); err == nil && n == want {
		return chunk
	}
	out := append([]byte(nil), chunk[:i]...)
	out = strconv.AppendInt(out, int64(want), 10)
	return append(out, chunk[k:]...)
}

// substitutes pairs the unmatched new nodes with the unmatched base nodes
// between the same two matches, in order: sub[j] is the base node next[j]
// takes the place of, or -1.
func substitutes(match []int, nb int) []int {
	sub := make([]int, len(match))
	prevB := -1
	for j := 0; j < len(match); {
		if match[j] >= 0 {
			sub[j] = -1
			prevB = match[j]
			j++
			continue
		}
		k := j
		for k < len(match) && match[k] < 0 {
			k++
		}
		nextB := nb
		if k < len(match) {
			nextB = match[k]
		}
		for x := j; x < k; x++ {
			if b := prevB + 1 + (x - j); b < nextB {
				sub[x] = b
			} else {
				sub[x] = -1
			}
		}
		j = k
	}
	return sub
}

// align is the longest common subsequence of two fingerprint lists: for
// each of b's entries, the index of a's it matches, or -1. Common ends
// are matched first (an edit in a long page touches a few blocks); the
// middle by dynamic programming when small, else by the entries unique
// on both sides first (patience), recursing between them.
func align(a, b []fp) []int {
	out := make([]int, len(b))
	for i := range out {
		out[i] = -1
	}
	alignRange(a, b, 0, len(a), 0, len(b), out)
	return out
}

func alignRange(a, b []fp, a0, a1, b0, b1 int, out []int) {
	for a0 < a1 && b0 < b1 && a[a0] == b[b0] {
		out[b0] = a0
		a0, b0 = a0+1, b0+1
	}
	for a0 < a1 && b0 < b1 && a[a1-1] == b[b1-1] {
		out[b1-1] = a1 - 1
		a1, b1 = a1-1, b1-1
	}
	n, m := a1-a0, b1-b0
	if n == 0 || m == 0 {
		return
	}
	if n*m <= 1<<20 {
		lcs(a, b, a0, a1, b0, b1, out)
		return
	}
	type seen struct{ na, nb, ia, ib int }
	at := map[fp]*seen{}
	for i := a0; i < a1; i++ {
		x := at[a[i]]
		if x == nil {
			x = &seen{}
			at[a[i]] = x
		}
		x.na++
		x.ia = i
	}
	for j := b0; j < b1; j++ {
		x := at[b[j]]
		if x == nil {
			x = &seen{}
			at[b[j]] = x
		}
		x.nb++
		x.ib = j
	}
	var pairs [][2]int
	for j := b0; j < b1; j++ {
		if x := at[b[j]]; x.na == 1 && x.nb == 1 {
			pairs = append(pairs, [2]int{x.ia, j})
		}
	}
	anchors := increasing(pairs)
	if len(anchors) == 0 {
		return // nothing in common to anchor on: all of it is rewritten
	}
	pa, pb := a0, b0
	for _, p := range anchors {
		alignRange(a, b, pa, p[0], pb, p[1], out)
		out[p[1]] = p[0]
		pa, pb = p[0]+1, p[1]+1
	}
	alignRange(a, b, pa, a1, pb, b1, out)
}

// increasing is the longest run of pairs increasing in their first
// element (they come in order of the second): patience sorting.
func increasing(pairs [][2]int) [][2]int {
	if len(pairs) == 0 {
		return nil
	}
	var tails []int
	prev := make([]int, len(pairs))
	for i, p := range pairs {
		lo, hi := 0, len(tails)
		for lo < hi {
			mid := (lo + hi) / 2
			if pairs[tails[mid]][0] < p[0] {
				lo = mid + 1
			} else {
				hi = mid
			}
		}
		prev[i] = -1
		if lo > 0 {
			prev[i] = tails[lo-1]
		}
		if lo == len(tails) {
			tails = append(tails, i)
		} else {
			tails[lo] = i
		}
	}
	out := make([][2]int, len(tails))
	for k, i := len(tails)-1, tails[len(tails)-1]; k >= 0; k, i = k-1, prev[i] {
		out[k] = pairs[i]
	}
	return out
}

// lcs is the classic table, for small middles.
func lcs(a, b []fp, a0, a1, b0, b1 int, out []int) {
	n, m := a1-a0, b1-b0
	t := make([]int32, (n+1)*(m+1))
	at := func(i, j int) int32 { return t[i*(m+1)+j] }
	eq := func(i, j int) bool { return a[a0+i] == b[b0+j] }
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if eq(i, j) {
				t[i*(m+1)+j] = at(i+1, j+1) + 1
			} else {
				t[i*(m+1)+j] = max(at(i+1, j), at(i, j+1))
			}
		}
	}
	for i, j := 0, 0; i < n && j < m; {
		switch {
		case eq(i, j) && at(i, j) == at(i+1, j+1)+1:
			out[b0+j] = a0 + i
			i, j = i+1, j+1
		case at(i+1, j) >= at(i, j+1):
			i++
		default:
			j++
		}
	}
}

// Span is where a node of the document came from: bytes [start, end) of
// the file's body (Body), whole lines. ok is false for a node with no
// source (an empty paragraph the editor needs, a document's only one).
func (f *File) Span(n *Node) (start, end int, ok bool) {
	sp, ok := f.spans[n]
	return sp.start, sp.end, ok
}

// Body is the file's Markdown: everything after the front matter.
func (f *File) Body() []byte { return f.body }

// holdsSource: a Markdown block is in n (its text is written as is).
// freshSourceUnder: a Markdown block at or under n was written anew (as
// the person typed its source). Only then is a rewritten run not read
// back; a kept Markdown block in a list rewritten around it is read back like
// the rest (FuzzSave: an item added above a kept "%%" made it the item's
// text).
func (s *saver) freshSourceUnder(n *Node) bool {
	found := false
	var walk func(c *Node, fresh bool)
	walk = func(c *Node, fresh bool) {
		fresh = fresh || s.fresh[c]
		if fresh && c.Type == "markdown" {
			found = true
		}
		for _, k := range c.Content {
			walk(k, fresh)
		}
	}
	walk(n, false)
	return found
}

func holdsSource(n *Node) bool {
	found := false
	Walk(n, func(c *Node) { found = found || c.Type == "markdown" })
	return found
}

// sameMarker: two lists of a family written with the same marker.
func sameMarker(a, b style, fam string) bool {
	if fam == "ordered" {
		return orDot(a.delim) == orDot(b.delim)
	}
	return orDash(a.bullet) == orDash(b.bullet)
}

// allBlank: only spaces and line endings.
func allBlank(b []byte) bool {
	return len(bytes.Trim(b, " \t\r\n")) == 0
}

// quoteBlank: only blank lines and quote markers.
func quoteBlank(b []byte) bool {
	return len(bytes.Trim(b, " \t\r\n>")) == 0
}

// MapLinks is a copy of d with its links' addresses mapped by f (the
// document a save wrote, for the index: rewritten blocks name their
// targets; kept ones say what they said, which the index resolves the
// same way).
func MapLinks(d *Node, f func(string) string) *Node { return rewritten(d, f) }

// keepTail drops the empty paragraphs the editor keeps at a page's end,
// but not those the file itself ends with (a "<br>", an empty link): they
// are the file's, and a save must not drop them.
func (s *saver) keepTail(next, base []*Node) []*Node {
	trimmed := trimEnd(next)
	own := 0
	for i := len(base) - 1; i >= 0 && base[i].Type == "paragraph" && len(base[i].Content) == 0; i-- {
		if _, ok := s.f.spans[base[i]]; !ok {
			break
		}
		own++
	}
	extra := len(next) - len(trimmed)
	return next[:len(trimmed)+min(own, extra)]
}

// frameFor is a container's whole line prefix: its first line's lead and
// marker, and for the other lines the lead with markers made spaces (a
// quote's ">" kept) and the container's own indent. Inside a container
// already open whose first line is not written yet, the lead holds that
// container's marker too, as the file has it.
func (s *saver) frameFor(lead, marker, indent string) frame {
	rest := []byte(lead)
	for i, c := range rest {
		if c != ' ' && c != '\t' && c != '>' {
			rest[i] = ' '
		}
	}
	return frame{first: lead + marker, rest: string(rest) + indent}
}
