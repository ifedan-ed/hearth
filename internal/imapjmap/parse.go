package imapjmap

import (
	"bytes"
	"errors"
	"html"
	"io"
	"mime"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/emersion/go-imap/v2"
	gomessage "github.com/emersion/go-message"
	_ "github.com/emersion/go-message/charset" // decodes text in every charset go-message knows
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
	data        []byte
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

// parseMessage reads a message, decoding every leaf's transfer encoding
// (and, for text, its charset to UTF-8). An attached message is one leaf:
// its insides are its own business.
func parseMessage(raw []byte) (*parsed, error) {
	e, err := gomessage.Read(bytes.NewReader(raw))
	if err != nil && !gomessage.IsUnknownCharset(err) && !gomessage.IsUnknownEncoding(err) {
		return nil, err
	}
	root, err := readEntity(e, nil)
	if err != nil {
		return nil, err
	}
	return &parsed{header: e.Header, root: root}, nil
}

// maxNesting is the deepest multiparts are read inside each other; what
// stands deeper is left out. Each level costs a buffer and a part's path is
// as long as its level, so a small message of nothing but nested parts took
// all the memory there is.
const maxNesting = 100

func readEntity(e *gomessage.Entity, path []int) (*part, error) {
	typ, params, _ := e.Header.ContentType()
	typ = strings.ToLower(typ)
	if typ == "" {
		typ = "text/plain"
	}
	if mr := e.MultipartReader(); mr != nil {
		p := &part{path: partPath(path), typ: typ}
		for i := 1; len(path) < maxNesting; i++ {
			child, err := mr.NextPart()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil && child == nil {
				// A broken boundary ends the parts there; what came before stays.
				break
			}
			cp, err := readEntity(child, append(append([]int(nil), path...), i))
			if err != nil {
				return nil, err
			}
			p.sub = append(p.sub, cp)
		}
		return p, nil
	}
	if len(path) == 0 {
		path = []int{1}
	}
	p := &part{path: partPath(path), typ: typ, charset: strings.ToLower(params["charset"])}
	disp, dparams, _ := e.Header.ContentDisposition()
	p.disposition = strings.ToLower(disp)
	p.name = dparams["filename"]
	if p.name == "" {
		p.name = params["name"]
	}
	if d, err := new(mime.WordDecoder).DecodeHeader(p.name); err == nil {
		p.name = d
	}
	p.cid = strings.Trim(e.Header.Get("Content-Id"), "<> ")
	p.location = e.Header.Get("Content-Location")
	if l := e.Header.Get("Content-Language"); l != "" {
		for _, s := range strings.Split(l, ",") {
			p.language = append(p.language, strings.TrimSpace(s))
		}
	}
	data, err := io.ReadAll(e.Body)
	if err != nil {
		p.badEncoding = true
	}
	p.data = data
	p.size = int64(len(data))
	if strings.HasPrefix(typ, "text/") && !utf8.Valid(data) {
		p.badEncoding = true
		p.data = bytes.ToValidUTF8(data, []byte("�"))
	}
	return p, nil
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
	v := string(p.data)
	cut := false
	if max > 0 && len(v) > max {
		for max > 0 && !utf8.RuneStart(v[max]) {
			max--
		}
		v, cut = v[:max], true
	}
	return map[string]any{"value": v, "isEncodingProblem": p.badEncoding, "isTruncated": cut}
}

var (
	reHidden = regexp.MustCompile(`(?is)<(style|script|head|title)[^>]*>.*?</(style|script|head|title)>`)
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
