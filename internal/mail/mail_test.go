package mail

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"mime"
	"net"
	"net/http"
	"net/mail"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// mailpit is the mail catcher the test script starts: SMTP plus an API
// that shows what arrived.
type mailpit struct {
	host string
	port int
	api  string
	ca   string
}

func mailpitEnv(t *testing.T) mailpit {
	smtpAddr, api := os.Getenv("TEST_MAILPIT_SMTP"), os.Getenv("TEST_MAILPIT_API")
	if smtpAddr == "" || api == "" {
		t.Skip("TEST_MAILPIT_SMTP/API not set: run scripts/test-media.sh (needs a real mailpit)")
	}
	h, p, _ := net.SplitHostPort(smtpAddr)
	port, _ := strconv.Atoi(p)
	return mailpit{host: h, port: port, api: api, ca: os.Getenv("TEST_MAILPIT_CA")}
}

// latest returns the newest message's full JSON from mailpit.
func (m mailpit) latest(t *testing.T) map[string]any {
	var list struct {
		Messages []struct{ ID string }
	}
	get(t, m.api+"/api/v1/messages?limit=1", &list)
	if len(list.Messages) == 0 {
		t.Fatal("no message arrived")
	}
	var msg map[string]any
	get(t, m.api+"/api/v1/message/"+list.Messages[0].ID, &msg)
	return msg
}

func get(t *testing.T, url string, into any) {
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if err := json.NewDecoder(res.Body).Decode(into); err != nil {
		t.Fatal(err)
	}
}

func shareMsg(t *testing.T, to string) Message {
	exp := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	msg, err := ShareMessage(to, Share{Sharer: "Maintainer", SharerEmail: "maintainer@example.org", Item: "Holiday photos",
		Folder: true, Link: "https://hearth.example.org/s/AbC123", Expires: &exp, Password: true, Note: "From the trip <3"})
	if err != nil {
		t.Fatal(err)
	}
	return msg
}

func TestDeliverToMailpit(t *testing.T) {
	mp := mailpitEnv(t)
	m := New(Config{Host: mp.host, Port: mp.port, TLS: TLSNone, From: "noreply@hearth.example.org", FromName: "Hearth"})
	if err := m.Send(context.Background(), shareMsg(t, "Ada <ada@example.net>")); err != nil {
		t.Fatal(err)
	}
	got := mp.latest(t)
	if got["Subject"] != "Maintainer shared Holiday photos with you" {
		t.Fatalf("subject %v", got["Subject"])
	}
	text, _ := got["Text"].(string)
	html, _ := got["HTML"].(string)
	for _, want := range []string{"shared the folder", "https://hearth.example.org/s/AbC123", "24 December 2026", "needs a password", "From the trip <3"} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
	if !strings.Contains(html, "From the trip &lt;3") || strings.Contains(html, "<3") {
		t.Errorf("note not escaped in HTML:\n%s", html)
	}
	replyTo, _ := json.Marshal(got["ReplyTo"])
	if !strings.Contains(string(replyTo), "maintainer@example.org") {
		t.Errorf("reply-to %s", replyTo)
	}
}

func TestStartTLSToMailpit(t *testing.T) {
	mp := mailpitEnv(t)
	if mp.ca == "" {
		t.Skip("TEST_MAILPIT_CA not set")
	}
	pem, err := os.ReadFile(mp.ca)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(pem)
	m := New(Config{Host: mp.host, Port: mp.port, TLS: TLSStartTLS, From: "noreply@hearth.example.org",
		tlsConfig: &tls.Config{RootCAs: pool, ServerName: "localhost"}})
	msg := shareMsg(t, "bob@example.net")
	msg.Subject = "starttls check"
	if err := m.Send(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	if got := mp.latest(t); got["Subject"] != "starttls check" {
		t.Fatalf("subject %v", got["Subject"])
	}
	// The wrong CA: refused, never sent in the clear instead.
	m.cfg.tlsConfig = &tls.Config{RootCAs: x509.NewCertPool(), ServerName: "localhost"}
	if err := m.Send(context.Background(), msg); err == nil {
		t.Fatal("an untrusted certificate was accepted")
	}
}

// TestLongSubject: a long title goes out in lines a mail server takes
// (RFC 5322 allows 998 characters) and reads back as it was.
func TestLongSubject(t *testing.T) {
	for _, subject := range []string{"Приглашение: " + strings.Repeat("заседание учёного совета ", 25) + "конец", "Weekly  round: " + strings.Repeat("ward rounds and  handover ", 50) + "end", "Short"} {
		raw, err := Compose(mail.Address{Address: "h@example.org"}, &mail.Address{Address: "a@example.org"}, Message{Subject: subject, Text: "x"})
		if err != nil {
			t.Fatal(err)
		}
		head, _, _ := strings.Cut(string(raw), "\r\n\r\n")
		for _, l := range strings.Split(head, "\r\n") {
			if len(l) > 100 {
				t.Errorf("a header line of %d characters", len(l))
			}
		}
		m, err := mail.ReadMessage(strings.NewReader(string(raw)))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject")); err != nil || got != subject {
			t.Errorf("read back as %q (%v)", got, err)
		}
	}
}

func TestOffAndInjection(t *testing.T) {
	var m *Mailer = New(Config{})
	if m.Enabled() || !errors.Is(m.Send(context.Background(), Message{To: "a@b.c"}), ErrOff) {
		t.Fatal("mail without a host is not off")
	}
	on := New(Config{Host: "127.0.0.1", Port: 1, TLS: TLSNone, From: "a@b.c"})
	if err := on.Send(context.Background(), Message{To: "x@y.z", Subject: "hi\r\nBcc: evil@z"}); err == nil {
		t.Fatal("a header injection was accepted")
	}
	if err := on.Send(context.Background(), Message{To: "not an address"}); err == nil {
		t.Fatal("a bad recipient was accepted")
	}
}

// TestImplicitTLS runs a tiny SMTP server behind TLS from the first byte
// (port 465 style, as Cloudflare's) and checks the message arrives.
func TestImplicitTLS(t *testing.T) {
	cert, pool := selfSigned(t)
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan string, 1)
	go fakeSMTP(ln, got)
	_, p, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(p)
	m := New(Config{Host: "127.0.0.1", Port: port, TLS: TLSImplicit, Username: "api_token", Password: "secret",
		From: "noreply@hearth.example.org", tlsConfig: &tls.Config{RootCAs: pool, ServerName: "localhost"}})
	if err := m.Send(context.Background(), shareMsg(t, "c@example.net")); err != nil {
		t.Fatal(err)
	}
	select {
	case data := <-got:
		if !strings.Contains(data, "Subject: Maintainer shared Holiday photos with you") || !strings.Contains(data, "AUTH PLAIN") {
			t.Fatalf("server saw:\n%s", data)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("nothing arrived")
	}
}

// TestSignIn: Test connection's login, sending nothing: PLAIN, LOGIN where
// that is all there is, a refusal with the server's words, and a server
// without a login.
func TestSignIn(t *testing.T) {
	for _, c := range []struct{ offers, answer, want, saw string }{
		{"AUTH PLAIN LOGIN", "235 ok", "", "AUTH PLAIN AHUAcA=="},
		{"AUTH LOGIN", "235 ok", "", "AUTH LOGIN|dQ==|cA=="},
		{"AUTH PLAIN", "535 5.7.8 no", "535", "AUTH PLAIN"},
		{"SIZE 10", "235 ok", ErrNoLogin.Error(), ""},
	} {
		cert, pool := selfSigned(t)
		ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		saw := make(chan string, 1)
		go func() {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
			var log []string
			defer func() { saw <- strings.Join(log, "|") }()
			r := bufio.NewReader(conn)
			fmt.Fprint(conn, "220 fake\r\n")
			for {
				line, err := r.ReadString('\n')
				if err != nil {
					return
				}
				line = strings.TrimSpace(line)
				switch {
				case strings.HasPrefix(line, "EHLO"):
					fmt.Fprintf(conn, "250-fake\r\n250 %s\r\n", c.offers)
					continue
				case line == "QUIT":
					fmt.Fprint(conn, "221 bye\r\n")
					return
				case line == "AUTH LOGIN":
					fmt.Fprint(conn, "334 VXNlcm5hbWU6\r\n")
				case line == "dQ==":
					fmt.Fprint(conn, "334 UGFzc3dvcmQ6\r\n")
				default:
					fmt.Fprint(conn, c.answer+"\r\n")
				}
				log = append(log, line)
			}
		}()
		_, p, _ := net.SplitHostPort(ln.Addr().String())
		port, _ := strconv.Atoi(p)
		m := New(Config{Host: "127.0.0.1", Port: port, TLS: TLSImplicit, Username: "u", Password: "p", tlsConfig: &tls.Config{RootCAs: pool, ServerName: "localhost"}})
		err = m.SignIn(context.Background())
		if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.offers, err)
		}
		if got := <-saw; !strings.HasPrefix(got, c.saw) || strings.Contains(got, "MAIL") {
			t.Errorf("%s: the server saw %q", c.offers, got)
		}
	}
}

// fakeSMTP answers one session just enough for net/smtp, and reports the
// whole conversation.
func fakeSMTP(ln net.Listener, got chan<- string) {
	c, err := ln.Accept()
	if err != nil {
		return
	}
	defer c.Close()
	var log strings.Builder
	r := bufio.NewReader(c)
	fmt.Fprint(c, "220 fake ESMTP\r\n")
	inData := false
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		log.WriteString(line)
		switch {
		case inData:
			if line == ".\r\n" {
				inData = false
				fmt.Fprint(c, "250 queued\r\n")
			}
		case strings.HasPrefix(line, "EHLO"):
			fmt.Fprint(c, "250-fake\r\n250 AUTH PLAIN\r\n")
		case strings.HasPrefix(line, "AUTH"):
			fmt.Fprint(c, "235 ok\r\n")
		case strings.HasPrefix(line, "DATA"):
			inData = true
			fmt.Fprint(c, "354 go\r\n")
		case strings.HasPrefix(line, "QUIT"):
			fmt.Fprint(c, "221 bye\r\n")
			got <- log.String()
			return
		default:
			fmt.Fprint(c, "250 ok\r\n")
		}
	}
}

func selfSigned(t *testing.T) (tls.Certificate, *x509.CertPool) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "localhost"},
		DNSNames: []string{"localhost"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, pool
}
