package mail

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
)

// The test message's answer from the throwaway mail catcher: taken, with
// the catcher's own last line, and the message there with its subject.
func TestTestToMailpit(t *testing.T) {
	mp := mailpitEnv(t)
	m := New(Config{Host: mp.host, Port: mp.port, TLS: TLSNone, From: "noreply@hearth.example.org", FromName: "Hearth"})
	a, err := m.Test(context.Background(), "admin@hearth.test", "Hearth")
	if err != nil {
		t.Fatal(err)
	}
	if !a.Sent || !strings.HasPrefix(a.Reply, "250 ") || a.Error != "" || a.Code != 0 {
		t.Fatalf("answer %+v", a)
	}
	if got := mp.latest(t); got["Subject"] != "Test mail from Hearth" {
		t.Fatalf("subject %v", got["Subject"])
	}
}

// refusingSMTP answers like a server that takes everything but the
// command starting with refuse, which it answers with reply.
func refusingSMTP(t *testing.T, refuse, reply string) (host string, port int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		fmt.Fprint(c, "220 fake ESMTP\r\n")
		inData := false
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			switch {
			case inData:
				if line == ".\r\n" {
					inData = false
					if refuse == "." {
						fmt.Fprint(c, reply+"\r\n")
					} else {
						fmt.Fprint(c, "250 2.0.0 Ok: queued as 4F2B1\r\n")
					}
				}
			case refuse != "." && strings.HasPrefix(line, refuse):
				fmt.Fprint(c, reply+"\r\n")
			case strings.HasPrefix(line, "EHLO"):
				fmt.Fprint(c, "250-fake\r\n250 AUTH PLAIN\r\n")
			case strings.HasPrefix(line, "AUTH"):
				fmt.Fprint(c, "235 ok\r\n")
			case strings.HasPrefix(line, "DATA"):
				inData = true
				fmt.Fprint(c, "354 go\r\n")
			case strings.HasPrefix(line, "QUIT"):
				fmt.Fprint(c, "221 bye\r\n")
				return
			default:
				fmt.Fprint(c, "250 ok\r\n")
			}
		}
	}()
	addr := ln.Addr().(*net.TCPAddr)
	return "127.0.0.1", addr.Port
}

// Every way a server can answer comes back as said: taken with its queue
// id, or refused at the step with its code and words.
func TestTestAnswers(t *testing.T) {
	for _, c := range []struct {
		name, refuse, reply string
		user                string
		code                int
		says                string
	}{
		{name: "taken", refuse: "NONE", reply: ""},
		{name: "recipient refused", refuse: "RCPT", reply: "550 5.1.1 <nobody@hearth.test>: Recipient address rejected", code: 550, says: "mail: rcpt: 550 5.1.1"},
		{name: "sender refused", refuse: "MAIL", reply: "553 5.7.1 Sender address rejected: not owned by user", code: 553, says: "mail: from: 553"},
		{name: "password refused", refuse: "AUTH", reply: "535 5.7.8 Error: authentication failed", user: "noreply", code: 535, says: "mail: auth: 535 5.7.8"},
		{name: "message refused", refuse: ".", reply: "554 5.7.1 Message rejected as spam", code: 554, says: "mail: data: 554"},
	} {
		t.Run(c.name, func(t *testing.T) {
			host, port := refusingSMTP(t, c.refuse, c.reply)
			cfg := Config{Host: host, Port: port, TLS: TLSNone, From: "noreply@hearth.test"}
			if c.user != "" {
				// net/smtp sends PLAIN in the clear to 127.0.0.1 only, as here.
				cfg.Username, cfg.Password = c.user, "secret-word"
			}
			a, err := New(cfg).Test(context.Background(), "nobody@hearth.test", "Hearth")
			if err != nil {
				t.Fatal(err)
			}
			if c.code == 0 {
				if !a.Sent || a.Reply != "250 2.0.0 Ok: queued as 4F2B1" {
					t.Fatalf("answer %+v", a)
				}
				return
			}
			if a.Sent || a.Code != c.code || !strings.HasPrefix(a.Error, c.says) || !strings.Contains(a.Error, c.reply[4:]) {
				t.Fatalf("answer %+v", a)
			}
			if strings.Contains(a.Error, "secret-word") {
				t.Fatal("the password is in the answer")
			}
		})
	}
}

// A server never reached is an answer too (no code), and what is no
// test at all is an error: mail off, an address that is not one.
func TestTestUnreachableAndRefusedInput(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close() // nothing listens there now
	a, err := New(Config{Host: "127.0.0.1", Port: port, TLS: TLSNone, From: "noreply@hearth.test"}).Test(context.Background(), "a@hearth.test", "Hearth")
	if err != nil || a.Sent || a.Code != 0 || !strings.Contains(a.Error, "refused") {
		t.Fatalf("answer %+v, %v", a, err)
	}
	var off *Mailer
	if _, err := off.Test(context.Background(), "a@hearth.test", "Hearth"); !errors.Is(err, ErrOff) {
		t.Fatalf("mail off: %v", err)
	}
	if _, ok := off.Settings(); ok {
		t.Fatal("mail off has settings")
	}
	m := New(Config{Host: "127.0.0.1", Port: port, TLS: TLSNone, From: "noreply@hearth.test"})
	if _, err := m.Test(context.Background(), "not an address", "Hearth"); err == nil {
		t.Fatal("a bad address was tried")
	}
	s, ok := New(Config{Host: "mail.hearth.test", Port: 587, TLS: TLSStartTLS, Username: "noreply", Password: "pw", From: "noreply@hearth.test", FromName: "Hearth"}).Settings()
	if !ok || s != (Settings{Host: "mail.hearth.test", Port: 587, TLS: "starttls", Username: "noreply", Password: true, From: "noreply@hearth.test", FromName: "Hearth"}) {
		t.Fatalf("settings %+v", s)
	}
}

// Ping greets and leaves: a server that answers is reachable, one that
// does not is not, and mail off is ErrOff.
func TestPing(t *testing.T) {
	host, port := refusingSMTP(t, "NONE", "")
	if err := New(Config{Host: host, Port: port, TLS: TLSNone, From: "noreply@hearth.test"}).Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	gone := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	if err := New(Config{Host: "127.0.0.1", Port: gone, TLS: TLSNone, From: "noreply@hearth.test"}).Ping(context.Background()); err == nil {
		t.Fatal("nothing listening is reachable")
	}
	// STARTTLS asked of a server that does not offer it: not as expected.
	host, port = refusingSMTP(t, "NONE", "")
	if err := New(Config{Host: host, Port: port, TLS: TLSStartTLS, From: "noreply@hearth.test"}).Ping(context.Background()); err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("no STARTTLS: %v", err)
	}
	var off *Mailer
	if !errors.Is(off.Ping(context.Background()), ErrOff) {
		t.Fatal("mail off pinged")
	}
}
