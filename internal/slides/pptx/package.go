// Package pptx writes a .pptx file: blank 16:9 slides with a background,
// preset shapes, text boxes, straight lines with or without an arrowhead,
// and speaker notes, and (Write) a presentation's laid-out
// scenes as exactly those shapes. Every text is a text box and every
// shape a preset shape, so a person edits the slides in Hearth Office or
// PowerPoint as their own; nothing is a picture of text. No slide has a
// transition or an animation (another app's themes had them for its videos):
// a presentation comes in as plain slides unless the person adds them.
//
// Origin: another app's deckrender/pptx and topptx.go, commit b099d1e50,
// same owner (itself from another app' Go writer, tools-go
// internal/ooxml), and the default template python-pptx ships (MIT,
// NOTICE). Hearth's own from then on. Changed: the file names Hearth as
// its application and the person as its author, never a model or an
// assistant.
package pptx

import (
	"archive/zip"
	"compress/flate"
	"fmt"
	"io"
	"sort"
	"strings"
)

// xmlHead is the declaration every XML part starts with.
const xmlHead = "<?xml version='1.0' encoding='UTF-8' standalone='yes'?>\n"

// EmuPerPt is DrawingML's unit: 12700 English Metric Units to the point.
const EmuPerPt = 12700

var (
	textEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\r", "&#13;")
	attrEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "\n", "&#10;", "\r", "&#13;", "\t", "&#9;")
)

func escapeText(s string) string { return textEscaper.Replace(xmlSafe(s)) }
func escapeAttr(s string) string { return attrEscaper.Replace(xmlSafe(s)) }

// xmlSafe drops what XML 1.0 cannot hold. The content is checked before it
// is drawn (deckspec.Check refuses control characters), so this only
// stands between a missed character and a file PowerPoint will not open.
func xmlSafe(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\t' || r == '\n' || r == '\r':
		case r >= 0x20 && r <= 0xD7FF, r >= 0xE000 && r <= 0xFFFD, r >= 0x10000 && r <= 0x10FFFF:
		default:
			return -1
		}
		return r
	}, s)
}

// rel is one relationship of a part.
type rel struct {
	id, typ, target string
	// external is a link that leaves the package (a web address).
	external bool
}

const relBase = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/"

func relsXML(rels []rel) []byte {
	var b strings.Builder
	b.WriteString(xmlHead + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	for _, r := range rels {
		mode := ""
		if r.external {
			mode = ` TargetMode="External"`
		}
		fmt.Fprintf(&b, `<Relationship Id="%s" Type="%s" Target="%s"%s/>`, r.id, r.typ, escapeAttr(r.target), mode)
	}
	b.WriteString("</Relationships>")
	return []byte(b.String())
}

// part is one file of the package.
type part struct {
	name        string // without the leading slash
	contentType string // "" for a .rels part
	data        []byte
}

// contentTypes is [Content_Types].xml: rels and xml as Defaults, every
// other part an Override, sorted so the file is the same for the same deck.
func contentTypes(parts []part) []byte {
	overrides := map[string]string{}
	for _, p := range parts {
		if !strings.HasSuffix(p.name, ".rels") {
			overrides["/"+p.name] = p.contentType
		}
	}
	names := make([]string, 0, len(overrides))
	for name := range overrides {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString(xmlHead + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">`)
	b.WriteString(`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/>`)
	for _, name := range names {
		fmt.Fprintf(&b, `<Override PartName="%s" ContentType="%s"/>`, escapeAttr(name), overrides[name])
	}
	b.WriteString("</Types>")
	return []byte(b.String())
}

// writePackage writes the zip: [Content_Types].xml first, then the parts in
// order, every entry deflated by one compressor reset between entries
// rather than a new one per entry (Tools measured that as most of a small
// deck's write time).
func writePackage(w io.Writer, parts []part) error {
	z := zip.NewWriter(w)
	var compressor *flate.Writer
	z.RegisterCompressor(zip.Deflate, func(out io.Writer) (io.WriteCloser, error) {
		if compressor == nil {
			var err error
			if compressor, err = flate.NewWriter(out, flate.DefaultCompression); err != nil {
				return nil, err
			}
		} else {
			compressor.Reset(out)
		}
		return compressor, nil
	})
	all := append([]part{{name: "[Content_Types].xml", data: contentTypes(parts)}}, parts...)
	for _, p := range all {
		f, err := z.CreateHeader(&zip.FileHeader{Name: p.name, Method: zip.Deflate})
		if err != nil {
			return err
		}
		if _, err := f.Write(p.data); err != nil {
			return err
		}
	}
	return z.Close()
}
