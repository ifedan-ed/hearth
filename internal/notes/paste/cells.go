package paste

import (
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// A Markdown table's cell is one line of text, so what a copied table has
// in its cells beyond text and line breaks is made into lines before the
// HTML is converted (the converter gives up on a whole table for one
// list in one cell): a list's items one a line behind a bullet or a
// number, a heading as a bold line, a quote's text, a table inside a cell
// as a line a row. The same lines as a page's file writes for such cells
// (doc's cellInline; docs/notes-syntax/README.md, "Tables").

// flattenCells rewrites every table cell under n in place.
func flattenCells(n *html.Node) {
	if n.Type == html.ElementNode && (n.DataAtom == atom.Td || n.DataAtom == atom.Th) {
		alignFromStyle(n)
		flatten(n, 0)
		return
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		flattenCells(c)
	}
}

// alignFromStyle gives a cell aligned by its style (text-align, as chat
// answers and most pages draw a Markdown table's alignment) the align
// attribute the converter reads for the delimiter row's colons.
func alignFromStyle(n *html.Node) {
	var style string
	for _, a := range n.Attr {
		switch strings.ToLower(a.Key) {
		case "align":
			return
		case "style":
			style = a.Val
		}
	}
	for _, decl := range strings.Split(style, ";") {
		k, v, _ := strings.Cut(decl, ":")
		if strings.EqualFold(strings.TrimSpace(k), "text-align") {
			switch v = strings.ToLower(strings.TrimSpace(v)); v {
			case "left", "center", "right":
				n.Attr = append(n.Attr, html.Attribute{Key: "align", Val: v})
			}
		}
	}
}

// flatten rewrites the children of n (in a cell) that a cell cannot hold;
// depth is how many lists deep n is.
func flatten(n *html.Node, depth int) {
	for c := n.FirstChild; c != nil; {
		next := c.NextSibling
		if c.Type != html.ElementNode {
			c = next
			continue
		}
		switch c.DataAtom {
		case atom.Ul, atom.Ol, atom.Blockquote, atom.Table:
			// On a line of its own, whatever stands before it.
			if p := c.PrevSibling; p != nil && (p.Type != html.ElementNode || p.DataAtom != atom.Br) {
				n.InsertBefore(br(), c)
			}
		}
		switch c.DataAtom {
		case atom.Ul, atom.Ol:
			k := 0
			for li := c.FirstChild; li != nil; li = c.FirstChild {
				c.RemoveChild(li)
				if li.Type != html.ElementNode || li.DataAtom != atom.Li {
					continue
				}
				k++
				sign := "• "
				if c.DataAtom == atom.Ol {
					sign = strconv.Itoa(k) + ". "
				} else if depth > 0 {
					sign = "◦ "
				}
				flatten(li, depth+1)
				n.InsertBefore(&html.Node{Type: html.TextNode, Data: sign}, c)
				lift(n, li, c)
				n.InsertBefore(br(), c)
			}
			n.RemoveChild(c)
		case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
			flatten(c, depth)
			c.DataAtom, c.Data, c.Attr = atom.Strong, "strong", nil
			n.InsertBefore(br(), next)
		case atom.Blockquote:
			flatten(c, depth)
			lift(n, c, c)
			n.InsertBefore(br(), c)
			n.RemoveChild(c)
		case atom.Hr:
			n.RemoveChild(c)
		case atom.Table:
			// A line a row, " · " between its cells.
			var rows []*html.Node
			collect(c, atom.Tr, &rows)
			for _, tr := range rows {
				first := true
				for cell := tr.FirstChild; cell != nil; cell = tr.FirstChild {
					tr.RemoveChild(cell)
					if cell.Type != html.ElementNode || (cell.DataAtom != atom.Td && cell.DataAtom != atom.Th) {
						continue
					}
					if !first {
						n.InsertBefore(&html.Node{Type: html.TextNode, Data: " · "}, c)
					}
					first = false
					flatten(cell, depth)
					lift(n, cell, c)
				}
				n.InsertBefore(br(), c)
			}
			n.RemoveChild(c)
		default:
			flatten(c, depth)
		}
		c = next
	}
}

// lift moves the children of from into parent, before the node at.
func lift(parent, from, at *html.Node) {
	for k := from.FirstChild; k != nil; k = from.FirstChild {
		from.RemoveChild(k)
		parent.InsertBefore(k, at)
	}
}

// collect gathers the elements a under n that are not inside another
// table than n's own.
func collect(n *html.Node, a atom.Atom, out *[]*html.Node) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.ElementNode {
			continue
		}
		if c.DataAtom == a {
			*out = append(*out, c)
		} else if c.DataAtom != atom.Table {
			collect(c, a, out)
		}
	}
}

func br() *html.Node {
	return &html.Node{Type: html.ElementNode, DataAtom: atom.Br, Data: "br"}
}
