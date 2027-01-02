// Package svgsafe makes an SVG safe to draw: one sanitiser for every SVG
// Hearth draws or hands out as its own (Files' previews and thumbnails,
// the SVG code view's live preview and its Clean action, Theming's logos
// and backgrounds, and later the Copilot's drawings).
//
// It is an allow-list, as the Markdown renderer is (web/src/ui/markdown):
// the document is parsed as XML and written out again with only the
// elements and attributes of static SVG drawing. Everything else goes:
// scripts, event handlers, foreignObject (HTML inside an SVG), animation
// (it can change a link into a script address), links, elements from
// other namespaces (editors' bookkeeping), DOCTYPEs and the entities they
// declare (so a "billion laughs" file fails to parse instead of growing),
// and every reference to anything outside the file: an href may point
// only at an element in the same file (#id) or, on a picture, carry the
// picture itself (data:image/png and the like, never another SVG); CSS
// may not import, may refer only to the file's own elements with url(),
// and is dropped whole when it uses escapes or functions that fetch.
//
// Why on the server and in Go: the result is what resvg draws for
// previews and what Theming serves on every page, so one implementation
// in one place is the rule; the browser never sees the unsanitised file
// inlined (Files shows SVGs as images, which run nothing either).
package svgsafe

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
)

// Limits bound what a file may cost to clean.
const (
	// MaxBytes is the largest SVG cleaned.
	MaxBytes = 16 << 20
	// MaxElements and MaxDepth stop a file built to exhaust the parser
	// (or resvg after it).
	MaxElements = 200_000
	MaxDepth    = 256
)

// ErrNotSVG is a file that is not an SVG document, or not well-formed.
var ErrNotSVG = errors.New("svgsafe: not a well-formed SVG")

// ErrTooLarge is a file over the limits.
var ErrTooLarge = errors.New("svgsafe: the SVG is too large or too deeply nested")

// Report says what was removed, so a person can be told.
type Report struct {
	// Removed lists the kinds removed ("script", "onload", "external
	// reference"), each once, sorted.
	Removed []string `json:"removed"`
	// Count is how many parts were removed in all.
	Count int `json:"count"`
}

// Changed reports whether anything was removed.
func (r Report) Changed() bool { return r.Count > 0 }

const (
	nsSVG   = "http://www.w3.org/2000/svg"
	nsXLink = "http://www.w3.org/1999/xlink"
	nsXML   = "http://www.w3.org/XML/1998/namespace"
)

// Clean parses an SVG and writes the safe form.
func Clean(src []byte) ([]byte, Report, error) {
	if len(src) > MaxBytes {
		return nil, Report{}, ErrTooLarge
	}
	c := cleaner{removed: map[string]bool{}}
	out, err := c.run(src)
	if err != nil {
		return nil, Report{}, err
	}
	rep := Report{Count: c.count}
	for k := range c.removed {
		rep.Removed = append(rep.Removed, k)
	}
	sort.Strings(rep.Removed)
	return out, rep, nil
}

// Is reports whether data starts like an SVG document (after an XML
// declaration, comments and a DOCTYPE), for callers that must decide
// whether to clean.
func Is(data []byte) bool {
	head := data[:min(len(data), 4096)]
	head = bytes.TrimPrefix(head, []byte("\xef\xbb\xbf"))
	return bytes.HasPrefix(bytes.TrimSpace(head), []byte("<")) && bytes.Contains(head, []byte("<svg"))
}

type cleaner struct {
	buf      bytes.Buffer
	removed  map[string]bool
	count    int
	elements int
	// skip > 0 while inside an element that is dropped with its content.
	skip int
	// stack holds, per open element, whether it was written (false for
	// an unwrapped element: its children stay, its tags go) and whether
	// it is <style>.
	stack  []frame
	rooted bool
	// css gathers the open <style>'s text: a comment or CDATA section in
	// it splits the text, and only the whole can be checked.
	css strings.Builder
}

type frame struct {
	written bool
	style   bool
	name    string
}

func (c *cleaner) drop(what string) {
	c.removed[what] = true
	c.count++
}

func (c *cleaner) run(src []byte) ([]byte, error) {
	d := xml.NewDecoder(bytes.NewReader(src))
	d.Strict = true
	// No entity beyond XML's five: a DOCTYPE's own entities are never
	// expanded, so a reference to one is a parse error.
	d.Entity = nil
	for {
		tok, err := d.RawToken()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrNotSVG, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if err := c.start(t); err != nil {
				return nil, err
			}
		case xml.EndElement:
			c.end()
		case xml.CharData:
			c.text(t)
		case xml.Directive:
			// <!DOCTYPE ...> with its entity declarations.
			c.drop("doctype")
		case xml.ProcInst:
			// xml-stylesheet and the like can fetch; the XML declaration
			// itself is written anew.
			if t.Target != "xml" {
				c.drop("processing instruction")
			}
		case xml.Comment:
			// Left out: nothing in a comment is drawn.
		}
	}
	if !c.rooted || len(c.stack) != 0 {
		return nil, ErrNotSVG
	}
	return append([]byte(`<?xml version="1.0" encoding="UTF-8"?>`+"\n"), c.buf.Bytes()...), nil
}

// RawToken keeps prefixes as written (Space holds the prefix, not the
// URL): resolve maps the few prefixes SVG uses to their namespaces from
// the declarations in scope.
func (c *cleaner) start(t xml.StartElement) error {
	c.elements++
	if c.elements > MaxElements || len(c.stack) >= MaxDepth {
		return ErrTooLarge
	}
	if c.skip > 0 {
		c.skip++
		return nil
	}
	if len(c.stack) == 0 {
		if c.rooted || t.Name.Local != "svg" || (t.Name.Space != "" && t.Name.Space != "svg") {
			return ErrNotSVG
		}
		c.rooted = true
	}
	if len(c.stack) > 0 && c.stack[len(c.stack)-1].style {
		c.drop("element in a style")
		c.skip = 1
		return nil
	}
	name := t.Name.Local
	foreign := t.Name.Space != "" && t.Name.Space != "svg"
	switch {
	case foreign || dropWithContent[name]:
		what := name
		if foreign {
			what = "foreign element"
		}
		c.drop(what)
		c.skip = 1
		return nil
	case unwrap[name]:
		c.drop(name)
		c.stack = append(c.stack, frame{written: false, name: name})
		return nil
	case !elements[name]:
		c.drop("unknown element")
		c.skip = 1
		return nil
	}
	c.buf.WriteByte('<')
	c.buf.WriteString(name)
	if len(c.stack) == 0 {
		c.buf.WriteString(` xmlns="` + nsSVG + `" xmlns:xlink="` + nsXLink + `"`)
	}
	for _, a := range t.Attr {
		c.attr(name, a)
	}
	c.buf.WriteByte('>')
	c.stack = append(c.stack, frame{written: true, style: name == "style", name: name})
	return nil
}

func (c *cleaner) end() {
	if c.skip > 0 {
		c.skip--
		return
	}
	if len(c.stack) == 0 {
		return
	}
	f := c.stack[len(c.stack)-1]
	c.stack = c.stack[:len(c.stack)-1]
	if f.style {
		if css, ok := cleanCSS(c.css.String()); ok {
			_ = xml.EscapeText(&c.buf, []byte(css))
		} else {
			c.drop("unsafe style")
		}
		c.css.Reset()
	}
	if f.written {
		c.buf.WriteString("</" + f.name + ">")
	}
}

func (c *cleaner) text(t xml.CharData) {
	if c.skip > 0 || len(c.stack) == 0 {
		return
	}
	if c.stack[len(c.stack)-1].style {
		c.css.Write(t)
		return
	}
	_ = xml.EscapeText(&c.buf, t)
}

// attr writes one attribute if it is allowed and its value is safe.
func (c *cleaner) attr(el string, a xml.Attr) {
	prefix, local := a.Name.Space, a.Name.Local
	switch {
	case prefix == "" && local == "xmlns", prefix == "xmlns":
		return // namespaces are declared once on the root
	case prefix == "xml" && local == "space":
		c.write("xml:space", a.Value)
		return
	case prefix == "xlink" && local == "href", prefix == "" && local == "href":
		if v, ok := safeHref(el, a.Value); ok {
			c.write("href", v)
		} else {
			c.drop("external reference")
		}
		return
	case prefix != "":
		c.drop("foreign attribute")
		return
	case strings.HasPrefix(strings.ToLower(local), "on"):
		c.drop("event handler")
		return
	case !attributes[local]:
		c.drop("unknown attribute")
		return
	}
	v := a.Value
	if local == "style" {
		css, ok := cleanCSS(v)
		if !ok {
			c.drop("unsafe style")
			return
		}
		v = css
	} else if !safeValue(v) {
		c.drop("external reference")
		return
	}
	c.write(local, v)
}

func (c *cleaner) write(name, v string) {
	c.buf.WriteByte(' ')
	c.buf.WriteString(name)
	c.buf.WriteString(`="`)
	_ = xml.EscapeText(&c.buf, []byte(v))
	c.buf.WriteByte('"')
}

// pictureData are the embedded picture types an <image> may carry.
var pictureData = []string{"data:image/png;", "data:image/jpeg;", "data:image/jpg;", "data:image/gif;", "data:image/webp;"}

// safeHref allows a reference to an element of the same file, and on a
// picture element the picture itself as data.
func safeHref(el, v string) (string, bool) {
	t := strings.TrimSpace(v)
	if strings.HasPrefix(t, "#") && !strings.ContainsAny(t, "():/\\") {
		return t, true
	}
	if el == "image" || el == "feImage" {
		l := strings.ToLower(t)
		for _, p := range pictureData {
			if strings.HasPrefix(l, p) && strings.Contains(l[:min(len(l), 40)], ";base64,") {
				return t, true
			}
		}
	}
	return "", false
}

// lowerCompact is v lowercased without spaces and control characters,
// which browsers skip inside a scheme ("java\tscript:").
func lowerCompact(v string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(v) {
		if r > ' ' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// safeValue refuses a value that names a script address or refers to
// anything outside the file: through url(), the other functions that
// fetch, or any of them spelled with a CSS escape.
func safeValue(v string) bool {
	l := lowerCompact(v)
	if strings.Contains(l, "javascript:") || strings.Contains(l, "vbscript:") || strings.Contains(l, "data:text") ||
		strings.Contains(l, "image-set(") || strings.Contains(l, "src(") || strings.Contains(l, `\`) && strings.Contains(l, "(") {
		return false
	}
	return urlsLocal(l)
}

// urlsLocal checks every url( ... ) in a lowercased, space-free value
// points at the file itself (#id).
func urlsLocal(l string) bool {
	for {
		i := strings.Index(l, "url(")
		if i < 0 {
			return true
		}
		inner := strings.TrimLeft(l[i+4:], `"'`)
		if !strings.HasPrefix(inner, "#") {
			return false
		}
		l = l[i+4:]
	}
}

// cssDenied are what makes CSS fetch or run: imports, fonts from
// elsewhere, image-set and src(), old script hooks, and escapes, which
// could spell any of them in a form a check cannot see.
var cssDenied = []string{"@import", "@font-face", "image-set(", "src(", "expression(", "behavior:", "-moz-binding", "javascript:", "vbscript:", `\`, "@namespace"}

// cleanCSS returns CSS without comments if it is safe, or false.
func cleanCSS(css string) (string, bool) {
	// Comments go first, so they cannot hide a denied word. One pass: a
	// file may hold millions of them.
	var b strings.Builder
	for rest := css; ; {
		before, after, found := strings.Cut(rest, "/*")
		b.WriteString(before)
		if !found {
			break
		}
		if _, rest, found = strings.Cut(after, "*/"); !found {
			break
		}
		b.WriteByte(' ')
	}
	css = b.String()
	l := lowerCompact(css)
	for _, d := range cssDenied {
		if strings.Contains(l, strings.ReplaceAll(d, " ", "")) {
			return "", false
		}
	}
	if !urlsLocal(l) {
		return "", false
	}
	return css, true
}
