// Package convert turns HTML into a note: the web clipper's selection or
// article, Evernote's ENML, OneNote's pages and anything else that arrives
// as HTML. Pictures and other files the HTML points at are handed to the
// caller (Pictures), which stores them beside the page and answers the
// path the page should use; script, style, frames and forms never reach
// the note. The result is the editor's document (internal/notes/doc), so
// every source ends in the same Markdown dialect.
package convert

import (
	"bytes"
	"io"
	"net/url"
	"strings"

	"codeberg.org/readeck/go-readability/v2"
	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/base"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/commonmark"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/strikethrough"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/table"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"hearth/internal/notes/doc"
)

// Pictures stores what an <img> (or an <svg> drawing) points at and
// answers the path the page uses for it. src is the address as written,
// resolved against the page's address when one is known; svg, when set,
// is an inline drawing's own markup. An empty answer drops the picture
// (its alt text, if any, stays as text).
type Pictures func(src string, svg []byte) string

// Options say where the HTML came from.
type Options struct {
	// Base resolves relative links and picture addresses (a clipped
	// page's address); nil leaves them as written.
	Base *url.URL
	// Pictures stores pictures; nil drops them all.
	Pictures Pictures
	// Article picks the main text out of a whole page (readability), as
	// the clipper does when nothing was selected.
	Article bool
}

// Result is the converted note.
type Result struct {
	Doc *doc.Node
	// Title is the page's own title, when the HTML has one.
	Title string
}

// HTML converts r.
func HTML(r io.Reader, o Options) (Result, error) {
	root, err := html.Parse(r)
	if err != nil {
		return Result{}, err
	}
	return Node(root, o)
}

// Node converts a parsed HTML tree (changing it).
func Node(root *html.Node, o Options) (Result, error) {
	var res Result
	if t := find(root, atom.Title); t != nil {
		res.Title = strings.TrimSpace(textContent(t))
	}
	if o.Article {
		if a, err := readability.FromDocument(root, o.Base); err == nil && a.Node != nil {
			if t := strings.TrimSpace(a.Title()); t != "" {
				res.Title = t
			}
			root = a.Node
		}
	}
	clean(root, o)
	// Tables: a cell's line breaks, paragraphs and lists are kept (as
	// <br>, which the page's reader makes line breaks); without that the
	// converter gives up on any table with a break in a cell and writes
	// its cells as loose lines. A table with no heading row gets its first
	// row as one, since a Markdown table must have one.
	tables := table.NewTablePlugin(table.WithNewlineBehavior(table.NewlineBehaviorPreserve), table.WithHeaderPromotion(true))
	conv := converter.NewConverter(converter.WithPlugins(base.NewBasePlugin(), commonmark.NewCommonmarkPlugin(), tables, strikethrough.NewStrikethroughPlugin()))
	// Addresses were made absolute in clean(); the converter must not
	// resolve the stored pictures' relative paths against the page.
	md, err := conv.ConvertNode(root)
	if err != nil {
		return res, err
	}
	res.Doc = doc.ParseMarkdown(md)
	return res, nil
}

// dropped are elements whose content never belongs in a note.
var dropped = map[atom.Atom]bool{
	atom.Script: true, atom.Style: true, atom.Noscript: true, atom.Iframe: true, atom.Frame: true, atom.Frameset: true,
	atom.Object: true, atom.Embed: true, atom.Form: true, atom.Input: true, atom.Button: true, atom.Select: true,
	atom.Textarea: true, atom.Template: true, atom.Link: true, atom.Meta: true, atom.Head: true, atom.Canvas: true,
	atom.Video: true, atom.Audio: true, atom.Nav: true,
}

// clean removes what has no place in a note and hands pictures to the
// caller, rewriting their addresses.
func clean(n *html.Node, o Options) {
	for c := n.FirstChild; c != nil; {
		next := c.NextSibling
		if c.Type == html.CommentNode {
			n.RemoveChild(c)
			c = next
			continue
		}
		if c.Type != html.ElementNode {
			c = next
			continue
		}
		switch {
		case dropped[c.DataAtom]:
			n.RemoveChild(c)
		case c.DataAtom == atom.Svg || c.Data == "svg":
			// An inline drawing (OneNote's ink) becomes a picture file.
			src := ""
			if o.Pictures != nil {
				var b bytes.Buffer
				setAttr(c, "xmlns", "http://www.w3.org/2000/svg")
				_ = html.Render(&b, c)
				src = o.Pictures("", b.Bytes())
			}
			if src == "" {
				n.RemoveChild(c)
			} else {
				img := &html.Node{Type: html.ElementNode, DataAtom: atom.Img, Data: "img", Attr: []html.Attribute{{Key: "src", Val: src}, {Key: "alt", Val: "Drawing"}}}
				n.InsertBefore(img, c)
				n.RemoveChild(c)
			}
		case c.DataAtom == atom.Img:
			src := attr(c, "src")
			if src == "" {
				src = attr(c, "data-src")
			}
			if o.Base != nil && src != "" && !strings.HasPrefix(src, "data:") {
				if u, err := o.Base.Parse(src); err == nil {
					src = u.String()
				}
			}
			local := ""
			if o.Pictures != nil && src != "" {
				local = o.Pictures(src, nil)
			}
			if local == "" {
				alt := attr(c, "alt")
				if alt != "" {
					n.InsertBefore(&html.Node{Type: html.TextNode, Data: alt}, c)
				}
				n.RemoveChild(c)
			} else {
				c.Attr = []html.Attribute{{Key: "src", Val: local}, {Key: "alt", Val: attr(c, "alt")}}
			}
		case c.DataAtom == atom.A:
			href := attr(c, "href")
			if o.Base != nil && href != "" {
				if u, err := o.Base.Parse(href); err == nil {
					href = u.String()
				}
			}
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(href)), "javascript:") {
				href = ""
			}
			c.Attr = []html.Attribute{{Key: "href", Val: href}}
			clean(c, o)
		default:
			clean(c, o)
		}
		c = next
	}
}

func attr(n *html.Node, k string) string {
	for _, a := range n.Attr {
		if a.Key == k {
			return a.Val
		}
	}
	return ""
}

func setAttr(n *html.Node, k, v string) {
	for i, a := range n.Attr {
		if a.Key == k {
			n.Attr[i].Val = v
			return
		}
	}
	n.Attr = append(n.Attr, html.Attribute{Key: k, Val: v})
}

func find(n *html.Node, a atom.Atom) *html.Node {
	if n.Type == html.ElementNode && n.DataAtom == a {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if f := find(c, a); f != nil {
			return f
		}
	}
	return nil
}

func textContent(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

// TextContent is an element's text (the importers' titles).
func TextContent(n *html.Node) string { return textContent(n) }
