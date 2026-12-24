package httpapi_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/digitorus/pkcs7"

	"hearth/internal/config"
	"hearth/internal/mailprov"
	"hearth/internal/signer"
	"hearth/internal/testenv"
	"hearth/internal/users"
)

// The phone profile's mail (internal/mailprov profilemail.go) against the
// throwaway Hearth Mail (scripts/mail-server.sh). The rule: the person's
// native mailbox signs in with the profile's own Hearth app password, made
// with the Mail scope, when Hearth's mail channel is configured AND Hearth
// Mail checks the mailbox's domain with Hearth only (hearthAuthOnly);
// otherwise, and for any other mailbox, the mailbox gets a password of its
// own on the mail server, tied to the profile's. Revoking the profile's
// password ends all of it.

// profileMail is a Hearth with Hearth Mail connected and mail in profiles
// on, and Nora: her native mailbox made by provisioning, and a second
// mailbox on the same server (not hers by Hearth's rules) linked in web
// Mail.
type profileMail struct {
	e *env
	// app is Nora's native app session, web her browser.
	app, web *client
	// jmapURL is Hearth Mail's address; native and other are the two
	// mailboxes' addresses, nativeID and otherID their mail account ids.
	jmapURL           string
	native, other     string
	nativeID, otherID float64
	// channel is this Hearth's answer to Hearth Mail's questions, and key
	// the channel's key.
	channel http.Handler
	key     string
	// admin is Hearth Mail's management API; domain is the test's own
	// mail domain, where Nora's native mailbox is made.
	admin            *mailprov.Client
	domain, domainID string
	// asked is each sign-in question the mail server sent this Hearth
	// ("login protocol status"), so a test can tell Hearth's yes from a
	// password the mail server holds itself.
	mu    sync.Mutex
	asked []string
}

// hearthAnswered says whether the mail server asked this Hearth about a
// sign-in of login over protocol and was told status.
func (p *profileMail) hearthAnswered(login, protocol string, status int) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Contains(p.asked, fmt.Sprintf("%s %s %d", strings.ToLower(login), protocol, status))
}

// newProfileMail sets it up. With channel, Hearth's mail channel is
// configured and answers the mail server for the test's life
// (lendChannel), as a live Hearth's does; without, Hearth has no channel
// (the package's standing listener answers as a Hearth that knows nobody).
func newProfileMail(t *testing.T, channel bool) *profileMail {
	t.Helper()
	mailEnv := testenv.Mail(t, "MAIL_TEST_JMAP_URL", "MAIL_TEST_ADMIN_TOKEN", "MAIL_TEST_HEARTH_URL", "MAIL_TEST_HEARTH_KEY")
	jmapURL, tok, hearthURL, keyFile := mailEnv[0], mailEnv[1], mailEnv[2], mailEnv[3]
	_, boxes := mailTestEnv(t)
	rawKey, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	at, err := url.Parse(hearthURL)
	if err != nil || at.Host == "" {
		t.Fatalf("MAIL_TEST_HEARTH_URL %q: %v", hearthURL, err)
	}
	key := strings.TrimSpace(string(rawKey))
	e := newEnv(t, withSigner(profileSigner(t, jmapURL)), func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20, ProvisionURL: jmapURL, ProvisionToken: tok}
		if channel {
			c.MailChannel = config.MailChannel{Listen: at.Host, Key: key}
		}
	})
	p := &profileMail{e: e, jmapURL: jmapURL, channel: e.app.MailChannelHandler(), key: key, admin: mailprov.NewClient(jmapURL, tok, nil)}
	if channel {
		p.lend(t)
	}
	ctx := context.Background()
	mail := &codeMail{}
	e.app.Users.SetMailer(mail, e.base)
	boss := e.user("boss", true, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	// Nora's mailbox is made on a domain of the test's own, so the test
	// can switch that domain to Hearth-checked alone: the management key's
	// account and the other mailbox stay on example.org, as a live key's
	// would stay usable (with the switch on its own domain Hearth Mail
	// refuses the key making app passwords for other accounts).
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	p.domain = "prof-" + hex.EncodeToString(suffix) + ".test"
	domID := must(t, admin.do("POST", "/api/v1/admin/mail/domains", map[string]string{"name": p.domain}), 201).body["id"].(string)
	p.domainID = domID
	t.Cleanup(func() { wipeDomain(t, p.admin, domID) })
	settings := map[string]any{"enabled": true, "domain": p.domain, "pattern": "first.last", "quotaMb": 100, "retentionDays": 0,
		// Off at first (on is the default now), to see that off offers nothing.
		"mailInProfile": false}
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", settings), 200)

	in, err := e.app.Users.Inviter(ctx, users.User{ID: boss.ID, Username: "boss", IsAdmin: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Users.CreateInvite(ctx, in, users.NewInvite{Email: "nora@northwind-trading.org", DisplayName: "Nora Profile", Days: 7}); err != nil {
		t.Fatal(err)
	}
	must(t, e.client().do("POST", "/api/v1/invite/accept", map[string]string{"token": inviteLink(t, mail), "username": "nora", "password": pw}), 200)
	nora := mustUser(t, e, "nora")
	if err := e.app.MailProv.Provision(ctx, nora.ID); err != nil {
		t.Fatal(err)
	}
	// The mail server outlives this test's database: the mailbox goes
	// with the test, or the next test's member with the same id would be
	// given it (its externalId).
	remote := p.admin
	remoteID, err := remote.ByExternalID(ctx, markFor(t, e, nora.ID))
	if err != nil || remoteID == "" {
		t.Fatalf("on the server: %q %v", remoteID, err)
	}
	t.Cleanup(func() { _ = remote.Destroy(context.Background(), remoteID) })
	p.native = "nora.profile@" + p.domain

	// A second mailbox on Hearth Mail, linked with its own password: a
	// shared or older mailbox, which Hearth's mail sign-in never accepts
	// a Hearth password for.
	web := e.client()
	must(t, web.signin("nora", pw), 200)
	p.web = web
	shared := boxes[2]
	p.other = strings.ToLower(shared.login)
	must(t, web.do("POST", "/api/v1/mail/accounts", map[string]string{"address": jmapURL, "username": shared.login, "secret": shared.password, "auth": "password"}), 201)

	p.app = e.appClient()
	must(t, p.app.signin("nora", pw), 200)
	// Off: nothing offered.
	if r := must(t, p.app.do("GET", "/api/v1/native/dav-profile/mailboxes", nil), 200); len(r.body["mailboxes"].([]any)) != 0 {
		t.Fatalf("offered while off: %s", r.raw)
	}
	settings["mailInProfile"] = true
	if r := must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", settings), 200); r.body["settings"].(map[string]any)["mailInProfile"] != true {
		t.Fatal(r.raw)
	}
	r := must(t, p.app.do("GET", "/api/v1/native/dav-profile/mailboxes", nil), 200)
	offered := map[string]map[string]any{}
	for _, b := range r.body["mailboxes"].([]any) {
		m := b.(map[string]any)
		offered[m["address"].(string)] = m
	}
	// Every offered mailbox comes ticked (up to the profile's twenty).
	if len(offered) != 2 || offered[p.native]["chosen"] != true || offered[p.other]["chosen"] != true {
		t.Fatalf("offered: %s", r.raw)
	}
	p.nativeID, p.otherID = offered[p.native]["id"].(float64), offered[p.other]["id"].(float64)
	return p
}

// lend answers the mail server's questions with this Hearth's channel,
// noting each sign-in question and Hearth's answer.
func (p *profileMail) lend(t *testing.T) {
	t.Helper()
	lendChannel(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/internal/mail/auth" {
			p.channel.ServeHTTP(w, r)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var in struct{ Login, Protocol string }
		_ = json.Unmarshal(raw, &in)
		r.Body = io.NopCloser(bytes.NewReader(raw))
		rec := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		p.channel.ServeHTTP(rec, r)
		p.mu.Lock()
		p.asked = append(p.asked, fmt.Sprintf("%s %s %d", strings.ToLower(in.Login), in.Protocol, rec.status))
		p.mu.Unlock()
	}))
}

// hearthAuthOnly turns Hearth Mail's "Hearth App Passwords Only" on or off
// for the native mailbox's domain (the test's own), and off again when the
// test ends. Only a Hearth Mail build with the credential check knows the
// switch.
func (p *profileMail) hearthAuthOnly(t *testing.T, on bool) {
	t.Helper()
	ctx := context.Background()
	set := func(on bool) error {
		id, err := p.admin.DomainID(ctx, p.domain)
		if err != nil || id == "" {
			return fmt.Errorf("domain %s: %q %v", p.domain, id, err)
		}
		var r struct {
			NotUpdated map[string]any `json:"notUpdated"`
		}
		if err := p.admin.Call(ctx, "x:Domain/set", map[string]any{"update": map[string]any{id: map[string]any{"hearthAuthOnly": on}}}, &r); err != nil {
			return err
		}
		if len(r.NotUpdated) > 0 {
			return fmt.Errorf("not updated: %v", r.NotUpdated)
		}
		return nil
	}
	if err := set(on); err != nil {
		t.Fatalf("hearthAuthOnly %v: %v", on, err)
	}
	t.Cleanup(func() {
		if err := set(false); err != nil {
			t.Errorf("hearthAuthOnly back off: %v", err)
		}
	})
}

// profileSigner is the real profile signer, signing with an uploaded
// certificate, with Hearth Mail's host as its mail host, served for the
// test: every profile with mail must come out signed. The test server is
// plain http, so Hearth writes its CardDAV and CalDAV accounts without
// TLS, which the signer rightly refuses: TLS is turned on in those two
// accounts on the way to the signer and nothing else is changed, so the
// mail accounts reach the signer's checks exactly as Hearth wrote them.
func profileSigner(t *testing.T, mailURL string) string {
	t.Helper()
	mu, err := url.Parse(mailURL)
	if err != nil {
		t.Fatal(err)
	}
	sgn, err := signer.New(signer.Config{Domain: "localhost", MailHost: strings.ToLower(mu.Hostname()), StateDir: t.TempDir(), Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	cert, key := testSignerCert(t)
	der, _ := x509.MarshalPKCS8PrivateKey(key)
	if err := sgn.Upload(append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})...), ""); err != nil {
		t.Fatal(err)
	}
	inner := signer.Handler(sgn, []byte(signerSecret), slog.New(slog.DiscardHandler))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		for _, k := range []string{"CardDAVUseSSL", "CalDAVUseSSL"} {
			b = bytes.Replace(b, []byte("<key>"+k+"</key>\n\t\t\t<false/>"), []byte("<key>"+k+"</key>\n\t\t\t<true/>"), 1)
		}
		r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(b)), int64(len(b))
		inner.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// download makes a profile with these mailboxes and downloads it: its
// app password's id, and the profile's content, whose signature is
// checked (a profile with mail is never served unsigned with a signer).
func (p *profileMail) download(t *testing.T, device string, mailboxes ...float64) (int64, string) {
	t.Helper()
	r := must(t, p.app.do("POST", "/api/v1/native/dav-profile", map[string]any{"device": device, "mailboxes": mailboxes}), 201)
	res, signed := profileGet(t, r.body["url"].(string))
	if res.StatusCode != 200 {
		t.Fatalf("download: %d %s", res.StatusCode, signed)
	}
	p7, err := pkcs7.Parse([]byte(signed))
	if err != nil {
		t.Fatalf("the profile is not signed: %v", err)
	}
	if err := p7.Verify(); err != nil {
		t.Fatalf("signature: %v", err)
	}
	return int64(r.body["id"].(float64)), string(p7.Content)
}

// scope is an app password's scope as stored.
func (p *profileMail) scope(t *testing.T, id int64) string {
	t.Helper()
	var s string
	if err := p.e.app.Pool.QueryRow(context.Background(), "SELECT scope FROM app_passwords WHERE id = $1", id).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

// devicePasswords is the mailboxes with a password of their own made on
// the mail server for the profile (mail_device_passwords).
func (p *profileMail) devicePasswords(t *testing.T, id int64) []string {
	t.Helper()
	rows, err := p.e.app.Pool.Query(context.Background(), "SELECT address FROM mail_device_passwords WHERE app_password_id = $1 ORDER BY id", id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			t.Fatal(err)
		}
		out = append(out, a)
	}
	return out
}

// jmapStatus signs in to Hearth Mail's JMAP session with a password.
func (p *profileMail) jmapStatus(t *testing.T, login, secret string) int {
	t.Helper()
	req, _ := http.NewRequest("GET", strings.TrimRight(p.jmapURL, "/")+"/.well-known/jmap", nil)
	req.SetBasicAuth(login, secret)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

// hearthSays is this Hearth's own answer to Hearth Mail's sign-in
// question (POST /internal/mail/auth), asked directly: what the mail
// server is told whenever it does not remember a yes.
func (p *profileMail) hearthSays(t *testing.T, login, secret string) int {
	t.Helper()
	raw, _ := json.Marshal(map[string]string{"login": login, "secret": secret, "protocol": "activesync", "remoteIp": "192.0.2.7"})
	req := httptest.NewRequest("POST", "/internal/mail/auth", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+p.key)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	p.channel.ServeHTTP(rec, req)
	return rec.Code
}

// easPassword is the password of the profile's Exchange account for an
// address; empty when the profile has none.
func easPassword(profile, address string) string {
	parts := strings.Split(profile, "<key>EmailAddress</key>")
	for _, part := range parts[1:] {
		if between(part, "", "</string>") == address {
			return between(part, "<key>Password</key>", "</string>")
		}
	}
	return ""
}

// easEnabled says whether the profile's Exchange account for an address
// has the switch key (EnableCalendars, ...) on.
func easEnabled(profile, address, key string) bool {
	for _, part := range strings.Split(profile, "<key>EmailAddress</key>")[1:] {
		if between(part, "", "</string>") == address {
			account, _, _ := strings.Cut(part, "</dict>")
			return regexp.MustCompile(`<key>` + key + `</key>\s*<true/>`).MatchString(account)
		}
	}
	return false
}

// pimSwitches are the Exchange account's switches for what the bridge
// carries besides mail.
var pimSwitches = []string{"EnableCalendars", "EnableContacts", "EnableReminders"}

// oneAccountOrDAV checks the profile against the one rule of
// docs/mail-integration.md, section 7.5: the mailbox on the profile's
// Hearth password (hearth, or "" for none) carries calendars, contacts and
// reminders and the profile has no CardDAV or CalDAV account; with none,
// the two DAV accounts stay. Every other Exchange account is mail only,
// and notes are off everywhere.
func oneAccountOrDAV(t *testing.T, profile, hearth string, addresses ...string) {
	t.Helper()
	for _, kind := range []string{"com.apple.carddav.account", "com.apple.caldav.account"} {
		if has := strings.Contains(profile, kind); has != (hearth == "") {
			t.Errorf("%s in the profile: %v; the mailbox on the Hearth password: %q", kind, has, hearth)
		}
	}
	for _, address := range addresses {
		for _, key := range pimSwitches {
			if on := easEnabled(profile, address, key); on != (address == hearth) {
				t.Errorf("%s's Exchange account has %s %v; the mailbox on the Hearth password: %q", address, key, on, hearth)
			}
		}
		if easEnabled(profile, address, "EnableNotes") {
			t.Errorf("%s's Exchange account has notes on", address)
		}
	}
}

// mailboxPasswords downloads a profile with both mailboxes and returns
// its app password's id, the profile, and the CardDAV (empty when the
// profile has no DAV accounts), native and other mailbox's passwords in
// it.
func (p *profileMail) mailboxPasswords(t *testing.T, device string) (apID int64, body, dav, native, other string) {
	t.Helper()
	apID, body = p.download(t, device, p.nativeID, p.otherID)
	for _, want := range []string{"com.apple.eas.account", "<string>" + p.native + "</string>", "<string>" + p.other + "</string>"} {
		if !strings.Contains(body, want) {
			t.Errorf("profile lacks %q", want)
		}
	}
	dav = between(body, "<key>CardDAVPassword</key>", "</string>")
	native, other = easPassword(body, p.native), easPassword(body, p.other)
	if native == "" || other == "" {
		t.Fatalf("passwords in the profile: native %q, other %q", native, other)
	}
	return apID, body, dav, native, other
}

// revoke revokes a profile's app password from the app, then runs the
// sweep that revokes its mailbox passwords on the mail server.
func (p *profileMail) revoke(t *testing.T, apID int64) {
	t.Helper()
	must(t, p.app.do("DELETE", "/api/v1/native/dav-accounts/"+itoa(apID), nil), 204)
	if err := p.e.app.MailProv.SweepDevicePasswords(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// TestDavProfileMail, the rule's "no" side on any Hearth Mail: with the
// channel configured but the domain not checked with Hearth only (the
// switch off, or a server without it), every mailbox, the native one
// included, carries a password of its own made on the mail server, and
// the profile's password stays Files and DAV. Each signs in, a mailbox
// not offered is refused, and revoking the profile's password revokes
// both on the mail server.
//
// Needs a Hearth Mail build (MAIL_TEST_HEARTH_MAIL): with the channel
// configured, Hearth connects the native mailbox in Nora's web Mail with
// a Mail app password of its own that the mail server checks by asking
// Hearth over the channel (internal/mailprov webaccess.go,
// connectMailbox). A server without the channel (upstream Inbuxa, GitHub's
// runs) holds no such password and refuses it ("400 wrong_secret") before
// anything here is reached. On a machine whose firewall keeps containers
// from the Docker bridge (the test machine, AGENTS.md) Hearth Mail cannot ask
// Hearth, and it fails there ("JMAP session answered HTTP 503"): the
// firewall's, not the code's.
func TestDavProfileMail(t *testing.T) {
	ownPasswords(t)
	if os.Getenv("MAIL_TEST_HEARTH_MAIL") == "" {
		t.Skip("MAIL_TEST_HEARTH_MAIL not set: with the channel configured the new mailbox is connected with a Hearth app password the mail server checks over the channel, which needs a Hearth Mail build (scripts/test.sh with the default image, scripts/mail-image)")
	}
	p := newProfileMail(t, true)

	// A mailbox that is not offered is refused.
	must(t, p.app.do("POST", "/api/v1/native/dav-profile", map[string]any{"device": "iPhone", "mailboxes": []float64{p.nativeID + 1000}}), 422)

	apID, body, dav, native, other := p.mailboxPasswords(t, "iPhone")
	if got := p.scope(t, apID); got != "dav" {
		t.Errorf("the profile's app password has scope %q, want dav", got)
	}
	// Neither mailbox is on the Hearth password, so the bridge could not
	// open Hearth's DAV with either: the DAV accounts stay and both
	// Exchange accounts are mail only, the native one too.
	oneAccountOrDAV(t, body, "", p.native, p.other)
	if dav == "" || native == dav || other == dav {
		t.Errorf("a mailbox carries the profile's Hearth password though its domain is not checked with Hearth")
	}
	if got := p.devicePasswords(t, apID); len(got) != 2 || got[0] != p.native || got[1] != p.other {
		t.Errorf("passwords made on the mail server: %v, want both mailboxes'", got)
	}
	for _, box := range []struct{ login, secret string }{{p.native, native}, {p.other, other}} {
		if code := p.jmapStatus(t, box.login, box.secret); code != 200 {
			t.Fatalf("%s with its own password: %d", box.login, code)
		}
	}

	p.revoke(t, apID)
	for _, box := range []struct{ login, secret string }{{p.native, native}, {p.other, other}} {
		if code := p.jmapStatus(t, box.login, box.secret); code != 401 {
			t.Errorf("after the revoke %s still answers %d", box.login, code)
		}
	}
	var left int
	if err := p.e.app.Pool.QueryRow(context.Background(), "SELECT count(*) FROM mail_device_passwords").Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d rows left (%v)", left, err)
	}

	// From web Settings: the same mailboxes offered ticked, the same
	// signed profile with both Exchange accounts, and the same end when
	// App passwords revokes it.
	r := must(t, p.web.do("GET", "/api/v1/me/dav-profile/mailboxes", nil), 200)
	if boxes := r.body["mailboxes"].([]any); len(boxes) != 2 || boxes[0].(map[string]any)["chosen"] != true || boxes[1].(map[string]any)["chosen"] != true {
		t.Fatalf("offered on the web: %s", r.raw)
	}
	r = must(t, p.web.do("POST", "/api/v1/me/dav-profile", map[string]any{"device": "iPhone", "mailboxes": []float64{p.nativeID, p.otherID}}), 201)
	webID := int64(r.body["id"].(float64))
	res, signed := profileGet(t, r.body["url"].(string))
	if res.StatusCode != 200 {
		t.Fatalf("web download: %d %s", res.StatusCode, signed)
	}
	p7, err := pkcs7.Parse([]byte(signed))
	if err != nil || p7.Verify() != nil {
		t.Fatalf("the web profile is not signed: %v", err)
	}
	native, other = easPassword(string(p7.Content), p.native), easPassword(string(p7.Content), p.other)
	for _, box := range []struct{ login, secret string }{{p.native, native}, {p.other, other}} {
		if code := p.jmapStatus(t, box.login, box.secret); code != 200 {
			t.Fatalf("%s from the web profile: %d", box.login, code)
		}
	}
	must(t, p.web.do("DELETE", "/api/v1/me/app-passwords/"+itoa(webID), nil), 204)
	if err := p.e.app.MailProv.SweepDevicePasswords(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, box := range []struct{ login, secret string }{{p.native, native}, {p.other, other}} {
		if code := p.jmapStatus(t, box.login, box.secret); code != 401 {
			t.Errorf("after the web revoke %s still answers %d", box.login, code)
		}
	}
}

// TestDavProfileMailHearthChecked, the rule's "yes" side: with the
// channel configured and the domain checked with Hearth only, another
// mailbox of that domain is not offered, and the native
// mailbox's Exchange account carries the profile's own Hearth app
// password, made with the Mail scope; Hearth Mail asks Hearth about it
// and ActiveSync signs in; the other mailbox keeps a password of its own;
// revoking the profile's password ends both (a profile revoked before its
// first sign-in is refused by the mail server; Hearth refuses the used
// one's next check at once, and Hearth Mail's five-minute memory of a yes
// is TestMailAppPasswordEndToEnd's proof, not repeated here). A profile
// without the native mailbox keeps a Files and DAV password.
//
// Needs a Hearth Mail build (MAIL_TEST_HEARTH_MAIL, set by scripts/test.sh
// for the default image), as TestMailAppPasswordEndToEnd does.
func TestDavProfileMailHearthChecked(t *testing.T) {
	ownPasswords(t)
	if os.Getenv("MAIL_TEST_HEARTH_MAIL") == "" {
		t.Skip("MAIL_TEST_HEARTH_MAIL not set: the hearthAuthOnly switch and sign-in with Hearth app passwords need a Hearth Mail build (scripts/test.sh with the default image, scripts/mail-image)")
	}
	p := newProfileMail(t, true)
	// A shared mailbox on Nora's (soon Hearth-checked) domain, linked in
	// web Mail with its own password while that still works.
	const sharedPassword = "a shared mailbox password"
	if _, err := p.admin.Create(context.Background(), mailprov.Account{Name: "office", DomainID: p.domainID, Password: sharedPassword, Description: "Office", ExternalID: "test:office"}); err != nil {
		t.Fatal(err)
	}
	must(t, p.web.do("POST", "/api/v1/mail/accounts", map[string]string{"address": p.jmapURL, "username": "office@" + p.domain, "secret": sharedPassword, "auth": "password"}), 201)
	p.hearthAuthOnly(t, true)

	// On the Hearth-checked domain only the native mailbox is offered: the
	// shared one is used with its own account's Mail app password, and the
	// management key may not make one for it there. The other domain's
	// mailbox is still offered.
	r := must(t, p.app.do("GET", "/api/v1/native/dav-profile/mailboxes", nil), 200)
	var offered []string
	for _, b := range r.body["mailboxes"].([]any) {
		offered = append(offered, b.(map[string]any)["address"].(string))
	}
	if slices.Contains(offered, "office@"+p.domain) || !slices.Contains(offered, p.native) || !slices.Contains(offered, p.other) {
		t.Errorf("offered on a Hearth-checked domain: %v, want %s and %s only", offered, p.native, p.other)
	}

	apID, body, _, native, other := p.mailboxPasswords(t, "iPhone")
	if got := p.scope(t, apID); got != "mail" {
		t.Errorf("the profile's app password has scope %q, want mail", got)
	}
	// The native mailbox is on the Hearth password: its Exchange account
	// carries calendars, contacts and reminders, and the profile has no
	// CardDAV or CalDAV account; the other mailbox stays mail only.
	oneAccountOrDAV(t, body, p.native, p.native, p.other)
	// That password is the profile's own Hearth one: it opens Hearth's
	// CalDAV and CardDAV, as the bridge will with it (the end to end is
	// TestPhoneExchangeAccountEndToEnd); the other mailbox's does not.
	dav := native
	if other == dav {
		t.Errorf("the other mailbox carries the Hearth app password, which Hearth refuses for it")
	}
	if got := p.devicePasswords(t, apID); len(got) != 1 || got[0] != p.other {
		t.Errorf("passwords made on the mail server: %v, want the other mailbox's only", got)
	}
	if code, _ := davCall(t, "PROPFIND", p.e.base+"/remote.php/dav/", "nora", dav, davPropfind, map[string]string{"Depth": "0"}); code != 207 {
		t.Errorf("CardDAV and CalDAV with the native mailbox's (the profile's) password: %d", code)
	}
	if code, _ := davCall(t, "PROPFIND", p.e.base+"/remote.php/dav/", "nora", other, davPropfind, map[string]string{"Depth": "0"}); code != 401 {
		t.Errorf("CardDAV and CalDAV with the other mailbox's password: %d, want 401", code)
	}
	if code := p.activeSync(t, p.native, native); code != 200 {
		t.Fatalf("ActiveSync for the native mailbox with the profile's Hearth password: %d", code)
	}
	// It was Hearth that said yes: the mail server does not hold the
	// password (a mailbox password made on the side would never be asked).
	if !p.hearthAnswered(p.native, "activesync", 200) {
		t.Fatalf("the native mailbox signed in, but Hearth was never asked about it (asked: %v)", p.asked)
	}
	if code := p.activeSync(t, p.other, other); code != 200 {
		t.Fatalf("ActiveSync for the other mailbox with its own password: %d", code)
	}

	p.revoke(t, apID)
	if code := p.hearthSays(t, p.native, native); code != 401 {
		t.Errorf("after the revoke Hearth answers %d for the native mailbox", code)
	}
	if code := p.activeSync(t, p.other, other); code != 401 {
		t.Errorf("after the revoke the other mailbox's password still answers %d", code)
	}

	// A second profile, revoked before any sign-in: both its accounts are
	// refused by the mail server.
	apID, _, _, native, other = p.mailboxPasswords(t, "iPad")
	p.revoke(t, apID)
	if code := p.activeSync(t, p.native, native); code != 401 {
		t.Errorf("ActiveSync for the native mailbox with a revoked profile's password: %d", code)
	}
	if code := p.activeSync(t, p.other, other); code != 401 {
		t.Errorf("ActiveSync for the other mailbox after the revoke: %d", code)
	}

	// Without the native mailbox the profile's password stays Files and DAV.
	apID, body = p.download(t, "Mac", p.otherID)
	if got := p.scope(t, apID); got != "dav" {
		t.Errorf("a profile with another mailbox only: scope %q, want dav", got)
	}
	if easPassword(body, p.native) != "" || easPassword(body, p.other) == "" {
		t.Errorf("a profile with another mailbox only carries the wrong accounts")
	}
	oneAccountOrDAV(t, body, "", p.other)
}

// TestDavProfileMailNoChannel, the rule's "no" side for a Hearth without
// its mail channel while Hearth Mail checks the domain with Hearth only (a
// setup in which nobody's Hearth password can sign in): the profile's
// password stays Files and DAV, never Mail, so the native mailbox would
// need a password of its own, which Hearth Mail does not let the
// management key make on a Hearth-checked domain ("not an owner"). The
// download is refused (the expired page) instead of handing out an
// account that cannot sign in, and nothing is left on the mail server.
// Needs a Hearth Mail build (MAIL_TEST_HEARTH_MAIL).
func TestDavProfileMailNoChannel(t *testing.T) {
	ownPasswords(t)
	if os.Getenv("MAIL_TEST_HEARTH_MAIL") == "" {
		t.Skip("MAIL_TEST_HEARTH_MAIL not set: the hearthAuthOnly switch and sign-in with Hearth app passwords need a Hearth Mail build (scripts/test.sh with the default image, scripts/mail-image)")
	}
	p := newProfileMail(t, false)
	p.hearthAuthOnly(t, true)

	r := must(t, p.app.do("POST", "/api/v1/native/dav-profile", map[string]any{"device": "iPhone", "mailboxes": []float64{p.nativeID}}), 201)
	apID := int64(r.body["id"].(float64))
	if got := p.scope(t, apID); got != "dav" {
		t.Errorf("the profile's app password has scope %q, want dav", got)
	}
	if res, body := profileGet(t, r.body["url"].(string)); res.StatusCode != 404 || !strings.Contains(body, "This link has expired") {
		t.Errorf("download: %d, want the expired page", res.StatusCode)
	}
	if got := p.devicePasswords(t, apID); len(got) != 0 {
		t.Errorf("passwords made on the mail server: %d, want none", len(got))
	}
	if got := p.app.do("GET", "/api/v1/native/dav-accounts/"+itoa(apID), nil).status; got != 404 {
		t.Errorf("unused profile remained after refusal: %d, want 404", got)
	}
}

// activeSync signs in to Hearth Mail's ActiveSync (OPTIONS) with a
// password, as the phone's Mail app does first.
func (p *profileMail) activeSync(t *testing.T, login, secret string) int {
	t.Helper()
	req, _ := http.NewRequest("OPTIONS", strings.TrimRight(p.jmapURL, "/")+"/Microsoft-Server-ActiveSync", nil)
	req.SetBasicAuth(login, secret)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("ActiveSync: %v", err)
	}
	res.Body.Close()
	return res.StatusCode
}
