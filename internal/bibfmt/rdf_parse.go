package bibfmt

import (
	"encoding/xml"
	"strconv"
	"strings"
)

// Zotero RDF is RDF/XML: resources (an article, its journal, a note, an
// attachment, a collection) as elements with an rdf:about, their
// properties as child elements holding text, a reference
// (rdf:resource="..."), or a nested resource. The parser builds that
// graph; rdf_read.go walks it from each item. It understands the RDF/XML
// that Zotero and tools imitating it write (typed nodes, rdf:Description,
// rdf:Seq, property attributes, parseType="Resource"), not every corner
// of the RDF/XML grammar.

// Namespaces, shortened to the prefixes Zotero uses so the reader can
// name predicates "dc:title".
var rdfPrefixes = map[string]string{
	"http://www.w3.org/1999/02/22-rdf-syntax-ns#":    "rdf",
	"http://www.zotero.org/namespaces/export#":       "z",
	"http://purl.org/dc/elements/1.1/":               "dc",
	"http://purl.org/dc/terms/":                      "dcterms",
	"http://purl.org/net/biblio#":                    "bib",
	"http://xmlns.com/foaf/0.1/":                     "foaf",
	"http://prismstandard.org/namespaces/1.2/basic/": "prism",
	"http://prismstandard.org/namespaces/basic/2.0/": "prism",
	"http://purl.org/rss/1.0/modules/link/":          "link",
	"http://nwalsh.com/rdf/vCard#":                   "vcard",
	"http://www.w3.org/2006/vcard/ns#":               "vcard2",
}

// qname is a name with its prefix, or with its whole namespace when that
// is not one of rdfPrefixes: declared once, it is then repeated by every
// element that uses it.
func (g *rdfGraph) qname(n xml.Name) string {
	if p, ok := rdfPrefixes[n.Space]; ok {
		return p + ":" + n.Local
	}
	if n.Space == "" || !g.b.repeat(len(n.Space)) {
		return n.Local
	}
	return n.Space + n.Local
}

// rdfNode is one resource: its id (rdf:about, or a made-up blank-node
// id), its type (the element it was written as) and its properties in
// order.
type rdfNode struct {
	id    string
	typ   string
	props []rdfProp
}

// rdfProp is one property: a literal, a reference to another node by id,
// or a node written inside it.
type rdfProp struct {
	pred string
	lit  string
	ref  string
	node *rdfNode
}

// rdfGraph is the parsed file: nodes by id, and the top-level ones in
// the order written, each once.
type rdfGraph struct {
	b     *builder
	byID  map[string]*rdfNode
	order []*rdfNode
	blank int
}

// parseRDF reads the whole file into a graph. Literal text is bounded by
// the field limit; nesting by the XML reader.
func parseRDF(x *xmlReader, b *builder) (*rdfGraph, error) {
	g := &rdfGraph{b: b, byID: map[string]*rdfNode{}}
	listed := map[*rdfNode]bool{}
	inRoot := false
	for {
		tok, err := x.token()
		if err != nil {
			return g, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if !inRoot && g.qname(t.Name) == "rdf:RDF" {
				inRoot = true
				continue
			}
			if !inRoot {
				continue
			}
			n, err := g.node(x, b, t)
			if err != nil {
				return g, err
			}
			// A resource written in several places is one node.
			if !listed[n] {
				listed[n] = true
				g.order = append(g.order, n)
			}
		case xml.EndElement:
			if g.qname(t.Name) == "rdf:RDF" {
				return g, nil
			}
		}
	}
}

// node reads a node element whose start tag was just read.
func (g *rdfGraph) node(x *xmlReader, b *builder, start xml.StartElement) (*rdfNode, error) {
	n := &rdfNode{}
	if typ := g.qname(start.Name); typ != "rdf:Description" {
		n.typ = typ
	}
	for _, a := range start.Attr {
		switch name := g.qname(a.Name); name {
		case "rdf:about":
			n.id = a.Value
		case "rdf:ID":
			n.id = "#" + a.Value
		case "rdf:nodeID":
			n.id = "_:" + a.Value
		default:
			if a.Name.Space != "" && a.Name.Space != "xmlns" && !strings.HasPrefix(name, "rdf:") {
				n.props = append(n.props, rdfProp{pred: name, lit: a.Value})
			}
		}
	}
	n = g.register(n)
	for {
		tok, err := x.token()
		if err != nil {
			return n, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			p, err := g.property(x, b, t)
			if err != nil {
				return n, err
			}
			n.props = append(n.props, p)
		case xml.EndElement:
			return n, nil
		}
	}
}

// register gives a node its id (a blank-node id when it has none) and
// merges it with a node of the same id met before, since RDF lets a
// resource's properties be written in several places.
func (g *rdfGraph) register(n *rdfNode) *rdfNode {
	if n.id == "" {
		g.blank++
		n.id = "_:b" + strconv.Itoa(g.blank)
	}
	if old, ok := g.byID[n.id]; ok {
		if old.typ == "" {
			old.typ = n.typ
		}
		old.props = append(old.props, n.props...)
		return old
	}
	g.byID[n.id] = n
	return n
}

// property reads a property element whose start tag was just read.
func (g *rdfGraph) property(x *xmlReader, b *builder, start xml.StartElement) (rdfProp, error) {
	p := rdfProp{pred: g.qname(start.Name)}
	resourceParse := false
	var attrProps []rdfProp
	for _, a := range start.Attr {
		switch name := g.qname(a.Name); name {
		case "rdf:resource":
			p.ref = a.Value
		case "rdf:nodeID":
			p.ref = "_:" + a.Value
		case "rdf:parseType":
			resourceParse = a.Value == "Resource"
		default:
			if a.Name.Space != "" && a.Name.Space != "xmlns" && !strings.HasPrefix(name, "rdf:") {
				attrProps = append(attrProps, rdfProp{pred: name, lit: a.Value})
			}
		}
	}
	if resourceParse || len(attrProps) > 0 {
		// The element's content (or attributes) are the properties of a
		// resource with no name of its own.
		p.node = g.register(&rdfNode{props: attrProps})
	}
	var text strings.Builder
	for {
		tok, err := x.token()
		if err != nil {
			return p, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if resourceParse {
				q, err := g.property(x, b, t)
				if err != nil {
					return p, err
				}
				p.node.props = append(p.node.props, q)
				continue
			}
			child, err := g.node(x, b, t)
			if err != nil {
				return p, err
			}
			if p.node == nil {
				p.node = child
			}
		case xml.CharData:
			if text.Len() <= b.lim.MaxField {
				text.Write(t)
			}
		case xml.EndElement:
			if p.node == nil && p.ref == "" {
				p.lit = strings.TrimSpace(b.text(0, p.pred, text.String()))
			}
			return p, nil
		}
	}
}

// resolve is the node a property points at, written inside it or named
// by reference; nil for a literal or a reference to nothing in the file.
func (g *rdfGraph) resolve(p rdfProp) *rdfNode {
	if p.node != nil {
		return p.node
	}
	if p.ref != "" {
		return g.byID[p.ref]
	}
	return nil
}

// follow is resolve for a reader that takes what the node holds: any
// number of items may point at one node, so each time counts as its text
// repeated (builder.repeat), and past the bound there is no node.
func (g *rdfGraph) follow(p rdfProp) *rdfNode {
	n := g.resolve(p)
	if n == nil || g.b.repeats < 0 {
		return nil
	}
	size := 16
	for _, q := range n.props {
		size += 16 + len(q.lit) + len(q.ref)
	}
	if !g.b.repeat(size) {
		return nil
	}
	return n
}

// first is the first literal of pred on n.
func (n *rdfNode) first(pred string) string {
	for _, p := range n.props {
		if p.pred == pred && p.lit != "" {
			return p.lit
		}
	}
	return ""
}
