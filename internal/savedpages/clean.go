package savedpages

import (
	"net/url"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// A page's text was written by a stranger. It is shown on Hearth's own
// page, so it is rebuilt here from a short list of elements that only
// carry meaning, with no attribute but a link's address and a cell's
// span; the browser cleans it once more (DOMPurify). Pictures are left
// out: they are still on the site the page came from, and loading them
// would tell that site who reads what. "As saved" has them.

// kept are the elements written, as they are.
var kept = map[atom.Atom]bool{
	atom.P: true, atom.Br: true, atom.Hr: true, atom.H1: true, atom.H2: true, atom.H3: true, atom.H4: true, atom.H5: true, atom.H6: true,
	atom.Ul: true, atom.Ol: true, atom.Li: true, atom.Dl: true, atom.Dt: true, atom.Dd: true,
	atom.Blockquote: true, atom.Pre: true, atom.Code: true, atom.Kbd: true, atom.Samp: true,
	atom.Em: true, atom.Strong: true, atom.I: true, atom.B: true, atom.U: true, atom.S: true, atom.Del: true, atom.Ins: true,
	atom.Sub: true, atom.Sup: true, atom.Small: true, atom.Mark: true, atom.Cite: true, atom.Q: true,
	atom.Table: true, atom.Caption: true, atom.Thead: true, atom.Tbody: true, atom.Tfoot: true, atom.Tr: true, atom.Td: true, atom.Th: true,
	atom.Figure: true, atom.Figcaption: true, atom.A: true, atom.Div: true,
}

// skipped are left out with everything in them; any other element is
// unwrapped: its content stays.
var skipped = map[atom.Atom]bool{
	atom.Script: true, atom.Style: true, atom.Noscript: true, atom.Template: true, atom.Head: true, atom.Title: true, atom.Svg: true, atom.Math: true,
	atom.Iframe: true, atom.Frame: true, atom.Frameset: true, atom.Object: true, atom.Embed: true, atom.Applet: true,
	atom.Form: true, atom.Input: true, atom.Button: true, atom.Select: true, atom.Textarea: true, atom.Option: true,
	atom.Audio: true, atom.Video: true, atom.Canvas: true, atom.Map: true, atom.Link: true, atom.Meta: true, atom.Base: true, atom.Img: true, atom.Picture: true,
}

var void = map[atom.Atom]bool{atom.Br: true, atom.Hr: true}

// maxDepth bounds how deep elements may lie in each other; what lies
// deeper keeps its text only.
const maxDepth = 100

// clean is an extracted page as safe HTML, its links made whole from the
// page's address; "" when it has no words, or lies deeper than the parser
// goes.
func clean(raw, address string) string {
	doc, err := html.Parse(strings.NewReader(raw))
	if err != nil {
		return ""
	}
	base, err := url.Parse(address)
	if err != nil {
		base = &url.URL{}
	}
	c := cleaner{base: base}
	c.node(doc, 0)
	if !c.words {
		return ""
	}
	return c.out.String()
}

type cleaner struct {
	base  *url.URL
	out   strings.Builder
	words bool
}

func (c *cleaner) children(n *html.Node, depth int) {
	for k := n.FirstChild; k != nil; k = k.NextSibling {
		c.node(k, depth)
	}
}

func (c *cleaner) node(n *html.Node, depth int) {
	switch n.Type {
	case html.TextNode:
		c.words = c.words || strings.TrimSpace(n.Data) != ""
		c.out.WriteString(html.EscapeString(n.Data))
		return
	case html.ElementNode:
	default:
		c.children(n, depth)
		return
	}
	// An element of another language (SVG, MathML) is none of these.
	if skipped[n.DataAtom] || n.Namespace != "" {
		return
	}
	tag := n.DataAtom.String()
	if !kept[n.DataAtom] || depth > maxDepth {
		c.children(n, depth+1)
		return
	}
	attrs := ""
	switch n.DataAtom {
	case atom.A:
		href := c.link(attr(n, "href"))
		if href == "" {
			c.children(n, depth+1)
			return
		}
		attrs = ` href="` + html.EscapeString(href) + `" target="_blank" rel="noopener noreferrer"`
	case atom.Td, atom.Th:
		for _, k := range []string{"colspan", "rowspan"} {
			if v := attr(n, k); len(v) > 0 && len(v) <= 3 && strings.Trim(v, "0123456789") == "" {
				attrs += ` ` + k + `="` + v + `"`
			}
		}
	}
	c.out.WriteString("<" + tag + attrs + ">")
	if void[n.DataAtom] {
		return
	}
	c.children(n, depth+1)
	c.out.WriteString("</" + tag + ">")
}

// link is a link's address when it leads to the web or to mail.
func (c *cleaner) link(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "#") {
		return ""
	}
	u, err := c.base.Parse(raw)
	if err != nil {
		return ""
	}
	switch u.Scheme {
	case "http", "https":
		if u.Host == "" {
			return ""
		}
	case "mailto":
	default:
		return ""
	}
	return u.String()
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key && a.Namespace == "" {
			return a.Val
		}
	}
	return ""
}
