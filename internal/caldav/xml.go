package caldav

// The XML of CalDAV and CardDAV: requests are read into a small tree (the
// reports nest filters several levels deep, which a streaming parser would
// make hard to follow), answers are written as text with fixed prefixes.

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"strings"

	"hearth/internal/davns"
	"hearth/internal/fault"
)

// Namespaces.
const (
	nsDAV   = "DAV:"
	nsCal   = "urn:ietf:params:xml:ns:caldav"
	nsCard  = "urn:ietf:params:xml:ns:carddav"
	nsCS    = "http://calendarserver.org/ns/"
	nsApple = "http://apple.com/ns/ical/"
	nsOC    = davns.OC
	nsNC    = davns.NC
	nsSabre = "http://sabredav.org/ns"
)

// prefixes used in every answer; rootNS declares them once.
var prefixes = map[string]string{nsDAV: "d", nsCal: "cal", nsCard: "card", nsCS: "cs", nsApple: "x1", nsOC: "oc", nsNC: "nc", nsSabre: "s"}

const rootNS = `xmlns:d="DAV:" xmlns:cal="urn:ietf:params:xml:ns:caldav" xmlns:card="urn:ietf:params:xml:ns:carddav" ` +
	`xmlns:cs="http://calendarserver.org/ns/" xmlns:x1="http://apple.com/ns/ical/" xmlns:oc="` + nsOC + `" ` +
	`xmlns:nc="` + nsNC + `" xmlns:s="http://sabredav.org/ns"`

// name is an element or property name.
type name struct{ ns, local string }

func (n name) String() string { return "{" + n.ns + "}" + n.local }

// tag gives the open and close tags of a name, with a local declaration
// when its namespace has no fixed prefix.
func (n name) tag() (string, string) {
	if p, ok := prefixes[n.ns]; ok {
		return "<" + p + ":" + n.local + ">", "</" + p + ":" + n.local + ">"
	}
	if n.ns == "" {
		return "<" + n.local + ` xmlns="">`, "</" + n.local + ">"
	}
	return "<" + n.local + ` xmlns="` + esc(n.ns) + `">`, "</" + n.local + ">"
}

// empty is the self-closed element.
func (n name) empty() string {
	o, _ := n.tag()
	return strings.TrimSuffix(o, ">") + "/>"
}

// node is one element of a request.
type node struct {
	name     name
	attrs    map[string]string
	children []*node
	text     string
	typed    strings.Builder // text while it is read: it can come in many pieces
}

// child is the first child of that name, or nil.
func (n *node) child(ns, local string) *node {
	if n == nil {
		return nil
	}
	for _, c := range n.children {
		if c.name.ns == ns && c.name.local == local {
			return c
		}
	}
	return nil
}

// all are the children of that name.
func (n *node) all(ns, local string) []*node {
	var out []*node
	if n == nil {
		return nil
	}
	for _, c := range n.children {
		if c.name.ns == ns && c.name.local == local {
			out = append(out, c)
		}
	}
	return out
}

// size counts the elements under n.
func (n *node) size() int {
	if n == nil {
		return 0
	}
	sum := len(n.children)
	for _, c := range n.children {
		sum += c.size()
	}
	return sum
}

func (n *node) attr(local string) string {
	if n == nil {
		return ""
	}
	return n.attrs[local]
}

// Limits on a request body: CalDAV bodies are small; a multiget of a
// thousand hrefs is well under a megabyte.
const (
	maxBody  = 4 << 20
	maxDepth = 64
	maxNodes = 100000
)

var errBadXML = fault.New(400, "bad_request", "The XML body could not be read")

// parse reads a body into a tree; an empty body is nil (no error).
func parse(r io.Reader) (*node, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxBody+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxBody {
		return nil, fault.New(413, "too_large", "Request body too large")
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil
	}
	d := xml.NewDecoder(bytes.NewReader(data))
	d.Strict = true
	var stack []*node
	var root *node
	count := 0
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, errBadXML
		}
		switch t := tok.(type) {
		case xml.StartElement:
			count++
			if count > maxNodes || len(stack) >= maxDepth {
				return nil, errBadXML
			}
			n := &node{name: name{t.Name.Space, t.Name.Local}, attrs: map[string]string{}}
			for _, a := range t.Attr {
				if a.Name.Space == "xmlns" || a.Name.Local == "xmlns" {
					continue
				}
				n.attrs[a.Name.Local] = a.Value
			}
			if len(stack) > 0 {
				p := stack[len(stack)-1]
				p.children = append(p.children, n)
			} else if root == nil {
				root = n
			} else {
				return nil, errBadXML
			}
			stack = append(stack, n)
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].typed.Write(t)
			}
		case xml.EndElement:
			if len(stack) == 0 {
				return nil, errBadXML
			}
			n := stack[len(stack)-1]
			n.text = n.typed.String()
			stack = stack[:len(stack)-1]
		}
	}
	if root == nil {
		return nil, errBadXML
	}
	return root, nil
}

// esc escapes text for XML.
func esc(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// el wraps inner XML in an element.
func el(n name, inner string) string {
	o, c := n.tag()
	return o + inner + c
}

// href writes a DAV:href.
func hrefEl(h string) string { return "<d:href>" + esc(h) + "</d:href>" }

// propstat is one group of properties with their status.
type propstat struct {
	status int
	props  []string // each a whole property element
}

// response is one d:response.
type response struct {
	href   string
	status int // for a response without properties (404, a sync deletion)
	stats  []propstat
	extra  string // e.g. an error element
}

func statusLine(code int) string {
	switch code {
	case 200:
		return "HTTP/1.1 200 OK"
	case 403:
		return "HTTP/1.1 403 Forbidden"
	case 404:
		return "HTTP/1.1 404 Not Found"
	case 409:
		return "HTTP/1.1 409 Conflict"
	case 424:
		return "HTTP/1.1 424 Failed Dependency"
	case 507:
		return "HTTP/1.1 507 Insufficient Storage"
	}
	return "HTTP/1.1 500 Internal Server Error"
}

func (r response) write(b *bytes.Buffer) {
	b.WriteString("<d:response>")
	b.WriteString(hrefEl(r.href))
	if r.status != 0 {
		b.WriteString("<d:status>" + statusLine(r.status) + "</d:status>")
	}
	for _, ps := range r.stats {
		if len(ps.props) == 0 {
			continue
		}
		b.WriteString("<d:propstat><d:prop>")
		for _, p := range ps.props {
			b.WriteString(p)
		}
		b.WriteString("</d:prop><d:status>" + statusLine(ps.status) + "</d:status></d:propstat>")
	}
	b.WriteString(r.extra)
	b.WriteString("</d:response>")
}

// multistatus is a 207 body being built.
type multistatus struct {
	b bytes.Buffer
}

func newMultistatus() *multistatus {
	m := &multistatus{}
	m.b.WriteString(`<?xml version="1.0" encoding="utf-8"?>` + "\n<d:multistatus " + rootNS + ">")
	return m
}

func (m *multistatus) add(r response) { r.write(&m.b) }

// raw adds XML directly (a sync-token at the end).
func (m *multistatus) raw(s string) { m.b.WriteString(s) }

func (m *multistatus) bytes() []byte {
	m.b.WriteString("</d:multistatus>")
	return m.b.Bytes()
}
