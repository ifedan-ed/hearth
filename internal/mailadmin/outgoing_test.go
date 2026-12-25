package mailadmin

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/mail"
)

// TestRelaysReadBack: what the page writes reads back as the same relays,
// and any other routing as set by hand.
func TestRelaysReadBack(t *testing.T) {
	routes := map[string]routeObject{
		"hearth-relay-1": {Type: "Relay", Name: "hearth-relay-1", Address: "smtp.one.test", Port: 587},
		"hearth-relay-2": {Type: "Relay", Name: "hearth-relay-2", Address: "smtp.two.test", Port: 465, ImplicitTLS: true},
		"hearth-relay-3": {Type: "Mx", Name: "hearth-relay-3"},
	}
	one := MailRelay{Name: "hearth-relay-1", Server: "smtp.one.test", Port: 587, Security: mail.TLSStartTLS, Domains: []string{}}
	two := MailRelay{Name: "hearth-relay-2", Server: "smtp.two.test", Port: 465, Security: mail.TLSImplicit, Domains: []string{"a.test", "b.test"}}
	all := one
	all.AllDomains = true
	some := one
	some.Domains = []string{"c.test"}
	for _, want := range [][]MailRelay{{}, {all}, {two}, {all, two}, {some, two}} {
		got, ok := routing{route: routeFor(want), routes: routes}.relays()
		if !ok || !reflect.DeepEqual(got, want) {
			t.Errorf("%v read back as %v %v", want, got, ok)
		}
	}
	if !tlsFor(routeFor(nil)).equal(directTLS) {
		t.Error("without relays the TLS rules are not the default")
	}
	if got := tlsFor(routeFor([]MailRelay{two})).lines(); !slices.Equal(got, []string{"sender_domain == 'a.test': 'hearth-relay'", "sender_domain == 'b.test': 'hearth-relay'",
		"retry_num > 0 && last_error == 'tls': 'invalid-tls'", "else: 'default'"}) {
		t.Errorf("TLS rules: %q", got)
	}
	for name, e := range map[string]expression{
		"nothing":                {},
		"local mail relayed":     expr("'hearth-relay-1'"),
		"another way out":        expr("'other'", localRule),
		"a relay that is gone":   expr("'hearth-relay-9'", localRule),
		"not a relay":            expr("'hearth-relay-3'", localRule),
		"a rule of another sort": expr("'mx'", localRule, rule{"rcpt_domain == 'a.test'", "'hearth-relay-1'"}),
	} {
		if got, ok := (routing{route: e, routes: routes}).relays(); ok {
			t.Errorf("%s: read as %v", name, got)
		}
	}
}

func TestCheckRelays(t *testing.T) {
	now := routing{domains: []string{"a.test", "b.test"}, routes: map[string]routeObject{"hearth-relay-1": {Type: "Relay", Address: "one.test"}}}
	relay := func(name string, domains ...string) MailRelayInput {
		return MailRelayInput{MailRelayServer: MailRelayServer{Server: "one.test"}, Name: name, AllDomains: len(domains) == 0, Domains: domains}
	}
	for says, in := range map[string][]MailRelayInput{
		"Only one relay can take all domains":       {relay(""), relay("")},
		"a.test is chosen twice":                    {relay("", "a.test"), relay("", "A.test")},
		"Not a domain of the mail server: x' || '1": {relay("", "x' || '1")},
		"The relays changed meanwhile":              {relay("hearth-relay-7")},
		"Choose the domains of one.test":            {{MailRelayServer: MailRelayServer{Server: "one.test"}}},
	} {
		if err := checkRelays(in, now); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%s: %v", says, err)
		}
	}
	in := []MailRelayInput{relay("", "a.test"), relay("hearth-relay-1", "b.test"), relay("")}
	if err := checkRelays(in, now); err != nil || in[0].Name != "hearth-relay-2" || in[1].Name != "hearth-relay-1" || in[2].Name != "hearth-relay-3" {
		t.Fatalf("%v: %+v", err, in)
	}
}

// TestRelayFailure: what goes wrong at a relay, said in plain words.
func TestRelayFailure(t *testing.T) {
	// A server that greets and answers EHLO, then nothing it offers fits.
	serve := func(answer func(net.Conn)) int {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ln.Close() })
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				go func() { defer c.Close(); answer(c) }()
			}
		}()
		return ln.Addr().(*net.TCPAddr).Port
	}
	smtp := serve(func(c net.Conn) {
		fmt.Fprint(c, "220 relay\r\n")
		r := bufio.NewReader(c)
		for {
			if _, err := r.ReadString('\n'); err != nil {
				return
			}
			fmt.Fprint(c, "250 relay\r\n")
		}
	})
	busy := serve(func(c net.Conn) { fmt.Fprint(c, "421 Too busy\r\n") })
	silent := serve(func(c net.Conn) { time.Sleep(5 * time.Second) })
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	closed := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	for _, c := range []struct {
		port     int
		security string
		says     string
	}{
		{smtp, mail.TLSStartTLS, "does not offer STARTTLS"},
		{smtp, mail.TLSImplicit, "does not start with TLS"},
		{busy, mail.TLSStartTLS, "answered: 421 Too busy"},
		{silent, mail.TLSStartTLS, "did not answer"},
		{silent, mail.TLSImplicit, "did not answer"},
		{closed, mail.TLSStartTLS, "refused the connection"},
	} {
		in := MailRelayServer{Server: "127.0.0.1", Port: c.port, Security: c.security}
		err := mail.New(mail.Config{Host: in.Server, Port: in.Port, TLS: in.Security, Timeout: time.Second}).SignIn(context.Background())
		if err == nil {
			t.Fatalf("%s: connected", c.says)
		}
		if got := relayFailure(in, err); !strings.Contains(got, c.says) {
			t.Errorf("%q for %v, want %q", got, err, c.says)
		}
	}
}
