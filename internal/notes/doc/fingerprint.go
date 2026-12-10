package doc

import (
	"hash/fnv"
	"strconv"
	"strings"
)

// fp is a fingerprint: 128 bits of FNV-1a over a node's canonical form,
// wide enough that two different blocks never share one by chance (a
// collision would keep a block's old bytes over an edit).
type fp [2]uint64

// A node's fingerprint is its meaning as a file can hold it: what the
// writer would write, read without the cost of writing. A save (save.go)
// compares fingerprints to tell the blocks the editor changed from those
// it did not: equal fingerprints mean the file's own bytes for the block
// still say exactly what the editor holds.
//
// So the fingerprint must see every difference the writer would write
// (or an edit would be lost) and may see a little more (that only costs a
// block written again). It reads the attributes the writer reads and no
// others: the editor adds its own (a link's rel and target, a table
// cell's width) that no file holds. And it does not see what Markdown
// cannot say: spaces at the edges of a paragraph, a line break at its
// end, a picture's empty title.

// canon appends a node's canonical form to b.
func canon(b []byte, n *Node) []byte {
	if n.Type == "table" {
		return canonTable(b, n)
	}
	b = append(b, '(')
	b = append(b, n.Type...)
	switch n.Type {
	case "heading":
		b = strconv.AppendInt(append(b, " l"...), int64(n.intAttr("level", 1)), 10)
	case "codeBlock":
		b = append(append(b, " lang="...), n.attr("language")...)
	case "orderedList":
		b = strconv.AppendInt(append(b, " s"...), int64(n.intAttr("start", 1)), 10)
	case "taskItem":
		if n.boolAttr("checked") {
			b = append(b, " x"...)
		}
	case "image":
		b = append(append(b, " src="...), n.attr("src")...)
		b = append(append(b, " alt="...), n.attr("alt")...)
		b = append(append(b, " title="...), n.attr("title")...)
	case "ink", "sketch":
		b = append(append(b, " src="...), n.attr("src")...)
	case "attachment":
		b = append(append(b, " src="...), n.attr("src")...)
		b = append(append(b, " name="...), n.attr("name")...)
	case "markdownInline":
		b = appendMarks(append(append(b, " src="...), n.attr("source")...), n.Marks)
	case "text":
		b = appendMarks(append(append(b, ' '), n.Text...), n.Marks)
	}
	if textblock(n.Type) {
		b = canonInline(b, n.Content)
	} else {
		for _, c := range n.Content {
			b = canon(b, c)
		}
	}
	return append(b, ')')
}

// canonTable writes a table as the file holds it (tableRows): the first
// row headings, the others cells, each cell its one line of text. What
// the editor's table has beyond that (a cell's paragraphs, a cell
// spanning columns, which cells are headings) is not seen, since the
// file cannot say it. The columns' alignment is seen (the delimiter row
// says it), written only when a column has one, so a table without any
// keeps the form it always had.
func canonTable(b []byte, n *Node) []byte {
	b = append(b, "(table"...)
	rows := tableRows(n)
	if len(rows) > 0 {
		aligns := tableAligns(n, len(rows[0]))
		if strings.Join(aligns, "") != "" {
			b = append(append(b, " align="...), strings.Join(aligns, ",")...)
		}
	}
	for i, r := range rows {
		b = append(b, "(tableRow"...)
		for _, c := range r {
			if i == 0 {
				b = append(b, "(tableHeader(paragraph"...)
			} else {
				b = append(b, "(tableCell(paragraph"...)
			}
			b = append(canonInline(b, c), "))"...)
		}
		b = append(b, ')')
	}
	return append(b, ')')
}

// textblock: a block whose children are inline (text, breaks, chips).
func textblock(t string) bool {
	return t == "paragraph" || t == "heading"
}

// canonInline writes a text block's inline content as the file would
// keep it: neighbouring text with the same marks as one, no spaces at the
// edges, no line break at the end, no empty text; and the spaces at the
// edges of a marked run unmarked, since Markdown can only close a mark
// before a space and open one after it (a bold trailing space is no
// different on the page from a plain one).
func canonInline(b []byte, in []*Node) []byte {
	in = idsLast(in)
	if k := len(in) - 1; k >= 0 && isBlockID(in[k]) {
		// A block id at the end is set off by a space, which is not text.
		return append(canonInline(b, in[:k]), canon(nil, in[k])...)
	}
	type part struct {
		text  string
		marks []Mark
		node  *Node
	}
	var parts []part
	for _, n := range in {
		if n.Type != "text" {
			parts = append(parts, part{node: n})
			continue
		}
		t := n.Text
		if hasMark(n.Marks, "code") || len(n.Marks) == 0 {
			parts = append(parts, part{text: t, marks: n.Marks})
			continue
		}
		core := strings.TrimLeft(t, " \t")
		lead := t[:len(t)-len(core)]
		trail := core[len(strings.TrimRight(core, " \t")):]
		core = strings.TrimRight(core, " \t")
		if lead != "" {
			parts = append(parts, part{text: lead})
		}
		if core != "" {
			parts = append(parts, part{text: core, marks: n.Marks})
		}
		if trail != "" {
			parts = append(parts, part{text: trail})
		}
	}
	// The first and last parts that are not breaks or blank text.
	first, last := 0, len(parts)-1
	blank := func(p part, left bool) bool {
		if p.node != nil {
			return p.node.Type == "hardBreak"
		}
		if left {
			return strings.TrimLeft(p.text, " \t") == ""
		}
		return strings.TrimRight(p.text, " \t") == ""
	}
	for first <= last && blank(parts[first], true) {
		first++
	}
	for last >= first && blank(parts[last], false) {
		last--
	}
	var run []Mark
	var text strings.Builder
	flush := func() {
		if text.Len() > 0 {
			b = appendMarks(append(append(b, "(text "...), text.String()...), run)
			b = append(b, ')')
			text.Reset()
		}
	}
	for i := first; i <= last; i++ {
		p := parts[i]
		if p.node != nil {
			flush()
			b = canon(b, p.node)
			continue
		}
		t := p.text
		if i == first {
			t = strings.TrimLeft(t, " \t")
		}
		if i == last {
			t = strings.TrimRight(t, " \t")
		}
		if t == "" {
			continue
		}
		if text.Len() > 0 && !sameMarks(sortMarks(run), sortMarks(p.marks)) {
			flush()
		}
		if text.Len() == 0 {
			run = p.marks
		}
		text.WriteString(t)
	}
	flush()
	return b
}

// appendMarks writes marks in their written order, with a link's address.
func appendMarks(b []byte, ms []Mark) []byte {
	for _, m := range sortMarks(ms) {
		b = append(append(b, " +"...), m.Type...)
		if m.Type == "link" {
			b = append(append(b, '='), markHref(m)...)
		}
	}
	return b
}

// fingerprints are the fingerprints of nodes, in order; buf is reused.
func fingerprints(ns []*Node, buf *[]byte) []fp {
	out := make([]fp, len(ns))
	h := fnv.New128a()
	var sum [16]byte
	for i, n := range ns {
		*buf = canon((*buf)[:0], n)
		h.Reset()
		h.Write(*buf)
		h.Sum(sum[:0])
		for k := 0; k < 8; k++ {
			out[i][0] = out[i][0]<<8 | uint64(sum[k])
			out[i][1] = out[i][1]<<8 | uint64(sum[8+k])
		}
	}
	return out
}

// sameMeaning reports whether two nodes say the same.
func sameMeaning(a, b *Node) bool {
	return string(canon(nil, a)) == string(canon(nil, b))
}

// SameDocument reports whether two documents say the same, as a file
// can hold them (a save's measure: what it keeps, it keeps because of
// this). Empty paragraphs at the end are the editor's, not the page's.
func SameDocument(a, b *Node) bool {
	x, y := trimEnd(a.Content), trimEnd(b.Content)
	if len(x) != len(y) {
		return false
	}
	for i := range x {
		if !sameMeaning(x[i], y[i]) {
			return false
		}
	}
	return true
}

// idsLast moves block id chips to the end of a text block's content: a
// block id names its block wherever the caret left it, and the writer
// writes it last (it is one only at the end of the line).
func idsLast(in []*Node) []*Node {
	var ids []*Node
	for i, n := range in {
		if isBlockID(n) && i != len(in)-1 {
			ids = append(ids, n)
		}
	}
	if len(ids) == 0 {
		return in
	}
	out := make([]*Node, 0, len(in))
	for i, n := range in {
		if !isBlockID(n) || i == len(in)-1 {
			out = append(out, n)
		}
	}
	return append(out, ids...)
}

// isBlockID: a source chip holding a block id ("^a1b2").
func isBlockID(n *Node) bool {
	if n.Type != "markdownInline" {
		return false
	}
	src := n.attr("source")
	return len(src) > 1 && src[0] == '^' && blockIDRe.MatchString(" "+src)
}

// fingerprints of a file's own nodes are worked out once and kept with
// it: a page is saved many times from one read.
func (f *File) fingerprints(ns []*Node, buf *[]byte) []fp {
	f.fpMu.Lock()
	defer f.fpMu.Unlock()
	if f.fps == nil {
		f.fps = map[*Node]fp{}
	}
	out := make([]fp, len(ns))
	for i, n := range ns {
		v, ok := f.fps[n]
		if !ok {
			v = fingerprints([]*Node{n}, buf)[0]
			f.fps[n] = v
		}
		out[i] = v
	}
	return out
}
