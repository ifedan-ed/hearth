package imapjmap

import (
	"bufio"
	"bytes"
	"html"
	"io"
	"mime"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/emersion/go-imap/v2"
	gomessage "github.com/emersion/go-message"
	"github.com/emersion/go-message/charset"
	"github.com/emersion/go-message/textproto"
)

// part is one MIME part, from a parsed message (with its decoded bytes)
// or from IMAP's BODYSTRUCTURE (without). Paths are IMAP section numbers
// ("1", "2.1"); a multipart has the path of its place and no partId.
type part struct {
	path        string
	typ         string
	charset     string
	name        string
	disposition string
	cid         string
	location    string
	language    []string
	encoding    string
	size        int64
	data        []byte // as the sender's file was, in its own charset
	badEncoding bool
	sub         []*part
}

func (p *part) multipart() bool { return strings.HasPrefix(p.typ, "multipart/") }

// fromStructure turns BODYSTRUCTURE into parts, so the list's cache knows
// a message's attachments and where its text starts without its body.
func fromStructure(bs imap.BodyStructure, path []int) *part {
	switch b := bs.(type) {
	case *imap.BodyStructureMultiPart:
		p := &part{path: partPath(path), typ: b.MediaType()}
		if len(path) >= maxNesting {
			return p
		}
		for i, ch := range b.Children {
			p.sub = append(p.sub, fromStructure(ch, append(append([]int(nil), path...), i+1)))
		}
		return p
	case *imap.BodyStructureSinglePart:
		if len(path) == 0 {
			path = []int{1}
		}
		p := &part{path: partPath(path), typ: b.MediaType(), charset: strings.ToLower(b.Params["charset"]), name: b.Filename(),
			cid: strings.Trim(b.ID, "<> "), encoding: strings.ToLower(b.Encoding), size: int64(b.Size)}
		if d := b.Disposition(); d != nil {
			p.disposition = strings.ToLower(d.Value)
		}
		if b.Extended != nil {
			p.language, p.location = b.Extended.Language, b.Extended.Location
		}
		return p
	}
	return &part{path: partPath(path), typ: "application/octet-stream"}
}

// summarise notes what a list row shows of the body: whether there are
// attachments, and the part the preview comes from.
func summarise(m *message, bs imap.BodyStructure) {
	root := fromStructure(bs, nil)
	text, htmlParts, attachments := bodies(root)
	for _, a := range attachments {
		if a.cid == "" || a.disposition == "attachment" {
			m.hasAttach = true
		}
	}
	var src *part
	for _, p := range text {
		if p.typ == "text/plain" {
			src = p
			break
		}
	}
	if src == nil && len(htmlParts) > 0 {
		src = htmlParts[0]
	}
	if src == nil && len(text) > 0 {
		src = text[0]
	}
	if src != nil {
		m.previewPart, m.previewEnc, m.previewCharset, m.previewHTML = src.path, src.encoding, src.charset, src.typ == "text/html"
	}
}

// bodies is RFC 8621 4.1.4's parseStructure: which parts are the text
// body, which the HTML body, and which attachments.
func bodies(root *part) (text, htmlBody, attachments []*part) {
	t, h := []*part{}, []*part{}
	var att []*part
	walkStructure([]*part{root}, "mixed", false, &t, &h, &att)
	return t, h, att
}

func walkStructure(parts []*part, multipartType string, inAlternative bool, text, htmlBody, attachments *[]*part) {
	textStart, htmlStart := -1, -1
	if text != nil {
		textStart = len(*text)
	}
	if htmlBody != nil {
		htmlStart = len(*htmlBody)
	}
	for i, p := range parts {
		inlineMedia := strings.HasPrefix(p.typ, "image/") || strings.HasPrefix(p.typ, "audio/") || strings.HasPrefix(p.typ, "video/")
		isInline := p.disposition != "attachment" &&
			(p.typ == "text/plain" || p.typ == "text/html" || inlineMedia) &&
			(i == 0 || (multipartType != "related" && (inlineMedia || p.name == "")))
		switch {
		case p.multipart():
			sub := strings.TrimPrefix(p.typ, "multipart/")
			walkStructure(p.sub, sub, inAlternative || sub == "alternative", text, htmlBody, attachments)
		case isInline:
			if multipartType == "alternative" {
				switch p.typ {
				case "text/plain":
					if text != nil {
						*text = append(*text, p)
					}
				case "text/html":
					if htmlBody != nil {
						*htmlBody = append(*htmlBody, p)
					}
				default:
					*attachments = append(*attachments, p)
				}
				continue
			}
			localText, localHTML := text, htmlBody
			if inAlternative {
				if p.typ == "text/plain" {
					localHTML = nil
				}
				if p.typ == "text/html" {
					localText = nil
				}
			}
			if localText != nil {
				*localText = append(*localText, p)
			}
			if localHTML != nil {
				*localHTML = append(*localHTML, p)
			}
			// RFC 8621 lists inline media among the attachments only when one
			// of the two bodies leaves it out. A reader that shows text there
			// then has it nowhere (the photo an iPhone puts between two texts),
			// so it is always among them, as Hearth Mail does.
			if inlineMedia {
				*attachments = append(*attachments, p)
			}
		default:
			*attachments = append(*attachments, p)
		}
	}
	if multipartType == "alternative" && text != nil && htmlBody != nil {
		// Only one of the two found something: the other shows the same.
		if textStart == len(*text) && htmlStart != len(*htmlBody) {
			*text = append(*text, (*htmlBody)[htmlStart:]...)
		}
		if htmlStart == len(*htmlBody) && textStart != len(*text) {
			*htmlBody = append(*htmlBody, (*text)[textStart:]...)
		}
	}
}

// parsed is a whole message read for Email/get's body properties.
type parsed struct {
	header gomessage.Header
	root   *part
}

// parseMessage reads a message, decoding every leaf's transfer encoding.
// An attached message is one leaf: its insides are its own business. A
// message whose header cannot be read at all is one text, as it came.
func parseMessage(raw []byte) *parsed {
	r := bufio.NewReader(bytes.NewReader(mendHeaders(raw)))
	h, err := textproto.ReadHeader(r)
	if err != nil {
		return &parsed{root: &part{path: "1", typ: "text/plain", size: int64(len(raw)), data: raw, badEncoding: true}}
	}
	p := &parsed{header: gomessage.Header{Header: h}}
	p.root = readEntity(p.header, r, nil)
	return p
}

// mendHeaders leaves out the lines the parser refuses in the header of the
// message and of its parts: old scanners and gateways write them, and for
// one of them the whole message, or all from that part on, was not shown.
// A message without such lines is returned as it is.
func mendHeaders(raw []byte) []byte {
	var out []byte
	kept := 0 // raw[:kept] is in out already, or left out
	marks := map[string]bool{}
	for at := 0; at < len(raw); {
		var head []byte
		bad := true // a header cannot begin with a line that goes on from one before
		for at < len(raw) {
			line := raw[at:lineEnd(raw, at)]
			mark := string(bytes.TrimRight(line, " \t\r\n"))
			if len(bytes.TrimRight(line, "\r\n")) == 0 || marks[mark] || marks[strings.TrimSuffix(mark, "--")] {
				break
			}
			if line[0] != ' ' && line[0] != '\t' {
				bad = !isField(line)
			}
			if bad {
				out = append(out, raw[kept:at]...)
				kept = at + len(line)
			} else {
				head = append(head, line...)
			}
			at += len(line)
		}
		if bytes.Contains(bytes.ToLower(head), []byte("boundary")) {
			h, _ := textproto.ReadHeader(bufio.NewReader(bytes.NewReader(head)))
			mh := gomessage.Header{Header: h}
			if typ, params, _ := mh.ContentType(); strings.HasPrefix(typ, "multipart/") && params["boundary"] != "" {
				marks["--"+params["boundary"]] = true
			}
		}
		if len(marks) == 0 {
			break
		}
		// On to the next part's header.
		for found := false; at < len(raw) && !found; {
			if !bytes.HasPrefix(raw[at:], []byte("--")) {
				i := bytes.Index(raw[at:], []byte("\n--"))
				if i < 0 {
					at = len(raw)
					break
				}
				at += i + 1
			}
			end := lineEnd(raw, at)
			found = marks[string(bytes.TrimRight(raw[at:end], " \t\r\n"))]
			at = end
		}
	}
	if kept == 0 {
		return raw
	}
	return append(out, raw[kept:]...)
}

// lineEnd is where the line that begins at i ends, its line feed included.
func lineEnd(b []byte, i int) int {
	if n := bytes.IndexByte(b[i:], '\n'); n >= 0 {
		return i + n + 1
	}
	return len(b)
}

// isField says whether a header line names a field (RFC 5322 2.2).
func isField(line []byte) bool {
	name, _, ok := bytes.Cut(line, []byte(":"))
	return ok && !bytes.ContainsFunc(bytes.Trim(name, " \t"), func(r rune) bool { return r < '!' || r > '~' })
}

// maxNesting is the deepest multiparts are read inside each other; what
// stands deeper is left out. Each level costs a buffer and a part's path is
// as long as its level, so a small message of nothing but nested parts took
// all the memory there is.
const maxNesting = 100

// readEntity reads the message or part with header h. It goes by textproto,
// not by gomessage.Entity, which turns every text into UTF-8, files too.
func readEntity(h gomessage.Header, body io.Reader, path []int) *part {
	typ, params, _ := h.ContentType()
	typ = strings.ToLower(typ)
	if typ == "" {
		typ = "text/plain"
	}
	if strings.HasPrefix(typ, "multipart/") {
		mr := textproto.NewMultipartReader(body, params["boundary"])
		p := &part{path: partPath(path), typ: typ}
		for i := 1; len(path) < maxNesting; i++ {
			child, err := mr.NextPart()
			if err != nil {
				// The end, or a broken boundary: what came before stays.
				break
			}
			p.sub = append(p.sub, readEntity(gomessage.Header{Header: child.Header}, child, append(append([]int(nil), path...), i)))
		}
		return p
	}
	if len(path) == 0 {
		path = []int{1}
	}
	p := &part{path: partPath(path), typ: typ, charset: strings.ToLower(params["charset"])}
	disp, dparams, _ := h.ContentDisposition()
	p.disposition = strings.ToLower(disp)
	p.name = dparams["filename"]
	if p.name == "" {
		p.name = params["name"]
	}
	if d, err := new(mime.WordDecoder).DecodeHeader(p.name); err == nil {
		p.name = d
	}
	p.cid = strings.Trim(h.Get("Content-Id"), "<> ")
	p.location = h.Get("Content-Location")
	if l := h.Get("Content-Language"); l != "" {
		for _, s := range strings.Split(l, ",") {
			p.language = append(p.language, strings.TrimSpace(s))
		}
	}
	// The transfer encoding alone; an unknown one leaves the bytes as sent.
	var enc gomessage.Header
	enc.Set("Content-Transfer-Encoding", h.Get("Content-Transfer-Encoding"))
	e, _ := gomessage.New(enc, body)
	data, err := io.ReadAll(e.Body)
	p.data, p.size, p.badEncoding = data, int64(len(data)), err != nil
	return p
}

// text is a part's text in UTF-8, and whether all of it could be read.
func (p *part) text() (string, bool) {
	s, ok := toUTF8(p.data, p.charset)
	return s, ok && !p.badEncoding
}

// toUTF8 turns text in charset cs into UTF-8, and says whether all of it
// could be.
func toUTF8(data []byte, cs string) (string, bool) {
	ok := true
	if cs != "" && cs != "utf-8" && cs != "us-ascii" {
		if r, err := charset.Reader(cs, bytes.NewReader(data)); err == nil {
			data, err = io.ReadAll(r)
			ok = err == nil
		}
	}
	return string(bytes.ToValidUTF8(data, []byte("�"))), ok && utf8.Valid(data)
}

// find returns the part with the path.
func (p *part) find(path string) *part {
	if p.path == path && !p.multipart() {
		return p
	}
	for _, s := range p.sub {
		if f := s.find(path); f != nil {
			return f
		}
	}
	return nil
}

// leaves lists every non-multipart part.
func (p *part) leaves() []*part {
	if !p.multipart() {
		return []*part{p}
	}
	var out []*part
	for _, s := range p.sub {
		out = append(out, s.leaves()...)
	}
	return out
}

// bodyPart is a part as JMAP's EmailBodyPart; sub adds subParts
// (bodyStructure).
func bodyPart(p *part, emailID string, sub bool) map[string]any {
	m := map[string]any{"type": p.typ, "size": p.size, "partId": nil, "blobId": nil,
		"name": nilIfEmpty(p.name), "charset": nil, "disposition": nilIfEmpty(p.disposition), "cid": nilIfEmpty(p.cid),
		"language": nil, "location": nilIfEmpty(p.location)}
	if len(p.language) > 0 {
		m["language"] = p.language
	}
	if !p.multipart() {
		m["partId"] = p.path
		m["blobId"] = blobOf(emailID, p.path)
		if strings.HasPrefix(p.typ, "text/") {
			cs := p.charset
			if cs == "" {
				cs = "us-ascii"
			}
			m["charset"] = cs
		}
	}
	if sub && p.multipart() {
		list := []any{}
		for _, s := range p.sub {
			list = append(list, bodyPart(s, emailID, true))
		}
		m["subParts"] = list
	}
	return m
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// bodyValue is a text part's value, cut at max bytes on a character
// boundary.
func bodyValue(p *part, max int) map[string]any {
	v, ok := p.text()
	cut := false
	if max > 0 && len(v) > max {
		for max > 0 && !utf8.RuneStart(v[max]) {
			max--
		}
		v, cut = v[:max], true
	}
	return map[string]any{"value": v, "isEncodingProblem": !ok, "isTruncated": cut}
}

var (
	// An element still open at the end is hidden too: a preview is made from
	// a message's first bytes, which may end inside its style sheet.
	reHidden = regexp.MustCompile(`(?is)<(style|script|head|title)\b[^>]*>.*?(</(style|script|head|title)>|$)`)
	reTag    = regexp.MustCompile(`(?s)<[^>]*>`)
	reSpace  = regexp.MustCompile(`\s+`)
)

// previewOf is the start of a text, as list rows show it: tags and
// quoted lines gone, white space collapsed, 256 characters at most.
func previewOf(text string, isHTML bool) string {
	if isHTML {
		text = reTag.ReplaceAllString(reHidden.ReplaceAllString(text, " "), " ")
		text = html.UnescapeString(text)
	}
	var keep []string
	for _, l := range strings.Split(text, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), ">") {
			keep = append(keep, l)
		}
	}
	text = strings.TrimSpace(reSpace.ReplaceAllString(strings.Join(keep, " "), " "))
	if utf8.RuneCountInString(text) > 256 {
		r := []rune(text)
		text = string(r[:256])
	}
	return text
}
