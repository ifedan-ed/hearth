package importer

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"

	"hearth/internal/notes/doc"
	"hearth/internal/notes/importer/onenote"
)

// oneNoteDoc builds one page's document from the reader's blocks. OneNote
// keeps a paragraph's indent and its list or to-do marker on the
// paragraph itself; Notes' document (Tiptap's) nests lists, so runs of
// list paragraphs are rebuilt into nested lists here, deeper paragraphs
// becoming the children of the item before them.
type oneNoteDoc struct {
	res   *onenote.Result
	ids   map[string]string // OneNote page id (upper case) -> Hearth page id
	files map[string]File
	title string

	skipped    []string
	unresolved int
	firstText  string // the page's first words, for an untitled page
}

func (b *oneNoteDoc) page(blocks []onenote.Block) *doc.Node {
	content := b.flow(blocks)
	if len(content) == 0 {
		content = []*doc.Node{{Type: "paragraph"}}
	}
	return &doc.Node{Type: "doc", Content: content}
}

func (b *oneNoteDoc) skip(what string) {
	t := b.title
	if t == "" {
		t = "a page without a title"
	}
	b.skipped = append(b.skipped, t+": "+what)
}

// isListItem: a paragraph with a list marker or a to-do box.
func isListItem(x onenote.Block) bool {
	return x.T == "para" && (x.List != "" || x.Todo != nil)
}

// flow turns a sequence of blocks into document blocks.
func (b *oneNoteDoc) flow(in []onenote.Block) []*doc.Node {
	var out []*doc.Node
	for i := 0; i < len(in); {
		x := in[i]
		switch {
		case isListItem(x):
			// A run of list items, with the deeper paragraphs that
			// belong to them.
			j, base := i+1, x.Depth
			for j < len(in) && in[j].T == "para" && (isListItem(in[j]) || in[j].Depth > base) {
				if isListItem(in[j]) {
					base = min(base, in[j].Depth)
				}
				j++
			}
			out = append(out, b.lists(in[i:j])...)
			i = j
		case x.T == "para" && x.Code:
			// Consecutive code paragraphs make one code block.
			var lines []string
			for i < len(in) && in[i].T == "para" && in[i].Code {
				lines = append(lines, plainRuns(in[i].Runs))
				i++
			}
			body := strings.Join(lines, "\n")
			n := &doc.Node{Type: "codeBlock", Attrs: map[string]any{"language": nil}}
			if body != "" {
				n.Content = []*doc.Node{{Type: "text", Text: body}}
			}
			out = append(out, n)
		case x.T == "para" && x.Quote:
			q := &doc.Node{Type: "blockquote"}
			for i < len(in) && in[i].T == "para" && in[i].Quote {
				if p := b.para(in[i]); p != nil {
					q.Content = append(q.Content, p)
				}
				i++
			}
			if len(q.Content) > 0 {
				out = append(out, q)
			}
		default:
			out = append(out, b.block(x)...)
			i++
		}
	}
	return out
}

// lists builds nested lists from a run that starts with a list item:
// each item takes the following blocks that sit deeper as its children.
func (b *oneNoteDoc) lists(run []onenote.Block) []*doc.Node {
	var out []*doc.Node
	var cur *doc.Node
	for i := 0; i < len(run); {
		it := run[i]
		j := i + 1
		for j < len(run) && run[j].Depth > it.Depth {
			j++
		}
		if !isListItem(it) {
			// A deeper paragraph without a marker before any item of
			// its own level: a plain paragraph.
			out = append(out, b.block(it)...)
			cur = nil
			i = j
			continue
		}
		kind, item := "bulletList", "listItem"
		switch {
		case it.Todo != nil:
			kind, item = "taskList", "taskItem"
		case it.List == "ordered":
			kind = "orderedList"
		}
		if cur == nil || cur.Type != kind {
			cur = &doc.Node{Type: kind}
			if kind == "orderedList" {
				cur.Attrs = map[string]any{"start": float64(1)}
			}
			out = append(out, cur)
		}
		first := b.para(it)
		if first == nil || first.Type != "paragraph" {
			first = &doc.Node{Type: "paragraph"}
		}
		li := &doc.Node{Type: item, Content: []*doc.Node{first}}
		if it.Todo != nil {
			li.Attrs = map[string]any{"checked": *it.Todo}
		}
		if j > i+1 {
			li.Content = append(li.Content, b.flow(run[i+1:j])...)
		}
		cur.Content = append(cur.Content, li)
		i = j
	}
	return out
}

// block turns one block that is not part of a list into document blocks.
func (b *oneNoteDoc) block(x onenote.Block) []*doc.Node {
	switch x.T {
	case "para":
		if p := b.para(x); p != nil {
			return []*doc.Node{p}
		}
	case "table":
		return b.table(x)
	case "image":
		if n := b.image(x); n != nil {
			return []*doc.Node{n}
		}
	case "file":
		data := b.blob(x.Blob)
		if len(data) == 0 {
			b.skip("the attached file " + x.Name + " (empty)")
			return nil
		}
		key := fmt.Sprintf("onenote:%d", x.Blob)
		b.files[key] = File{Name: x.Name, Data: data}
		return []*doc.Node{{Type: "attachment", Attrs: map[string]any{"src": key, "name": x.Name}}}
	case "ink":
		if n := b.ink(x); n != nil {
			return []*doc.Node{n}
		}
	}
	return nil
}

// para is a paragraph (or heading) with its text; nil when it has none.
func (b *oneNoteDoc) para(x onenote.Block) *doc.Node {
	inl := b.inline(x.Runs)
	if len(inl) == 0 {
		return nil
	}
	if b.firstText == "" {
		b.firstText = plainRuns(x.Runs)
	}
	if prefix := tagPrefix(x.Tags); prefix != "" {
		inl = append([]*doc.Node{{Type: "text", Text: prefix}}, inl...)
	}
	if x.Heading >= 1 && x.Heading <= 6 && !isListItem(x) {
		return &doc.Node{Type: "heading", Attrs: map[string]any{"level": float64(x.Heading)}, Content: inl}
	}
	return &doc.Node{Type: "paragraph", Content: inl}
}

// inline turns runs into text nodes with marks, line breaks into hard
// breaks. Superscript and subscript have no mark in Notes and stay plain.
func (b *oneNoteDoc) inline(runs []onenote.Run) []*doc.Node {
	var out []*doc.Node
	for _, r := range runs {
		var marks []doc.Mark
		if r.B {
			marks = append(marks, doc.Mark{Type: "bold"})
		}
		if r.I {
			marks = append(marks, doc.Mark{Type: "italic"})
		}
		if r.U {
			marks = append(marks, doc.Mark{Type: "underline"})
		}
		if r.S {
			marks = append(marks, doc.Mark{Type: "strike"})
		}
		if r.HL {
			marks = append(marks, doc.Mark{Type: "highlight"})
		}
		if href := b.link(r.Href); href != "" {
			marks = append(marks, doc.Mark{Type: "link", Attrs: map[string]any{"href": href}})
		}
		for i, line := range strings.Split(r.Text, "\n") {
			if i > 0 {
				out = append(out, &doc.Node{Type: "hardBreak"})
			}
			if line != "" {
				out = append(out, &doc.Node{Type: "text", Text: line, Marks: marks})
			}
		}
	}
	// No line breaks at the ends; no paragraph of spaces alone.
	for len(out) > 0 && out[len(out)-1].Type == "hardBreak" {
		out = out[:len(out)-1]
	}
	for len(out) > 0 && out[0].Type == "hardBreak" {
		out = out[1:]
	}
	blank := true
	for _, n := range out {
		if n.Type != "text" || strings.TrimSpace(n.Text) != "" {
			blank = false
		}
	}
	if blank {
		return nil
	}
	return out
}

// pageIDRe finds the page a onenote: link points at.
var pageIDRe = regexp.MustCompile(`(?i)page-id=(\{[0-9a-f-]{36}\})`)

// link is a link's address in Notes: a link to an imported page becomes
// a link to that page (note:<id>); web and mail addresses stay; a
// onenote: link to a page outside the import, and anything else, is left
// as plain text (counted for the report).
func (b *oneNoteDoc) link(href string) string {
	h := strings.TrimSpace(href)
	lower := strings.ToLower(h)
	switch {
	case h == "":
		return ""
	case strings.HasPrefix(lower, "onenote:"):
		if m := pageIDRe.FindStringSubmatch(h); m != nil {
			if id, ok := b.ids[strings.ToUpper(m[1])]; ok {
				return doc.NoteScheme + id
			}
		}
		b.unresolved++
		return ""
	case strings.HasPrefix(lower, "http://"), strings.HasPrefix(lower, "https://"), strings.HasPrefix(lower, "mailto:"):
		return h
	}
	return ""
}

// tagPrefix shows note tags other than to-do boxes as a sign before the
// text (Notes has no tags on paragraphs): the common ones by their shape,
// the rest by name.
func tagPrefix(tags []onenote.Tag) string {
	var b strings.Builder
	for _, t := range tags {
		s := strings.ToLower(t.Shape)
		switch {
		case strings.Contains(s, "star"):
			b.WriteString("⭐ ")
		case strings.Contains(s, "question"):
			b.WriteString("❓ ")
		case strings.Contains(s, "exclamation") || strings.Contains(s, "highpriority"):
			b.WriteString("❗ ")
		case strings.Contains(s, "flag"):
			b.WriteString("🚩 ")
		case strings.Contains(s, "lightbulb") || strings.Contains(s, "idea"):
			b.WriteString("💡 ")
		case strings.TrimSpace(t.Label) != "":
			b.WriteString("[" + strings.TrimSpace(t.Label) + "] ")
		}
	}
	return b.String()
}

func plainRuns(runs []onenote.Run) string {
	var s strings.Builder
	for _, r := range runs {
		s.WriteString(r.Text)
	}
	return s.String()
}

// table: Markdown tables hold one line of text per cell, so a cell's
// paragraphs are joined with line breaks and its pictures (and other
// blocks) follow the table.
func (b *oneNoteDoc) table(x onenote.Block) []*doc.Node {
	t := &doc.Node{Type: "table"}
	var after []onenote.Block
	cols := 0
	for _, row := range x.Rows {
		cols = max(cols, len(row))
	}
	for ri, row := range x.Rows {
		r := &doc.Node{Type: "tableRow"}
		cellType := "tableCell"
		if ri == 0 {
			cellType = "tableHeader"
		}
		for ci := 0; ci < cols; ci++ {
			var inl []*doc.Node
			if ci < len(row) {
				for _, c := range row[ci] {
					if c.T != "para" {
						after = append(after, c)
						continue
					}
					p := b.inline(c.Runs)
					if len(p) == 0 {
						continue
					}
					if c.Todo != nil {
						box := "☐ "
						if *c.Todo {
							box = "☑ "
						}
						p = append([]*doc.Node{{Type: "text", Text: box}}, p...)
					} else if c.List != "" {
						p = append([]*doc.Node{{Type: "text", Text: "• "}}, p...)
					}
					if len(inl) > 0 {
						inl = append(inl, &doc.Node{Type: "hardBreak"})
					}
					inl = append(inl, p...)
				}
			}
			r.Content = append(r.Content, &doc.Node{Type: cellType,
				Attrs:   map[string]any{"colspan": float64(1), "rowspan": float64(1), "colwidth": nil},
				Content: []*doc.Node{{Type: "paragraph", Content: inl}}})
		}
		t.Content = append(t.Content, r)
	}
	out := []*doc.Node{}
	if cols > 0 {
		out = append(out, t)
	}
	for _, a := range after {
		out = append(out, b.block(a)...)
	}
	return out
}

func (b *oneNoteDoc) blob(i int) []byte {
	data, err := b.res.Blob(i)
	if err != nil {
		return nil
	}
	return data
}

func (b *oneNoteDoc) image(x onenote.Block) *doc.Node {
	data := b.blob(x.Blob)
	if len(data) == 0 {
		b.skip("a picture without its data")
		return nil
	}
	key := fmt.Sprintf("onenote:%d", x.Blob)
	name := x.Name
	if path.Ext(name) == "" {
		name += ".png"
	}
	b.files[key] = File{Name: name, Data: data}
	n := &doc.Node{Type: "image", Attrs: map[string]any{"src": key, "alt": nil, "title": nil}}
	if alt := strings.TrimSpace(x.Alt); alt != "" {
		n.Attrs["alt"] = alt
	}
	return n
}

// ink writes a drawing as Hearth's own ink file (web/src/screens/notes/
// ink.ts): the strokes as SVG lines any viewer shows, and the points in
// its metadata, so Notes' pen goes on editing them. OneNote's files keep
// no pen pressure, so every point has the editor's "no pressure" 0.5.
func (b *oneNoteDoc) ink(x onenote.Block) *doc.Node {
	if len(x.Strokes) == 0 {
		return nil
	}
	type stroke struct {
		ID string       `json:"id"`
		C  string       `json:"c"`
		S  float64      `json:"s"`
		P  [][3]float64 `json:"p"`
		HL bool         `json:"hl,omitempty"`
	}
	meta := struct {
		V       int      `json:"v"`
		W       float64  `json:"w"`
		H       float64  `json:"h"`
		Strokes []stroke `json:"strokes"`
	}{V: 1, W: x.W, H: x.H}
	var paths strings.Builder
	for _, s := range x.Strokes {
		color := s.C
		if !hexColor.MatchString(color) {
			color = "#1d1d1f"
		}
		st := stroke{ID: strokeID(), C: color, S: s.S, HL: s.HL}
		var pts strings.Builder
		for _, p := range s.P {
			st.P = append(st.P, [3]float64{p[0], p[1], 0.5})
			pts.WriteString(strconv.FormatFloat(p[0], 'f', -1, 64) + "," + strconv.FormatFloat(p[1], 'f', -1, 64) + " ")
		}
		opacity := ""
		if s.HL {
			opacity = ` stroke-opacity="0.35"`
		}
		fmt.Fprintf(&paths, `<polyline points="%s" fill="none" stroke="%s" stroke-width="%s" stroke-linecap="round" stroke-linejoin="round"%s/>`,
			strings.TrimSpace(pts.String()), color, strconv.FormatFloat(s.S, 'f', -1, 64), opacity)
		meta.Strokes = append(meta.Strokes, st)
	}
	js, err := json.Marshal(meta)
	if err != nil {
		return nil
	}
	// As ink.ts writes it: "<" and "&" never appear raw in the metadata.
	safe := strings.NewReplacer("<", `<`, "&", `&`).Replace(string(js))
	w, h := strconv.FormatFloat(x.W, 'f', -1, 64), strconv.FormatFloat(x.H, 'f', -1, 64)
	svg := `<svg xmlns="http://www.w3.org/2000/svg" width="` + w + `" height="` + h + `" viewBox="0 0 ` + w + ` ` + h + `"><metadata id="hearth-ink">` +
		safe + `</metadata>` + paths.String() + "</svg>\n"
	key := fmt.Sprintf("onenote:ink:%d", len(b.files))
	b.files[key] = File{Name: "drawing" + doc.InkSuffix, Data: []byte(svg)}
	return &doc.Node{Type: "ink", Attrs: map[string]any{"src": key}}
}

var hexColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// strokeID is a stroke's id as the editor makes them (12 hex digits).
func strokeID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
