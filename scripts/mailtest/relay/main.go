// Command relay is an SMTP relay for the test of Administration,
// Mailboxes, Outgoing mail (internal/httpapi mailoutgoing_test.go): it
// takes mail to any address from whoever signs in with the user name and
// password given, delivers it nowhere, and prints each message as one
// JSON line, which the test reads with docker logs.
//
//	relay -user relay-user -password secret
//
// Port 2587 offers STARTTLS with a certificate made at start, which
// nobody trusts; port 2588 offers no TLS. It prints "ready" when both are
// open. Test use only.
package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"time"

	"github.com/emersion/go-sasl"
	"github.com/emersion/go-smtp"
)

func main() {
	user := flag.String("user", "", "user name")
	password := flag.String("password", "", "password")
	flag.Parse()
	b := backend{user: *user, password: *password}
	secure, plain := server(b), server(b)
	secure.TLSConfig = &tls.Config{Certificates: []tls.Certificate{certificate()}}
	plain.AllowInsecureAuth = true
	failed := make(chan error)
	for port, s := range map[string]*smtp.Server{"2587": secure, "2588": plain} {
		ln, err := net.Listen("tcp", ":"+port)
		if err != nil {
			log.Fatal(err)
		}
		go func() { failed <- s.Serve(ln) }()
	}
	fmt.Println("ready")
	log.Fatal(<-failed)
}

func server(b backend) *smtp.Server {
	s := smtp.NewServer(b)
	s.Domain = "relay.test"
	s.ReadTimeout, s.WriteTimeout = time.Minute, time.Minute
	return s
}

func certificate() tls.Certificate {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		log.Fatal(err)
	}
	about := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "relay.test"}, DNSNames: []string{"relay.test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, about, about, &key.PublicKey, key)
	if err != nil {
		log.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

type backend struct{ user, password string }

func (b backend) NewSession(*smtp.Conn) (smtp.Session, error) { return &session{b: b}, nil }

// message is what the test reads.
type message struct {
	User string   `json:"user"`
	From string   `json:"from"`
	To   []string `json:"to"`
	Data string   `json:"data"`
}

type session struct {
	b   backend
	msg message
}

func (s *session) AuthMechanisms() []string { return []string{sasl.Plain} }

func (s *session) Auth(string) (sasl.Server, error) {
	return sasl.NewPlainServer(func(_, user, password string) error {
		if user != s.b.user || password != s.b.password {
			return errors.New("wrong user name or password")
		}
		s.msg.User = user
		return nil
	}), nil
}

func (s *session) Mail(from string, _ *smtp.MailOptions) error {
	if s.msg.User == "" {
		return smtp.ErrAuthRequired
	}
	s.msg.From = from
	return nil
}

func (s *session) Rcpt(to string, _ *smtp.RcptOptions) error {
	s.msg.To = append(s.msg.To, to)
	return nil
}

func (s *session) Data(r io.Reader) error {
	raw, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	s.msg.Data = string(raw)
	line, err := json.Marshal(s.msg)
	fmt.Println(string(line))
	return err
}

func (s *session) Reset() { s.msg = message{User: s.msg.User} }

func (s *session) Logout() error { return nil }
