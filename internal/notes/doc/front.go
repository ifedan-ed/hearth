package doc

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Front matter: the lines between "---" fences at the top of a page file.
//
// Hearth owns four keys (hearth-id, created, order, also-in), reads two
// more it does not write (onenote-level, template), and writes the
// person's own list of tags (tags) only when they change it. Every
// other line is somebody else's (Obsidian's aliases, Joplin's source, an
// editor's own keys) and is copied exactly as it was: Hearth sets its keys
// in place, line by line, and never re-serialises the YAML (B3, step 6 of
// docs/notes-v2.md). That is why the front matter is kept here as its own
// lines and not as a parsed map: a YAML library would reorder keys,
// requote strings and drop comments.

// Hearth's own front matter keys, in the order Hearth writes them.
const (
	KeyID      = "hearth-id"
	KeyCreated = "created"
	KeyOrder   = "order"
	KeyAlsoIn  = "also-in"
	// KeyTags is the person's list of tags, shared with other tools: set
	// when they add or remove one, in the form the file has it in.
	KeyTags = "tags"
)

// ownKeys are the keys Hearth writes, in the order a new page has them.
var ownKeys = []string{KeyID, KeyCreated, KeyOrder, KeyAlsoIn}

// Meta is a page's front matter as Hearth reads it. ID ties the file to
// Hearth's index even after a sync client rewrites it; Created is when
// the page was made; Order is its place among its siblings (a fractional
// key, compared as a string: docs/notes-syntax/README.md, "Order");
// AlsoIn lists the other sections that show the page, as
// "Notebook/Section" from /Notebooks. Tags are the person's, written only
// by a change of them; Level (the OneNote importer's subpage level) is
// read, never written.
type Meta struct {
	ID      string
	Created time.Time
	Order   string
	AlsoIn  []string
	Tags    []string
	Level   int
	// Extra holds the front matter lines that are not Hearth's own keys,
	// untouched and in order (Render writes them after Hearth's keys).
	Extra []string
}

// frontMatter is where the front matter sits in a file: the byte offsets
// of its lines between the fences, and where the Markdown body starts.
type frontMatter struct {
	present bool
	// lines are the lines between the fences, without their line endings;
	// start is the offset of the first one.
	lines []string
	start int
	// end is the offset just past the closing fence's line ending: the
	// body starts here.
	end int
}

// bomLen is the length of the byte-order mark at the start of src (0 or
// 3).
func bomLen(src []byte) int {
	if len(src) >= 3 && src[0] == 0xEF && src[1] == 0xBB && src[2] == 0xBF {
		return 3
	}
	return 0
}

// unfenced is a body that will stand at the top of its file (no front
// matter written before it, after the file's byte-order mark bom) made
// sure not to read as front matter. A body whose first line is a
// horizontal rule written "---" and which has another "---" line further
// down would be read as front matter holding everything between: the
// writer's own "---" for a rule, or kept blocks brought together by an
// edit (the paragraph above a rule deleted). The first rule is then
// written "***", the same rule, three bytes for three so the save's
// source map still holds. Any other body is returned as it is.
func unfenced(bom, body []byte) []byte {
	file := append(append(make([]byte, 0, len(bom)+len(body)), bom...), body...)
	if !readFront(file).present {
		return body
	}
	// Where the fence starts in body: past the mark the reader skips,
	// which may be the body's own when the file has none.
	at := bomLen(file) - len(bom)
	out := append([]byte(nil), body...)
	copy(out[at:], "***")
	return out
}

// readFront finds the front matter of a file (after a byte-order mark).
// A file whose first line is "---" but which has no closing "---" has no
// front matter: the whole file is Markdown (a thematic break, then text).
func readFront(src []byte) frontMatter {
	at := bomLen(src)
	s := string(src[at:])
	first, rest, ok := strings.Cut(s, "\n")
	if !ok || strings.TrimRight(first, "\r") != "---" {
		return frontMatter{end: at}
	}
	start := at + len(first) + 1
	var lines []string
	off := start
	for {
		line, more, ok := strings.Cut(rest, "\n")
		if strings.TrimRight(line, "\r") == "---" {
			end := off + len(line)
			if ok {
				end++
			}
			return frontMatter{present: true, lines: lines, start: start, end: end}
		}
		if !ok {
			return frontMatter{end: at}
		}
		lines = append(lines, strings.TrimRight(line, "\r"))
		off += len(line) + 1
		rest = more
	}
}

// keyOf is the top-level key a front matter line sets ("" for a
// continuation line, a list item, a comment or a blank line).
func keyOf(line string) string {
	if line == "" || line[0] == ' ' || line[0] == '\t' || line[0] == '-' || line[0] == '#' {
		return ""
	}
	k, _, ok := strings.Cut(line, ":")
	if !ok {
		return ""
	}
	return strings.TrimSpace(k)
}

// blockEnd is the end of the key whose line is lines[i]: the indented or
// list-item lines below it (a block list) belong to it.
func blockEnd(lines []string, i int) int {
	j := i + 1
	for j < len(lines) && lines[j] != "" && keyOf(lines[j]) == "" && lines[j][0] != '#' {
		j++
	}
	return j
}

// keyBlock is the lines of one key, as [from, to).
func keyBlock(lines []string, key string) (from, to int, ok bool) {
	for i, l := range lines {
		if keyOf(l) == key {
			return i, blockEnd(lines, i), true
		}
	}
	return 0, 0, false
}

// scalar reads a key's value on its own line: unquoted, without a
// trailing comment.
func scalar(v string) string {
	v = strings.TrimSpace(v)
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		if s, err := strconv.Unquote(v); err == nil {
			return s
		}
		return v[1 : len(v)-1]
	}
	if len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'' {
		return strings.ReplaceAll(v[1:len(v)-1], "''", "'")
	}
	if i := strings.Index(v, " #"); i >= 0 {
		v = strings.TrimSpace(v[:i])
	}
	return v
}

// listValue reads a key's value as a list: a flow list ([a, "b c"]), a block
// list (the "- item" lines below the key) or one scalar.
func listValue(lines []string) []string {
	if len(lines) == 0 {
		return nil
	}
	_, v, _ := strings.Cut(lines[0], ":")
	// A flow list may run over several lines.
	all := strings.TrimSpace(v + " " + strings.Join(lines[1:], " "))
	v = strings.TrimSpace(v)
	var out []string
	switch {
	case strings.HasPrefix(all, "["):
		inner := strings.TrimSuffix(strings.TrimPrefix(all, "["), "]")
		for _, part := range splitFlow(inner) {
			if s := scalar(part); s != "" {
				out = append(out, s)
			}
		}
	case v == "":
		for _, l := range lines[1:] {
			t := strings.TrimSpace(l)
			if item, ok := strings.CutPrefix(t, "-"); ok {
				if s := scalar(item); s != "" {
					out = append(out, s)
				}
			}
		}
	default:
		if s := scalar(v); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// splitFlow splits a flow list's inside on the commas outside quotes.
func splitFlow(s string) []string {
	var out []string
	var quote byte
	start := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0 && c == '\\' && quote == '"':
			i++
		case quote != 0 && c == quote:
			quote = 0
		case quote == 0 && (c == '"' || c == '\''):
			quote = c
		case quote == 0 && c == ',':
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

// createdLayouts are the times of creation other programs write: Obsidian's,
// Joplin's, a plain date.
var createdLayouts = []string{time.RFC3339, "2006-01-02 15:04:05Z07:00", "2006-01-02 15:04:05", "2006-01-02T15:04:05",
	"2006-01-02 15:04", "2006-01-02T15:04", time.DateOnly}

// readCreated reads a created key's value (UTC where it names no zone).
func readCreated(v string) (time.Time, bool) {
	for _, layout := range createdLayouts {
		if t, err := time.Parse(layout, v); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// HasCreated: the file says when the page was made, in Hearth's words or
// in others that Hearth does not read.
func (m Meta) HasCreated() bool {
	_, _, ok := keyBlock(m.Extra, KeyCreated)
	return ok || !m.Created.IsZero()
}

// WithoutKeys is front matter lines without those of some keys.
func WithoutKeys(lines []string, keys ...string) []string {
	out := slices.Clone(lines)
	for _, k := range keys {
		for {
			from, to, ok := keyBlock(out, k)
			if !ok {
				break
			}
			out = slices.Delete(out, from, to)
		}
	}
	return out
}

// parseMeta reads Hearth's view of the front matter lines.
func parseMeta(lines []string) Meta {
	var m Meta
	for i := 0; i < len(lines); {
		key := keyOf(lines[i])
		if key == "" {
			m.Extra = append(m.Extra, lines[i])
			i++
			continue
		}
		end := blockEnd(lines, i)
		block := lines[i:end]
		_, v, _ := strings.Cut(lines[i], ":")
		switch key {
		case KeyID:
			m.ID = scalar(v)
		case KeyCreated:
			if t, ok := readCreated(scalar(v)); ok {
				m.Created = t
			} else {
				// Not a time Hearth reads: somebody else's line, kept.
				m.Extra = append(m.Extra, block...)
			}
		case KeyOrder:
			m.Order = scalar(v)
		case KeyAlsoIn:
			m.AlsoIn = listValue(block)
		default:
			switch key {
			case KeyTags:
				m.Tags = listValue(block)
			case "onenote-level":
				m.Level, _ = strconv.Atoi(scalar(v))
			}
			m.Extra = append(m.Extra, block...)
		}
		i = end
	}
	return m
}

// SplitMeta separates a file's front matter from its Markdown body.
func SplitMeta(src []byte) (Meta, []byte) {
	fm := readFront(src)
	return parseMeta(fm.lines), src[fm.end:]
}

// ownLines are the lines Hearth writes for its own keys of m (only the
// keys that are set).
func ownLines(m Meta) map[string]string {
	out := map[string]string{}
	if m.ID != "" {
		out[KeyID] = KeyID + ": " + m.ID
	}
	if !m.Created.IsZero() {
		out[KeyCreated] = KeyCreated + ": " + m.Created.UTC().Format(time.RFC3339)
	}
	if m.Order != "" {
		out[KeyOrder] = KeyOrder + ": " + m.Order
	}
	if len(m.AlsoIn) > 0 {
		b, _ := json.Marshal(m.AlsoIn)
		out[KeyAlsoIn] = KeyAlsoIn + ": " + strings.ReplaceAll(string(b), `","`, `", "`)
	}
	return out
}

// renderFront writes the front matter of a new page: Hearth's keys, then
// the extra lines ("" when there is nothing to write).
func renderFront(m Meta) string {
	own := ownLines(m)
	if len(own) == 0 && len(m.Extra) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("---\n")
	for _, k := range ownKeys {
		if l, ok := own[k]; ok {
			b.WriteString(l + "\n")
		}
	}
	for _, l := range m.Extra {
		b.WriteString(l + "\n")
	}
	b.WriteString("---\n\n")
	return b.String()
}

// MetaChange is what a save changes in the front matter: each of
// Hearth's keys given is set (an empty value removes the key); keys not
// given are left exactly as they are.
type MetaChange struct {
	ID      *string
	Created *time.Time
	Order   *string
	AlsoIn  *[]string
	Tags    *[]string
}

// empty reports whether the change changes nothing.
func (c MetaChange) empty() bool {
	return c.ID == nil && c.Created == nil && c.Order == nil && c.AlsoIn == nil && c.Tags == nil
}

// lines are the new lines of each key the change sets ("" removes).
func (c MetaChange) lines() map[string]string {
	var m Meta
	set := map[string]bool{}
	if c.ID != nil {
		m.ID, set[KeyID] = *c.ID, true
	}
	if c.Created != nil {
		m.Created, set[KeyCreated] = *c.Created, true
	}
	if c.Order != nil {
		m.Order, set[KeyOrder] = *c.Order, true
	}
	if c.AlsoIn != nil {
		m.AlsoIn, set[KeyAlsoIn] = *c.AlsoIn, true
	}
	own := ownLines(m)
	out := map[string]string{}
	for k := range set {
		out[k] = own[k]
	}
	return out
}

// applyFront returns the file's front matter with the change made, as
// bytes (fences included, ending in nl), and whether anything changed.
// Lines of keys that are set are replaced where they stand; new keys go
// after the last of Hearth's keys already there, else first; every other
// line is the file's own, byte for byte (its line endings are nl, the
// file's). A file without front matter gets one only when a key is set.
func applyFront(fm frontMatter, src []byte, c MetaChange, nl string) (string, bool) {
	old := ""
	if fm.present {
		old = string(src[bomLen(src):fm.end])
	}
	if c.empty() {
		return old, false
	}
	lines := append([]string(nil), fm.lines...)
	set := c.lines()
	changed := false
	lastOwn := -1
	for _, k := range ownKeys {
		v, want := set[k]
		from, to, has := keyBlock(lines, k)
		switch {
		case !want:
			if has {
				lastOwn = max(lastOwn, from)
			}
			continue
		case has && v == "":
			lines = append(lines[:from], lines[to:]...)
			changed = true
		case has:
			if to-from != 1 || lines[from] != v {
				lines = append(lines[:from], append([]string{v}, lines[to:]...)...)
				changed = true
			}
			lastOwn = max(lastOwn, from)
		case v != "":
			at := lastOwn + 1
			lines = append(lines[:at], append([]string{v}, lines[at:]...)...)
			lastOwn = at
			changed = true
		}
	}
	if c.Tags != nil {
		from, to, has := keyBlock(lines, KeyTags)
		var now []string
		if has {
			now = listValue(lines[from:to])
		} else {
			from, to = lastOwn+1, lastOwn+1
		}
		if !slices.Equal(now, *c.Tags) {
			lines = slices.Concat(lines[:from], tagLines(lines[from:to], *c.Tags), lines[to:])
			changed = true
		}
	}
	if !changed {
		return old, false
	}
	if len(lines) == 0 && !fm.present {
		return "", false
	}
	var b strings.Builder
	b.WriteString("---" + nl)
	for _, l := range lines {
		b.WriteString(l + nl)
	}
	b.WriteString("---" + nl)
	if !fm.present {
		// A new front matter is set off from the text by a blank line, as
		// Hearth writes new pages.
		b.WriteString(nl)
	}
	return b.String(), true
}

// tagLines are the lines of the tags key: a list below it where the file
// has one so (block, its lines now), else a list on its line. None for no
// tags.
func tagLines(block, tags []string) []string {
	if len(tags) == 0 {
		return nil
	}
	quoted := make([]string, len(tags))
	for i, t := range tags {
		quoted[i] = tagScalar(t)
	}
	if len(block) > 1 {
		if at := strings.IndexByte(block[1], '-'); at >= 0 && strings.TrimSpace(block[1][:at]) == "" {
			out := []string{KeyTags + ":"}
			for _, q := range quoted {
				out = append(out, block[1][:at]+"- "+q)
			}
			return out
		}
	}
	return []string{KeyTags + ": [" + strings.Join(quoted, ", ") + "]"}
}

// TagLines are the front matter lines of a new page with these tags.
func TagLines(tags []string) []string { return tagLines(nil, tags) }

// plainTagRe is a tag YAML reads as itself without quotes; the words it
// would read as true, false or nothing are the exceptions.
var plainTagRe = regexp.MustCompile(`^[\p{L}_][\p{L}\p{N}_/-]*$`)

func tagScalar(t string) string {
	switch strings.ToLower(t) {
	case "true", "false", "yes", "no", "on", "off", "y", "n", "null":
	default:
		if plainTagRe.MatchString(t) {
			return t
		}
	}
	return strconv.Quote(t)
}
