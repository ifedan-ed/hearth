package httpapi_test

import (
	"encoding/base64"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jcmturner/gokrb5/v8/gssapi"

	"hearth/internal/audit"
	"hearth/internal/auth/totp"
	"hearth/internal/kerberos/kdctest"
	"hearth/internal/kerberos/krbtest"
)

// negotiate is a request with a Negotiate header ("" for none), as the
// browser sends it to the sign-in route.
func negotiate(c *client, path, header string) resp {
	c.e.t.Helper()
	if header != "" {
		c.extra = http.Header{"Authorization": {header}}
	}
	return c.do("POST", path, nil)
}

// kerberosSetup saves Kerberos sign-in as the admin, from the defaults
// and the realm's keytab, with changes.
func kerberosSetup(admin *client, r *krbtest.Realm, keytab []byte, change map[string]any) resp {
	body := map[string]any{"enabled": true, "realm": r.Name, "spn": r.SPN(), "mapping": "username", "unknown": "refuse",
		"strong": false, "silent": false, "keytab": base64.StdEncoding.EncodeToString(keytab)}
	for k, v := range change {
		body[k] = v
	}
	return admin.do("PUT", "/api/v1/admin/kerberos", body)
}

// TestKerberosAdmin: Administration, Sign-in, Kerberos. Off by default
// and its route then answers 404; a save checks the realm, the service
// principal and the keytab (it must hold the principal before Kerberos
// is switched on); the keytab is shown by its keys' principals, never
// their values, and kept when a save sends none; members cannot see or
// change any of it. The signed-out page offers the button once it is on.
func TestKerberosAdmin(t *testing.T) {
	e := newEnv(t)
	e.user("root", true, "user")
	e.user("mia", false, "user")
	admin := e.client()
	must(t, admin.signin("root", pw), 200)
	r := krbtest.New(t, "CORP.EXAMPLE", "localhost")

	got := must(t, admin.do("GET", "/api/v1/admin/kerberos", nil), 200)
	set := got.body["settings"].(map[string]any)
	if set["enabled"] != false || set["mapping"] != "username" || set["unknown"] != "refuse" || set["hasKeytab"] != false {
		t.Fatalf("defaults: %s", got.raw)
	}
	if r := negotiate(e.client(), "/api/v1/auth/kerberos", ""); r.status != 404 || r.code() != "kerberos_off" {
		t.Fatalf("off: %d %s", r.status, r.raw)
	}
	if strings.Contains(get(t, e.base+"/"), `"kerberos":true`) {
		t.Fatal("the signed-out page offers Kerberos while it is off")
	}

	other := krbtest.New(t, "CORP.EXAMPLE", "other.example")
	for _, tc := range []struct {
		change map[string]any
		code   string
	}{
		{map[string]any{"realm": "CORP EXAMPLE"}, "realm"},
		{map[string]any{"spn": "HTTP/localhost"}, "spn"},
		{map[string]any{"spn": "HTTP/localhost@OTHER.EXAMPLE"}, "spn"},
		{map[string]any{"keytab": base64.StdEncoding.EncodeToString([]byte("not a keytab"))}, "keytab"},
		{map[string]any{"keytab": "%%%"}, "keytab"},
		{map[string]any{"keytab": base64.StdEncoding.EncodeToString(other.Keytab(t))}, "keytab"},
		{map[string]any{"keytab": ""}, "keytab"},
		{map[string]any{"mapping": "email", "unknown": "create"}, "unknown"},
	} {
		if r := kerberosSetup(admin, r, r.Keytab(t), tc.change); r.status != 422 || r.code() != tc.code {
			t.Fatalf("%v: %d %s", tc.change, r.status, r.raw)
		}
	}
	// Off, a keytab that does not hold the principal is kept (the admin
	// may upload first and fix the principal after), and shown so.
	saved := must(t, kerberosSetup(admin, r, other.Keytab(t), map[string]any{"enabled": false}), 200)
	if st := saved.body["status"].(map[string]any); st["loads"] != true || st["holdsSpn"] != false || st["problem"] == "" {
		t.Fatalf("status: %s", saved.raw)
	}

	saved = must(t, kerberosSetup(admin, r, r.Keytab(t), nil), 200)
	st := saved.body["status"].(map[string]any)
	keys := st["keys"].([]any)
	if st["loads"] != true || st["holdsSpn"] != true || len(keys) != 2 || keys[0].(map[string]any)["principal"] != "HTTP/localhost@CORP.EXAMPLE" {
		t.Fatalf("status: %s", saved.raw)
	}
	if strings.Contains(string(saved.raw), base64.StdEncoding.EncodeToString(r.Keytab(t))) {
		t.Fatal("the keytab came back")
	}
	// Saving again without a keytab keeps the one stored.
	must(t, admin.do("PUT", "/api/v1/admin/kerberos", map[string]any{"enabled": true, "realm": r.Name, "spn": r.SPN(), "mapping": "username",
		"unknown": "refuse", "strong": false, "silent": true}), 200)
	if !hasAudit(t, e, audit.KerberosChanged) {
		t.Fatal("no audit entry")
	}
	if page := get(t, e.base+"/"); !strings.Contains(page, `"kerberos":true,"kerberosSilent":true`) {
		t.Fatalf("the signed-out page does not offer Kerberos: %s", regexp.MustCompile(`"ways":\{[^}]*\}`).FindString(page))
	}
	// Clearing the keytab while on is refused; off, it goes.
	if r := admin.do("PUT", "/api/v1/admin/kerberos", map[string]any{"enabled": true, "realm": r.Name, "spn": r.SPN(), "mapping": "username",
		"unknown": "refuse", "clearKeytab": true}); r.status != 422 {
		t.Fatalf("cleared while on: %s", r.raw)
	}

	member := e.client()
	must(t, member.signin("mia", pw), 200)
	must(t, member.do("GET", "/api/v1/admin/kerberos", nil), 403)
	must(t, kerberosSetup(member, r, r.Keytab(t), nil), 403)
}

// TestKerberosSignIn: the exchange as browsers make it. No token: 401
// with "WWW-Authenticate: Negotiate". A good token: signed in exactly as
// with a password (the cookie, the Boot), with the AP-REP the client
// checks. The same token again is a replay; a clock off, an expired
// ticket, NTLM, another realm, a principal with no account and a disabled
// account each get their own refusal, and none of those that are not a
// forgery cost a try.
func TestKerberosSignIn(t *testing.T) {
	e := newEnv(t)
	e.user("root", true, "user")
	e.user("alice", false, "user")
	admin := e.client()
	must(t, admin.signin("root", pw), 200)
	r := krbtest.New(t, "CORP.EXAMPLE", "localhost")
	must(t, kerberosSetup(admin, r, r.Keytab(t), nil), 200)
	must(t, kerberosLink(t, admin, "alice", "alice@CORP.EXAMPLE"), 200)

	b := e.client()
	first := negotiate(b, "/api/v1/auth/kerberos", "")
	if first.status != 401 || first.header.Get("WWW-Authenticate") != "Negotiate" || first.code() != "kerberos_negotiate" {
		t.Fatalf("challenge: %d %v %s", first.status, first.header, first.raw)
	}
	tok := r.Token(t, krbtest.Ticket{Client: "Alice", Legacy: true})
	ok := must(t, negotiate(b, "/api/v1/auth/kerberos", tok.Header()), 200)
	if ok.body["signedIn"] != true || ok.body["kerberos"] != true || ok.header.Get("Set-Cookie") == "" {
		t.Fatalf("not signed in: %s", ok.raw)
	}
	reply, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(ok.header.Get("WWW-Authenticate"), "Negotiate "))
	if err != nil {
		t.Fatal(err)
	}
	krbtest.CheckReply(t, reply, tok, false, gssapi.OIDMSLegacyKRB5.OID())
	me := must(t, b.do("GET", "/api/v1/auth/me", nil), 200)
	if me.body["user"].(map[string]any)["username"] != "alice" {
		t.Fatalf("signed in as: %s", me.raw)
	}
	// The same token again, from anywhere: a replay.
	if r := negotiate(e.client(), "/api/v1/auth/kerberos", tok.Header()); r.status != 403 || r.code() != "kerberos_refused" {
		t.Fatalf("replay: %d %s", r.status, r.raw)
	}

	// Each refusal many times: none of these is somebody guessing, so none
	// closes the network (the harness allows 30 wrong tries). A token is
	// made afresh each time: a good one sent twice is a replay.
	token := func(o krbtest.Ticket) func() string { return func() string { return r.Token(t, o).Header() } }
	stale := r.Rekeyed(t)
	for _, tc := range []struct {
		name   string
		header func() string
		code   string
	}{
		{"clock", token(krbtest.Ticket{Client: "alice", Skew: 10 * time.Minute}), "kerberos_clock"},
		{"expired", token(krbtest.Ticket{Client: "alice", Expired: true}), "kerberos_expired"},
		{"ntlm", func() string { return "Negotiate " + base64.StdEncoding.EncodeToString(krbtest.NTLM(t)) }, "kerberos_ntlm"},
		{"realm", token(krbtest.Ticket{Client: "alice", ClientRealm: "TRUSTED.EXAMPLE"}), "kerberos_realm"},
		{"instance principal", token(krbtest.Ticket{Client: "alice/admin"}), "kerberos_realm"},
		{"stale keytab", func() string { return stale.Token(t, krbtest.Ticket{Client: "alice"}).Header() }, "kerberos_key"},
		{"no account", token(krbtest.Ticket{Client: "nobody"}), "kerberos_no_account"},
	} {
		for range 12 {
			if got := negotiate(e.client(), "/api/v1/auth/kerberos", tc.header()); got.status != 403 || got.code() != tc.code {
				t.Fatalf("%s: %d %s", tc.name, got.status, got.raw)
			}
		}
	}
	must(t, negotiate(e.client(), "/api/v1/auth/kerberos", r.Token(t, krbtest.Ticket{Client: "alice"}).Header()), 200)

	// Forgeries are counted against the network, as passkeys are: the
	// network closes, and Kerberos with it.
	var last resp
	for range 40 {
		if last = negotiate(e.client(), "/api/v1/auth/kerberos", "Negotiate "+base64.StdEncoding.EncodeToString([]byte("forged token"))); last.status == 429 {
			break
		}
		if last.status != 403 || last.code() != "kerberos_refused" {
			t.Fatalf("forgery: %d %s", last.status, last.raw)
		}
	}
	if last.status != 429 {
		t.Fatal("forgeries never held back")
	}
}

// TestKerberosAccounts: how a principal finds its account and what one
// without an account gets. By its link (TestKerberosNeedsLink), or by the
// whole address at the realm's mail domain; guests and disabled
// accounts are never signed in; a new account is made only when the
// admins chose so and creating accounts is Open, named exactly as the
// principal and with no password.
func TestKerberosAccounts(t *testing.T) {
	e := newEnv(t)
	e.user("root", true, "user")
	e.user("carol", false, "user")
	e.setProfile("carol", "Carol", "c.smith@corp.example")
	e.user("dup1", false, "user")
	e.setProfile("dup1", "", "dup@one.example")
	e.user("dup2", false, "user")
	e.setProfile("dup2", "", "dup@two.example")
	e.user("gina", false, "guest")
	dave := e.user("dave", false, "user")
	admin := e.client()
	must(t, admin.signin("root", pw), 200)
	r := krbtest.New(t, "CORP.EXAMPLE", "localhost")
	try := func(name string) resp {
		return negotiate(e.client(), "/api/v1/auth/kerberos", r.Token(t, krbtest.Ticket{Client: name}).Header())
	}

	must(t, kerberosSetup(admin, r, r.Keytab(t), nil), 200)
	must(t, kerberosLink(t, admin, "dave", "dave@CORP.EXAMPLE"), 200)
	if got := try("gina"); got.status != 403 || got.code() != "kerberos_no_account" {
		t.Fatalf("guest: %s", got.raw)
	}
	must(t, admin.do("PATCH", "/api/v1/admin/users/"+itoa(dave.ID), map[string]any{"disabled": true}), 200)
	if got := try("dave"); got.status != 403 || got.code() != "account_disabled" {
		t.Fatalf("disabled: %s", got.raw)
	}

	must(t, kerberosSetup(admin, r, r.Keytab(t), map[string]any{"mapping": "email", "mailDomain": "corp.example"}), 200)
	ok := must(t, try("C.Smith"), 200)
	if ok.body["user"].(map[string]any)["username"] != "carol" {
		t.Fatalf("by address: %s", ok.raw)
	}
	if got := try("dup"); got.status != 403 || got.code() != "kerberos_no_account" {
		t.Fatalf("addresses at other domains: %s", got.raw)
	}
	if got := try("carol"); got.status != 403 {
		t.Fatalf("the username is not the mapping now: %s", got.raw)
	}

	// Making accounts: chosen, but creating accounts is Off.
	must(t, kerberosSetup(admin, r, r.Keytab(t), map[string]any{"unknown": "create"}), 200)
	if got := try("erin"); got.status != 403 || got.code() != "kerberos_no_account" {
		t.Fatalf("made while sign-up is off: %s", got.raw)
	}
	must(t, admin.do("PUT", "/api/v1/admin/signin-settings", map[string]any{"emailCodes": true, "signup": "open", "signupDomains": []string{}}), 200)
	made := must(t, try("Erin"), 200)
	u := made.body["user"].(map[string]any)
	if u["username"] != "erin" || u["noPassword"] != true {
		t.Fatalf("made: %s", made.raw)
	}
	again := must(t, try("erin"), 200)
	if again.body["user"].(map[string]any)["id"] != u["id"] {
		t.Fatal("a second sign-in made another account")
	}
	// A name the username rule cannot hold as it is gets no account.
	if got := try("-weird"); got.status != 403 || got.code() != "kerberos_no_account" {
		t.Fatalf("unfit name: %s", got.raw)
	}
}

// TestKerberosSecondStep: a ticket stands for the password. An account
// with an authenticator app still gets its second step, and the session
// counts as two-factor only after it; with Kerberos marked strong the
// ticket alone signs in. A Kerberos session confirms security changes
// with a fresh ticket of its own account, never another's.
func TestKerberosSecondStep(t *testing.T) {
	e := newEnv(t)
	e.user("root", true, "user")
	e.user("fay", false, "user")
	e.user("gus", false, "user")
	admin := e.client()
	must(t, admin.signin("root", pw), 200)
	r := krbtest.New(t, "CORP.EXAMPLE", "localhost")
	must(t, kerberosSetup(admin, r, r.Keytab(t), nil), 200)
	must(t, kerberosLink(t, admin, "fay", "fay@CORP.EXAMPLE"), 200)
	must(t, kerberosLink(t, admin, "gus", "gus@CORP.EXAMPLE"), 200)

	f := e.client()
	must(t, f.signin("fay", pw), 200)
	setup := must(t, f.do("POST", "/api/v1/me/totp/begin", nil), 200)
	secret := decodeSecret(t, setup.body["secret"].(string))
	must(t, f.do("POST", "/api/v1/me/totp/confirm", map[string]string{"code": totp.Code(secret, totp.Step(time.Now()))}), 200)

	b := e.client()
	pending := must(t, negotiate(b, "/api/v1/auth/kerberos", r.Token(t, krbtest.Ticket{Client: "fay"}).Header()), 200)
	if pending.body["signedIn"] != false || !strings.Contains(string(pending.raw), `"pending":["totp","backup_code"]`) {
		t.Fatalf("not pending: %s", pending.raw)
	}
	must(t, b.do("GET", "/api/v1/auth/me", nil), 401)
	// The code of the next step (the one above is used).
	next := totp.Code(secret, totp.Step(time.Now())+1)
	full := must(t, b.do("POST", "/api/v1/auth/signin/totp", map[string]string{"code": next}), 200)
	if full.body["signedIn"] != true {
		t.Fatalf("second step: %s", full.raw)
	}

	must(t, kerberosSetup(admin, r, r.Keytab(t), map[string]any{"strong": true}), 200)
	s := e.client()
	strong := must(t, negotiate(s, "/api/v1/auth/kerberos", r.Token(t, krbtest.Ticket{Client: "fay"}).Header()), 200)
	if strong.body["signedIn"] != true {
		t.Fatalf("strong: %s", strong.raw)
	}

	// Confirming with a ticket: the account's own, then another's.
	g := e.client()
	must(t, negotiate(g, "/api/v1/auth/kerberos", r.Token(t, krbtest.Ticket{Client: "gus"}).Header()), 200)
	if c := negotiate(g, "/api/v1/auth/confirm/kerberos", ""); c.status != 401 || c.header.Get("WWW-Authenticate") != "Negotiate" {
		t.Fatalf("confirm challenge: %d %s", c.status, c.raw)
	}
	if c := negotiate(g, "/api/v1/auth/confirm/kerberos", r.Token(t, krbtest.Ticket{Client: "fay"}).Header()); c.status != 403 || c.code() != "kerberos_other_account" {
		t.Fatalf("another's ticket: %d %s", c.status, c.raw)
	}
	conf := must(t, negotiate(g, "/api/v1/auth/confirm/kerberos", r.Token(t, krbtest.Ticket{Client: "gus"}).Header()), 200)
	if conf.body["confirmed"] != true {
		t.Fatalf("not confirmed: %s", conf.raw)
	}
	// A password session is never offered the Kerberos confirmation.
	p := e.client()
	if me := must(t, p.signin("gus", pw), 200); me.body["kerberos"] == true {
		t.Fatal("a password session offered Kerberos confirmation")
	}
}

// TestKerberosRealKDC is the end-to-end proof against MIT Kerberos (no
// code of Hearth's on the client side): a real KDC makes the realm, the
// user and Hearth's service principal and exports its keytab, the admin
// uploads it, and curl --negotiate on the "domain-joined computer" (kinit
// as the user) signs in; the session cookie that comes back opens
// /auth/me; and MIT's GSS-API library accepts Hearth's AP-REP (mutual
// authentication).
func TestKerberosRealKDC(t *testing.T) {
	e := newEnv(t)
	e.user("root", true, "user")
	e.user("alice", false, "user")
	kdc := kdctest.Start(t, "TEST.HEARTH", "localhost", kdctest.User{Name: "alice", Password: "alice-kerberos-password"})
	admin := e.client()
	must(t, admin.signin("root", pw), 200)
	saved := must(t, admin.do("PUT", "/api/v1/admin/kerberos", map[string]any{"enabled": true, "realm": "TEST.HEARTH", "spn": "HTTP/localhost@TEST.HEARTH",
		"mapping": "username", "unknown": "refuse", "strong": false, "silent": false, "keytab": base64.StdEncoding.EncodeToString(kdc.Keytab(t))}), 200)
	if st := saved.body["status"].(map[string]any); st["loads"] != true || st["holdsSpn"] != true {
		t.Fatalf("the KDC's keytab: %s", saved.raw)
	}
	must(t, kerberosLink(t, admin, "alice", "alice@TEST.HEARTH"), 200)

	// First the browser's view without a ticket (the challenge), then
	// curl --negotiate as a joined computer (curl sends its token at once
	// when Negotiate is the only way it is given), then MIT's GSS-API
	// library itself (mutual.py), which curl does not use to check the
	// answer's token: it completes the context only on a right AP-REP.
	out := string(kdc.Sh(t, `
echo alice-kerberos-password | kinit alice >/dev/null
echo "--- challenge"; curl -sS -X POST -D - -o /dev/null `+e.base+`/api/v1/auth/kerberos
curl -v -sS --negotiate -u : -X POST -c /srv/jar -D /srv/head -o /srv/body `+e.base+`/api/v1/auth/kerberos 2>/srv/curl
echo "--- head"; cat /srv/head
echo "--- body"; cat /srv/body; echo
echo "--- curl"; cat /srv/curl
echo "--- me"; curl -sS -b /srv/jar `+e.base+`/api/v1/auth/me; echo
echo "--- mutual"; mutual.py `+e.base+`/api/v1/auth/kerberos
`))
	t.Logf("the exchange:\n%s", out)
	if ch := section(out, "challenge"); !strings.Contains(ch, "HTTP/1.1 401") || !regexp.MustCompile(`(?mi)^www-authenticate: Negotiate\r?$`).MatchString(ch) {
		t.Fatalf("no challenge:\n%s", ch)
	}
	head := section(out, "head")
	if !regexp.MustCompile(`(?m)^HTTP/1.1 200`).MatchString(head) || !regexp.MustCompile(`(?mi)^www-authenticate: Negotiate \S+`).MatchString(head) ||
		!strings.Contains(strings.ToLower(head), "set-cookie: hearth=") {
		t.Fatalf("not signed in with a mutual token and a cookie:\n%s", head)
	}
	if body := section(out, "body"); !strings.Contains(body, `"signedIn":true`) || !strings.Contains(body, `"username":"alice"`) {
		t.Fatalf("not signed in: %s", body)
	}
	// MIT's GSS-API library accepted Hearth's AP-REP, and curl found
	// nothing wrong with the exchange.
	if m := section(out, "mutual"); !strings.Contains(m, "status: 200") || !strings.Contains(m, "mutual: ok") {
		t.Fatalf("MIT's client did not accept Hearth's mutual authentication:\n%s", m)
	}
	if c := section(out, "curl"); strings.Contains(c, "Authentication problem") || strings.Contains(c, "gss_") {
		t.Fatalf("curl refused the exchange:\n%s", c)
	}
	if me := section(out, "me"); !strings.Contains(me, `"username":"alice"`) {
		t.Fatalf("the session does not open /auth/me: %s", me)
	}
	if !hasAudit(t, e, audit.SigninOK) {
		t.Fatal("no sign-in in the audit log")
	}
}

// section is the part of the script's output after "--- name".
func section(out, name string) string {
	_, rest, _ := strings.Cut(out, "--- "+name+"\n")
	if i := strings.Index(rest, "\n--- "); i >= 0 {
		rest = rest[:i]
	}
	return rest
}
