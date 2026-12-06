package httpapi_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"

	"hearth/internal/config"
	"hearth/internal/mailprov"
)

// TestMailPasswordImportEndToEnd: the proof of keeping mail passwords
// against a real Hearth Mail (docs/mail-integration.md, "Mail passwords
// from before"). A mailbox an admin made on the mail server with a
// password, the mail server's way (it hashes it with its own Argon2id);
// a Hearth person with that address; the reconcile links them, which puts
// the import on the list; the import reads the hash from the server
// (POST /api/hearth/account-password) and keeps it as the person's "Mail"
// app password. Then the server is made to forget that password (a new
// one is set there), so a mail program's IMAP sign-in with the original
// password can only pass through Hearth: the server asks Hearth (POST
// /internal/mail/auth), Hearth checks the imported hash, and says yes.
//
// It runs whenever the mail server is a Hearth Mail build with the
// channel (MAIL_TEST_HEARTH_MAIL, as TestMailAppPasswordEndToEnd); a build
// from before the password export answers 404 there, and the test skips
// saying so.
func TestMailPasswordImportEndToEnd(t *testing.T) {
	if os.Getenv("MAIL_TEST_HEARTH_MAIL") == "" {
		t.Skip("MAIL_TEST_HEARTH_MAIL not set: needs a Hearth Mail build (scripts/test.sh with a Hearth Mail image)")
	}
	jmap, tok := os.Getenv("MAIL_TEST_JMAP_URL"), os.Getenv("MAIL_TEST_ADMIN_TOKEN")
	hearthURL, keyFile, imapAddr := os.Getenv("MAIL_TEST_HEARTH_URL"), os.Getenv("MAIL_TEST_HEARTH_KEY"), os.Getenv("MAIL_TEST_IMAP")
	if jmap == "" || tok == "" || hearthURL == "" || keyFile == "" || imapAddr == "" {
		t.Fatal("MAIL_TEST_JMAP_URL, _ADMIN_TOKEN, _HEARTH_URL, _HEARTH_KEY and _IMAP must all be set: start the mail server through scripts/test.sh")
	}
	rawKey, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	at, err := url.Parse(hearthURL)
	if err != nil || at.Host == "" {
		t.Fatalf("MAIL_TEST_HEARTH_URL %q: %v", hearthURL, err)
	}
	logs := captureStdout(t)
	e := newEnv(t, func(c *config.Config) {
		c.LogLevel = "debug"
		c.MailChannel = config.MailChannel{Listen: at.Host, Key: strings.TrimSpace(string(rawKey))}
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20, OAuthClients: map[string]string{}, ProvisionURL: jmap, ProvisionToken: tok}
	})
	ctx := context.Background()
	remote := mailprov.NewClient(jmap, tok, nil)
	e.user("boss", true, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)

	// Hearth's channel answers the mail server, noting each sign-in
	// question and Hearth's answer.
	type question struct {
		login  string
		status int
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
		var in struct{ Login string }
		_ = json.Unmarshal(raw, &in)
		r.Body = io.NopCloser(bytes.NewReader(raw))
		rec := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		channel.ServeHTTP(rec, r)
		mu.Lock()
		asked = append(asked, question{strings.ToLower(in.Login), rec.status})
		mu.Unlock()
	}))
	lastAsked := func() question {
		mu.Lock()
		defer mu.Unlock()
		if len(asked) == 0 {
			return question{}
		}
		return asked[len(asked)-1]
	}

	// A domain of this test's own, removed with everything on it at the end.
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	dom := "keep-" + hex.EncodeToString(suffix) + ".test"
	domID := must(t, admin.do("POST", "/api/v1/admin/mail/domains", map[string]string{"name": dom}), 201).body["id"].(string)
	t.Cleanup(func() { wipeDomain(t, remote, domID) })

	// Kim's mailbox from before Hearth, with the password her phone has.
	address := "kim@" + dom
	original := "kims-own-mail-password-" + hex.EncodeToString(suffix)
	must(t, admin.do("POST", "/api/v1/admin/mail/domains/"+domID+"/mailboxes", map[string]any{"name": "kim", "fullName": "Kim Park", "password": original, "quotaMb": 0}), 201)
	e.user("kim", false, "")
	kim := e.setProfile("kim", "Kim Park", address)

	// The reconcile links it, and the import waits for a run.
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", reconcileOn(map[string]any{"enabled": true, "domain": dom, "pattern": "first.last", "quotaMb": 0, "retentionDays": 30})), 200)
	rep, err := e.app.MailProv.Reconcile(ctx)
	if err != nil || rep.Linked != 1 {
		t.Fatalf("the reconcile: linked %d, %v (%+v)", rep.Linked, err, rep)
	}
	if n := e.dbCount(`SELECT count(*) FROM mail_provisioned WHERE user_id = $1 AND password_import = 'waiting'`, kim.ID); n != 1 {
		t.Fatalf("Kim's import is not waiting after the link (%d rows)", n)
	}
	if n := e.dbCount(`SELECT count(*) FROM jobs WHERE kind = 'mail.password-import' AND state = 'pending'`); n != 1 {
		t.Fatalf("%d import runs queued by the link, want 1", n)
	}
	// Boss got a mailbox made by Hearth (its password Hearth's own): never
	// on the list.
	if n := e.dbCount(`SELECT count(*) FROM mail_provisioned WHERE password_import <> ''`); n != 1 {
		t.Fatalf("%d people on the import's list, want Kim alone", n)
	}

	n, err := e.app.MailProv.ImportPasswords(ctx)
	if errors.Is(err, mailprov.ErrNoExport) {
		t.Skipf("this Hearth Mail build (%s) has no password export (404): needs hearth-mail branch password-export or later", os.Getenv("MAIL_TEST_HEARTH_MAIL"))
	}
	if err != nil || n != 1 {
		t.Fatalf("the import: %d, %v", n, err)
	}
	var stored string
	if err := e.app.Pool.QueryRow(ctx, `SELECT password_hash FROM app_passwords WHERE user_id = $1 AND name = 'Mail' AND scope = 'mail'`, kim.ID).Scan(&stored); err != nil {
		t.Fatalf("Kim's Mail app password: %v", err)
	}
	if !strings.HasPrefix(stored, "$argon2id$") {
		t.Fatal("the imported hash is not the server's Argon2id")
	}

	// The server forgets the original: a new password of its own.
	var acct string
	for _, a := range directoryOf(t, remote, domID) {
		if strings.EqualFold(a.Address, address) {
			acct = a.ID
		}
	}
	if acct == "" {
		t.Fatalf("%s is not on the server", address)
	}
	if err := remote.SetPassword(ctx, acct, "replaced-"+hex.EncodeToString(suffix)+"-x"); err != nil {
		t.Fatal(err)
	}

	// IMAP with the original password: the server does not hold it, asks
	// Hearth, and Hearth says yes from the imported hash.
	if line, _ := imapSignin(t, imapAddr, address, original); !strings.Contains(line, " OK") {
		t.Fatalf("IMAP with the original password through Hearth: %q; Hearth's last answer %+v", line, lastAsked())
	}
	if q := lastAsked(); q.login != address || q.status != 200 {
		t.Fatalf("Hearth's answer to the IMAP sign-in: %+v, want 200 for %s", q, address)
	}
	// A wrong one is refused, by Hearth.
	if line, _ := imapSignin(t, imapAddr, address, original+"-wrong"); !strings.Contains(line, "AUTHENTICATIONFAILED") {
		t.Fatalf("IMAP with a wrong password: %q", line)
	}
	if q := lastAsked(); q.status != 401 {
		t.Fatalf("Hearth's answer to the wrong password: %+v", q)
	}

	// No log line carries the hash or the password.
	out := logs()
	keyPart := stored[strings.LastIndex(stored, "$")+1:] // the hash's own bytes
	for _, leak := range []string{stored, keyPart, original} {
		if strings.Contains(out, leak) {
			t.Fatal("Hearth's log carries the imported hash or the password")
		}
	}
	if !strings.Contains(out, "mail password imported") {
		t.Fatalf("the log does not show the import (is it captured?): %d bytes", len(out))
	}
}
