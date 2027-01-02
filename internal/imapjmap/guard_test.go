package imapjmap

// What a server sends is not trusted: these servers answer by a script.

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/jmap"
)

// scripted starts an IMAP server with an Inbox of one message. answer gives
// the whole answer to a command (without its tag), or "" for the usual one.
// It takes STARTTLS with the certificate of cert.
func scripted(t *testing.T, cert *httptest.Server, answer func(tag, cmd string) string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	serve := func(c net.Conn) {
		defer c.Close()
		_, _ = io.WriteString(c, "* OK hello\r\n")
		lines := bufio.NewScanner(c)
		for lines.Scan() {
			tag, cmd, _ := strings.Cut(lines.Text(), " ")
			if cmd == "STARTTLS" {
				_, _ = io.WriteString(c, tag+" OK go on\r\n")
				c = tls.Server(c, cert.TLS)
				lines = bufio.NewScanner(c)
				continue
			}
			a := answer(tag, cmd)
			if a == "" {
				switch {
				case cmd == "CAPABILITY":
					a = "* CAPABILITY IMAP4rev1 UIDPLUS\r\n"
				case strings.HasPrefix(cmd, "LIST"):
					a = "* LIST () \"/\" INBOX\r\n"
				case strings.HasPrefix(cmd, "SELECT"):
					a = "* 1 EXISTS\r\n* OK [UIDVALIDITY 1] ok\r\n* OK [UIDNEXT 2] ok\r\n"
				case strings.HasPrefix(cmd, "UID FETCH"):
					a = oneMessage(`("text" "plain" NIL NIL NIL "7bit" 5 1)`)
				}
				a += tag + " OK done\r\n"
			}
			if _, err := io.WriteString(c, a); err != nil {
				return
			}
		}
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serve(c)
		}
	}()
	return ln.Addr().String()
}

// oneMessage is a FETCH answer with a message of that structure.
func oneMessage(structure string) string {
	return `* 1 FETCH (UID 1 FLAGS () INTERNALDATE "01-Jan-2027 10:00:00 +0000" RFC822.SIZE 5 ` +
		`ENVELOPE (NIL "Hi" NIL NIL NIL NIL NIL NIL NIL "<a@example.org>") BODYSTRUCTURE ` + structure +
		` BODY[HEADER.FIELDS ("References")] {2}` + "\r\n\r\n)\r\n"
}

// inbox lists the Inbox's messages that pass the filter.
func inbox(t *testing.T, c *Conn, filter map[string]any) ([]string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	filter["inMailbox"] = folderID("INBOX")
	r, err := jmap.Run(ctx, c, jmap.Using, jmap.Call("Email/query", map[string]any{"accountId": c.account, "filter": filter}, "q"))
	if err != nil {
		if ctx.Err() != nil {
			t.Fatal("the answer was still being read after ten seconds")
		}
		return nil, err
	}
	var out struct{ IDs []string }
	err = r.Get("q", &out)
	return out.IDs, err
}

// A structure is read to the depth mail has; one without an end closes the
// connection, and the account goes on with the next. After STARTTLS too,
// where the library makes the connection it reads from.
func TestStructureDepth(t *testing.T) {
	cert := httptest.NewTLSServer(nil)
	defer cert.Close()
	for _, security := range []Security{None, StartTLS} {
		t.Run(string(security), func(t *testing.T) {
			var endless atomic.Bool
			c := openTest(t, scripted(t, cert, func(tag, cmd string) string {
				if !strings.HasPrefix(cmd, "UID FETCH") {
					return ""
				}
				if endless.Load() {
					return "* 1 FETCH (UID 1 BODYSTRUCTURE " + strings.Repeat("(", 6000)
				}
				return oneMessage(strings.Repeat("(", 100)+`("text" "plain" NIL NIL NIL "7bit" 5 1)`+strings.Repeat(` "mixed")`, 100)) + tag + " OK done\r\n"
			}), "", "", "ann@example.org", "pass")
			c.cfg.IMAP.Security = security
			c.cfg.TLS = cert.Client().Transport.(*http.Transport).TLSClientConfig
			endless.Store(true)
			if _, err := inbox(t, c, map[string]any{}); err == nil {
				t.Fatal("a structure without an end was read")
			}
			endless.Store(false)
			if ids, err := inbox(t, c, map[string]any{}); err != nil || len(ids) != 1 {
				t.Fatalf("a hundred levels, after it: %v %v", ids, err)
			}
		})
	}
}

// A SEARCH answer's range is not written out number by number.
func TestSearchRange(t *testing.T) {
	c := openTest(t, scripted(t, nil, func(tag, cmd string) string {
		if strings.HasPrefix(cmd, "UID SEARCH") {
			return fmt.Sprintf("* ESEARCH (TAG %q) UID ALL 1:50000000\r\n%s OK done\r\n", tag, tag)
		}
		return ""
	}), "", "", "ann@example.org", "pass")
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	ids, err := inbox(t, c, map[string]any{"body": "hello"})
	runtime.ReadMemStats(&after)
	if err != nil || len(ids) != 1 {
		t.Fatalf("%v %v", ids, err)
	}
	if mb := (after.TotalAlloc - before.TotalAlloc) >> 20; mb > 50 {
		t.Fatalf("the search took %d MB", mb)
	}
}

func TestGuardVolume(t *testing.T) {
	g := &guard{}
	g.got.Store(maxAnswers - 1)
	if _, err := g.Write([]byte("a")); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Write([]byte("a")); !errors.Is(err, errTooMuch) || !isConnError(err) {
		t.Fatalf("past the limit: %v", err)
	}
	g.reset()
	if _, err := g.Write([]byte("a")); err != nil {
		t.Fatal(err)
	}
}

// sink is a connection that takes what is written.
type sink struct{ net.Conn }

func (sink) Write(p []byte) (int, error) { return len(p), nil }

func sieveSaying(s string) *sieveSession {
	return &sieveSession{conn: sink{}, r: sieveReader(strings.NewReader(s))}
}

// The lengths and names in a ManageSieve answer are checked.
func TestSieveAnswers(t *testing.T) {
	for _, n := range []string{"-1", "99999999", "9999999999999999999999"} {
		if _, err := sieveSaying("{" + n + "}\r\nabc\r\nOK\r\n").response(); err == nil || errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("length %s: %v", n, err)
		}
	}
	if l, err := sieveSaying("{3}\r\nabc\r\nOK\r\n").response(); err != nil || l[0] != "abc" {
		t.Errorf("%q %v", l, err)
	}
	// What is wrong with a script, said over several lines; the next answer
	// is read from its own beginning.
	ss := sieveSaying("NO {17}\r\nline 2: no such\r\n\r\nOK\r\n")
	if _, err := ss.response(); err == nil || err.Error() != "NO line 2: no such" {
		t.Errorf("a reason of several lines: %v", err)
	}
	if l, err := ss.response(); err != nil || len(l) != 0 {
		t.Errorf("after it: %q %v", l, err)
	}
	l, err := sieveSaying("\"\r\n\"rules\" ACTIVE\r\nOK\r\n").list()
	if err != nil || len(l) != 1 || l[0] != (script{"rules", true}) {
		t.Errorf("%v %v", l, err)
	}
}
