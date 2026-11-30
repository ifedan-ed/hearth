// Package mail sends Hearth's few emails (a share sent by mail, for now)
// through an SMTP server the deployment names: Cloudflare Email Service on
// example.org, or any relay. Every part is explicit (MAIL_*): host, port,
// the kind of TLS, the sender. With none of it set, mail is off and the
// features that need it say so; there is no guessed relay or port.
//
// Messages are plain words in a text part and a simple HTML part, with no
// tracking pixels or rewritten links.
package mail

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

// TLS modes.
const (
	// TLSImplicit: TLS from the first byte (port 465; Cloudflare's).
	TLSImplicit = "tls"
	// TLSStartTLS: plain first, then STARTTLS, which must be offered.
	TLSStartTLS = "starttls"
	// TLSNone: no encryption; config allows it for localhost only (a local
	// relay or a test mail catcher).
	TLSNone = "none"
)

// ErrOff means mail is not configured.
var ErrOff = errors.New("mail: not configured")

// Config is where and as whom mail goes out.
type Config struct {
	Host     string
	Port     int
	Username string
	Password string
	TLS      string
	From     string
	FromName string
	// Timeout bounds one delivery; default 30 s.
	Timeout time.Duration
	// tlsConfig overrides the TLS settings (tests trust their own CA).
	tlsConfig *tls.Config
}

// Message is one email.
type Message struct {
	To      string
	Subject string
	Text    string
	HTML    string
	// ReplyTo, when set, is where answers go (the person who shared).
	ReplyTo string
	// Calendar, when set, is an iMIP message (RFC 6047): the iCalendar
	// text goes in as a text/calendar alternative with Method, which
	// Gmail, Outlook and Apple Mail turn into their invitation buttons,
	// and again as an invite.ics attachment for every other client.
	Calendar []byte
	Method   string
	// Attachments travel as files beside the text (signed documents and
	// their records, internal/signing).
	Attachments []Attachment
}

// Attachment is one file attached to a message.
type Attachment struct {
	// Name is the file name the recipient sees.
	Name string
	// Type is its media type (application/pdf).
	Type string
	Data []byte
}

// Mailer sends messages. A nil *Mailer is mail switched off: Send answers
// ErrOff, so callers need no branch.
type Mailer struct{ cfg Config }

// New makes a Mailer, or nil when cfg names no host (mail off).
func New(cfg Config) *Mailer {
	if cfg.Host == "" {
		return nil
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Second
	}
	return &Mailer{cfg: cfg}
}

// Enabled reports whether mail can be sent.
func (m *Mailer) Enabled() bool { return m != nil }

// clean refuses header values that could inject headers.
func clean(s string) error {
	if strings.ContainsAny(s, "\r\n") {
		return errors.New("mail: line break in a header value")
	}
	return nil
}

// Send delivers one message.
func (m *Mailer) Send(ctx context.Context, msg Message) error {
	if m == nil {
		return ErrOff
	}
	for _, v := range []string{msg.To, msg.Subject, msg.ReplyTo} {
		if err := clean(v); err != nil {
			return err
		}
	}
	to, err := mail.ParseAddress(msg.To)
	if err != nil {
		return fmt.Errorf("mail: recipient: %w", err)
	}
	body, err := m.build(msg, to)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, m.cfg.Timeout)
	defer cancel()
	return m.deliver(ctx, to.Address, body)
}

// build writes the message from Hearth's own sender.
func (m *Mailer) build(msg Message, to *mail.Address) ([]byte, error) {
	return Compose(mail.Address{Name: m.cfg.FromName, Address: m.cfg.From}, to, msg)
}

// Compose writes a message: headers and a multipart/alternative body
// (text, HTML, and the calendar part for iMIP), wrapped in
// multipart/mixed when files travel with it (invite.ics for iMIP, and any
// attachments). The mail app uses it too, for answers to invitations sent
// from a person's own mailbox.
func Compose(from mail.Address, to *mail.Address, msg Message) ([]byte, error) {
	domain := from.Address[strings.LastIndexByte(from.Address, '@')+1:]
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	boundary := "hearth-" + hex.EncodeToString(id[:8])

	files := msg.Attachments
	if len(msg.Calendar) > 0 {
		if err := clean(msg.Method); err != nil || msg.Method == "" {
			return nil, errors.New("mail: a calendar message needs its method")
		}
		// Clients that do not read the calendar part still get the file.
		files = append([]Attachment{{Name: "invite.ics", Type: "application/ics", Data: msg.Calendar}}, files...)
	}
	for _, f := range files {
		if err := clean(f.Name); err != nil || strings.ContainsAny(f.Name, `"\`) || f.Name == "" {
			return nil, errors.New("mail: an attachment needs a plain file name")
		}
		if err := clean(f.Type); err != nil || !strings.Contains(f.Type, "/") {
			return nil, errors.New("mail: an attachment needs its media type")
		}
	}

	var b bytes.Buffer
	h := func(k, v string) { fmt.Fprintf(&b, "%s: %s\r\n", k, v) }
	h("From", from.String())
	h("To", to.String())
	if msg.ReplyTo != "" {
		r, err := mail.ParseAddress(msg.ReplyTo)
		if err != nil {
			return nil, fmt.Errorf("mail: reply-to: %w", err)
		}
		h("Reply-To", r.String())
	}
	h("Subject", mime.QEncoding.Encode("utf-8", msg.Subject))
	h("Date", time.Now().Format(time.RFC1123Z))
	h("Message-ID", "<"+hex.EncodeToString(id)+"@"+domain+">")
	h("MIME-Version", "1.0")
	h("Auto-Submitted", "auto-generated")
	mixed := ""
	if len(files) > 0 {
		mixed = "hearth-mixed-" + hex.EncodeToString(id[8:])
		h("Content-Type", `multipart/mixed; boundary="`+mixed+`"`)
		fmt.Fprintf(&b, "\r\n--%s\r\n", mixed)
	}
	h("Content-Type", `multipart/alternative; boundary="`+boundary+`"`)
	b.WriteString("\r\n")
	part := func(ctype, body string) error {
		fmt.Fprintf(&b, "--%s\r\nContent-Type: %s; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n", boundary, ctype)
		w := quotedprintable.NewWriter(&b)
		if _, err := w.Write([]byte(strings.ReplaceAll(body, "\n", "\r\n"))); err != nil {
			return err
		}
		if err := w.Close(); err != nil {
			return err
		}
		b.WriteString("\r\n")
		return nil
	}
	if err := part("text/plain", msg.Text); err != nil {
		return nil, err
	}
	if msg.HTML != "" {
		if err := part("text/html", msg.HTML); err != nil {
			return nil, err
		}
	}
	if len(msg.Calendar) > 0 {
		fmt.Fprintf(&b, "--%s\r\nContent-Type: text/calendar; charset=utf-8; method=%s\r\nContent-Transfer-Encoding: base64\r\n\r\n", boundary, msg.Method)
		writeBase64(&b, msg.Calendar)
	}
	fmt.Fprintf(&b, "--%s--\r\n", boundary)
	for _, f := range files {
		// FormatMediaType quotes the name, and writes it in RFC 2231's form
		// when it is not plain ASCII.
		fmt.Fprintf(&b, "\r\n--%s\r\nContent-Type: %s\r\nContent-Disposition: %s\r\nContent-Transfer-Encoding: base64\r\n\r\n",
			mixed, mime.FormatMediaType(f.Type, map[string]string{"name": f.Name}),
			mime.FormatMediaType("attachment", map[string]string{"filename": f.Name}))
		writeBase64(&b, f.Data)
	}
	if mixed != "" {
		fmt.Fprintf(&b, "--%s--\r\n", mixed)
	}
	return b.Bytes(), nil
}

// writeBase64 writes data base64-encoded in lines of 76 (RFC 2045).
func writeBase64(b *bytes.Buffer, data []byte) {
	enc := base64.StdEncoding.EncodeToString(data)
	for len(enc) > 76 {
		b.WriteString(enc[:76] + "\r\n")
		enc = enc[76:]
	}
	b.WriteString(enc + "\r\n")
}

// deliver opens the connection in the configured TLS mode and hands the
// message over.
func (m *Mailer) deliver(ctx context.Context, rcpt string, body []byte) error {
	addr := net.JoinHostPort(m.cfg.Host, strconv.Itoa(m.cfg.Port))
	tlsConf := m.cfg.tlsConfig
	if tlsConf == nil {
		tlsConf = &tls.Config{ServerName: m.cfg.Host, MinVersion: tls.VersionTLS12}
	}
	d := &net.Dialer{}
	var conn net.Conn
	var err error
	if m.cfg.TLS == TLSImplicit {
		conn, err = (&tls.Dialer{NetDialer: d, Config: tlsConf}).DialContext(ctx, "tcp", addr)
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("mail: %w", err)
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	c, err := smtp.NewClient(conn, m.cfg.Host)
	if err != nil {
		conn.Close()
		return fmt.Errorf("mail: %w", err)
	}
	defer c.Close()
	if err := c.Hello(helloName(m.cfg.From)); err != nil {
		return fmt.Errorf("mail: %w", err)
	}
	if m.cfg.TLS == TLSStartTLS {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return errors.New("mail: the server does not offer STARTTLS")
		}
		if err := c.StartTLS(tlsConf); err != nil {
			return fmt.Errorf("mail: starttls: %w", err)
		}
	}
	if m.cfg.Username != "" {
		// net/smtp refuses PLAIN over an unencrypted link except to
		// localhost, which is the right rule.
		if err := c.Auth(smtp.PlainAuth("", m.cfg.Username, m.cfg.Password, m.cfg.Host)); err != nil {
			return fmt.Errorf("mail: auth: %w", err)
		}
	}
	if err := c.Mail(m.cfg.From); err != nil {
		return fmt.Errorf("mail: from: %w", err)
	}
	if err := c.Rcpt(rcpt); err != nil {
		return fmt.Errorf("mail: rcpt: %w", err)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("mail: data: %w", err)
	}
	if _, err := w.Write(body); err != nil {
		return fmt.Errorf("mail: data: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("mail: data: %w", err)
	}
	return c.Quit()
}

// helloName is the name given in EHLO: the sender's domain.
func helloName(from string) string {
	if i := strings.LastIndexByte(from, '@'); i >= 0 {
		return from[i+1:]
	}
	return "localhost"
}
