package httpapi_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/mailconsole"
)

// consoleOrigin is the console's host in these tests. Nothing listens
// there: the tests play the reverse proxy, sending what it would to
// Hearth. The real proxy, console and mail server are in the browser test
// (no browser test since the console went, 2026-12-06).
const consoleOrigin = "https://mail-admin.example.org"

// consoleEnv is a Hearth with MAIL_CONSOLE_* set; pub checks what it
// signs.
func consoleEnv(t *testing.T, tweak ...func(*config.Config)) (*env, ed25519.PublicKey) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(consoleOrigin)
	return newEnv(t, append([]func(*config.Config){func(c *config.Config) {
		c.MailConsole = config.MailConsole{URL: u, Account: "admin@example.org", Key: priv}
	}}, tweak...)...), pub
}

// consoleAdmin is an admin signed in with the password, in a browser of
// its own; id is the account's.
func consoleAdmin(t *testing.T, e *env, name string) *client {
	t.Helper()
	e.user(name, true, "user")
	c := e.client()
	must(t, c.signin(name, pw), 200)
	return c
}

// navigate is a top-level GET as the browser makes it, with its cookies,
// not following the redirect.
func navigate(t *testing.T, c *client, path string) *http.Response {
	t.Helper()
	hc := *c.hc
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := hc.Get(c.e.base + path)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res
}

// forwardAuth is the proxy's forward_auth for a request to the console
// that carries the gate cookie (empty: none) and nothing of Hearth's.
func forwardAuth(t *testing.T, e *env, gate string) int {
	t.Helper()
	req, _ := http.NewRequest("GET", e.base+"/api/v1/admin/forward-auth", nil)
	req.Header.Set("X-Forwarded-Method", "GET")
	req.Header.Set("X-Forwarded-Uri", "/settings")
	if gate != "" {
		req.Header.Set("Cookie", "__Host-hearth-console="+gate)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

// enterGate opens the console as c: Administration's button (the open
// door's ticket), then the ticket handed back on the console's host (the
// enter door). It answers the gate cookie.
func enterGate(t *testing.T, c *client) string {
	t.Helper()
	opened := must(t, c.do("POST", "/api/v1/admin/mail-console/open", nil), 200)
	to, err := url.Parse(opened.body["url"].(string))
	if err != nil || to.Scheme+"://"+to.Host != consoleOrigin || to.Path != mailconsole.EnterPath || len(to.Query()) != 1 {
		t.Fatalf("open sent the browser to %s", opened.raw)
	}
	// The proxy passes /.hearth/enter on the console's host to Hearth's
	// enter door, query and all. The browser there carries nothing of
	// Hearth's.
	entered := navigate(t, c.e.client(), "/api/v1/mail-console/enter?"+to.RawQuery)
	if entered.StatusCode != http.StatusSeeOther || entered.Header.Get("Location") != "/" {
		t.Fatalf("enter: %d to %q", entered.StatusCode, entered.Header.Get("Location"))
	}
	for _, ck := range entered.Cookies() {
		if ck.Name == "__Host-hearth-console" {
			if !ck.Secure || !ck.HttpOnly || ck.Path != "/" || ck.Domain != "" || ck.SameSite != http.SameSiteLaxMode {
				t.Fatalf("gate cookie: %+v", ck)
			}
			// A ticket works once.
			if again := navigate(t, c.e.client(), "/api/v1/mail-console/enter?"+to.RawQuery); again.StatusCode != http.StatusUnauthorized {
				t.Fatalf("ticket used twice: %d", again.StatusCode)
			}
			return ck.Value
		}
	}
	t.Fatal("no gate cookie")
	return ""
}

// signInQuery is the console's authorization request as the mail server
// passes it on to Hearth.
func signInQuery(redirect string) string {
	return url.Values{"response_type": {"code"}, "client_id": {mailconsole.ClientID}, "redirect_uri": {redirect}, "state": {"st"},
		"code_challenge": {"E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"}, "code_challenge_method": {"S256"}, "prompt": {"login"}}.Encode()
}

const signInPath = "/api/v1/admin/mail-console/sign-in?"

// TestMailConsoleGate: the forward_auth gate lets through only a browser
// an admin opened the console in, asks the Hearth session again on every
// request, and says nothing more. The door asks for a fresh password
// confirmation; the gate, once open, does not ask again.
func TestMailConsoleGate(t *testing.T) {
	e, _ := consoleEnv(t, func(c *config.Config) { c.Sessions.Confirm = 3 * time.Second })
	admin := consoleAdmin(t, e, "root")

	// Nobody: no cookie, a made-up one, or anything but the cookie.
	if got := forwardAuth(t, e, ""); got != 401 {
		t.Fatalf("no gate: %d", got)
	}
	if got := forwardAuth(t, e, strings.Repeat("x", 43)); got != 401 {
		t.Fatalf("a made-up gate: %d", got)
	}
	// Hearth's own session cookie does not open the console's gate.
	if r := admin.do("GET", "/api/v1/admin/forward-auth", nil); r.status != 401 {
		t.Fatalf("Hearth's cookie at the gate: %d", r.status)
	}

	gate := enterGate(t, admin)
	if got := forwardAuth(t, e, gate); got != 204 {
		t.Fatalf("admin through the gate: %d", got)
	}
	var n int
	if err := e.app.Pool.QueryRow(t.Context(), "SELECT count(*) FROM audit_log WHERE action = $1", audit.MailConsoleOpened).Scan(&n); err != nil || n != 1 {
		t.Fatalf("opening not audited: %d %v", n, err)
	}
	// An Authorization header is refused, whatever the cookie.
	req, _ := http.NewRequest("GET", e.base+"/api/v1/admin/forward-auth", nil)
	req.Header.Set("Cookie", "__Host-hearth-console="+gate)
	req.Header.Set("Authorization", "Basic cm9vdDp4")
	if res, err := http.DefaultClient.Do(req); err != nil || res.StatusCode != 403 {
		t.Fatalf("with Authorization: %v %v", res, err)
	}

	// The confirmation grows old: the door asks for the password again,
	// the open gate stays open.
	time.Sleep(3200 * time.Millisecond)
	if r := admin.do("POST", "/api/v1/admin/mail-console/open", nil); r.code() != "confirm_required" {
		t.Fatalf("open with an old confirmation: %s", r.raw)
	}
	if got := forwardAuth(t, e, gate); got != 204 {
		t.Fatalf("an open gate with an old confirmation: %d", got)
	}

	// No longer an admin: refused at once.
	if _, err := e.app.Pool.Exec(t.Context(), "UPDATE users SET is_admin = false WHERE username = 'root'"); err != nil {
		t.Fatal(err)
	}
	if got := forwardAuth(t, e, gate); got != 403 {
		t.Fatalf("no longer an admin: %d", got)
	}
	if _, err := e.app.Pool.Exec(t.Context(), "UPDATE users SET is_admin = true WHERE username = 'root'"); err != nil {
		t.Fatal(err)
	}
	if got := forwardAuth(t, e, gate); got != 204 {
		t.Fatalf("an admin again: %d", got)
	}

	// Signed out of Hearth: the gate shuts for good, and signing in
	// again does not bring the old cookie back.
	must(t, admin.do("POST", "/api/v1/auth/signout", nil), 204)
	if got := forwardAuth(t, e, gate); got != 401 {
		t.Fatalf("after signing out: %d", got)
	}
	must(t, admin.signin("root", pw), 200)
	if got := forwardAuth(t, e, gate); got != 401 {
		t.Fatalf("the old gate after a new sign-in: %d", got)
	}
}

// TestMailConsoleRefusals: a member and a signed-out browser are refused
// at every door, an admin's app session too, and nothing changes by GET.
func TestMailConsoleRefusals(t *testing.T) {
	e, _ := consoleEnv(t)
	memberUser := e.user("member", false, "user")
	member := e.client()
	must(t, member.signin("member", pw), 200)

	signIn := signInPath + signInQuery(consoleOrigin+mailconsole.CallbackPath)
	if r := member.do("POST", "/api/v1/admin/mail-console/open", nil); r.status != 403 {
		t.Fatalf("a member opening: %s", r.raw)
	}
	if r := navigate(t, member, signIn); r.StatusCode != 403 || r.Header.Get("Location") != "" {
		t.Fatalf("a member's assertion: %d", r.StatusCode)
	}
	nobody := e.client()
	if r := nobody.do("POST", "/api/v1/admin/mail-console/open", nil); r.status != 401 {
		t.Fatalf("nobody opening: %s", r.raw)
	}
	if r := navigate(t, nobody, signIn); r.StatusCode != 401 {
		t.Fatalf("nobody's assertion: %d", r.StatusCode)
	}
	// The door is a POST with the session's CSRF token: a link or a form
	// on another site opens nothing.
	admin := consoleAdmin(t, e, "root")
	if r := navigate(t, admin, "/api/v1/admin/mail-console/open"); r.StatusCode != http.StatusNotFound && r.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("open by GET: %d", r.StatusCode)
	}
	forged, _ := http.NewRequest("POST", e.base+"/api/v1/admin/mail-console/open", nil)
	forged.Header.Set("Origin", "https://evil.example")
	if res, err := admin.hc.Do(forged); err != nil || res.StatusCode != 403 {
		t.Fatalf("open from another site: %v %v", res, err)
	}

	// A gate made for a member's session (as if the door had let one
	// through) still does not open: the gate asks who the session is.
	var token string
	u, _ := url.Parse(e.base)
	for _, ck := range member.hc.Jar.Cookies(u) {
		if ck.Name == "hearth" {
			token = ck.Value
		}
	}
	sum := sha256.Sum256([]byte(token))
	svc := mailconsole.New(e.cfg, e.app.KV)
	to, err := svc.Ticket(t.Context(), hex.EncodeToString(sum[:]), memberUser.ID)
	if err != nil {
		t.Fatal(err)
	}
	gate, err := svc.Enter(t.Context(), strings.TrimPrefix(to, consoleOrigin+mailconsole.EnterPath+"?ticket="))
	if err != nil {
		t.Fatal(err)
	}
	if got := forwardAuth(t, e, gate); got != 403 {
		t.Fatalf("a member's session at the gate: %d", got)
	}
	// And the member's session, though marked as through the gate, gets
	// no assertion: the sign-in door asks for an admin too.
	if r := navigate(t, member, signIn); r.StatusCode != 403 {
		t.Fatalf("a member's assertion after a gate: %d", r.StatusCode)
	}
}

// TestMailConsoleAssertion: the assertion an admin's sign-in carries to
// the mail server, only for a session that came through the gate, and
// the requests it is never made for.
func TestMailConsoleAssertion(t *testing.T) {
	e, pub := consoleEnv(t)
	admin := consoleAdmin(t, e, "root")
	good := signInPath + signInQuery(consoleOrigin+mailconsole.CallbackPath)

	// Not through the gate (a planted link, a stale tab): nothing is
	// signed; the browser lands where the console is opened.
	res := navigate(t, admin, good)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/admin/mailboxes" {
		t.Fatalf("before the gate: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	var n int
	if err := e.app.Pool.QueryRow(t.Context(), "SELECT count(*) FROM audit_log WHERE action = $1", audit.MailConsoleSignin).Scan(&n); err != nil || n != 0 {
		t.Fatalf("a sign-in recorded before the gate: %d %v", n, err)
	}

	enterGate(t, admin)
	res = navigate(t, admin, good)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("sign-in: %d", res.StatusCode)
	}
	to, _ := url.Parse(res.Header.Get("Location"))
	if to.Scheme+"://"+to.Host != consoleOrigin || to.Path != mailconsole.AuthorizePath {
		t.Fatalf("sent to %s", to)
	}
	q := to.Query()
	if q.Get("client_id") != mailconsole.ClientID || q.Get("state") != "st" || q.Get("redirect_uri") != consoleOrigin+mailconsole.CallbackPath || q.Has("prompt") {
		t.Fatalf("request passed on: %s", to.RawQuery)
	}
	var c mailconsole.Claims
	if _, err := jwt.ParseWithClaims(q.Get(mailconsole.AssertionParam), &c, func(*jwt.Token) (any, error) { return pub, nil },
		jwt.WithValidMethods([]string{"EdDSA"}), jwt.WithIssuer(e.base), jwt.WithAudience(consoleOrigin), jwt.WithExpirationRequired()); err != nil {
		t.Fatal(err)
	}
	if c.Account != "admin@example.org" || c.Name != "root" || c.Subject == "" || c.ExpiresAt.Sub(c.IssuedAt.Time) != mailconsole.AssertionTTL {
		t.Fatalf("claims: %+v", c)
	}
	var details string
	if err := e.app.Pool.QueryRow(t.Context(), "SELECT details::text FROM audit_log WHERE action = $1", audit.MailConsoleSignin).Scan(&details); err != nil ||
		!strings.Contains(details, c.ID) || !strings.Contains(details, "admin@example.org") {
		t.Fatalf("sign-in not audited: %q %v", details, err)
	}

	// Never for a request that would send the code anywhere but the
	// console's callback, for another client, or without S256 PKCE.
	for name, query := range map[string]string{
		"another host":   signInQuery("https://evil.example/oauth/callback"),
		"a look-alike":   signInQuery(consoleOrigin + ".evil.example/oauth/callback"),
		"another path":   signInQuery(consoleOrigin + "/elsewhere"),
		"another client": strings.Replace(signInQuery(consoleOrigin+mailconsole.CallbackPath), mailconsole.ClientID, "an-app", 1),
		"plain PKCE":     strings.Replace(signInQuery(consoleOrigin+mailconsole.CallbackPath), "S256", "plain", 1),
		"no PKCE at all": strings.Replace(signInQuery(consoleOrigin+mailconsole.CallbackPath), "code_challenge=", "x=", 1),
	} {
		if r := navigate(t, admin, signInPath+query); r.StatusCode != 400 || r.Header.Get("Location") != "" {
			t.Errorf("%s: %d %s", name, r.StatusCode, r.Header.Get("Location"))
		}
	}

	// Another session of the same admin did not come through the gate.
	second := e.client()
	must(t, second.signin("root", pw), 200)
	if r := navigate(t, second, good); r.StatusCode != http.StatusSeeOther || r.Header.Get("Location") != "/admin/mailboxes" {
		t.Fatalf("another session: %d %s", r.StatusCode, r.Header.Get("Location"))
	}
	// Signed out: the session that came through is gone, and with it
	// any assertion.
	must(t, admin.do("POST", "/api/v1/auth/signout", nil), 204)
	if r := navigate(t, admin, good); r.StatusCode != 401 {
		t.Fatalf("after signing out: %d", r.StatusCode)
	}
}

// TestMailConsoleOff: without MAIL_CONSOLE_* nothing opens and nothing is
// signed, for anyone, and Administration shows no button.
func TestMailConsoleOff(t *testing.T) {
	e := newEnv(t)
	admin := consoleAdmin(t, e, "root")
	if r := admin.do("POST", "/api/v1/admin/mail-console/open", nil); r.status != 404 {
		t.Fatalf("open: %s", r.raw)
	}
	for _, path := range []string{signInPath + signInQuery(consoleOrigin+mailconsole.CallbackPath), "/api/v1/mail-console/enter?ticket=x"} {
		if r := navigate(t, admin, path); r.StatusCode != 404 {
			t.Errorf("%s: %d", path, r.StatusCode)
		}
	}
	if got := forwardAuth(t, e, "x"); got != 401 {
		t.Fatalf("gate when off: %d", got)
	}
	if r := must(t, admin.do("GET", "/api/v1/admin/mail/domains", nil), 200); r.body["console"] != false {
		t.Fatal(r.raw)
	}
}

// TestMailConsoleButton: with MAIL_CONSOLE_* Administration's Mailboxes
// page is told to show the console's button, in the answer it reads
// anyway.
func TestMailConsoleButton(t *testing.T) {
	e, _ := consoleEnv(t)
	admin := consoleAdmin(t, e, "root")
	if r := must(t, admin.do("GET", "/api/v1/admin/mail/domains", nil), 200); r.body["console"] != true {
		t.Fatal(r.raw)
	}
}

// TestMailConsoleGateReadsTheAccountFresh: admin rights taken away shut
// the gate on its very next request even when this instance never heard
// of the change (the trigger off, as a notification lost would be): the
// gate reads the account from the database, not from memory.
func TestMailConsoleGateReadsTheAccountFresh(t *testing.T) {
	e, _ := consoleEnv(t)
	admin := consoleAdmin(t, e, "root")
	gate := enterGate(t, admin)
	// Twice: the second answer would come from memory.
	for range 2 {
		if got := forwardAuth(t, e, gate); got != 204 {
			t.Fatalf("admin through the gate: %d", got)
		}
	}
	ctx := t.Context()
	if _, err := e.app.Pool.Exec(ctx, `ALTER TABLE users DISABLE TRIGGER users_changed`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = e.app.Pool.Exec(context.Background(), `ALTER TABLE users ENABLE TRIGGER users_changed`)
	})
	if _, err := e.app.Pool.Exec(ctx, `UPDATE users SET is_admin = false WHERE username = 'root'`); err != nil {
		t.Fatal(err)
	}
	if got := forwardAuth(t, e, gate); got != 403 {
		t.Fatalf("admin rights taken away, unheard: the gate answered %d", got)
	}
}
