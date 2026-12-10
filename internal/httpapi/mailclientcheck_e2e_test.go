package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/mailclientcheck"
)

// TestMailClientCheck runs the client check (scripts/mail-client-check,
// internal/mailclientcheck) against a throwaway Hearth Mail and this
// throwaway Hearth: a person's Mail app password, made in Settings as
// people make it, signs in the way Thunderbird does at setup
// (autoconfig, then IMAP and SMTP) and the way phones and Outlook do
// (Autodiscover, ActiveSync, JMAP), and opens the person's calendars and
// address books on Hearth. The mail server holds no such password: every
// sign-in is Hearth's answer over the channel.
//
// The server publishes its plain listeners (143, 587, with STARTTLS) and
// its web port on loopback, so the check is pointed there; what it reads
// from autoconfig and Autodiscover is still what the server announced.
// Autoconfig announces implicit TLS (993, 465), which the throwaway does
// not publish: those two are dialled on the plain ports with STARTTLS,
// so this test proves the sign-ins, not the TLS ports themselves.
// The bridge to Hearth's DAV inside ActiveSync is not set up by
// scripts/mail-server.sh, so that one check reports a skip, not a pass.
//
// It runs whenever the mail server is a Hearth Mail build
// (MAIL_TEST_HEARTH_MAIL; the default image, scripts/mail-image, asks
// Hearth about passwords it does not hold), like TestMailAppPasswordEndToEnd;
// against another JMAP server or none it is skipped.
func TestMailClientCheck(t *testing.T) {
	if os.Getenv("MAIL_TEST_HEARTH_MAIL") == "" {
		t.Skip("MAIL_TEST_HEARTH_MAIL not set: the client check needs a Hearth Mail build (scripts/test.sh with the default image, scripts/mail-image)")
	}
	base, mailboxes := mailTestEnv(t)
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
	})
	// Hearth's answers to the mail server's sign-in questions, by
	// protocol: every protocol's yes must have come from here, since the
	// mail server holds no such password.
	var mu sync.Mutex
	yes := map[string]int{}
	channel := e.app.MailChannelHandler()
	lendChannel(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/internal/mail/auth" {
			channel.ServeHTTP(w, r)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var in struct{ Protocol string }
		_ = json.Unmarshal(raw, &in)
		r.Body = io.NopCloser(bytes.NewReader(raw))
		rec := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		channel.ServeHTTP(rec, r)
		if rec.status == http.StatusOK {
			mu.Lock()
			yes[in.Protocol]++
			mu.Unlock()
		}
	}))

	// The third test mailbox: the other end-to-end tests use the first
	// two, and a server-side memory of their passwords must not help here.
	box := mailboxes[2]
	cara := e.user("cara", false, "user")
	e.setNative(cara.ID, box.login)
	c := e.client()
	must(t, c.signin("cara", pw), 200)
	secret, login, _ := newAppPassword(t, c, "Laptop mail", "mail")

	q := url.QueryEscape(login)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	report := mailclientcheck.Run(ctx, mailclientcheck.Config{
		Address:  login,
		Password: secret,
		// Thunderbird's two addresses (autoconfig.<domain>, then the
		// domain's .well-known), both on the server's own web port.
		AutoconfigURLs: []string{
			base + "/mail/config-v1.1.xml?emailaddress=" + q,
			base + "/.well-known/autoconfig/mail/config-v1.1.xml?emailaddress=" + q,
		},
		AutodiscoverURL: base + "/autodiscover/autodiscover.json/v1.0/" + url.PathEscape(login) + "?Protocol=ActiveSync",
		HTTPBase:        base,
		// Autoconfig names the TLS ports (993, 465); the throwaway
		// publishes only its plain listeners, which take STARTTLS.
		Connect:  map[string]string{"993": imapAddr + "/starttls", "465": smtpAddr + "/starttls"},
		DAVURL:   e.base,
		Insecure: true,
		Logf:     t.Logf,
	})
	t.Logf("mail-client-check against %s (%s):\n%s", os.Getenv("MAIL_TEST_HEARTH_MAIL"), base, report)
	if report.Failed() {
		t.Fatal("a client check failed (report above)")
	}
	mu.Lock()
	t.Logf("Hearth said yes to the mail server's sign-in questions: %v", yes)
	// JMAP is not among them: the mail server keeps one memory of an HTTP
	// sign-in for all its web paths, keyed on the Authorization header,
	// so with the same password JMAP is let in on ActiveSync's yes.
	for _, p := range []string{"imap", "smtp", "activesync"} {
		if yes[p] == 0 {
			t.Errorf("no %s sign-in was answered by Hearth (answers: %v)", p, yes)
		}
	}
	mu.Unlock()
	// Every check but the bridge must have passed, not been skipped.
	for _, r := range report {
		if r.Outcome != mailclientcheck.Pass && r.Name != "activesync bridge folders" {
			t.Errorf("%s: %s, want PASS (%s)", r.Name, r.Outcome, r.Detail)
		}
	}
}
