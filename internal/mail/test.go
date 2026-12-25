package mail

import (
	"context"
	"errors"
	"fmt"
	"net/smtp"
	"net/textproto"
	"strings"
	"time"
)

// Settings is how Hearth's own mail goes out, as Administration, Mail
// server shows it: every part the deployment set (MAIL_*), the password
// only as whether there is one. Nothing here can be changed at run time
// (docs/decisions.md, "Mail server settings stay with the deployment").
type Settings struct {
	Host string `json:"host"`
	Port int    `json:"port"`
	// TLS is tls, starttls or none (TLSImplicit, TLSStartTLS, TLSNone).
	TLS      string `json:"tls" enum:"tls,starttls,none"`
	Username string `json:"username"`
	// Password: a password file is set (MAIL_SMTP_PASSWORD_FILE).
	Password bool   `json:"password"`
	From     string `json:"from"`
	FromName string `json:"fromName"`
}

// Settings describes the mailer; ok is false when mail is off.
func (m *Mailer) Settings() (s Settings, ok bool) {
	if m == nil {
		return Settings{}, false
	}
	c := m.cfg
	return Settings{Host: c.Host, Port: c.Port, TLS: c.TLS, Username: c.Username, Password: c.Password != "", From: c.From, FromName: c.FromName}, true
}

// Answer is what the mail server said to a test message.
type Answer struct {
	// Sent: the server took the message; Reply is its last answer then
	// ("250 2.0.0 Ok: queued as 4F2B1").
	Sent  bool   `json:"sent"`
	Reply string `json:"reply,omitempty"`
	// Code is the server's refusal code (535, 550), 0 when it refused
	// nothing because it was never reached (a refused connection, a
	// certificate, a timeout); Error is the whole refusal as said.
	Code  int    `json:"code,omitempty"`
	Error string `json:"error,omitempty"`
	// Millis is how long the whole exchange took.
	Millis int64 `json:"millis"`
}

// Test sends one short message to to and reports the server's answer
// either way: a refusal is an answer to show, not a failure of the test.
// The error is only for what is no test at all (mail off, an address
// that is not one).
func (m *Mailer) Test(ctx context.Context, to, instance string) (Answer, error) {
	if m == nil {
		return Answer{}, ErrOff
	}
	body, rcpt, err := m.prepare(TestMail(to, instance, m.cfg.Host, m.cfg.Port, m.cfg.From))
	if err != nil {
		return Answer{}, err
	}
	start := time.Now()
	reply, err := m.deliverTimed(ctx, rcpt, body)
	a := Answer{Sent: err == nil, Reply: reply, Millis: time.Since(start).Milliseconds()}
	if err != nil {
		a.Error = err.Error()
		var te *textproto.Error
		if errors.As(err, &te) {
			// textproto quotes the server's words; show them as said.
			a.Code = te.Code
			a.Error = strings.Replace(a.Error, te.Error(), fmt.Sprintf("%03d %s", te.Code, strings.ReplaceAll(te.Msg, "\n", " ")), 1)
		}
	}
	return a, nil
}

// Ping says whether the mail server answers as the settings expect: it
// connects in the configured TLS mode, greets, takes STARTTLS when that
// is the mode, and says goodbye, signing in to nothing and sending
// nothing. Administration, System shows it as the mail server's
// reachability.
func (m *Mailer) Ping(ctx context.Context) error {
	return m.try(ctx, func(*smtp.Client) error { return nil })
}

// SignIn is Ping with the login: it shows that the server takes the user
// name and password, sending nothing (Administration, Mailboxes, Outgoing
// mail, Test connection).
func (m *Mailer) SignIn(ctx context.Context) error {
	return m.try(ctx, m.signIn)
}

// try opens the connection, does step on it and says goodbye.
func (m *Mailer) try(ctx context.Context, step func(*smtp.Client) error) error {
	if m == nil {
		return ErrOff
	}
	ctx, cancel := context.WithTimeout(ctx, m.cfg.Timeout)
	defer cancel()
	c, err := m.dial(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := step(c); err != nil {
		return err
	}
	return c.Quit()
}
