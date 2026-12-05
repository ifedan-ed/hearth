package mailclientcheck

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
)

// A small WBXML codec, only as much as an ActiveSync client needs to send
// FolderSync and Sync and read their answers ([MS-ASWBXML]): tags with
// content, inline strings and opaque data, no attributes, no string table.
// The mail server's own codec is the full one (hearth-mail
// crates/activesync-proto); this one exists so the check talks to it the
// way a phone does, as bytes on the wire, not through shared code.

// The code pages and tokens used here, from [MS-ASWBXML] section
// 2.1.2.1 (the same numbers hearth-mail generates its tables from).
const (
	pageAirSync         = 0
	pageEmail           = 2
	pageFolderHierarchy = 7

	// AirSync (code page 0).
	asSync            = 0x05
	asAdd             = 0x07
	asSyncKey         = 0x0B
	asServerID        = 0x0D
	asStatus          = 0x0E
	asCollection      = 0x0F
	asCollectionID    = 0x12
	asGetChanges      = 0x13
	asMoreAvailable   = 0x14
	asWindowSize      = 0x15
	asCommands        = 0x16
	asCollections     = 0x1C
	asApplicationData = 0x1D

	// Email (code page 2).
	emSubject = 0x14

	// FolderHierarchy (code page 7).
	fhDisplayName = 0x07
	fhServerID    = 0x08
	fhType        = 0x0A
	fhStatus      = 0x0C
	fhChanges     = 0x0E
	fhAdd         = 0x0F
	fhSyncKey     = 0x12
	fhFolderSync  = 0x16
)

// node is one element: its code page and token, its children, and the
// text inside it (inline string or opaque data, joined).
type node struct {
	page, tag byte
	kids      []*node
	text      string
}

// el makes an element with children; leaf makes one holding text.
func el(page, tag byte, kids ...*node) *node { return &node{page: page, tag: tag, kids: kids} }
func leaf(page, tag byte, text string) *node { return &node{page: page, tag: tag, text: text} }

// child returns the first direct child with this page and tag, or nil.
func (n *node) child(page, tag byte) *node {
	if n == nil {
		return nil
	}
	for _, k := range n.kids {
		if k.page == page && k.tag == tag {
			return k
		}
	}
	return nil
}

// path follows children by (page, tag) pairs; nil when one is missing.
func (n *node) path(steps ...[2]byte) *node {
	for _, s := range steps {
		n = n.child(s[0], s[1])
	}
	return n
}

// all returns every direct child with this page and tag.
func (n *node) all(page, tag byte) []*node {
	var out []*node
	if n == nil {
		return nil
	}
	for _, k := range n.kids {
		if k.page == page && k.tag == tag {
			out = append(out, k)
		}
	}
	return out
}

// textOf is the text of a child, "" when there is none.
func (n *node) textOf(page, tag byte) string {
	if c := n.child(page, tag); c != nil {
		return c.text
	}
	return ""
}

const (
	wbSwitchPage = 0x00
	wbEnd        = 0x01
	wbStrI       = 0x03
	wbOpaque     = 0xC3
	wbContent    = 0x40
	wbAttributes = 0x80
)

// encode writes the document: version 1.3, public id 1 (unknown), UTF-8,
// no string table, as every ActiveSync client sends.
func encode(root *node) []byte {
	var b bytes.Buffer
	b.Write([]byte{0x03, 0x01, 0x6A, 0x00})
	page := byte(0)
	var walk func(n *node)
	walk = func(n *node) {
		if n.page != page {
			b.WriteByte(wbSwitchPage)
			b.WriteByte(n.page)
			page = n.page
		}
		if len(n.kids) == 0 && n.text == "" {
			b.WriteByte(n.tag)
			return
		}
		b.WriteByte(n.tag | wbContent)
		if n.text != "" {
			b.WriteByte(wbStrI)
			b.WriteString(n.text)
			b.WriteByte(0)
		}
		for _, k := range n.kids {
			walk(k)
		}
		b.WriteByte(wbEnd)
	}
	walk(root)
	return b.Bytes()
}

// decode reads a document written as encode writes it, also taking opaque
// data (the server sends message bodies that way). Attributes and a
// string table are refused: ActiveSync uses neither, so meeting one means
// the answer is not what the check thinks it is.
func decode(raw []byte) (*node, error) {
	r := bufio.NewReader(bytes.NewReader(raw))
	head := make([]byte, 3)
	if _, err := io.ReadFull(r, head); err != nil {
		return nil, fmt.Errorf("wbxml: short header: %w", err)
	}
	if head[0] != 0x03 {
		return nil, fmt.Errorf("wbxml: version %#x, want 0x03", head[0])
	}
	if n, err := mbUint(r); err != nil || n != 0 {
		return nil, fmt.Errorf("wbxml: string table of %d bytes (%v): not used by ActiveSync", n, err)
	}
	page := byte(0)
	var stack []*node
	var root *node
	for {
		t, err := r.ReadByte()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		switch {
		case t == wbSwitchPage:
			if page, err = r.ReadByte(); err != nil {
				return nil, err
			}
		case t == wbEnd:
			if len(stack) == 0 {
				return nil, errors.New("wbxml: END with no open element")
			}
			stack = stack[:len(stack)-1]
		case t == wbStrI:
			s, err := r.ReadString(0)
			if err != nil {
				return nil, fmt.Errorf("wbxml: unterminated string: %w", err)
			}
			if len(stack) == 0 {
				return nil, errors.New("wbxml: text outside an element")
			}
			stack[len(stack)-1].text += s[:len(s)-1]
		case t == wbOpaque:
			n, err := mbUint(r)
			if err != nil {
				return nil, err
			}
			buf := make([]byte, n)
			if _, err := io.ReadFull(r, buf); err != nil {
				return nil, fmt.Errorf("wbxml: short opaque data: %w", err)
			}
			if len(stack) == 0 {
				return nil, errors.New("wbxml: data outside an element")
			}
			stack[len(stack)-1].text += string(buf)
		case t&wbAttributes != 0:
			return nil, fmt.Errorf("wbxml: tag %#x has attributes: not used by ActiveSync", t)
		default:
			n := &node{page: page, tag: t &^ wbContent}
			if len(stack) > 0 {
				p := stack[len(stack)-1]
				p.kids = append(p.kids, n)
			} else if root == nil {
				root = n
			} else {
				return nil, errors.New("wbxml: a second root element")
			}
			if t&wbContent != 0 {
				stack = append(stack, n)
			}
		}
	}
	if root == nil {
		return nil, errors.New("wbxml: no element")
	}
	if len(stack) != 0 {
		return nil, fmt.Errorf("wbxml: %d elements left open", len(stack))
	}
	return root, nil
}

// mbUint reads WBXML's multi-byte integer: seven bits a byte, high bit set
// on every byte but the last.
func mbUint(r io.ByteReader) (uint32, error) {
	var v uint32
	for range 5 {
		b, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		v = v<<7 | uint32(b&0x7F)
		if b&0x80 == 0 {
			return v, nil
		}
	}
	return 0, errors.New("wbxml: integer longer than 5 bytes")
}
