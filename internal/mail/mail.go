// Package mail writes and sends the mails Hearth writes itself (codes,
// links, invitations, notices: every one in the one design of letter.go,
// their words in this package's other files and in signing's and the
// weekly summary's own) through an SMTP server the deployment names: Cloudflare Email Service on
// example.org, or any relay. Every part is explicit (MAIL_*): host, port,
// the kind of TLS, the sender. With none of it set, mail is off and the
// features that need it say so; there is no guessed relay or port.
//
// Messages are a text part and an HTML part with the same words, with no
// tracking pixels, remote images or rewritten links.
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
	"net/textproto"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/netguard"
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

// ErrNoStartTLS and ErrNoLogin: the server lacks what the settings ask of
// it.
var (
	ErrNoStartTLS = errors.New("mail: the server does not offer STARTTLS")
	ErrNoLogin    = errors.New("mail: the server offers no login with a password")
)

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
	// ContentID, when set, makes the file part of the HTML (a letter's
	// mark, shown by cid:): it travels inline beside the HTML part, not
	// as a file to open.
	ContentID string `json:"contentId,omitempty"`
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
	body, to, err := m.prepare(msg)
	if err != nil {
		return err
	}
	_, err = m.deliverTimed(ctx, to, body)
	return err
}

// prepare checks msg and writes it: the bytes and the recipient's bare
// address. Its errors are the caller's (mail off, a bad address or
// header), never the server's.
func (m *Mailer) prepare(msg Message) (body []byte, rcpt string, err error) {
	if m == nil {
		return nil, "", ErrOff
	}
	for _, v := range []string{msg.To, msg.Subject, msg.ReplyTo} {
		if err := clean(v); err != nil {
			return nil, "", err
		}
	}
	to, err := mail.ParseAddress(msg.To)
	if err != nil {
		return nil, "", fmt.Errorf("mail: recipient: %w", err)
	}
	body, err = m.build(msg, to)
	return body, to.Address, err
}

// deliverTimed is deliver within the mailer's Timeout.
func (m *Mailer) deliverTimed(ctx context.Context, rcpt string, body []byte) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, m.cfg.Timeout)
	defer cancel()
	return m.deliver(ctx, rcpt, body)
}

// build writes the message from Hearth's own sender.
func (m *Mailer) build(msg Message, to *mail.Address) ([]byte, error) {
	return Compose(mail.Address{Name: m.cfg.FromName, Address: m.cfg.From}, to, msg)
}

// Compose writes a message: headers and a multipart/alternative body
// (text, HTML with the files it shows inline in a multipart/related, and
// the calendar part for iMIP), wrapped in
// multipart/mixed when files travel with it (invite.ics for iMIP, and any
// attachments). The mail app uses it too, for answers to invitations sent
// from a person's own mailbox.
func Compose(from mail.Address, to *mail.Address, msg Message) ([]byte, error) {
	domain := from.Address[strings.LastIndexByte(from.Address, '@')+1:]
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	boundary := "hearth-" + hex.EncodeToString(id[:8])

	var files, inline []Attachment
	for _, f := range msg.Attachments {
		if f.ContentID != "" {
			if err := clean(f.ContentID); err != nil || strings.ContainsAny(f.ContentID, "<>") || msg.HTML == "" {
				return nil, errors.New("mail: an inline file needs a plain Content-ID and an HTML part")
			}
			inline = append(inline, f)
		} else {
			files = append(files, f)
		}
	}
	if len(msg.Calendar) > 0 {
		if err := clean(msg.Method); err != nil || msg.Method == "" {
			return nil, errors.New("mail: a calendar message needs its method")
		}
		// Clients that do not read the calendar part still get the file.
		files = append([]Attachment{{Name: "invite.ics", Type: "application/ics", Data: msg.Calendar}}, files...)
	}
	for _, f := range append(files[:len(files):len(files)], inline...) {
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
	h("Subject", fold(mime.QEncoding.Encode("utf-8", msg.Subject)))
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
	part := func(bound, ctype, body string) error {
		fmt.Fprintf(&b, "--%s\r\nContent-Type: %s; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n", bound, ctype)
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
	if err := part(boundary, "text/plain", msg.Text); err != nil {
		return nil, err
	}
	switch {
	case len(inline) > 0:
		// The HTML and the files it shows by cid: travel together
		// (RFC 2387), so no client lists the mark as an attachment.
		related := "hearth-related-" + hex.EncodeToString(id[4:12])
		fmt.Fprintf(&b, "--%s\r\nContent-Type: multipart/related; type=\"text/html\"; boundary=\"%s\"\r\n\r\n", boundary, related)
		if err := part(related, "text/html", msg.HTML); err != nil {
			return nil, err
		}
		for _, f := range inline {
			fmt.Fprintf(&b, "--%s\r\nContent-Type: %s\r\nContent-ID: <%s>\r\nContent-Disposition: %s\r\nContent-Transfer-Encoding: base64\r\n\r\n",
				related, mime.FormatMediaType(f.Type, map[string]string{"name": f.Name}), f.ContentID,
				mime.FormatMediaType("inline", map[string]string{"filename": f.Name}))
			writeBase64(&b, f.Data)
		}
		fmt.Fprintf(&b, "--%s--\r\n", related)
	case msg.HTML != "":
		if err := part(boundary, "text/html", msg.HTML); err != nil {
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

// fold breaks a long header at its spaces into lines of some 76 characters
// (RFC 5322 2.2.3): a mail server may refuse a line over 998, which an
// event's title of some hundred letters outside ASCII made once encoded.
func fold(v string) string {
	var b strings.Builder
	line, words := len("Subject: "), strings.Split(v, " ")
	for i, w := range words {
		switch {
		case i == 0:
		// Never inside a run of spaces: readers drop one at a line's end.
		case w != "" && words[i-1] != "" && line+1+len(w) > 76:
			b.WriteString("\r\n ")
			line = 1
		default:
			b.WriteByte(' ')
			line++
		}
		b.WriteString(w)
		line += len(w)
	}
	return b.String()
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

// dial connects in the configured TLS mode and greets the server, with
// STARTTLS taken when that is the mode: the client is ready to sign in.
// The connection closes when ctx ends.
func (m *Mailer) dial(ctx context.Context) (*smtp.Client, error) {
	addr := net.JoinHostPort(m.cfg.Host, strconv.Itoa(m.cfg.Port))
	tlsConf := m.cfg.tlsConfig
	if tlsConf == nil {
		tlsConf = &tls.Config{ServerName: m.cfg.Host, MinVersion: tls.VersionTLS12}
	}
	d := netguard.Dialer(0)
	var conn net.Conn
	var err error
	if m.cfg.TLS == TLSImplicit {
		conn, err = (&tls.Dialer{NetDialer: d, Config: tlsConf}).DialContext(ctx, "tcp", addr)
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return nil, fmt.Errorf("mail: %w", err)
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	// The connection's own deadline covers the rest; ctx's end closes it
	// sooner when the caller gives up.
	context.AfterFunc(ctx, func() { conn.Close() })
	c, err := smtp.NewClient(conn, m.cfg.Host)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("mail: %w", err)
	}
	if err := c.Hello(helloName(m.cfg.From)); err != nil {
		c.Close()
		return nil, fmt.Errorf("mail: %w", err)
	}
	if m.cfg.TLS == TLSStartTLS {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			c.Close()
			return nil, ErrNoStartTLS
		}
		if err := c.StartTLS(tlsConf); err != nil {
			c.Close()
			return nil, fmt.Errorf("mail: starttls: %w", err)
		}
	}
	return c, nil
}

// signIn logs in on an open connection when the settings name a user:
// PLAIN, or LOGIN on a server that offers only that (Microsoft 365).
// Either is refused over an unencrypted link except to localhost, which
// is the right rule.
func (m *Mailer) signIn(c *smtp.Client) error {
	if m.cfg.Username == "" {
		return nil
	}
	_, offered := c.Extension("AUTH")
	ways := strings.Fields(strings.ToUpper(offered))
	auth := smtp.PlainAuth("", m.cfg.Username, m.cfg.Password, m.cfg.Host)
	switch {
	case slices.Contains(ways, "PLAIN"):
	case slices.Contains(ways, "LOGIN"):
		auth = loginAuth{auth, m.cfg.Username, m.cfg.Password}
	default:
		return ErrNoLogin
	}
	if err := c.Auth(auth); err != nil {
		return fmt.Errorf("mail: auth: %w", err)
	}
	return nil
}

// loginAuth is the LOGIN mechanism, which net/smtp lacks: the server asks
// for the user name, then the password. PLAIN's own Start keeps its rule
// about unencrypted links.
type loginAuth struct {
	smtp.Auth
	user, password string
}

func (a loginAuth) Start(s *smtp.ServerInfo) (string, []byte, error) {
	_, _, err := a.Auth.Start(s)
	return "LOGIN", nil, err
}

func (a loginAuth) Next(ask []byte, more bool) ([]byte, error) {
	switch {
	case !more:
		return nil, nil
	case strings.HasPrefix(strings.ToLower(string(ask)), "user"):
		return []byte(a.user), nil
	default:
		return []byte(a.password), nil
	}
}

// deliver opens the connection in the configured TLS mode and hands the
// message over. reply is the server's answer to the message's end ("250
// 2.0.0 Ok: queued as 4F2B1"); a refusal at any step comes back in the
// error with the server's own code and words (*textproto.Error inside).
func (m *Mailer) deliver(ctx context.Context, rcpt string, body []byte) (reply string, err error) {
	c, err := m.dial(ctx)
	if err != nil {
		return "", err
	}
	defer c.Close()
	if err := m.signIn(c); err != nil {
		return "", err
	}
	if err := c.Mail(m.cfg.From); err != nil {
		return "", fmt.Errorf("mail: from: %w", err)
	}
	if err := c.Rcpt(rcpt); err != nil {
		var te *textproto.Error
		lasts := errors.As(err, &te) && lasting(te.Code)
		err = fmt.Errorf("mail: rcpt: %w", err)
		if lasts {
			err = Refused{err}
		}
		return "", err
	}
	// DATA through the connection's own text protocol rather than
	// c.Data, whose writer drops the server's last answer: that answer
	// (often with the server's queue id) is what Administration, Mail
	// server's test shows.
	if _, err := answer(c.Text, "DATA", 354); err != nil {
		return "", fmt.Errorf("mail: data: %w", err)
	}
	w := c.Text.DotWriter()
	if _, err := w.Write(body); err != nil {
		return "", fmt.Errorf("mail: data: %w", err)
	}
	if err := w.Close(); err != nil {
		return "", fmt.Errorf("mail: data: %w", err)
	}
	// The answer to the message's end belongs to the DATA command's turn
	// in the connection's sequence, as net/smtp's own writer reads it.
	reply, err = answer(c.Text, "", 250)
	if err != nil {
		return "", fmt.Errorf("mail: data: %w", err)
	}
	// The message is the server's now; a failed QUIT changes nothing.
	_ = c.Quit()
	return reply, nil
}

// answer sends cmd (none when ""), reads the server's answer, which must
// carry the code want, and gives it back as one line ("250 2.0.0 Ok").
// It keeps the connection's request and response sequence the way
// net/smtp's own commands do, so later commands (QUIT) still take their
// turn.
func answer(t *textproto.Conn, cmd string, want int) (string, error) {
	var id uint
	if cmd != "" {
		var err error
		if id, err = t.Cmd("%s", cmd); err != nil {
			return "", err
		}
		t.StartResponse(id)
		defer t.EndResponse(id)
	}
	code, msg, err := t.ReadResponse(want)
	if err != nil {
		return "", err
	}
	return strconv.Itoa(code) + " " + strings.ReplaceAll(msg, "\n", " "), nil
}

// helloName is the name given in EHLO: the sender's domain.
func helloName(from string) string {
	if i := strings.LastIndexByte(from, '@'); i >= 0 {
		return from[i+1:]
	}
	return "localhost"
}
