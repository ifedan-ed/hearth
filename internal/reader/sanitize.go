package reader

import (
	"bytes"
	"fmt"
	"net/url"
	"path"
	"strings"

	"golang.org/x/net/html"
)

// A chapter is shown as plain, safe HTML that Hearth styles itself: the
// book's markup is kept only as far as it carries meaning (headings,
// paragraphs, emphasis, lists, tables, pictures, links), and everything
// that could act (scripts, event handlers, forms, frames, styles, links
// to other sites' resources) is dropped here, on the server, before the
// browser sees it. The browser cleans it once more with DOMPurify.
//
// The book's own CSS is left out: Hearth's reading column sets the type,
// colours and width the person chose, the same in every book.

// allowed are the elements kept, each with the attributes it may carry
// beyond the ones every element may (id, lang, dir, title).
var allowed = map[string][]string{
	"p": nil, "div": nil, "span": nil, "section": nil, "article": nil, "aside": nil, "header": nil,
	"footer": nil, "main": nil, "nav": nil, "figure": nil, "figcaption": nil, "blockquote": nil,
	"h1": nil, "h2": nil, "h3": nil, "h4": nil, "h5": nil, "h6": nil, "hgroup": nil,
	"em": nil, "strong": nil, "i": nil, "b": nil, "u": nil, "s": nil, "small": nil, "sub": nil, "sup": nil,
	"mark": nil, "del": nil, "ins": nil, "abbr": nil, "cite": nil, "q": nil, "dfn": nil, "kbd": nil,
	"samp": nil, "var": nil, "code": nil, "pre": nil, "br": nil, "hr": nil, "wbr": nil, "bdi": nil, "bdo": nil,
	"ruby": nil, "rt": nil, "rp": nil, "time": nil,
	"ul": nil, "ol": {"start", "reversed", "type"}, "li": {"value"}, "dl": nil, "dt": nil, "dd": nil,
	"table": nil, "caption": nil, "thead": nil, "tbody": nil, "tfoot": nil, "tr": nil,
	"td": {"colspan", "rowspan"}, "th": {"colspan", "rowspan", "scope"}, "colgroup": nil, "col": {"span"},
	"a": {"href"}, "img": {"src", "alt", "width", "height"},
}

// dropped are elements left out with everything inside them. Any other
// element not in allowed is unwrapped: its content stays, the tag goes.
var dropped = map[string]bool{
	"script": true, "style": true, "head": true, "title": true, "noscript": true, "template": true,
	"iframe": true, "frame": true, "frameset": true, "object": true, "embed": true, "applet": true,
	"input": true, "button": true, "select": true, "textarea": true, "option": true,
	"audio": true, "video": true, "source": true, "track": true, "canvas": true, "map": true,
	"link": true, "meta": true, "base": true,
}

// voids are written without a closing tag.
var voids = map[string]bool{"br": true, "hr": true, "img": true, "wbr": true, "col": true}

// empty are the elements that hold nothing and may come without a closing
// tag.
var empty = map[string]bool{"br": true, "hr": true, "img": true, "wbr": true, "col": true, "area": true, "base": true,
	"basefont": true, "embed": true, "frame": true, "input": true, "isindex": true, "link": true, "meta": true, "param": true,
	"source": true, "track": true}

// IDPrefix is put before every id from the book, so a book's ids never
// clash with the page's own; links to them use the same prefix.
const IDPrefix = "r-"

// Chapter returns chapter i as safe HTML. resourceURL turns a picture's
// path in the book into the address the browser fetches it from.
func (b *Book) Chapter(i int, resourceURL func(path string) string) (string, error) {
	if i < 0 || i >= len(b.Chapters) {
		return "", fmt.Errorf("reader: no chapter %d", i)
	}
	ch := b.Chapters[i]
	data, err := b.read(ch.Path, maxPart)
	if err != nil {
		return "", err
	}
	s := &sanitizer{book: b, base: ch.Path, chapter: i, resourceURL: resourceURL, open: map[string]int{}}
	return s.run(data), nil
}

type sanitizer struct {
	book        *Book
	base        string
	chapter     int
	resourceURL func(string) string

	out strings.Builder
	// stack is the open elements, and open how many of each name are in
	// it.
	stack []element
	open  map[string]int
	// dropping counts open dropped elements; while above zero nothing is
	// written.
	dropping int
	inBody   bool
	// svg counts open svg elements: their content is not text, only an
	// <image> in one becomes a picture.
	svg int
}

// element is an open element of the book, and what it became: the tag
// written ("" when unwrapped), or drop for one being left out.
type element struct{ name, became string }

const drop = "\x00drop"

func (s *sanitizer) push(name, became string) {
	s.stack = append(s.stack, element{name, became})
	s.open[name]++
}

func (s *sanitizer) run(data []byte) string {
	if sawBody := s.walk(data); !sawBody && s.out.Len() == 0 {
		// A content document without <body> (a fragment) is all body.
		s.inBody = true
		s.walk(data)
	}
	return s.out.String()
}

// walk reads a chapter through, as HTML: books carry HTML entities, tags
// left open or closed twice, a bare "<" in the text, and none of that may
// end the chapter. It says whether the document had a body.
func (s *sanitizer) walk(data []byte) (sawBody bool) {
	z := html.NewTokenizer(bytes.NewReader(toUTF8(data)))
	z.AllowCDATA(true)
	for {
		switch z.Next() {
		case html.ErrorToken: // the end: the bytes are in memory
			// Close whatever a broken document left open.
			for len(s.stack) > 0 {
				s.end()
			}
			return sawBody
		case html.TextToken:
			if s.writing() && s.svg == 0 {
				s.out.WriteString(html.EscapeString(string(z.Text())))
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			t := z.Token()
			name := local(t.Data)
			closed := t.Type == html.SelfClosingTagToken
			// XHTML's <title/> is whole; HTML would take all that follows
			// it for its text.
			if closed || name != "script" && name != "style" {
				z.NextIsNotRawText()
			}
			switch name {
			case "body":
				sawBody, s.inBody = true, true
				s.push(name, "")
			case "html":
				s.push(name, "")
			default:
				s.start(name, t)
			}
			if closed || empty[name] {
				s.end()
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			s.close(local(string(name)))
		}
	}
}

// writing is whether text and tags go out now: inside the body and not
// inside something dropped.
func (s *sanitizer) writing() bool { return s.inBody && s.dropping == 0 }

func (s *sanitizer) start(name string, t html.Token) {
	switch {
	case !s.writing() || dropped[name]:
		s.dropping++
		s.push(name, drop)
		return
	case name == "svg":
		s.svg++
		s.push(name, "svg")
		return
	case s.svg > 0:
		// Inside an svg: a cover is often <svg><image xlink:href=.../></svg>;
		// that becomes a plain picture, the rest of the drawing is left out.
		if name == "image" {
			if src := s.picture(htmlAttr(t, "href")); src != "" {
				fmt.Fprintf(&s.out, `<img src="%s" alt="">`, html.EscapeString(src))
			}
		}
		s.push(name, "")
		return
	}
	extra, ok := allowed[name]
	if !ok {
		s.push(name, "")
		return
	}
	var attrs strings.Builder
	for _, a := range t.Attr {
		key := local(a.Key) // xml:lang is lang
		switch {
		case key == "id":
			if v := htmlID(a.Val); v != "" {
				fmt.Fprintf(&attrs, ` id="%s"`, html.EscapeString(v))
			}
		case key == "lang" || key == "title":
			fmt.Fprintf(&attrs, ` %s="%s"`, key, html.EscapeString(a.Val))
		case key == "dir" && (a.Val == "ltr" || a.Val == "rtl" || a.Val == "auto"):
			fmt.Fprintf(&attrs, ` dir="%s"`, a.Val)
		case key == "href" && name == "a":
			attrs.WriteString(s.link(a.Val))
		case key == "src" && name == "img":
			src := s.picture(a.Val)
			if src == "" {
				// A picture from another site is not fetched: its words
				// stand in for it.
				alt := htmlAttr(t, "alt")
				s.push(name, "")
				if alt != "" {
					s.out.WriteString(html.EscapeString("[" + alt + "]"))
				}
				return
			}
			fmt.Fprintf(&attrs, ` src="%s"`, html.EscapeString(src))
		case contains(extra, key) && key != "href" && key != "src":
			if numeric(key) && !isNumber(a.Val) {
				continue
			}
			fmt.Fprintf(&attrs, ` %s="%s"`, key, html.EscapeString(a.Val))
		}
	}
	fmt.Fprintf(&s.out, "<%s%s>", name, attrs.String())
	if voids[name] {
		s.push(name, "")
		return
	}
	s.push(name, name)
}

// end closes the innermost open element.
func (s *sanitizer) end() {
	top := s.stack[len(s.stack)-1]
	s.stack = s.stack[:len(s.stack)-1]
	s.open[top.name]--
	switch top.became {
	case drop:
		s.dropping--
	case "svg":
		s.svg--
	case "":
	default:
		fmt.Fprintf(&s.out, "</%s>", top.became)
	}
}

// close ends the innermost element of a name, with what was left open
// inside it; a closing tag that closes nothing is passed over.
func (s *sanitizer) close(name string) {
	if s.open[name] == 0 {
		return
	}
	for last := ""; last != name; {
		last = s.stack[len(s.stack)-1].name
		s.end()
	}
}

// local is a tag's or attribute's name without its prefix (xlink:href).
func local(name string) string { return name[strings.LastIndexByte(name, ':')+1:] }

// htmlAttr is a tag's attribute by its local name.
func htmlAttr(t html.Token, name string) string {
	for _, a := range t.Attr {
		if local(a.Key) == name {
			return a.Val
		}
	}
	return ""
}

// link rewrites an anchor's target. A place in the book becomes a link
// the reader follows itself (data-chapter and the prefixed id); a web
// page opens in a new tab; anything else (javascript:, data:, a file in
// the book that is not a chapter) loses its link.
func (s *sanitizer) link(href string) string {
	href = strings.TrimSpace(href)
	if u, err := url.Parse(href); err == nil && u.Scheme != "" {
		switch strings.ToLower(u.Scheme) {
		case "http", "https", "mailto":
			return fmt.Sprintf(` href="%s" target="_blank" rel="noopener noreferrer"`, html.EscapeString(u.String()))
		}
		return ""
	}
	ch, frag, ok := s.book.target(s.base, href)
	if !ok {
		return ""
	}
	return fmt.Sprintf(` href="#%s" data-chapter="%d"`, html.EscapeString(htmlID(frag)), ch)
}

// picture is the address a picture inside the book is fetched from, or ""
// for one that is not in the book (another site's, data:, broken).
func (s *sanitizer) picture(src string) string {
	full, ok := resolve(path.Dir(s.base), strings.TrimSpace(src))
	if !ok {
		return ""
	}
	if !strings.HasPrefix(s.book.media[full], "image/") {
		return ""
	}
	return s.resourceURL(full)
}

// htmlID is the id a fragment of the book has in the sanitised HTML, or ""
// for none.
func htmlID(frag string) string {
	if v := safeID(frag); v != "" {
		return IDPrefix + v
	}
	return ""
}

// safeID keeps an id usable as an HTML id and in a URL fragment.
func safeID(v string) string {
	v, _ = url.PathUnescape(v)
	var b strings.Builder
	for _, r := range v {
		if r == '-' || r == '_' || r == '.' || r == ':' || ('0' <= r && r <= '9') || ('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z') {
			b.WriteRune(r)
		}
	}
	if b.Len() > 200 {
		return ""
	}
	return b.String()
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

func numeric(key string) bool {
	switch key {
	case "colspan", "rowspan", "start", "value", "span", "width", "height":
		return true
	}
	return false
}

func isNumber(v string) bool {
	if v == "" || len(v) > 6 {
		return false
	}
	for _, r := range v {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
