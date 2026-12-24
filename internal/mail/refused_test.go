package mail

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/textproto"
	"strings"
	"testing"

	"hearth/internal/jobs"
)

// smtpSaying is a mail server that answers rcpt to every recipient and
// data to every message, and takes the rest.
func smtpSaying(t *testing.T, rcpt, data string) *Mailer {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				r := bufio.NewReader(c)
				say := func(s string) { fmt.Fprintf(c, "%s\r\n", s) }
				say("220 test")
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					switch verb, _, _ := strings.Cut(strings.TrimSpace(line), " "); verb {
					case "RCPT":
						say(rcpt)
					case "DATA":
						say("354 go on")
						if _, err := textproto.NewReader(r).ReadDotBytes(); err != nil {
							return
						}
						say(data)
					case "QUIT":
						say("221 bye")
						return
					default:
						say("250 ok")
					}
				}
			}()
		}
	}()
	addr := l.Addr().(*net.TCPAddr)
	return New(Config{Host: "127.0.0.1", Port: addr.Port, TLS: TLSNone, From: "noreply@hearth.test"})
}

// Only a recipient refused for good ends a mail job at once. A server
// that is away, busy, or refuses the session or the message is tried
// again as before.
func TestRefusedRecipientIsNotTriedAgain(t *testing.T) {
	for _, c := range []struct {
		rcpt, data string
		refused    bool
	}{
		{"550 5.1.1 No such user", "", true},
		{"553 5.1.3 Bad address", "", true},
		{"450 4.2.1 Try again later", "", false},
		{"452 4.2.2 Mailbox full", "", false},
		{"530 5.7.0 Sign in first", "", false},
		{"250 ok", "451 4.3.0 Try again later", false},
		{"250 ok", "554 5.7.1 Message refused", false},
	} {
		err := smtpSaying(t, c.rcpt, c.data).Send(context.Background(), Message{To: "sam@elsewhere.test", Subject: "Hi", Text: "Hi"})
		if err == nil {
			t.Fatalf("%s %s: sent", c.rcpt, c.data)
		}
		if IsRefused(err) != c.refused || jobs.IsPermanent(err) != c.refused {
			t.Errorf("%s %s: refused %v, permanent %v (%v)", c.rcpt, c.data, IsRefused(err), jobs.IsPermanent(err), err)
		}
		var te *textproto.Error
		if !errors.As(err, &te) {
			t.Errorf("%s: the server's answer is lost: %v", c.rcpt, err)
		}
	}
	away := New(Config{Host: "127.0.0.1", Port: 1, TLS: TLSNone, From: "noreply@hearth.test"})
	if err := away.Send(context.Background(), Message{To: "sam@elsewhere.test"}); err == nil || jobs.IsPermanent(err) {
		t.Errorf("a server that is away: %v", err)
	}
	if !LastingReply("550 5.1.1 No such user\r\n") || LastingReply("250 2.1.5 Queued") || LastingReply("450 later") || LastingReply("") {
		t.Error("a reply read wrongly")
	}
}
