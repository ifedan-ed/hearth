package httpapi_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/smtp"
	"net/textproto"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/testenv"
	"hearth/internal/users"
)

// The proof of step 3 against a real Hearth Mail (docs/mail-integration.md,
// section 10): mail programs sign in over IMAP, SMTP submission and
// ActiveSync with a Hearth app password of the Mail scope, which the mail
// server does not hold and asks this Hearth about (POST
// /internal/mail/auth). A Files and DAV app password and the account's
// own password are refused on every one of them, a revoked Mail password
// and a disabled person's are refused at once though the mail server
// still remembered Hearth's yes (Hearth tells it, POST
// /api/hearth/end-sign-ins), and 1,000 IMAP sign-ins are timed.
//
// Like TestMailChannelEndToEnd it runs whenever the mail server is a
// Hearth Mail build (MAIL_TEST_HEARTH_MAIL; the default image,
// scripts/mail-image, has the channel and the credential check), with
// scripts/test.sh pointing the server at MAIL_TEST_HEARTH_URL and
// MAIL_TEST_HEARTH_KEY. Against another JMAP server or none it is skipped
// and says so; with a Hearth Mail build that cannot ask Hearth it fails
// at the first sign-in, never passes.
func TestMailAppPasswordEndToEnd(t *testing.T) {
	if os.Getenv("MAIL_TEST_HEARTH_MAIL") == "" {
		t.Skip("MAIL_TEST_HEARTH_MAIL not set: sign-in with Hearth app passwords needs a Hearth Mail build (scripts/test.sh with the default image, scripts/mail-image)")
	}
	base, mailboxes := mailTestEnv(t)
	// The provisioning key: Hearth tells the mail server with it that a
	// person's sign-ins ended
	tok := testenv.Mail(t, "MAIL_TEST_ADMIN_TOKEN")[0]
	hearthURL, keyFile := os.Getenv("MAIL_TEST_HEARTH_URL"), os.Getenv("MAIL_TEST_HEARTH_KEY")
	imapAddr, smtpAddr := os.Getenv("MAIL_TEST_IMAP"), os.Getenv("MAIL_TEST_SMTP")
	if hearthURL == "" || keyFile == "" || imapAddr == "" || smtpAddr == "" {
		t.Fatalf("MAIL_TEST_HEARTH_URL (%q), MAIL_TEST_HEARTH_KEY (%q), MAIL_TEST_IMAP (%q) and MAIL_TEST_SMTP (%q) must all be set: start the mail server through scripts/test.sh",
			hearthURL, keyFile, imapAddr, smtpAddr)
	}
	rawKey, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	at, err := url.Parse(hearthURL)
	if err != nil || at.Host == "" {
		t.Fatalf("MAIL_TEST_HEARTH_URL %q: %v", hearthURL, err)
	}
	e := newEnv(t, func(c *config.Config) {
		c.MailChannel = config.MailChannel{Listen: at.Host, Key: strings.TrimSpace(string(rawKey))}
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20, OAuthClients: map[string]string{}, ProvisionURL: base, ProvisionToken: tok}
	})

	// This Hearth's channel answers the mail server (the package's
	// standing listener, mailchannel_standing_test.go), noting each
	// sign-in question (login, protocol) and Hearth's answer,
	// so the test can tell an answer from Hearth from one the mail server
	// remembered.
	type question struct {
		login, protocol string
		status          int
	}
	var mu sync.Mutex
	var asked []question
	channel := e.app.MailChannelHandler()
	lendChannel(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/internal/mail/auth" {
			channel.ServeHTTP(w, r)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var in struct{ Login, Protocol string }
		_ = json.Unmarshal(raw, &in)
		r.Body = io.NopCloser(bytes.NewReader(raw))
		rec := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		channel.ServeHTTP(rec, r)
		mu.Lock()
		asked = append(asked, question{strings.ToLower(in.Login), in.Protocol, rec.status})
		mu.Unlock()
	}))
	questions := func() []question {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(asked)
	}

	// Ada owns the first test mailbox (its native address in Hearth).
	// The mail server keeps its own password for it too; the app
	// passwords below are ones it does not hold, so it must ask Hearth.
	box := mailboxes[0]
	ada := e.user("ada", false, "user")
	e.setNative(ada.ID, box.login)
	c := e.client()
	must(t, c.signin("ada", pw), 200)
	// One Mail password per protocol: the mail server remembers a yes per
	// login and password, so each protocol's first sign-in reaches Hearth.
	imapSecret, login, imapID := newAppPassword(t, c, "Phone", "mail")
	smtpSecret, _, _ := newAppPassword(t, c, "Laptop mail", "mail")
	easSecret, _, _ := newAppPassword(t, c, "Tablet", "mail")
	// Files and DAV passwords, one per protocol (below: why).
	var davSecrets []string
	for _, name := range []string{"Laptop sync", "Desktop sync", "Tablet sync"} {
		secret, _, _ := newAppPassword(t, c, name, "dav")
		davSecrets = append(davSecrets, secret)
	}
	if !strings.EqualFold(login, box.login) {
		t.Fatalf("the name to type with a Mail password is %q, want the mailbox %q", login, box.login)
	}
	activeSync := func(login, secret string) int {
		req, _ := http.NewRequest("OPTIONS", base+"/Microsoft-Server-ActiveSync", nil)
		req.SetBasicAuth(login, secret)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("ActiveSync: %v", err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	lastAsked := func(protocol string) question {
		qs := questions()
		for i := len(qs) - 1; i >= 0; i-- {
			if qs[i].protocol == protocol {
				return qs[i]
			}
		}
		return question{}
	}

	// A Mail password signs in on each protocol, and Hearth said yes to
	// that protocol's question for this mailbox.
	if line, _ := imapSignin(t, imapAddr, box.login, imapSecret); !strings.Contains(line, " OK") {
		t.Fatalf("IMAP with a Mail app password: %q; Hearth was asked %v", line, questions())
	}
	if err := smtpSignin(t, smtpAddr, box.login, smtpSecret); err != nil {
		t.Fatalf("SMTP submission with a Mail app password: %v; Hearth was asked %v", err, questions())
	}
	if got := activeSync(box.login, easSecret); got != 200 {
		t.Fatalf("ActiveSync with a Mail app password: %d; Hearth was asked %v", got, questions())
	}
	for _, p := range []string{"imap", "smtp", "activesync"} {
		if q := lastAsked(p); q.login != strings.ToLower(box.login) || q.status != 200 {
			t.Fatalf("Hearth's answer to the %s sign-in: %+v (all: %v)", p, q, questions())
		}
	}

	// A Files and DAV password and the account's own password are refused
	// on each protocol, and it was Hearth that said no (the mail server
	// holds neither). Hearth lets the same wrong secret be tried twice and
	// answers the third with a wait (429, which the mail server passes on
	// as "try again later"), so no secret is sent more than twice here:
	// each protocol gets a Files and DAV password of its own, and the
	// account password is Ada's on IMAP and SMTP and Bea's (owner of the
	// second test mailbox, with a password of her own) on ActiveSync.
	bea, err := e.app.Users.Create(context.Background(), audit.Actor{Name: "test"}, users.NewUser{Username: "bea", Password: beaPassword, Kind: "user"})
	if err != nil {
		t.Fatal(err)
	}
	e.setNative(bea.ID, mailboxes[1].login)
	imapRefused := func(login, secret string) bool {
		line, _ := imapSignin(t, imapAddr, login, secret)
		return strings.Contains(line, "AUTHENTICATIONFAILED")
	}
	smtpRefused := func(login, secret string) bool {
		var te *textproto.Error
		return errors.As(smtpSignin(t, smtpAddr, login, secret), &te) && te.Code == 535
	}
	easRefused := func(login, secret string) bool { return activeSync(login, secret) == 401 }
	for _, wrong := range []struct {
		what, protocol, login, secret string
		refused                       func(login, secret string) bool
	}{
		{"a Files and DAV app password", "imap", box.login, davSecrets[0], imapRefused},
		{"a Files and DAV app password", "smtp", box.login, davSecrets[1], smtpRefused},
		{"a Files and DAV app password", "activesync", box.login, davSecrets[2], easRefused},
		{"the account's own password", "imap", box.login, pw, imapRefused},
		{"the account's own password", "smtp", box.login, pw, smtpRefused},
		{"the account's own password", "activesync", mailboxes[1].login, beaPassword, easRefused},
	} {
		before := len(questions())
		if !wrong.refused(wrong.login, wrong.secret) {
			t.Fatalf("%s over %s was not refused as a wrong password (IMAP NO [AUTHENTICATIONFAILED], SMTP 535, ActiveSync 401); Hearth was asked %v",
				wrong.what, wrong.protocol, questions()[before:])
		}
		if qs := questions()[before:]; len(qs) != 1 || qs[0].status != 401 || qs[0].protocol != wrong.protocol {
			t.Fatalf("Hearth's answer to %s over %s: %v, want one 401", wrong.what, wrong.protocol, qs)
		}
	}

	// 1,000 IMAP sign-ins, each on its own connection, timed from LOGIN
	// to its answer: 100 Mail passwords used ten times each, so 100 are
	// questions to Hearth and 900 are answered from the mail server's
	// memory of the yes.
	var many []string
	for i := range 100 {
		secret, _, _ := newAppPassword(t, c, fmt.Sprintf("Device %d", i), "mail")
		many = append(many, secret)
	}
	var first, cached []time.Duration
	start := time.Now()
	for round := range 10 {
		for _, secret := range many {
			line, took := imapSignin(t, imapAddr, box.login, secret)
			if !strings.Contains(line, " OK") {
				t.Fatalf("sign-in %d of 1,000: %q", round*len(many)+len(first)+len(cached)+1, line)
			}
			if round == 0 {
				first = append(first, took)
			} else {
				cached = append(cached, took)
			}
		}
	}
	total := time.Since(start)
	imapAsked := 0
	for _, q := range questions() {
		if q.protocol == "imap" && q.status == 200 {
			imapAsked++
		}
	}
	pct := func(d []time.Duration) string {
		slices.Sort(d)
		return fmt.Sprintf("p50 %v, p95 %v, slowest %v", d[len(d)/2].Round(10*time.Microsecond), d[len(d)*95/100].Round(10*time.Microsecond), d[len(d)-1].Round(10*time.Microsecond))
	}
	t.Logf("1,000 IMAP sign-ins with Hearth Mail app passwords in %v (%.0f a second, a new connection each): asking Hearth (%d) %s; remembered (%d) %s; Hearth answered %d IMAP questions in all",
		total.Round(time.Millisecond), 1000/total.Seconds(), len(first), pct(first), len(cached), pct(cached), imapAsked)
	// The first IMAP sign-in above, then one per Mail password: the
	// other 900 never reached Hearth.
	if imapAsked != 1+len(many) {
		t.Errorf("Hearth answered %d IMAP sign-in questions, want %d (one per password; the rest remembered)", imapAsked, 1+len(many))
	}

	// Revoked: refused at once, though the mail server remembers Hearth's
	// yes for this password (the sign-in just before is answered from that
	// memory, without a question to Hearth). Hearth tells it the sign-ins
	// ended (mailprov.EndSignins), and its next question gets Hearth's no.
	// Until 2026-12-10 the yes outlived the revoke by up to five minutes.
	remembered := func(what string, signin func() bool) {
		t.Helper()
		before := len(questions())
		if !signin() {
			t.Fatalf("%s did not sign in before the change; Hearth was asked %v", what, questions()[before:])
		}
		if qs := questions()[before:]; len(qs) != 0 {
			t.Fatalf("%s was asked about again (%v), want it answered from the mail server's memory", what, qs)
		}
	}
	remembered("the IMAP password", func() bool { return !imapRefused(box.login, imapSecret) })
	must(t, c.do("DELETE", fmt.Sprintf("/api/v1/me/app-passwords/%d", imapID), nil), 204)
	if !imapRefused(box.login, imapSecret) {
		t.Fatalf("the revoked app password still signs in over IMAP; Hearth was asked %v", questions())
	}
	if q := lastAsked("imap"); q.status != 401 {
		t.Fatalf("the revoked password was refused, but Hearth's last IMAP answer was %+v", q)
	}

	// Ada disabled: her other Mail passwords, remembered on SMTP and
	// ActiveSync a moment before, are refused at once there too. (The
	// revoke made every program of the mailbox ask Hearth again: each
	// signs in once, and the next sign-in is from the mail server's memory.)
	if err := smtpSignin(t, smtpAddr, box.login, smtpSecret); err != nil {
		t.Fatalf("SMTP with Ada's other Mail password after the revoke: %v", err)
	}
	if got := activeSync(box.login, easSecret); got != 200 {
		t.Fatalf("ActiveSync with Ada's other Mail password after the revoke: %d", got)
	}
	remembered("the SMTP password", func() bool { return smtpSignin(t, smtpAddr, box.login, smtpSecret) == nil })
	remembered("the ActiveSync password", func() bool { return activeSync(box.login, easSecret) == 200 })
	if err := e.app.Users.SetDisabled(context.Background(), audit.Actor{Name: "test"}, ada.ID, true); err != nil {
		t.Fatal(err)
	}
	if !smtpRefused(box.login, smtpSecret) {
		t.Fatalf("a disabled person's Mail password still signs in over SMTP; Hearth was asked %v", questions())
	}
	if got := activeSync(box.login, easSecret); got != 401 {
		t.Fatalf("a disabled person's Mail password over ActiveSync: %d, want 401; Hearth was asked %v", got, questions())
	}
	for _, p := range []string{"smtp", "activesync"} {
		if q := lastAsked(p); q.status != 401 {
			t.Fatalf("Hearth's last %s answer: %+v, want its 401 for a disabled person", p, q)
		}
	}
}

// beaPassword is the second person's account password: not pw, so that
// Hearth counts its wrong tries apart from Ada's.
const beaPassword = "a different correct horse"

// statusWriter notes the status a handler answered with.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

// imapSignin signs in on the test server's plain IMAP port as a phone
// does (STARTTLS, then LOGIN) and returns LOGIN's tagged answer and how
// long LOGIN took. The test server takes no LOGIN in the clear.
func imapSignin(t *testing.T, addr, login, secret string) (string, time.Duration) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	r := bufio.NewReader(conn)
	tagged := func(tag string) string {
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				t.Fatalf("IMAP at %s: %v", addr, err)
			}
			if strings.HasPrefix(line, tag+" ") {
				return strings.TrimSpace(line)
			}
		}
	}
	tagged("*") // the greeting
	fmt.Fprintf(conn, "a0 STARTTLS\r\n")
	if line := tagged("a0"); !strings.HasPrefix(line, "a0 OK") {
		t.Fatalf("STARTTLS: %s", line)
	}
	tc := tls.Client(conn, &tls.Config{InsecureSkipVerify: true}) //nolint:gosec // the throwaway server's own certificate
	_ = tc.SetDeadline(time.Now().Add(30 * time.Second))
	r = bufio.NewReader(tc)
	quote := func(s string) string { return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"` }
	t0 := time.Now()
	fmt.Fprintf(tc, "a1 LOGIN %s %s\r\n", quote(login), quote(secret))
	line := tagged("a1")
	took := time.Since(t0)
	// LOGOUT answered before the connection closes, so the server has
	// ended the session and 1,000 sign-ins in a row never pile up there.
	// A server may close at once after a refused LOGIN; that is no error.
	fmt.Fprintf(tc, "a2 LOGOUT\r\n")
	for {
		l, err := r.ReadString('\n')
		if err != nil || strings.HasPrefix(l, "a2 ") {
			break
		}
	}
	return line, took
}

// smtpSignin signs in on the test server's submission port (STARTTLS,
// AUTH PLAIN) and returns AUTH's error, nil when it was accepted.
func smtpSignin(t *testing.T, addr, login, secret string) error {
	t.Helper()
	c, err := smtp.Dial(addr)
	if err != nil {
		t.Fatalf("submission at %s: %v", addr, err)
	}
	defer c.Close()
	if err := c.StartTLS(&tls.Config{InsecureSkipVerify: true}); err != nil { //nolint:gosec // the throwaway server's own certificate
		t.Fatalf("submission STARTTLS: %v", err)
	}
	// net/smtp's PLAIN is sent only over TLS to the host dialled: both
	// hold here (STARTTLS above, the address's own host).
	host, _, _ := net.SplitHostPort(addr)
	if err := c.Auth(smtp.PlainAuth("", login, secret, host)); err != nil {
		return err
	}
	_ = c.Quit()
	return nil
}
