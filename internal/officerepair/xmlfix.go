package officerepair

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// Step 2, inside one part: reading damaged XML leniently.
//
// Office programs refuse a whole document for one bad byte in one part.
// The rewriter keeps everything that still reads: it takes the part token
// by token (encoding/xml's raw tokens, so prefixes are kept as written),
// and where the XML breaks it drops only the broken stretch, up to the
// next tag, and carries on. It balances what it writes: an end tag that
// closes nothing is dropped, one that closes an outer element closes the
// inner ones first, and whatever is open at the end (a part cut short) is
// closed. Characters XML does not allow (control characters, invalid
// UTF-8: a classic cause of "unreadable content") are taken out first.
//
// It also removes references to parts that are gone (a picture whose
// image is missing): an element pointing at a dropped relationship is
// removed whole, with its drawing or picture container, so the program
// does not refuse the document over a dangling id.
//
// Safety: encoding/xml expands no entities of a DTD and fetches nothing,
// so neither entity expansion nor external entities can happen; the
// rewriter drops DOCTYPE and other directives outright (office XML has
// none). Depth is capped (Limits.MaxDepth), and the work is linear in the
// part's size: every resync moves forward, and what resyncs read again is
// bounded (maxAgain).

// Namespaces the rewriter knows.
const (
	nsRel       = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	nsRelStrict = "http://purl.oclc.org/ooxml/officeDocument/relationships"
	nsW         = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"
	nsA         = "http://schemas.openxmlformats.org/drawingml/2006/main"
	nsP         = "http://schemas.openxmlformats.org/presentationml/2006/main"
	nsS         = "http://schemas.openxmlformats.org/spreadsheetml/2006/main"
	nsXDR       = "http://schemas.openxmlformats.org/drawingml/2006/spreadsheetDrawing"
	nsMC        = "http://schemas.openxmlformats.org/markup-compatibility/2006"
	nsV         = "urn:schemas-microsoft-com:vml"
	nsC         = "http://schemas.openxmlformats.org/drawingml/2006/chart"
	nsXlink     = "http://www.w3.org/1999/xlink"
	nsDraw      = "urn:oasis:names:tc:opendocument:xmlns:drawing:1.0"
	nsTable     = "urn:oasis:names:tc:opendocument:xmlns:table:1.0"
)

// qname is a resolved element or attribute name.
type qname struct{ ns, local string }

// containers are the elements a missing picture, chart or object takes
// with it: the drawing or picture that holds the reference, not just the
// reference, which alone would leave an empty frame programs refuse.
var containers = map[qname]bool{
	{nsW, "drawing"}: true, {nsW, "pict"}: true, {nsW, "object"}: true,
	{nsP, "pic"}: true, {nsP, "graphicFrame"}: true,
	{nsXDR, "twoCellAnchor"}: true, {nsXDR, "oneCellAnchor"}: true, {nsXDR, "absoluteAnchor"}: true,
	{nsMC, "AlternateContent"}: true,
	{nsDraw, "frame"}:          true,
}

// inner are reference holders that never stand alone: a missing target
// removes their nearest container.
var inner = map[qname]bool{
	{nsA, "blip"}: true, {nsV, "imagedata"}: true, {nsC, "chart"}: true,
	{"urn:schemas-microsoft-com:office:office", "OLEObject"}: true,
	{nsDraw, "image"}: true, {nsDraw, "object"}: true,
}

// noNest are elements that never directly contain one of their own kind.
var noNest = map[qname]bool{
	{nsW, "p"}: true, {nsW, "r"}: true, {nsW, "t"}: true, {nsW, "tr"}: true, {nsW, "tc"}: true,
	{nsA, "p"}: true, {nsA, "r"}: true, {nsA, "t"}: true, {nsA, "tr"}: true, {nsA, "tc"}: true,
	{nsS, "row"}: true, {nsS, "c"}: true, {nsS, "si"}: true, {nsS, "v"}: true,
	{"urn:oasis:names:tc:opendocument:xmlns:text:1.0", "p"}: true, {"urn:oasis:names:tc:opendocument:xmlns:text:1.0", "h"}: true,
	{nsTable, "table-row"}: true, {nsTable, "table-cell"}: true,
}

// unlinkOnly are elements that keep their content when their target is
// gone; only the reference is dropped (a hyperlink's text stays).
var unlinkOnly = map[qname]bool{{nsW, "hyperlink"}: true}

// fixOptions tells the rewriter what to remove.
type fixOptions struct {
	// gone says whether a relationship id of this part leads nowhere
	// (its target is missing, or the part's relationships were lost);
	// nil: every id stands.
	gone func(id string) bool
	// goneHref: for OpenDocument, package paths that are missing
	// (xlink:href="Pictures/x.png").
	goneHref map[string]bool
	maxDepth int
}

// fixResult says what the rewrite changed.
type fixResult struct {
	// dropped counts broken stretches of XML left out.
	dropped int
	// closed counts elements closed because the part ended early.
	closed int
	// removed counts what went with missing targets, by kind ("picture",
	// "chart", "object", "slide", "sheet", "header", "link", "other").
	removed map[string]int
	// where names the elements a broken stretch was inside, outermost
	// meaningful first ("table", "paragraph"), once each.
	where map[string]int
	// text counts characters of text kept.
	text int
}

// frame is an open element: its name as written, its resolved name, the
// namespaces it declared, and, for a container, its buffered output.
type frame struct {
	raw    string
	q      qname
	ns     map[string]string
	buf    *bytes.Buffer
	remove bool
}

// maxAgain is how many times a part's size may be read again after broken
// stretches. Most are found broken within a few bytes, but something
// opened and never closed (a comment, a CDATA section) is only known to be
// so at the part's end; a part with more of those than this loses what
// follows.
const maxAgain = 16

// fixXML rewrites data leniently; see the top of this file.
func fixXML(ctx context.Context, data []byte, opt fixOptions) ([]byte, fixResult, error) {
	res := fixResult{removed: map[string]int{}, where: map[string]int{}}
	data = cleanChars(data)
	out := bytes.NewBuffer(make([]byte, 0, len(data)+64))
	var stack []*frame
	scopes := []map[string]string{{"xml": "http://www.w3.org/XML/1998/namespace"}}
	// skip > 0: inside an element being removed whole, at that depth.
	skip := 0
	wroteDecl := false
	// rooted: the root element has begun; a second one is left out.
	rooted := false

	// w is where output goes now: the innermost container's buffer, or
	// the part.
	w := func() *bytes.Buffer {
		for i := len(stack) - 1; i >= 0; i-- {
			if stack[i].buf != nil {
				return stack[i].buf
			}
		}
		return out
	}
	resolve := func(prefix, local string, attr bool) qname {
		if attr && prefix == "" {
			return qname{"", local}
		}
		for i := len(scopes) - 1; i >= 0; i-- {
			if u, ok := scopes[i][prefix]; ok {
				return qname{u, local}
			}
		}
		return qname{prefix, local}
	}
	// closeTop ends the innermost element, flushing or dropping a
	// container's buffer into the level below.
	closeTop := func() {
		f := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		scopes = scopes[:len(scopes)-1]
		if f.buf != nil {
			if !f.remove {
				f.buf.WriteString("</" + f.raw + ">")
				w().Write(f.buf.Bytes())
			}
			return
		}
		w().WriteString("</" + f.raw + ">")
	}
	// mark removes the nearest container of a dangling reference, or
	// reports that there is none.
	mark := func() bool {
		for i := len(stack) - 1; i >= 0; i-- {
			if stack[i].buf == nil {
				continue
			}
			t := i
			// A picture inside mc:Choice or mc:Fallback takes the whole
			// mc:AlternateContent, or the other branch would remain.
			for j := i - 1; j >= 0 && stack[j].q.ns == nsMC; j-- {
				if stack[j].q.local == "AlternateContent" {
					t = j
					break
				}
			}
			stack[t].remove = true
			return true
		}
		return false
	}
	// context names where a broken stretch was, for the report.
	context := func() {
		for i := len(stack) - 1; i >= 0; i-- {
			if k := placeOf(stack[i].q); k != "" {
				res.where[k]++
				return
			}
		}
		res.where["text"]++
	}

	// endTag closes the element name and any open inside it; an end tag
	// that closes nothing open is dropped.
	endTag := func(name string) {
		if skip > 0 {
			// Inside a removed element: depth only.
			stack = stack[:len(stack)-1]
			scopes = scopes[:len(scopes)-1]
			skip--
			return
		}
		at := -1
		for i := len(stack) - 1; i >= 0; i-- {
			if stack[i].raw == name {
				at = i
				break
			}
		}
		if at < 0 {
			res.dropped++
			context()
			return
		}
		if at < len(stack)-1 {
			res.dropped++
			context()
		}
		for len(stack) > at {
			closeTop()
		}
	}

	pos, again := int64(0), int64(0)
	for pos < int64(len(data)) {
		if err := ctx.Err(); err != nil {
			return nil, res, err
		}
		dec := xml.NewDecoder(bytes.NewReader(data[pos:]))
		dec.Strict = false
		dec.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
		for {
			start := dec.InputOffset()
			tok, err := dec.RawToken()
			if err != nil {
				if errors.Is(err, io.EOF) {
					pos = int64(len(data))
					break
				}
				// Drop the broken stretch: from the token that failed up
				// to the next tag, always moving forward. An end tag cut
				// short ("</w:p" then the next tag) still says what it
				// closes, and is taken as said: dropped, everything after
				// it would nest one level too deep.
				from := pos + start
				next := bytes.IndexByte(data[from+1:], '<')
				if name := brokenEnd(data[from:]); name != "" && (next < 0 || !bytes.ContainsRune(data[from+1:from+1+int64(next)], '>')) {
					endTag(name)
				}
				res.dropped++
				context()
				if next < 0 {
					pos = int64(len(data))
				} else {
					read := pos + dec.InputOffset()
					pos = from + 1 + int64(next)
					if again += max(0, read-pos); again > maxAgain*int64(len(data)) {
						pos = int64(len(data))
					}
				}
				break
			}
			switch t := tok.(type) {
			case xml.ProcInst:
				if t.Target == "xml" && !wroteDecl && out.Len() == 0 && len(stack) == 0 {
					out.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n")
					wroteDecl = true
				} else if t.Target != "xml" && skip == 0 {
					w().WriteString("<?" + t.Target + " " + string(t.Inst) + "?>")
				}
			case xml.Directive:
				// DOCTYPE and its entities: never kept.
			case xml.Comment:
				if skip == 0 && len(stack) > 0 {
					w().WriteString("<!--" + strings.ReplaceAll(string(t), "--", "- -") + "-->")
				}
			case xml.CharData:
				if skip == 0 && len(stack) > 0 {
					escapeText(w(), t)
					res.text += utf8.RuneCount(bytes.TrimSpace(t))
				}
			case xml.StartElement:
				if len(stack) >= opt.maxDepth {
					return nil, res, ErrTooDeep
				}
				// Most elements declare no namespace: their scope is nil
				// (a nil map reads as empty), not a map each.
				var ns map[string]string
				for _, a := range t.Attr {
					switch {
					case a.Name.Space == "xmlns":
						if ns == nil {
							ns = map[string]string{}
						}
						ns[a.Name.Local] = a.Value
					case a.Name.Space == "" && a.Name.Local == "xmlns":
						if ns == nil {
							ns = map[string]string{}
						}
						ns[""] = a.Value
					}
				}
				scopes = append(scopes, ns)
				f := &frame{raw: rawName(t.Name), q: resolve(t.Name.Space, t.Name.Local, false), ns: ns}
				// A paragraph, run, row or cell never holds another of its
				// own kind directly: one starting while its like is open
				// on top means the first one's end tag was lost.
				if skip == 0 && len(stack) > 0 && noNest[f.q] && stack[len(stack)-1].q == f.q {
					res.dropped++
					context()
					// The new element's namespaces were pushed already;
					// close the old one beneath them.
					scopes = scopes[:len(scopes)-1]
					closeTop()
					scopes = append(scopes, ns)
				}
				if skip > 0 {
					skip++
					stack = append(stack, f)
					continue
				}
				if len(stack) == 0 {
					if rooted {
						// A second root (what followed a root closed by a
						// stray end tag): kept out, as no reader takes it.
						res.dropped++
						skip = 1
						stack = append(stack, f)
						continue
					}
					rooted = true
				}
				attrs, dangling := keepAttrs(t.Attr, resolve, opt, f.q)
				if dangling != "" {
					res.removed[dangling]++
					if inner[f.q] && mark() {
						// The container goes; this element is written
						// into its buffer and dropped with it.
					} else if !unlinkOnly[f.q] {
						skip = 1
						stack = append(stack, f)
						continue
					}
				}
				if containers[f.q] {
					f.buf = &bytes.Buffer{}
				}
				b := w()
				if f.buf != nil {
					b = f.buf
				}
				b.WriteString("<" + f.raw)
				for _, a := range attrs {
					b.WriteString(" " + rawName(a.Name) + `="`)
					escapeAttr(b, a.Value)
					b.WriteString(`"`)
				}
				b.WriteString(">")
				stack = append(stack, f)
			case xml.EndElement:
				endTag(rawName(t.Name))
			}
		}
	}
	for skip > 0 && len(stack) > 0 {
		stack = stack[:len(stack)-1]
		scopes = scopes[:len(scopes)-1]
		skip--
	}
	if len(stack) > 0 {
		res.closed = len(stack)
		context()
	}
	for len(stack) > 0 {
		closeTop()
	}
	if !rooted {
		// Not even the root element's start survived.
		return nil, res, ErrNoContent
	}
	return out.Bytes(), res, nil
}

// keepAttrs returns the attributes to write and, when one points at a
// missing target, the kind of thing that is lost ("" none). A hyperlink
// keeps its other attributes with the dangling one left out.
func keepAttrs(attrs []xml.Attr, resolve func(string, string, bool) qname, opt fixOptions, el qname) ([]xml.Attr, string) {
	// Filtered in place: the decoder gives each token its own slice. Most
	// elements have few attributes, so the repeat check is a scan; a map
	// for one with many.
	kept := attrs[:0]
	lost := ""
	var seen map[xml.Name]bool
	if len(attrs) > 32 {
		seen = make(map[xml.Name]bool, len(attrs))
	}
	repeated := func(n xml.Name) bool {
		if seen != nil {
			was := seen[n]
			seen[n] = true
			return was
		}
		return slices.ContainsFunc(kept, func(k xml.Attr) bool { return k.Name == n })
	}
	for _, a := range attrs {
		if repeated(a.Name) {
			// A repeated attribute makes the element unreadable to
			// strict parsers; the first one stands.
			continue
		}
		q := resolve(a.Name.Space, a.Name.Local, true)
		if (q.ns == nsRel || q.ns == nsRelStrict) && opt.gone != nil && a.Value != "" && opt.gone(a.Value) {
			lost = kindOf(el)
			if unlinkOnly[el] {
				continue
			}
		}
		if q.ns == nsXlink && q.local == "href" && opt.goneHref[strings.TrimPrefix(a.Value, "./")] {
			lost = kindOf(el)
		}
		kept = append(kept, a)
	}
	return kept, lost
}

// kindOf names what is lost with an element whose target is missing.
func kindOf(q qname) string {
	switch q {
	case qname{nsA, "blip"}, qname{nsV, "imagedata"}, qname{nsDraw, "image"}:
		return "picture"
	case qname{nsC, "chart"}:
		return "chart"
	case qname{nsP, "sldId"}:
		return "slide"
	case qname{nsS, "sheet"}:
		return "sheet"
	case qname{nsW, "headerReference"}, qname{nsW, "footerReference"}:
		return "header"
	case qname{nsW, "hyperlink"}:
		return "link"
	case qname{nsDraw, "object"}, qname{"urn:schemas-microsoft-com:office:office", "OLEObject"}:
		return "object"
	}
	return "other"
}

// placeOf names the elements a reader would recognise, for saying where
// text was lost.
func placeOf(q qname) string {
	switch q {
	case qname{nsW, "tbl"}, qname{nsA, "tbl"}, qname{nsTable, "table"}:
		return "table"
	case qname{nsS, "row"}, qname{nsS, "sheetData"}:
		return "cells"
	case qname{nsP, "sp"}, qname{nsP, "txBody"}:
		return "shape"
	case qname{nsW, "p"}, qname{nsA, "p"}, qname{"urn:oasis:names:tc:opendocument:xmlns:text:1.0", "p"}:
		return "paragraph"
	}
	return ""
}

// rawName is a name as written: "prefix:local" or "local".
func rawName(n xml.Name) string {
	if n.Space == "" {
		return n.Local
	}
	return n.Space + ":" + n.Local
}

// cleanChars removes what XML 1.0 does not allow: control characters
// other than tab, line feed and carriage return, invalid UTF-8, and the
// two non-characters U+FFFE and U+FFFF. It returns data itself when there
// is nothing to remove.
func cleanChars(data []byte) []byte {
	clean := true
	for i := 0; i < len(data); {
		c := data[i]
		if c < 0x80 {
			if c < 0x20 && c != '\t' && c != '\n' && c != '\r' {
				clean = false
				break
			}
			i++
			continue
		}
		r, n := utf8.DecodeRune(data[i:])
		if r == utf8.RuneError && n <= 1 || r == 0xFFFE || r == 0xFFFF {
			clean = false
			break
		}
		i += n
	}
	if clean {
		return data
	}
	out := make([]byte, 0, len(data))
	for i := 0; i < len(data); {
		c := data[i]
		if c < 0x80 {
			if c >= 0x20 || c == '\t' || c == '\n' || c == '\r' {
				out = append(out, c)
			}
			i++
			continue
		}
		r, n := utf8.DecodeRune(data[i:])
		if !(r == utf8.RuneError && n <= 1 || r == 0xFFFE || r == 0xFFFF) {
			out = append(out, data[i:i+n]...)
		}
		i += n
	}
	return out
}

// escapeText writes character data escaped.
func escapeText(b *bytes.Buffer, s []byte) {
	last := 0
	for i, c := range s {
		var esc string
		switch c {
		case '<':
			esc = "&lt;"
		case '>':
			esc = "&gt;"
		case '&':
			esc = "&amp;"
		default:
			continue
		}
		b.Write(s[last:i])
		b.WriteString(esc)
		last = i + 1
	}
	b.Write(s[last:])
}

// escapeAttr writes an attribute value escaped for double quotes,
// keeping line breaks and tabs as references so they survive.
func escapeAttr(b *bytes.Buffer, s string) {
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '<':
			b.WriteString("&lt;")
		case '&':
			b.WriteString("&amp;")
		case '"':
			b.WriteString("&quot;")
		case '\n':
			b.WriteString("&#xA;")
		case '\r':
			b.WriteString("&#xD;")
		case '\t':
			b.WriteString("&#x9;")
		default:
			b.WriteByte(c)
		}
	}
}

// strictXML says whether data is well-formed XML as encoding/xml's strict
// reader sees it (with no DTD: office XML never has one). Check uses it;
// the repair uses the faster wellFormed (scan.go), which never passes what
// this refuses (TestScannerAgrees).
func strictXML(data []byte) bool {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	depth, roots := 0, 0
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return depth == 0 && roots == 1
		}
		if err != nil {
			return false
		}
		switch tok.(type) {
		case xml.StartElement:
			if depth == 0 {
				roots++
			}
			depth++
		case xml.EndElement:
			depth--
		case xml.Directive:
			return false
		}
	}
}

// paraEnd finds the ends of paragraph-like elements: a Word or drawing
// paragraph, a sheet row, a shared string, an OpenDocument paragraph,
// heading or table row.
var paraEnd = regexp.MustCompile(`</(?:[A-Za-z0-9_]+:)?(?:p|h|row|si|table-row)>`)

// cutBeforeBreak shortens a part whose stream broke (part.corrupt) to
// what can be trusted: up to the second-last paragraph end before the
// first place the XML stops reading. What an inflater wrote just before
// it failed is often already garbage that happens to read (fragments of
// earlier words), so the last paragraph before the break goes too. The
// rewriter then closes what is left open.
func cutBeforeBreak(data []byte) []byte {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	var at int64 = -1
	for {
		_, err := dec.RawToken()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			at = dec.InputOffset()
			break
		}
	}
	if at < 0 {
		// It all reads; nothing tells where the damage is.
		return data
	}
	ends := paraEnd.FindAllIndex(data[:at], -1)
	switch {
	case len(ends) >= 2:
		return data[:ends[len(ends)-2][1]]
	case len(ends) == 1:
		return data[:ends[0][0]]
	}
	return data[:at]
}

// brokenEnd reads the name of an end tag cut short at the start of b
// ("</w:p" followed by anything but ">"); "" when b does not start so.
func brokenEnd(b []byte) string {
	if len(b) < 3 || b[0] != '<' || b[1] != '/' {
		return ""
	}
	i := 2
	for i < len(b) && isNameByte(b[i]) {
		i++
	}
	if i == 2 || !qName(b[2:i]) {
		return ""
	}
	return string(b[2:i])
}
