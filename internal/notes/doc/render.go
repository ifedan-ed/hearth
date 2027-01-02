package doc

import (
	"regexp"
	"strconv"
	"strings"
)

// The writer: a document (or one block of it) as Markdown that any editor
// reads (CommonMark with GitHub's tables and task lists; underline and
// highlight as <u> and <mark>, which have no Markdown; links between
// pages as [[wiki links]]). It is the canonical form: what a new page is
// written in, and what a block the editor changed is written in when a
// save puts it back among the file's own bytes (save.go). It never needs
// to be the form a file already has: blocks nobody changed are kept as
// they were, so the writer is free to be simple and strict.
//
// The one rule it must keep, tested by TestWriterRoundTrip and by every
// save (save.go reads its output again): reading what it writes gives
// back the same document. Hence the escapes below are exactly the ones
// that stop text from being read as syntax (syntax v2's included: wiki
// brackets, math dollars, comment percents, a trailing block id).

// writer writes blocks in a style (that of the block a rewritten one
// replaces; zero: Hearth's own) and maps link addresses on the way
// (rewrite: the old note:<id> links to wiki links; nil leaves them).
type writer struct {
	st      style
	rewrite func(href string) string
	// tags writes bold, italic and strikethrough as <b>, <i> and <s>:
	// for the text where their delimiters would run into each other
	// (inline checks it reads back, and falls back to this).
	tags bool
	// inItem: the blocks being written are a list item's own.
	inItem bool
	// rule is how a horizontal rule is written ("" is "---"): "***" in
	// an item whose marker is "-", where "- ---" would be one rule.
	rule string
}

// Render writes a page file: front matter, then the document as Markdown.
func Render(m Meta, d *Node) []byte {
	return []byte(renderFront(m) + Markdown(d))
}

// Markdown is the document's body as Markdown, ending in one newline
// (empty for an empty document).
func Markdown(d *Node) string {
	return writer{}.document(d)
}

func (w writer) document(d *Node) string {
	if d == nil {
		return ""
	}
	s := strings.TrimRight(w.blocks(trimEnd(d.Content), false), "\n")
	if s == "" {
		return ""
	}
	// A rule first and another later must not read as front matter.
	return string(unfenced(nil, []byte(s+"\n")))
}

// trimEnd drops the empty paragraphs the editor keeps at a page's end (so
// one can always type below a table or picture): they are not part of the
// page.
func trimEnd(content []*Node) []*Node {
	for len(content) > 0 && blankParagraph(content[len(content)-1]) {
		content = content[:len(content)-1]
	}
	return content
}

// blankParagraph: a paragraph with nothing in it, or only spaces, which
// no Markdown file can hold at a page's end (FuzzSave: a line of spaces
// typed last).
func blankParagraph(n *Node) bool {
	if n.Type != "paragraph" {
		return false
	}
	for _, c := range n.Content {
		if c.Type != "text" || strings.TrimSpace(c.Text) != "" || len(c.Marks) > 0 {
			return false // "` `", spaces in code, is the person's own
		}
	}
	return true
}

// family groups the lists that CommonMark joins into one when they touch:
// a bullet list and a task list are one family (a task list is a bullet
// list with boxes).
func family(n *Node) string {
	switch n.Type {
	case "bulletList", "taskList":
		return "bullet"
	case "orderedList":
		return "ordered"
	}
	return ""
}

// blocks writes block nodes separated by blank lines (tight: by one line
// break, inside a tight list item). Two lists of one family in a row get
// different markers, or CommonMark would read them as one list.
func (w writer) blocks(ns []*Node, tight bool) string {
	var parts []string
	var after []*Node // the node each part was written from
	prevFamily, alt := "", false
	for _, n := range ns {
		bw := w
		if f := family(n); f != "" && f == prevFamily {
			alt = !alt
		} else {
			alt = false
		}
		prevFamily = family(n)
		if alt {
			bw.st = alternate(w.st, n)
		}
		s := bw.block(n)
		if s == "" && n.Type == "paragraph" && len(ns) > 1 {
			// An empty paragraph between others keeps its space as a
			// line break of its own (the editor's blank line).
			s = "<br>"
		}
		if s != "" {
			parts = append(parts, s)
			after = append(after, n)
		}
	}
	sep := "\n\n"
	if tight {
		sep = "\n"
	}
	var b strings.Builder
	for i, p := range parts {
		if i > 0 {
			if tight && after[i-1].Type == "paragraph" && (startsEmpty(after[i]) || after[i].Type == "orderedList" && after[i].intAttr("start", 1) != 1) {
				// An empty item right under a line of text is not a list:
				// "-" would underline the text as a heading, and an empty
				// item cannot interrupt a paragraph; nor can a numbered
				// list that does not start at 1. A blank line between
				// them reads as written (FuzzRead).
				b.WriteString("\n\n")
			} else if w.inItem && endsEmpty(after[i-1]) {
				// Inside an item, a blank line after an empty item ("- -")
				// ends the outer item too, as goldmark reads it: the next
				// block follows on the next line instead (FuzzRead).
				b.WriteString("\n")
			} else {
				b.WriteString(sep)
			}
		}
		b.WriteString(p)
	}
	return b.String()
}

// atxText is a heading's text made safe after "## ": a run of "#" at its
// end, after a space or alone, would read as the optional closing
// sequence and be dropped, so its first "#" is escaped (FuzzRead).
func atxText(t string) string {
	run := len(t) - len(strings.TrimRight(t, "#"))
	if run == 0 {
		return t
	}
	at := len(t) - run
	if at == 0 || t[at-1] == ' ' || t[at-1] == '\t' {
		return t[:at] + "\\" + t[at:]
	}
	return t
}

// startsEmpty reports whether n is a list whose first item holds nothing.
func startsEmpty(n *Node) bool {
	if !isList(n) || len(n.Content) == 0 {
		return false
	}
	first := n.Content[0]
	return len(first.Content) == 0 || len(first.Content) == 1 && first.Content[0].Type == "paragraph" && len(first.Content[0].Content) == 0
}

// endsEmpty reports whether n is a list whose last item, at the deepest
// level, holds nothing (only the editor's empty paragraph).
func endsEmpty(n *Node) bool {
	if !isList(n) || len(n.Content) == 0 {
		return false
	}
	last := n.Content[len(n.Content)-1]
	switch {
	case len(last.Content) == 0:
		return true
	case len(last.Content) == 1 && last.Content[0].Type == "paragraph" && len(last.Content[0].Content) == 0:
		return true
	}
	return endsEmpty(last.Content[len(last.Content)-1])
}

// alternate is the style with the other list marker.
func alternate(st style, n *Node) style {
	if family(n) == "ordered" {
		if st.delim == ')' {
			st.delim = '.'
		} else {
			st.delim = ')'
		}
		return st
	}
	if st.bullet == '*' {
		st.bullet = '-'
	} else {
		st.bullet = '*'
	}
	return st
}

func (w writer) block(n *Node) string {
	switch n.Type {
	case "paragraph":
		return w.inline(n.Content, false)
	case "heading":
		lvl := n.intAttr("level", 1)
		if lvl < 1 || lvl > 6 {
			lvl = 1
		}
		text := w.inline(n.Content, false)
		if w.st.setext && lvl <= 2 && strings.TrimSpace(text) != "" {
			// A setext heading may run over lines: its line breaks stay.
			under := "="
			if lvl == 2 {
				under = "-"
			}
			return text + "\n" + strings.Repeat(under, max(3, min(len([]rune(text)), 40)))
		}
		// An ATX heading is one line: a line break in it is written as
		// <br>, which reads back as the break (FuzzRead: a setext heading
		// with a break, written in Hearth's own style).
		return strings.Repeat("#", lvl) + " " + atxText(strings.ReplaceAll(text, "\\\n", "<br>"))
	case "horizontalRule":
		if w.rule != "" {
			return w.rule
		}
		return "---"
	case "codeBlock":
		body := textOf(n)
		fence := "```"
		if w.st.fence != "" {
			fence = w.st.fence
		}
		if fence[0] == '`' && strings.Contains(n.attr("language"), "`") {
			// A backtick fence's info string may not hold a backtick
			// (CommonMark 4.5): a tilde fence may (FuzzRead).
			fence = "~~~"
		}
		for strings.Contains(body, fence) {
			fence += fence[:1]
		}
		return fence + n.attr("language") + "\n" + body + "\n" + fence
	case "markdown":
		return textOf(n)
	case "blockquote":
		return prefix(w.blocks(n.Content, false), "> ", "> ")
	case "bulletList", "orderedList", "taskList":
		return w.list(n)
	case "image":
		return image(n.attr("alt"), n.attr("src"), n.attr("title"))
	case "ink":
		return image("Ink", n.attr("src"), "")
	case "sketch":
		return image("Sketch", n.attr("src"), "")
	case "attachment":
		name := n.attr("name")
		if name == "" {
			name = n.attr("src")
		}
		return "[" + escape(name, false) + "](" + dest(n.attr("src")) + ")"
	case "table":
		return w.table(n)
	}
	// Unknown blocks keep their text.
	if len(n.Content) > 0 {
		return w.blocks(n.Content, false)
	}
	return ""
}

func image(alt, src, title string) string {
	s := "![" + escape(alt, false) + "](" + dest(src)
	if title != "" {
		s += titled(title)
	}
	return s + ")"
}

// titled is a picture's or link's title after its address. The reader
// keeps a title as its source has it, so only the quotes with no backslash
// yet get one.
func titled(title string) string {
	var b strings.Builder
	for i := 0; i < len(title); i++ {
		if title[i] == '\\' && i+1 < len(title) {
			b.WriteByte('\\')
			i++
		} else if title[i] == '"' {
			b.WriteByte('\\')
		}
		b.WriteByte(title[i])
	}
	return ` "` + b.String() + `"`
}

// escapePipes is a piece of a table's cell with every "|" that would end
// the cell escaped (one after a backslash does not, as goldmark reads it).
func escapePipes(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '|' && (i == 0 || s[i-1] != '\\') {
			b.WriteByte('\\')
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// dest writes a link or image address. The reader keeps an address as
// its source has it (goldmark resolves no escapes in it), so it is
// written back as it is: bare when Markdown allows (no spaces, balanced
// parentheses), else between < and > (an address read from that form
// already has its own < and > escaped).
func dest(s string) string {
	depth, ok, lone := 0, !strings.ContainsAny(s, " \t\n") && !strings.HasPrefix(s, "<") && s != "", false
	for i := 0; i < len(s) && ok; i++ {
		switch s[i] {
		case '\\':
			lone = i == len(s)-1
			i++
		case '(':
			depth++
		case ')':
			depth--
			ok = depth >= 0
		}
	}
	if ok && depth == 0 {
		if lone {
			// A backslash at the end would escape the ")" after it: a
			// space ends the address first, as the reader allows.
			return s + " "
		}
		return s
	}
	return "<" + s + ">"
}

func textOf(n *Node) string {
	var b strings.Builder
	for _, c := range n.Content {
		if c.Type == "text" {
			b.WriteString(c.Text)
		} else if c.Type == "hardBreak" {
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// prefix puts first before the first line and rest before the others
// (blank lines keep the prefix without its trailing space).
func prefix(s, first, rest string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		p := rest
		if i == 0 {
			p = first
		}
		if l == "" {
			lines[i] = strings.TrimRight(p, " ")
		} else {
			lines[i] = p + l
		}
	}
	return strings.Join(lines, "\n")
}

// tightList: a list is tight unless an item holds more than one block
// (a nested list after the item's text does not count).
func tightList(n *Node) bool {
	for _, it := range n.Content {
		if len(it.Content) > 1 && !(len(it.Content) == 2 && isList(it.Content[1])) {
			return false
		}
	}
	return true
}

// marker is the marker of a list's item number i (0-based).
func (w writer) marker(n, it *Node, i int) string {
	switch n.Type {
	case "orderedList":
		d := byte('.')
		if w.st.delim == ')' {
			d = ')'
		}
		return strconv.Itoa(n.intAttr("start", 1)+i) + string(d) + " "
	case "taskList":
		b := w.bullet()
		if it.boolAttr("checked") {
			return b + " [x] "
		}
		return b + " [ ] "
	}
	return w.bullet() + " "
}

func (w writer) bullet() string {
	if w.st.bullet == '*' || w.st.bullet == '+' {
		return string(w.st.bullet)
	}
	return "-"
}

func (w writer) list(n *Node) string {
	tight := tightList(n)
	var items []string
	for i, it := range n.Content {
		items = append(items, w.item(n, it, i, tight))
	}
	sep := "\n"
	if !tight {
		sep = "\n\n"
	}
	return strings.Join(items, sep)
}

// item writes one list item: its marker, then its blocks indented under
// it. The nested blocks are written in Hearth's own style.
func (w writer) item(n, it *Node, i int, tight bool) string {
	marker := w.marker(n, it, i)
	indent := strings.Repeat(" ", len(marker))
	if n.Type == "taskList" {
		indent = "  "
	}
	inner := writer{rewrite: w.rewrite, inItem: true}
	content := it.Content
	if len(content) > 1 && content[0].Type == "paragraph" && len(content[0].Content) == 0 && content[1].Type != "paragraph" {
		if n.Type == "taskList" {
			// After a box only text reads as the item's own ("- [ ] #"
			// is the text "#"): the box stands alone on its line and the
			// blocks follow under it (FuzzRead).
			return strings.TrimRight(marker, " ") + "\n\n" + strings.TrimRight(prefix(inner.blocks(content[1:], tight), indent, indent), " ")
		}
		// The editor's empty first paragraph before a nested list or
		// quote: the list starts on the marker's line ("- * a"). A
		// nested bullet takes the other bullet character, so a chain of
		// empty items ("- - -") never reads as a horizontal rule
		// (FuzzRead).
		content = content[1:]
		if strings.HasPrefix(marker, "-") {
			inner.st.bullet = '*'
			inner.rule = "***"
		}
	}
	return strings.TrimRight(prefix(inner.blocks(content, tight), marker, indent), " ")
}

func isList(n *Node) bool {
	return n.Type == "bulletList" || n.Type == "orderedList" || n.Type == "taskList"
}

// A table in the file is GitHub's: a first row of headings, then rows of
// cells, every row as wide as the widest, each cell one line of text
// with <br> for its line breaks. The editor's table can hold more (cells
// of several paragraphs, lists or headings in a cell, cells spanning
// columns, a first row that is not a heading row, as tables pasted from
// other programs have them). tableRows is the table as the file holds
// it, and both the writer and the fingerprint (canon) go through it, so
// such a table is saved as what the file can say and reads back as
// saved, instead of the save being refused.
//
// Each cell is its inline content (cellInline); a cell spanning columns
// is followed by empty cells for the columns it covered; short rows end
// with empty cells.
func tableRows(n *Node) [][][]*Node {
	var rows [][][]*Node
	cols := 0
	for _, r := range n.Content {
		var cells [][]*Node
		for _, c := range r.Content {
			cells = append(cells, cellInline(c.Content, 0))
			for k := c.intAttr("colspan", 1); k > 1 && len(cells) < maxTableCols; k-- {
				cells = append(cells, nil)
			}
		}
		cols = max(cols, len(cells))
		rows = append(rows, cells)
	}
	for i := range rows {
		for len(rows[i]) < cols {
			rows[i] = append(rows[i], nil)
		}
	}
	return rows
}

// tableAligns is each column's alignment as the file writes it in the
// delimiter row ("left", "center", "right", or "" for none): the first
// row's cell over the column (a cell spanning columns aligns each of
// them), "" past its end. The editor gives every cell of a column the
// same alignment (tableops.ts) and the reader does too, so the first
// row speaks for the column.
func tableAligns(n *Node, cols int) []string {
	out := make([]string, 0, cols)
	if len(n.Content) > 0 {
		for _, c := range n.Content[0].Content {
			a := cellAlign(c)
			for k := c.intAttr("colspan", 1); k > 0 && len(out) < cols; k-- {
				out = append(out, a)
			}
		}
	}
	for len(out) < cols {
		out = append(out, "")
	}
	return out
}

// cellAlign is a cell's align attribute when it is one the file can
// write, else "".
func cellAlign(c *Node) string {
	switch a := c.attr("align"); a {
	case "left", "center", "right":
		return a
	}
	return ""
}

// delimiter is a column's cell of the delimiter row: GitHub's colons for
// its alignment.
func delimiter(align string) string {
	switch align {
	case "left":
		return ":---"
	case "center":
		return ":---:"
	case "right":
		return "---:"
	}
	return "---"
}

// maxTableCols bounds the empty cells a colspan can ask for (a pasted
// colspan="100000" must not make a row of that many).
const maxTableCols = 200

// cellInline is a table cell's blocks as the one line of text a cell is
// in the file: paragraphs and headings one after another with a line
// break between; a list's items one a line behind a bullet, a number or
// a box; a code block's lines as text; a quote's blocks; a table inside
// the cell as lines of its cells; a picture its source and an attached
// file a link, as the reader gives them back. Other blocks are passed on
// as they are.
func cellInline(blocks []*Node, depth int) []*Node {
	var out []*Node
	line := func(ns ...*Node) {
		if len(out) > 0 {
			out = append(out, &Node{Type: "hardBreak"})
		}
		out = append(out, ns...)
	}
	for _, b := range blocks {
		switch b.Type {
		case "paragraph", "heading":
			line(b.Content...)
		case "codeBlock", "markdown":
			for _, l := range strings.Split(strings.TrimRight(PlainText(b), "\n"), "\n") {
				// Plain text, not a code span: a "|" inside one would
				// split the cell.
				if l == "" {
					line()
				} else {
					line(&Node{Type: "text", Text: l})
				}
			}
		case "bulletList", "orderedList", "taskList":
			for k, item := range b.Content {
				sign := "• "
				switch {
				case b.Type == "orderedList":
					sign = strconv.Itoa(b.intAttr("start", 1)+k) + ". "
				case b.Type == "taskList" && item.boolAttr("checked"):
					sign = "☑ "
				case b.Type == "taskList":
					sign = "☐ "
				case depth > 0:
					sign = "◦ "
				}
				line(append([]*Node{{Type: "text", Text: sign}}, cellInline(item.Content, depth+1)...)...)
			}
		case "blockquote":
			line(cellInline(b.Content, depth)...)
		case "table":
			for _, r := range tableRows(b) {
				var l []*Node
				for k, c := range r {
					if k > 0 {
						l = append(l, &Node{Type: "text", Text: " · "})
					}
					l = append(l, c...)
				}
				line(l...)
			}
		case "image", "ink", "sketch":
			line(chip(escapePipes(writer{}.block(b)), nil))
		case "attachment":
			name := b.attr("name")
			if name == "" {
				name = b.attr("src")
			}
			line(&Node{Type: "text", Text: name, Marks: []Mark{{Type: "link", Attrs: map[string]any{"href": b.attr("src")}}}})
		default:
			line(b)
		}
	}
	return out
}

func (w writer) table(n *Node) string {
	rows := tableRows(n)
	if len(rows) == 0 || len(rows[0]) == 0 {
		return ""
	}
	line := func(cells [][]*Node) string {
		parts := make([]string, len(cells))
		for i, c := range cells {
			parts[i] = w.inline(c, true)
		}
		return "| " + strings.Join(parts, " | ") + " |"
	}
	delim := "|"
	for _, a := range tableAligns(n, len(rows[0])) {
		delim += " " + delimiter(a) + " |"
	}
	out := []string{line(rows[0]), delim}
	for _, r := range rows[1:] {
		out = append(out, line(r))
	}
	return strings.Join(out, "\n")
}

// piece is one run of a line as the inline writer sees it: its marks
// (the link's among them, unless the piece is a wiki link or source
// chip, which carry their own syntax) and its text, already written.
type piece struct {
	marks []Mark
	out   string
	// text: plain text (its edge spaces go outside the marks); code: a
	// code span; atom: written as is (a wiki link, a chip, a break).
	text  bool
	code  bool
	brk   bool
	image bool
}

// inline writes inline nodes with their marks. Marks open and close as
// little as possible, and spaces at a marked span's edges go outside its
// delimiters (Markdown ignores "** bold**").
func (w writer) inline(ns []*Node, inTable bool) string {
	out := w.inlineRaw(ns, inTable)
	// Delimiters that run together ("***", "~~~", "**" beside "*"), or
	// that stand beside an escaped one ("\\**": a literal star in bold
	// text), can read back differently: such text is read again, and
	// written with tags when it does not read as itself. Plain formatted
	// text is not read again (the writer's speed budget).
	if w.tags || inTable || !delimitersTouch(out) {
		return out
	}
	back := ParseMarkdown([]byte(out))
	want := &Node{Type: "doc", Content: []*Node{{Type: "paragraph", Content: ns}}}
	if SameDocument(back, want) {
		return out
	}
	w.tags = true
	return w.inlineRaw(ns, inTable)
}

// delimitersTouch reports whether written inline text has emphasis
// delimiters that run into each other or into an escaped delimiter: the
// cases where CommonMark's delimiter rules may pair them otherwise.
func delimitersTouch(out string) bool {
	// U+FFFD stands for bytes that were not UTF-8 in the file (parse.go,
	// validUTF8), which the reader saw beside a delimiter as something
	// else than the replacement character: such text is read again too.
	for _, s := range [...]string{"***", "~~~", "*`", "`*", "\\*", "\\~", "\\_", "\uFFFD"} {
		if strings.Contains(out, s) {
			return true
		}
	}
	return false
}

func (w writer) inlineRaw(ns []*Node, inTable bool) string {
	ps := w.pieces(ns, inTable)
	var b strings.Builder
	var open []Mark
	closeTo := func(keep int) {
		for i := len(open) - 1; i >= keep; i-- {
			b.WriteString(w.closer(open[i]))
		}
		open = open[:keep]
	}
	atLineStart := true
	for k, p := range ps {
		if p.brk || p.image {
			closeTo(0)
			b.WriteString(p.out)
			atLineStart = p.brk && !inTable
			continue
		}
		text := p.out
		if !p.text {
			w.openMarks(&b, &open, p.marks, closeTo)
			b.WriteString(text)
			atLineStart = false
			continue
		}
		// Spaces at a span's edges: a closing mark goes before them, an
		// opening one after (Markdown ignores "** bold**"); marks the
		// neighbours share stay open across them. At the start of a line
		// they cannot be written at all (dropped, or an indented code
		// block).
		var nextMarks []Mark
		if k+1 < len(ps) && !ps[k+1].brk && !ps[k+1].image {
			nextMarks = ps[k+1].marks
		}
		lead := text[:len(text)-len(strings.TrimLeft(text, " \t"))]
		text = strings.TrimLeft(text, " \t")
		trail := text[len(strings.TrimRight(text, " \t")):]
		text = strings.TrimRight(text, " \t")
		if lead != "" && !atLineStart {
			keep := shared(open, p.marks)
			if text == "" {
				// Spaces alone are also this span's end: what the next
				// span does not share closes before them, never after
				// (a closer after a space does not close).
				keep = min(keep, shared(open, nextMarks))
			}
			closeTo(keep)
			b.WriteString(lead)
		}
		if text != "" {
			text = escapeAt(text, atLineStart, inTable)
			w.openMarks(&b, &open, p.marks, closeTo)
			b.WriteString(text)
			atLineStart = false
		}
		if trail != "" && !atLineStart {
			closeTo(shared(open, nextMarks))
			b.WriteString(trail)
		}
	}
	closeTo(0)
	return b.String()
}

// shared is how many of the open marks, from the outside, the next span
// also has (and may stay open into it).
func shared(open, marks []Mark) int {
	k := 0
	for k < len(open) && k < len(marks) && open[k].Type == marks[k].Type && markHref(open[k]) == markHref(marks[k]) && marks[k].Type != "code" {
		k++
	}
	return k
}

// openMarks keeps the marks the open span shares with the next one,
// closes the rest, and opens the next one's own (a code mark is its
// span's backticks, not an opener).
func (w writer) openMarks(b *strings.Builder, open *[]Mark, marks []Mark, closeTo func(int)) {
	keep := 0
	for keep < len(*open) && keep < len(marks) && (*open)[keep].Type == marks[keep].Type && markHref((*open)[keep]) == markHref(marks[keep]) && marks[keep].Type != "code" {
		keep++
	}
	closeTo(keep)
	for _, m := range marks[keep:] {
		if m.Type == "code" {
			continue
		}
		b.WriteString(w.opener(m))
		*open = append(*open, m)
	}
}

// pieces turns inline nodes into the writer's pieces: wiki links joined
// into one atom per link, text escaped where it would read as syntax.
func (w writer) pieces(ns []*Node, inTable bool) []piece {
	ns = idsLast(ns)
	if k := len(ns) - 1; k > 0 && isBlockID(ns[k]) && ns[k-1].Type == "text" && !strings.HasSuffix(ns[k-1].Text, " ") {
		// A block id is set off by a space.
		ns = append(append(append([]*Node(nil), ns[:k]...), &Node{Type: "text", Text: " "}), ns[k])
	}
	dollars, percents := 0, false
	for _, n := range ns {
		if n.Type == "text" && hasMark(n.Marks, "code") {
			// A dollar in code still pairs with one in the text around
			// it when math is read ("$`  0$ `"): counted (FuzzRead).
			dollars += strings.Count(n.Text, "$")
		} else if n.Type == "text" {
			dollars += strings.Count(n.Text, "$")
			percents = percents || strings.Contains(n.Text, "%%")
		} else if n.Type == "markdownInline" {
			// Kept math ("$x$") pairs with a lone dollar in the text
			// beside it just as two in the text do (FuzzRead).
			src := n.attr("source")
			dollars += strings.Count(src, "$")
			percents = percents || strings.Contains(src, "%%")
		}
	}
	var out []piece
	for i := 0; i < len(ns); i++ {
		n := ns[i]
		switch n.Type {
		case "hardBreak":
			if inTable {
				out = append(out, piece{brk: true, out: "<br>"})
			} else {
				out = append(out, piece{brk: true, out: "\\\n"})
			}
			continue
		case "image", "ink", "sketch":
			out = append(out, piece{image: true, out: w.block(n)})
			continue
		case "markdownInline":
			src := n.attr("source")
			if inTable {
				src = escapePipes(strings.ReplaceAll(src, "\n", " "))
			}
			out = append(out, piece{marks: sortMarks(n.Marks), out: src})
			continue
		case "text":
		default:
			continue
		}
		marks := sortMarks(n.Marks)
		href := ""
		for _, m := range marks {
			if m.Type == "link" {
				href = markHref(m)
				if w.rewrite != nil {
					href = w.rewrite(href)
				}
			}
		}
		if raw, ok := strings.CutPrefix(href, WikiScheme); ok {
			// One wiki link: the run of nodes carrying it, its text plain,
			// the marks all of them share around it.
			j := i
			var text strings.Builder
			shared := withoutLink(marks)
			for j < len(ns) && ns[j].Type == "text" && linkOf(ns[j]) == markHref(linkMark(marks)) {
				text.WriteString(ns[j].Text)
				shared = common(shared, withoutLink(sortMarks(ns[j].Marks)))
				j++
			}
			i = j - 1
			// Spaces at the link's edges go outside it, as plain text.
			t := text.String()
			core := strings.TrimSpace(t)
			if lead := t[:len(t)-len(strings.TrimLeft(t, " \t"))]; lead != "" && core != "" {
				out = append(out, piece{out: lead, text: true})
			}
			if core == "" {
				core = t
			}
			out = append(out, piece{marks: shared, out: wikiLink(raw, core, inTable)})
			if trail := t[len(strings.TrimRight(t, " \t")):]; trail != "" && core != t {
				out = append(out, piece{out: trail, text: true})
			}
			continue
		}
		if href != "" && href != markHref(linkMark(marks)) {
			marks = replaceLink(marks, href)
		}
		if hasMark(marks, "code") {
			out = append(out, piece{marks: marks, out: codeSpan(n.Text), code: true})
			continue
		}
		text := n.Text
		if inTable {
			text = strings.ReplaceAll(text, "\n", " ")
		}
		if href != "" && text == href && autolinkable(href) && len(marks) == 1 {
			// A bare address: written <href>, which reads back the same.
			out = append(out, piece{out: "<" + href + ">"})
			continue
		}
		t := escapeText(text, inTable, dollars >= 2, percents)
		out = append(out, piece{marks: marks, out: t, text: true})
	}
	// A tilde beside a strikethrough's "~~" joins its run even escaped
	// ("\~~~a~~" reads as text): there it is written as a reference.
	for k := range out {
		if !out[k].text {
			continue
		}
		strike := hasMark(out[k].marks, "strike")
		before := k > 0 && hasMark(out[k-1].marks, "strike") != strike
		after := k+1 < len(out) && hasMark(out[k+1].marks, "strike") != strike
		if (strike || before) && strings.HasPrefix(out[k].out, `\~`) {
			out[k].out = "&#126;" + out[k].out[2:]
		}
		if (strike || after) && strings.HasSuffix(out[k].out, `\~`) {
			out[k].out = out[k].out[:len(out[k].out)-2] + "&#126;"
		}
	}
	// A block id's shape at the very end of the text would be read as
	// one: its '^' is escaped.
	if k := len(out) - 1; k >= 0 && out[k].text && strings.IndexByte(out[k].out, '^') >= 0 {
		if m := blockIDRe.FindStringIndex(strings.TrimRight(out[k].out, " \t")); m != nil {
			out[k].out = out[k].out[:m[0]+1] + `\` + out[k].out[m[0]+1:]
		}
	}
	return out
}

// autolinkable: an address that <...> writes and reads back unchanged.
func autolinkable(href string) bool {
	return (strings.HasPrefix(href, "https://") || strings.HasPrefix(href, "http://") || strings.HasPrefix(href, "mailto:")) &&
		!strings.ContainsAny(href, " <>\\")
}

func linkMark(marks []Mark) Mark {
	for _, m := range marks {
		if m.Type == "link" {
			return m
		}
	}
	return Mark{}
}

func linkOf(n *Node) string { return markHref(linkMark(n.Marks)) }

func withoutLink(marks []Mark) []Mark {
	var out []Mark
	for _, m := range marks {
		if m.Type != "link" && m.Type != "code" {
			out = append(out, m)
		}
	}
	return out
}

func replaceLink(marks []Mark, href string) []Mark {
	out := make([]Mark, len(marks))
	for i, m := range marks {
		if m.Type == "link" {
			m = Mark{Type: "link", Attrs: map[string]any{"href": href}}
		}
		out[i] = m
	}
	return out
}

// common is the marks in both lists, in a's order.
func common(a, b []Mark) []Mark {
	var out []Mark
	for _, m := range a {
		if hasMark(b, m.Type) {
			out = append(out, m)
		}
	}
	return out
}

// wikiLink writes [[raw]] or [[raw|text]]: the text is left out when it
// is what the reader shows for the bare link (the target, unescaped).
func wikiLink(raw, text string, inTable bool) string {
	sep := "|"
	if inTable {
		sep = `\|`
	}
	if text == string(unescapeWiki([]byte(raw))) {
		return "[[" + raw + "]]"
	}
	alias := strings.NewReplacer(`\`, `\\`, "]", `\]`, "|", `\|`, "\n", " ").Replace(text)
	return "[[" + raw + sep + alias + "]]"
}

func hasMark(ms []Mark, t string) bool {
	for _, m := range ms {
		if m.Type == t {
			return true
		}
	}
	return false
}

func (w writer) opener(m Mark) string {
	if w.tags {
		switch m.Type {
		case "bold":
			return "<b>"
		case "italic":
			return "<i>"
		case "strike":
			return "<s>"
		}
	}
	switch m.Type {
	case "bold":
		if w.st.strong == '_' {
			return "__"
		}
		return "**"
	case "italic":
		if w.st.em == '_' {
			return "_"
		}
		return "*"
	case "strike":
		return "~~"
	case "underline":
		return "<u>"
	case "highlight":
		return "<mark>"
	case "link":
		return "["
	}
	return ""
}

func (w writer) closer(m Mark) string {
	if w.tags {
		switch m.Type {
		case "bold":
			return "</b>"
		case "italic":
			return "</i>"
		case "strike":
			return "</s>"
		}
	}
	switch m.Type {
	case "link":
		return "](" + dest(markHref(m)) + ")"
	case "underline":
		return "</u>"
	case "highlight":
		return "</mark>"
	}
	return w.opener(m)
}

func codeSpan(s string) string {
	fence := "`"
	for strings.Contains(s, fence) {
		fence += "`"
	}
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") || strings.TrimSpace(s) != s && strings.TrimSpace(s) != "" {
		return fence + " " + s + " " + fence
	}
	return fence + s + fence
}

var entityRe = regexp.MustCompile(`&(#?[A-Za-z0-9]+;)`)

// escaper backslashes the characters that would start Markdown syntax
// inside text. Built once: a Replacer is costly to build and was built
// per text run, which was a sixth of writing a long page.
var escaper = strings.NewReplacer(`\`, `\\`, "*", `\*`, "_", `\_`, "`", "\\`", "[", `\[`, "]", `\]`, "<", `\<`, "~", `\~`)

// linkifyRe finds what the bare-link reader would make a link of.
var linkifyRe = regexp.MustCompile(`(?i)(https?|ftp)://|www\.|[A-Za-z0-9._%+-]@[A-Za-z0-9-]+\.`)

func escape(s string, inTable bool) string {
	return escapeText(s, inTable, false, false)
}

// escapeText escapes text: the syntax characters always; '$' when the
// paragraph holds two (math); "%%" (a comment); the marks of a bare
// address (so text that reads like one stays text).
func escapeText(s string, inTable, dollars, percents bool) string {
	s = escaper.Replace(s)
	if strings.IndexByte(s, '&') >= 0 { // the regexp only when it can match: text runs are many
		s = entityRe.ReplaceAllString(s, `\&$1`)
	}
	if strings.IndexByte(s, '\r') >= 0 {
		// A carriage return alone is a line ending to a Markdown reader:
		// kept as a character reference (after the "&" escaping above,
		// which would undo it) (FuzzRead).
		s = strings.ReplaceAll(s, "\r", "&#13;")
	}
	if inTable {
		s = strings.ReplaceAll(s, "|", `\|`)
	}
	if dollars {
		s = strings.ReplaceAll(s, "$", `\$`)
	}
	if percents {
		// Every "%": escaping only the first of each "%%" leaves "%%" in
		// "%%%" (FuzzRead).
		s = strings.ReplaceAll(s, "%", `\%`)
	}
	// The regexp only when it can match: text runs are many.
	if (strings.Contains(s, "://") || strings.Contains(s, "www.") || strings.Contains(s, "WWW.") || strings.IndexByte(s, '@') >= 0) && linkifyRe.MatchString(s) {
		s = strings.NewReplacer("://", `\://`, "www.", `www\.`, "WWW.", `WWW\.`, "@", `\@`).Replace(s)
	}
	return s
}

// escapeAt escapes text (already escaped as text) that starts a line,
// where it would be read as a block: a heading ("# a", up to six), a
// quote, a list item ("- a", "+ a", "1. a", "1) a"), a thematic break or
// a setext underline (a line of '-' or '=' alone). Written out by hand:
// it runs for every line, and regexps were most of the writer's time.
func escapeAt(s string, lineStart, inTable bool) string {
	if !lineStart || s == "" {
		return s
	}
	spaceOrEnd := func(i int) bool { return i >= len(s) || s[i] == ' ' || s[i] == '\t' }
	switch c := s[0]; {
	case c == '>':
		return `\` + s
	case c == '#':
		n := 0
		for n < len(s) && s[n] == '#' {
			n++
		}
		if n <= 6 && spaceOrEnd(n) {
			return `\` + s
		}
	case c == '-' || c == '+':
		if spaceOrEnd(1) || c == '-' && onlyOf(s, '-') {
			return `\` + s
		}
	case c == '=':
		if onlyOf(s, '=') {
			return `\` + s
		}
	case c >= '0' && c <= '9':
		n := 0
		for n < len(s) && n < 10 && s[n] >= '0' && s[n] <= '9' {
			n++
		}
		if n <= 9 && n < len(s) && (s[n] == '.' || s[n] == ')') && spaceOrEnd(n+1) {
			return s[:n] + `\` + s[n:]
		}
	}
	return s
}

// onlyOf: s is c repeated, with spaces or tabs between (a setext
// underline or a thematic break).
func onlyOf(s string, c byte) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != c && s[i] != ' ' && s[i] != '\t' {
			return false
		}
	}
	return true
}
