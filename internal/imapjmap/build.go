package imapjmap

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	netmail "net/mail"
	"strings"
	"time"

	gomessage "github.com/emersion/go-message"
	"github.com/emersion/go-message/mail"

	"hearth/internal/jmap"
)

// emailCreate is an Email/set create object, the parts of RFC 8621 4.6
// the web app sends.
type emailCreate struct {
	MailboxIDs  map[string]bool      `json:"mailboxIds"`
	Keywords    map[string]bool      `json:"keywords"`
	ReceivedAt  *time.Time           `json:"receivedAt"`
	From        []jmap.Address       `json:"from"`
	Sender      []jmap.Address       `json:"sender"`
	To          []jmap.Address       `json:"to"`
	Cc          []jmap.Address       `json:"cc"`
	Bcc         []jmap.Address       `json:"bcc"`
	ReplyTo     []jmap.Address       `json:"replyTo"`
	Subject     string               `json:"subject"`
	SentAt      *time.Time           `json:"sentAt"`
	MessageID   []string             `json:"messageId"`
	InReplyTo   []string             `json:"inReplyTo"`
	References  []string             `json:"references"`
	BodyValues  map[string]bodyValIn `json:"bodyValues"`
	TextBody    []partIn             `json:"textBody"`
	HTMLBody    []partIn             `json:"htmlBody"`
	Attachments []partIn             `json:"attachments"`
	// extra holds header:Name:asText and header:Name:asRaw properties.
	extra map[string]string
}

type bodyValIn struct {
	Value string `json:"value"`
}

type partIn struct {
	PartID      string `json:"partId"`
	BlobID      string `json:"blobId"`
	Type        string `json:"type"`
	Name        string `json:"name"`
	Disposition string `json:"disposition"`
	Cid         string `json:"cid"`
	Charset     string `json:"charset"`
}

// known create properties; anything else is refused with its name.
var createProps = map[string]bool{"mailboxIds": true, "keywords": true, "receivedAt": true, "from": true, "sender": true, "to": true,
	"cc": true, "bcc": true, "replyTo": true, "subject": true, "sentAt": true, "messageId": true, "inReplyTo": true,
	"references": true, "bodyValues": true, "textBody": true, "htmlBody": true, "attachments": true}

func parseCreate(raw json.RawMessage) (*emailCreate, []string) {
	var all map[string]json.RawMessage
	if err := json.Unmarshal(raw, &all); err != nil {
		return nil, []string{"*"}
	}
	var bad []string
	e := &emailCreate{extra: map[string]string{}}
	for k, v := range all {
		if createProps[k] {
			continue
		}
		parts := strings.Split(k, ":")
		if len(parts) == 3 && parts[0] == "header" && (parts[2] == "asText" || parts[2] == "asRaw") {
			var s string
			if json.Unmarshal(v, &s) == nil {
				e.extra[parts[1]] = s
				continue
			}
		}
		bad = append(bad, k)
	}
	if err := json.Unmarshal(raw, e); err != nil {
		bad = append(bad, "*")
	}
	return e, bad
}

// buildMessage writes an RFC 5322 message: multipart/alternative for text
// and HTML, multipart/related around it with pictures in the text, and
// multipart/mixed around that when there are attachments.
// Attachments are blobs: uploads, or parts of messages already on the
// server (a forward's attachments).
func (c *Conn) buildMessage(ctx context.Context, e *emailCreate) ([]byte, string, error) {
	var h mail.Header
	h.SetAddressList("From", toMail(e.From))
	if len(e.Sender) > 0 {
		h.SetAddressList("Sender", toMail(e.Sender))
	}
	for k, list := range map[string][]jmap.Address{"To": e.To, "Cc": e.Cc, "Bcc": e.Bcc, "Reply-To": e.ReplyTo} {
		if len(list) > 0 {
			h.SetAddressList(k, toMail(list))
		}
	}
	h.SetSubject(e.Subject)
	when := time.Now()
	if e.SentAt != nil {
		when = *e.SentAt
	}
	h.SetDate(when)
	msgID := ""
	if len(e.MessageID) > 0 {
		msgID = e.MessageID[0]
	} else {
		msgID = newMessageID(e.From)
	}
	h.SetMessageID(msgID)
	if len(e.InReplyTo) > 0 {
		h.SetMsgIDList("In-Reply-To", e.InReplyTo)
	}
	if len(e.References) > 0 {
		h.SetMsgIDList("References", e.References)
	}
	for k, v := range e.extra {
		h.Set(k, mime.QEncoding.Encode("utf-8", v))
	}
	text := e.value(e.TextBody)
	htmlText := e.value(e.HTMLBody)
	var buf bytes.Buffer
	inline := func(w interface {
		CreatePart(mail.InlineHeader) (io.WriteCloser, error)
	}) error {
		for _, p := range []struct{ typ, body string }{{"text/plain", text}, {"text/html", htmlText}} {
			if p.body == "" && !(p.typ == "text/plain" && htmlText == "") {
				continue
			}
			var ih mail.InlineHeader
			ih.SetContentType(p.typ, map[string]string{"charset": "utf-8"})
			pw, err := w.CreatePart(ih)
			if err != nil {
				return err
			}
			if _, err := io.WriteString(pw, p.body); err != nil {
				return err
			}
			if err := pw.Close(); err != nil {
				return err
			}
		}
		return nil
	}
	if len(e.Attachments) == 0 {
		if htmlText == "" || text == "" {
			typ, body := "text/plain", text
			if text == "" && htmlText != "" {
				typ, body = "text/html", htmlText
			}
			h.SetContentType(typ, map[string]string{"charset": "utf-8"})
			w, err := mail.CreateSingleInlineWriter(&buf, h)
			if err != nil {
				return nil, "", err
			}
			if _, err := io.WriteString(w, body); err != nil {
				return nil, "", err
			}
			if err := w.Close(); err != nil {
				return nil, "", err
			}
			return buf.Bytes(), msgID, nil
		}
		w, err := mail.CreateInlineWriter(&buf, h)
		if err != nil {
			return nil, "", err
		}
		if err := inline(w); err != nil {
			return nil, "", err
		}
		if err := w.Close(); err != nil {
			return nil, "", err
		}
		return buf.Bytes(), msgID, nil
	}
	// Pictures in the text (inline, with a Content-ID) go with the HTML in
	// multipart/related (RFC 2387), which is how Gmail, Outlook and Apple
	// Mail expect them; files beside the text go in multipart/mixed
	// around that. Either level is left out when it would hold one part.
	var inlines, files []partIn
	for _, a := range e.Attachments {
		if a.Disposition == "inline" && a.Cid != "" && htmlText != "" {
			inlines = append(inlines, a)
		} else {
			files = append(files, a)
		}
	}
	h.Set("MIME-Version", "1.0")
	top := "multipart/mixed"
	if len(files) == 0 {
		top = "multipart/related"
	}
	h.SetContentType(top, related(top))
	w, err := gomessage.CreateWriter(&buf, h.Header)
	if err != nil {
		return nil, "", err
	}
	rw := w
	if len(files) > 0 && len(inlines) > 0 {
		var rh gomessage.Header
		rh.SetContentType("multipart/related", related("multipart/related"))
		if rw, err = w.CreatePart(rh); err != nil {
			return nil, "", err
		}
	}
	var ah gomessage.Header
	ah.SetContentType("multipart/alternative", nil)
	alt, err := rw.CreatePart(ah)
	if err != nil {
		return nil, "", err
	}
	if err := inline(partMaker{alt}); err != nil {
		return nil, "", err
	}
	if err := alt.Close(); err != nil {
		return nil, "", err
	}
	for _, a := range inlines {
		if err := c.writeBlobPart(ctx, rw, a); err != nil {
			return nil, "", err
		}
	}
	if rw != w {
		if err := rw.Close(); err != nil {
			return nil, "", err
		}
	}
	for _, a := range files {
		if err := c.writeBlobPart(ctx, w, a); err != nil {
			return nil, "", err
		}
	}
	if err := w.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), msgID, nil
}

// related is the type parameter multipart/related carries (RFC 2387 3.1):
// what its first part is, the text and HTML.
func related(mediaType string) map[string]string {
	if mediaType == "multipart/related" {
		return map[string]string{"type": "multipart/alternative"}
	}
	return nil
}

// partMaker lets the text-and-HTML writer above write into a nested
// multipart: each part's text is quoted-printable, as mail.InlineWriter
// would make it.
type partMaker struct{ w *gomessage.Writer }

func (p partMaker) CreatePart(h mail.InlineHeader) (io.WriteCloser, error) {
	if !h.Has("Content-Transfer-Encoding") {
		h.Set("Content-Transfer-Encoding", "quoted-printable")
	}
	return p.w.CreatePart(h.Header)
}

// writeBlobPart writes an attachment or an inline picture from its blob:
// base64, its name, inline or attachment, and its Content-ID.
func (c *Conn) writeBlobPart(ctx context.Context, w *gomessage.Writer, a partIn) error {
	data, typ, err := c.blobBytes(ctx, a.BlobID)
	if err != nil {
		return fmt.Errorf("attachment %s: %w", a.Name, err)
	}
	typ, params, _ := mime.ParseMediaType(typ)
	if a.Type != "" {
		typ = a.Type
	} else if typ == "" {
		typ = "application/octet-stream"
	}
	var ah mail.AttachmentHeader
	// The writer refuses a part that names any other charset: such a text
	// goes as it is, its charset not named.
	switch cs := strings.ToLower(params["charset"]); {
	case strings.HasPrefix(typ, "text/") && (cs == "utf-8" || cs == "us-ascii"):
		ah.SetContentType(typ, map[string]string{"charset": cs})
	default:
		ah.SetContentType(typ, nil)
	}
	if a.Name != "" {
		ah.SetFilename(a.Name)
	}
	if a.Disposition == "inline" {
		_, params, _ := ah.ContentDisposition()
		ah.SetContentDisposition("inline", params)
	}
	if a.Cid != "" {
		ah.Set("Content-Id", "<"+strings.Trim(a.Cid, "<>")+">")
	}
	ah.Set("Content-Transfer-Encoding", "base64")
	pw, err := w.CreatePart(ah.Header)
	if err != nil {
		return err
	}
	if _, err := pw.Write(data); err != nil {
		return err
	}
	return pw.Close()
}

// value is the text of the first part of a body list.
func (e *emailCreate) value(parts []partIn) string {
	var out []string
	for _, p := range parts {
		if v, ok := e.BodyValues[p.PartID]; ok {
			out = append(out, v.Value)
		}
	}
	return strings.Join(out, "\n")
}

func toMail(list []jmap.Address) []*mail.Address {
	out := make([]*mail.Address, 0, len(list))
	for _, a := range list {
		out = append(out, &mail.Address{Name: a.Name, Address: a.Email})
	}
	return out
}

// newMessageID makes a unique Message-ID on the sender's domain, which is
// also how a message just appended is found again without UIDPLUS.
func newMessageID(from []jmap.Address) string {
	host := "hearth.invalid"
	if len(from) > 0 {
		if _, d, ok := strings.Cut(from[0].Email, "@"); ok && d != "" {
			host = d
		}
	}
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:]) + "@" + host
}

// parseAddressList reads an address header, decoding encoded names.
func parseAddressList(v string) ([]jmap.Address, error) {
	p := netmail.AddressParser{WordDecoder: new(mime.WordDecoder)}
	list, err := p.ParseList(v)
	if err != nil {
		return nil, err
	}
	out := make([]jmap.Address, 0, len(list))
	for _, a := range list {
		out = append(out, jmap.Address{Name: a.Name, Email: a.Address})
	}
	return out, nil
}

func mailDate(v string) (time.Time, error) { return netmail.ParseDate(v) }

// withoutBcc is the message with its Bcc header removed: what is sent to
// recipients, who must not learn who else was told. Only the header block
// is rewritten; the body goes out byte for byte.
func withoutBcc(raw []byte) []byte {
	end := bytes.Index(raw, []byte("\r\n\r\n"))
	sep := 4
	if end < 0 {
		end = bytes.Index(raw, []byte("\n\n"))
		sep = 2
	}
	if end < 0 {
		return raw
	}
	head := raw[:end+sep/2]
	var out bytes.Buffer
	skipping := false
	for _, line := range bytes.SplitAfter(head, []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		folded := line[0] == ' ' || line[0] == '\t'
		if !folded {
			name, _, _ := bytes.Cut(line, []byte(":"))
			skipping = strings.EqualFold(strings.TrimSpace(string(name)), "Bcc")
		}
		if !skipping {
			out.Write(line)
		}
	}
	out.Write(raw[end+sep/2:])
	return out.Bytes()
}
