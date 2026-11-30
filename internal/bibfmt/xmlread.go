package bibfmt

import (
	"encoding/xml"
	"io"
	"strings"

	"golang.org/x/text/encoding/charmap"
)

// The XML formats (EndNote XML, Zotero RDF) are read token by token with
// encoding/xml, which never fetches a DTD or external entity and expands
// no entity a file declares: <!ENTITY> declarations are only a directive
// to it, so a "billion laughs" file stays as small as it is. A reference
// to an undeclared entity stays as its text (Strict off, the HTML
// entities known). What it does not bound is nesting, so newXMLReader
// counts depth and stops at maxXMLDepth.

// maxXMLDepth bounds element nesting; EndNote records nest about six
// deep and Zotero RDF about eight.
const maxXMLDepth = 64

// xmlReader wraps a decoder with the depth bound.
type xmlReader struct {
	d     *xml.Decoder
	depth int
}

func newXMLReader(r io.Reader) *xmlReader {
	d := xml.NewDecoder(r)
	d.Strict = false
	d.Entity = xml.HTMLEntity
	// Old EndNote exports declare Windows-1252 or Latin-1; anything else
	// is read as UTF-8.
	d.CharsetReader = func(label string, in io.Reader) (io.Reader, error) {
		switch strings.ToLower(label) {
		case "windows-1252", "cp1252", "iso-8859-1", "latin1", "latin-1":
			return charmap.Windows1252.NewDecoder().Reader(in), nil
		}
		return in, nil
	}
	return &xmlReader{d: d}
}

// errTooDeep stops a file nested deeper than maxXMLDepth.
type errTooDeep struct{}

func (errTooDeep) Error() string { return "elements nested too deeply" }

// token is the next token (copied, so it outlives the next call).
func (x *xmlReader) token() (xml.Token, error) {
	t, err := x.d.Token()
	if err != nil {
		return nil, err
	}
	switch t.(type) {
	case xml.StartElement:
		x.depth++
		if x.depth > maxXMLDepth {
			return nil, errTooDeep{}
		}
	case xml.EndElement:
		x.depth--
	}
	return xml.CopyToken(t), nil
}
