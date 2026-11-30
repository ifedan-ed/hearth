// Command smtpsink is the outgoing half of the throwaway Dovecot the mail
// tests use (scripts/mail-server.sh, scripts/test-imap.sh): a plain SMTP
// server that takes any sign-in and hands every message to Dovecot over
// LMTP, one delivery per recipient, so mail sent through Hearth's IMAP
// and SMTP connector arrives in the test mailboxes as real mail would.
//
// Dovecot has no SMTP server of its own that delivers locally (its
// submission service only relays to another MTA), and a full MTA would be
// a second server to configure for a test. It runs inside the Dovecot
// container (copied in, started with docker exec), so removing that one
// container removes everything. Test use only: no TLS, any password.
//
//	smtpsink -listen 0.0.0.0:2525 -lmtp 127.0.0.1:24
package main

import (
	"bytes"
	"flag"
	"io"
	"log"
	"net"
	"time"

	"github.com/emersion/go-sasl"
	"github.com/emersion/go-smtp"
)

func main() {
	listen := flag.String("listen", "0.0.0.0:2525", "SMTP address to serve")
	lmtp := flag.String("lmtp", "127.0.0.1:24", "Dovecot's LMTP address")
	flag.Parse()
	s := smtp.NewServer(backend{lmtp: *lmtp})
	s.Addr = *listen
	s.Domain = "smtpsink.test"
	s.AllowInsecureAuth = true
	s.MaxMessageBytes = 50 << 20
	s.ReadTimeout = time.Minute
	s.WriteTimeout = time.Minute
	log.Printf("smtpsink: SMTP on %s, delivering to LMTP %s", *listen, *lmtp)
	log.Fatal(s.ListenAndServe())
}

type backend struct{ lmtp string }

func (b backend) NewSession(*smtp.Conn) (smtp.Session, error) {
	return &session{lmtp: b.lmtp}, nil
}

// session collects one message's envelope; Data delivers it.
type session struct {
	lmtp string
	from string
	to   []string
}

// AuthMechanisms offers PLAIN, since clients with a password sign in when
// the server offers it; any user and password are taken.
func (s *session) AuthMechanisms() []string { return []string{sasl.Plain} }

func (s *session) Auth(string) (sasl.Server, error) {
	return sasl.NewPlainServer(func(string, string, string) error { return nil }), nil
}

func (s *session) Mail(from string, _ *smtp.MailOptions) error {
	s.from = from
	return nil
}

func (s *session) Rcpt(to string, _ *smtp.RcptOptions) error {
	s.to = append(s.to, to)
	return nil
}

// Data delivers the message to every recipient over LMTP and fails the
// whole message if any delivery fails, so a test sees the error at send
// time rather than as mail that never arrives.
func (s *session) Data(r io.Reader) error {
	msg, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	conn, err := net.DialTimeout("tcp", s.lmtp, 10*time.Second)
	if err != nil {
		return err
	}
	c := smtp.NewClientLMTP(conn)
	defer c.Close()
	if err := c.Hello("smtpsink.test"); err != nil {
		return err
	}
	if err := c.Mail(s.from, nil); err != nil {
		return err
	}
	for _, to := range s.to {
		if err := c.Rcpt(to, nil); err != nil {
			return err
		}
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := io.Copy(w, bytes.NewReader(msg)); err != nil {
		return err
	}
	// With LMTP, Close reads one answer per recipient and fails when any
	// delivery did.
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

func (s *session) Reset() { s.from, s.to = "", nil }

func (s *session) Logout() error { return nil }
