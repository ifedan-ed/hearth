// Package doc turns a note's Markdown file into the editor's document and
// back. A page is a Markdown file in the person's Files (so sync clients
// and other editors see plain text, as Joplin keeps notes); the web
// editor (Tiptap, on ProseMirror) works on a tree of typed nodes. The
// browser never parses Markdown or HTML strings (the page's Trusted Types
// policy forbids string-to-HTML sinks), so the conversion lives here, in
// one place, for loading, saving, search and imports alike.
//
// The node and mark names are Tiptap's (paragraph, heading, bulletList,
// taskItem, bold, link...), plus Hearth's own: three block atoms that
// point at files beside the page (ink, a stylus drawing, *.ink.svg;
// sketch, an Excalidraw scene, *.excalidraw.png; attachment, any other
// file), and two that hold Markdown the editor does not model, shown as
// their source: "markdown" (a block: raw HTML, footnotes, math, a
// reference definition, a comment) and "markdownInline" (a piece of a
// line: an embed, inline HTML, a footnote mark, a block id).
//
// The format is specified in docs/notes-syntax/README.md, with the cases
// both readers (this one and the phone app's) must pass in
// docs/notes-syntax/vectors. Three promises hold this package together,
// each with the test that proves it (docs/notes-v2.md, B3):
//
//   - P2, identity: a file read and saved with no edit is the same bytes
//     (TestVectors, TestWorldIdentity, FuzzRead, TestCorpus).
//   - P3, locality: an edit to one block changes only that block's bytes;
//     inside a list or quote, only that item (TestWorldLocality).
//   - P4, the unknown survives: what the editor does not model comes back
//     byte for byte even when the block beside it is edited
//     (TestCorpus, TestWorldLocality on the outside pages).
//
// P1 (nothing written when nothing changed) and P5 (every write
// conditional, the old content a version) are the service's
// (internal/notes, TestNotesP1, TestNotesP5).
package doc

import (
	"maps"
	"regexp"
	"strings"
	"unicode"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

// Node is one node of the editor's document, in ProseMirror's JSON shape.
type Node struct {
	Type    string         `json:"type"`
	Attrs   map[string]any `json:"attrs,omitempty"`
	Content []*Node        `json:"content,omitempty"`
	Text    string         `json:"text,omitempty"`
	Marks   []Mark         `json:"marks,omitempty"`
}

// Mark is a span's formatting: bold, italic, strike, code, underline,
// highlight or link (attrs.href).
type Mark struct {
	Type  string         `json:"type"`
	Attrs map[string]any `json:"attrs,omitempty"`
}

// Resource file suffixes for the block atoms.
const (
	InkSuffix    = ".ink.svg"
	SketchSuffix = ".excalidraw.png"
	// ResourceDir is the folder, in each notebook, that holds the files
	// pages show (images, ink, sketches, attachments).
	ResourceDir = "_resources"
)

// NoteScheme starts a link to another page by its id, note:<page id>:
// the form before syntax v2, read forever and never written for a new
// link (the migration and any rewrite of the block turn it into a wiki
// link).
const NoteScheme = "note:"

// WikiScheme starts the address of a wiki link in the document:
// wiki:<target as written>, from [[target]] or [[target|text]]. The
// target is kept as the file has it (escapes and all), so the writer puts
// back the same bytes; Target reads it.
const WikiScheme = "wiki:"

// attr reads a string attribute.
func (n *Node) attr(k string) string {
	if n == nil || n.Attrs == nil {
		return ""
	}
	switch v := n.Attrs[k].(type) {
	case string:
		return v
	}
	return ""
}

// intAttr reads a number attribute (JSON numbers arrive as float64).
func (n *Node) intAttr(k string, def int) int {
	if n == nil || n.Attrs == nil {
		return def
	}
	switch v := n.Attrs[k].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case int64:
		return int(v)
	}
	return def
}

// boolAttr reads a true/false attribute.
func (n *Node) boolAttr(k string) bool {
	if n == nil || n.Attrs == nil {
		return false
	}
	b, _ := n.Attrs[k].(bool)
	return b
}

// Walk calls fn for n and every node below it, depth first.
func Walk(n *Node, fn func(*Node)) {
	if n == nil {
		return
	}
	fn(n)
	for _, c := range n.Content {
		Walk(c, fn)
	}
}

// PlainText is the document's words, one block a line: what search reads
// and the dashboard shows.
func PlainText(d *Node) string {
	var b strings.Builder
	var walk func(n *Node)
	walk = func(n *Node) {
		switch n.Type {
		case "text":
			b.WriteString(n.Text)
			return
		case "hardBreak":
			b.WriteByte('\n')
			return
		case "image", "ink", "sketch":
			if alt := n.attr("alt"); alt != "" {
				b.WriteString(alt)
			}
		case "attachment":
			b.WriteString(n.attr("name"))
		case "markdownInline":
			if ps := pictures(n.attr("source")); len(ps) > 0 {
				for _, p := range ps {
					b.WriteString(p.alt)
				}
			} else {
				b.WriteString(n.attr("source"))
			}
		}
		for _, c := range n.Content {
			walk(c)
		}
		switch n.Type {
		case "paragraph", "heading", "codeBlock", "markdown", "image", "ink", "sketch", "attachment", "tableCell", "tableHeader":
			b.WriteByte('\n')
		}
	}
	walk(d)
	return strings.TrimSpace(b.String())
}

// NoteIDs are the page ids a document links to in the old form
// ([text](note:<id>)), each once.
func NoteIDs(d *Node) []string {
	seen := map[string]bool{}
	var out []string
	Walk(d, func(n *Node) {
		for _, m := range n.Marks {
			if m.Type != "link" {
				continue
			}
			if id, ok := strings.CutPrefix(markHref(m), NoteScheme); ok && id != "" && !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	})
	return out
}

// PageLink is one link from a page to another, as written: by name (a
// wiki link or embed: Target, Anchor) or, in the old form, by id (ID).
type PageLink struct {
	Target string `json:"target,omitempty"`
	Anchor string `json:"anchor,omitempty"`
	ID     string `json:"id,omitempty"`
	Embed  bool   `json:"embed,omitempty"`
}

// PageLinks are the links a document makes to pages, in order, each
// once: wiki links, embeds (kept as source chips, read here) and the old
// note: links.
func PageLinks(d *Node) []PageLink {
	seen := map[PageLink]bool{}
	var out []PageLink
	add := func(l PageLink) {
		if !seen[l] {
			seen[l] = true
			out = append(out, l)
		}
	}
	Walk(d, func(n *Node) {
		if n.Type == "markdownInline" {
			if raw, _, ok := embed(n.attr("source")); ok {
				t, a := Target(raw)
				add(PageLink{Target: t, Anchor: a, Embed: true})
			}
			return
		}
		for _, m := range n.Marks {
			if m.Type != "link" {
				continue
			}
			href := markHref(m)
			if raw, ok := strings.CutPrefix(href, WikiScheme); ok {
				t, a := Target(raw)
				add(PageLink{Target: t, Anchor: a})
			} else if id, ok := strings.CutPrefix(href, NoteScheme); ok && id != "" {
				add(PageLink{ID: id})
			}
		}
	})
	return out
}

// MapTargets is a copy of a document with the pages its links by name and
// its embeds name mapped by f: the link as written in, its new target out
// (escaped, without the anchor), or "" to leave it. Anchors and shown
// texts stay. The bool says whether any changed.
func MapTargets(d *Node, f func(PageLink) string) (*Node, bool) {
	changed := false
	raw := func(raw string, embed bool) string {
		t, a := Target(raw)
		to := f(PageLink{Target: t, Anchor: a, Embed: embed})
		if to == "" {
			return raw
		}
		changed = true
		return to + raw[anchorAt(raw):]
	}
	out := rewritten(d, func(href string) string {
		if r, ok := strings.CutPrefix(href, WikiScheme); ok {
			return WikiScheme + raw(r, false)
		}
		return href
	})
	Walk(out, func(n *Node) {
		if n.Type != "markdownInline" {
			return
		}
		r, rest, ok := embed(n.attr("source"))
		if !ok {
			return
		}
		if to := raw(r, true); to != r {
			// The copy shares its attributes with the document it is of.
			n.Attrs = maps.Clone(n.Attrs)
			n.Attrs["source"] = "![[" + to + rest + "]]"
		}
	})
	return out, changed
}

// embed is what a source chip shows of another page or file: the target
// as written, and what follows it ("|300"; in a table's cell "\|300").
func embed(source string) (raw, rest string, ok bool) {
	raw, ok = strings.CutPrefix(source, "![[")
	if !ok || !strings.HasSuffix(raw, "]]") {
		return "", "", false
	}
	raw = strings.TrimSuffix(raw, "]]")
	if i := strings.IndexByte(raw, '|'); i >= 0 {
		if i > 0 && raw[i-1] == '\\' {
			i--
		}
		raw, rest = raw[:i], raw[i:]
	}
	return raw, rest, true
}

// anchorAt is where a raw target's '#' is (its length: none).
func anchorAt(raw string) int {
	for i := 0; i < len(raw); i++ {
		switch raw[i] {
		case '\\':
			i++
		case '#':
			return i
		}
	}
	return len(raw)
}

// Target splits a wiki link's raw target into the page's name or path
// and the anchor after '#' (a heading, or ^id for a block), with the
// backslash escapes removed.
func Target(raw string) (target, anchor string) {
	var b strings.Builder
	split := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		switch {
		case c == '\\' && i+1 < len(raw):
			i++
			b.WriteByte(raw[i])
		case c == '#' && !split:
			target, split = b.String(), true
			b.Reset()
		default:
			b.WriteByte(c)
		}
	}
	if !split {
		return strings.TrimSpace(b.String()), ""
	}
	return strings.TrimSpace(target), strings.TrimSpace(b.String())
}

// hashtagRe finds a tag in text: '#' after the start or a space, then
// letters, digits, '_', '-' and '/' (Obsidian's rule; a tag of digits
// alone is not one).
var hashtagRe = regexp.MustCompile(`(?:^|[\s(\[])#([\p{L}\p{N}_/-]+)`)

// Tags are the tags written in a document's text (not in code), in
// order, each once, without '#'.
func Tags(d *Node) []string {
	seen := map[string]bool{}
	var out []string
	var walk func(n *Node)
	walk = func(n *Node) {
		if n.Type == "codeBlock" || n.Type == "markdown" {
			return
		}
		if n.Type == "text" && !hasMark(n.Marks, "code") && strings.IndexByte(n.Text, '#') >= 0 {
			for _, m := range hashtagRe.FindAllStringSubmatch(n.Text, -1) {
				t := strings.Trim(m[1], "/")
				if t == "" || strings.IndexFunc(t, func(r rune) bool { return !unicode.IsDigit(r) }) < 0 || seen[strings.ToLower(t)] {
					continue
				}
				seen[strings.ToLower(t)] = true
				out = append(out, t)
			}
		}
		for _, c := range n.Content {
			walk(c)
		}
	}
	walk(d)
	return out
}

// RenameTags is a copy of a document with the tags in its text (not in
// code) mapped by f, and whether any changed.
func RenameTags(d *Node, f func(tag string) string) (*Node, bool) {
	changed := false
	var walk func(n *Node) *Node
	walk = func(n *Node) *Node {
		c := *n
		if n.Type == "codeBlock" || n.Type == "markdown" {
			return &c
		}
		if n.Type == "text" && !hasMark(n.Marks, "code") && strings.IndexByte(n.Text, '#') >= 0 {
			var b strings.Builder
			at := 0
			for _, m := range hashtagRe.FindAllStringSubmatchIndex(n.Text, -1) {
				raw := n.Text[m[2]:m[3]]
				t := strings.Trim(raw, "/")
				if to := f(t); to != t {
					from := m[2] + strings.Index(raw, t)
					b.WriteString(n.Text[at:from] + to)
					at = from + len(t)
					changed = true
				}
			}
			c.Text = b.String() + n.Text[at:]
		}
		if n.Content != nil {
			c.Content = make([]*Node, len(n.Content))
			for i, k := range n.Content {
				c.Content[i] = walk(k)
			}
		}
		return &c
	}
	out := walk(d)
	return out, changed
}

// CleanTag is a tag as a person typed it made one Notes can write
// anywhere: no '#', words joined with '-'. False when nothing of it can be
// a tag.
func CleanTag(s string) (string, bool) {
	s = strings.Join(strings.Fields(strings.TrimLeft(strings.TrimSpace(s), "#")), "-")
	s = strings.Trim(s, "/")
	m := hashtagRe.FindStringSubmatch("#" + s)
	if s == "" || m == nil || m[1] != s || strings.IndexFunc(s, func(r rune) bool { return !unicode.IsDigit(r) }) < 0 {
		return "", false
	}
	return s, true
}

// Anchor is a place in a page a link can point at: a heading (Key its
// text) or a block with an id (Key "^id").
type Anchor struct {
	Key   string `json:"key"`
	Level int    `json:"level,omitempty"`
}

// Anchors are a document's headings and block ids, in order.
func Anchors(d *Node) []Anchor {
	var out []Anchor
	Walk(d, func(n *Node) {
		switch n.Type {
		case "heading":
			if t := strings.TrimSpace(PlainText(&Node{Type: "doc", Content: n.Content})); t != "" {
				out = append(out, Anchor{Key: t, Level: n.intAttr("level", 1)})
			}
		case "markdownInline":
			if src := n.attr("source"); blockIDRe.MatchString(" " + src) {
				out = append(out, Anchor{Key: src})
			}
		}
	})
	return out
}

// Resources are the relative paths of the files the document shows or
// links to (images, ink, sketches, attachments, links into _resources),
// each once: what moves with a page to another notebook.
func Resources(d *Node) []string {
	seen := map[string]bool{}
	var out []string
	add := func(src string) {
		if src == "" || seen[src] || !IsLocal(src) {
			return
		}
		seen[src] = true
		out = append(out, src)
	}
	Walk(d, func(n *Node) {
		switch n.Type {
		case "image", "ink", "sketch", "attachment":
			add(n.attr("src"))
		case "markdownInline":
			for _, p := range pictures(n.attr("source")) {
				add(p.src)
			}
		}
		for _, m := range n.Marks {
			if m.Type == "link" {
				href, _ := m.Attrs["href"].(string)
				if strings.Contains(href, ResourceDir+"/") {
					add(href)
				}
			}
		}
	})
	return out
}

// picture is one picture a source chip shows (pictures).
type picture struct{ alt, src string }

// pictures are the pictures a source chip holds: one in a heading, a
// table's cell or a link. None for a chip of another kind (an embed, a
// picture by reference).
func pictures(source string) []picture {
	if !strings.Contains(source, "![") || !strings.Contains(source, "](") {
		return nil
	}
	var out []picture
	src := []byte(source)
	_ = ast.Walk(md.Parser().Parse(text.NewReader(src)), func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if i, ok := n.(*ast.Image); ok && entering {
			out = append(out, picture{alt: plain(i, src), src: string(i.Destination)})
		}
		return ast.WalkContinue, nil
	})
	return out
}

// MapSrc maps the address of every picture and file d shows, in place.
func MapSrc(d *Node, f func(src string) string) {
	Walk(d, func(n *Node) {
		if src, ok := n.Attrs["src"].(string); ok {
			n.Attrs["src"] = f(src)
		} else if n.Type == "markdownInline" {
			source := n.attr("source")
			for _, p := range pictures(source) {
				from, to := "]("+dest(p.src), "]("+dest(f(p.src))
				source = strings.NewReplacer(from+")", to+")", from+" ", to+" ").Replace(source)
			}
			n.Attrs["source"] = source
		}
	})
}

// IsLocal reports whether a link or image source is a path beside the
// page rather than an address elsewhere or another page.
func IsLocal(src string) bool {
	if src == "" || strings.HasPrefix(src, "/") || strings.HasPrefix(src, "#") || strings.HasPrefix(src, NoteScheme) {
		return false
	}
	if i := strings.IndexByte(src, ':'); i > 0 && !strings.ContainsAny(src[:i], "/.") {
		return false // a scheme: https:, mailto:, data:
	}
	return true
}

// Empty is an empty document: one empty paragraph, as the editor makes.
func Empty() *Node {
	return &Node{Type: "doc", Content: []*Node{{Type: "paragraph"}}}
}
