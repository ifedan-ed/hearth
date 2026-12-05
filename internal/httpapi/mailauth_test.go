package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/kv"
	"hearth/internal/testenv/budget"
)

// App passwords with a scope, and Hearth Mail's question about a mail
// program's password (POST /internal/mail/auth), on a whole Hearth: what
// each scope opens, whose password passes for which mailbox, the
// counting of wrong tries, the audit entry, and revoking.

// mailAuth asks the channel whether secret signs login in, and returns
// the status, the body and Retry-After.
func mailAuth(t *testing.T, srv *httptest.Server, login, secret, protocol, ip string) (int, map[string]any, string) {
	t.Helper()
	raw, _ := json.Marshal(map[string]string{"login": login, "secret": secret, "protocol": protocol, "remoteIp": ip})
	req, _ := http.NewRequest("POST", srv.URL+"/internal/mail/auth", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+channelKey)
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	var body map[string]any
	if err := json.Unmarshal(b, &body); err != nil {
		t.Fatalf("auth: not JSON: %q", b)
	}
	return res.StatusCode, body, res.Header.Get("Retry-After")
}

// newAppPassword makes one as the signed-in person and returns its
// secret, the name to type with it, and its id.
func newAppPassword(t *testing.T, c *client, name, scope string) (secret, login string, id int64) {
	t.Helper()
	body := map[string]string{"name": name}
	if scope != "" {
		body["scope"] = scope
	}
	r := must(t, c.do("POST", "/api/v1/me/app-passwords", body), 200)
	ap := r.body["appPassword"].(map[string]any)
	want := scope
	if want == "" {
		want = "dav"
	}
	if ap["scope"] != want {
		t.Fatalf("made with scope %v, asked %q", ap["scope"], scope)
	}
	return r.body["secret"].(string), r.body["loginName"].(string), int64(ap["id"].(float64))
}

// dav sends one request with a name and app password and returns the status.
func (e *env) dav(method, path, name, secret string) int {
	e.t.Helper()
	d := &client{e: e, hc: &http.Client{}, basic: []string{name, secret}}
	res, _ := d.raw(method, path, nil, map[string]string{"Depth": "0"})
	return res.StatusCode
}

func TestAppPasswordScopes(t *testing.T) {
	e, srv := channelEnv(t)
	ada := e.user("ada", false, "user")
	e.setNative(ada.ID, "ada@corp.example")
	bob := e.user("bob", false, "user")
	e.setNative(bob.ID, "bob@corp.example")
	a, b := e.client(), e.client()
	must(t, a.signin("ada", pw), 200)
	must(t, b.signin("bob", pw), 200)

	davSecret, davLogin, _ := newAppPassword(t, a, "Laptop", "dav")
	plainSecret, _, _ := newAppPassword(t, a, "Old client", "") // no scope sent: files and DAV, as before
	mailSecret, mailLogin, mailID := newAppPassword(t, a, "Phone", "mail")
	bobMail, _, _ := newAppPassword(t, b, "Bob's phone", "mail")
	// Every refusal counts against the password that was sent (its
	// hash), and the third earns a wait: each refusal below is tried
	// with a Mail password of Ada's of its own, so each is the plain no.
	another := func() string {
		secret, _, _ := newAppPassword(t, a, "Another phone", "mail")
		return secret
	}
	// The name shown beside each: the username, and for mail the mailbox.
	if davLogin != "ada" || mailLogin != "ada@corp.example" {
		t.Fatalf("names to type: files %q, mail %q", davLogin, mailLogin)
	}
	if r := a.do("POST", "/api/v1/me/app-passwords", map[string]string{"name": "x", "scope": "everything"}); r.status != 422 {
		t.Fatalf("an unknown scope: %d %s", r.status, r.raw)
	}
	list := must(t, a.do("GET", "/api/v1/me/security", nil), 200).body["appPasswords"].([]any)
	scopes := map[string]any{}
	for _, x := range list {
		scopes[x.(map[string]any)["name"].(string)] = x.(map[string]any)["scope"]
	}
	if scopes["Laptop"] != "dav" || scopes["Old client"] != "dav" || scopes["Phone"] != "mail" {
		t.Fatalf("listed scopes: %v", scopes)
	}

	// Files and DAV: files, calendars, contacts and the API; never mail.
	const files, cals, books, me = "/remote.php/dav/files/ada/", "/remote.php/dav/calendars/ada/", "/remote.php/dav/addressbooks/users/ada/", "/api/v1/auth/me"
	for _, secret := range []string{davSecret, plainSecret} {
		for path, method := range map[string]string{files: "PROPFIND", cals: "PROPFIND", books: "PROPFIND", me: "GET"} {
			if got := e.dav(method, path, "ada", secret); got != 207 && got != 200 {
				t.Fatalf("a Files and DAV password at %s: %d", path, got)
			}
		}
		if status, body, _ := mailAuth(t, srv, "ada@corp.example", secret, "imap", "198.51.100.1"); status != 401 || body["error"] != "invalid" {
			t.Fatalf("a Files and DAV password as a mail password: %d %v", status, body)
		}
	}

	// Mail: mail, and the calendars and contacts of the same phone
	// account, under the username or the mailbox's address; never files
	// or the API.
	if status, body, _ := mailAuth(t, srv, "Ada@Corp.example", mailSecret, "imap", "198.51.100.2"); status != 200 || body["account"] != "ada@corp.example" || fmt.Sprint(body["scopes"]) != "[mail]" {
		t.Fatalf("a Mail password for its mailbox: %d %v", status, body)
	}
	for _, name := range []string{"ada", "ada@corp.example", "ADA@corp.example"} {
		for _, path := range []string{cals, books} {
			if got := e.dav("PROPFIND", path, name, mailSecret); got != 207 {
				t.Fatalf("a Mail password at %s as %s: %d", path, name, got)
			}
		}
	}
	if got := e.dav("PROPFIND", files, "ada", another()); got != 401 {
		t.Fatalf("a Mail password opened files: %d", got)
	}
	if got := e.dav("PROPFIND", "/remote.php/webdav/", "ada", another()); got != 401 {
		t.Fatalf("a Mail password opened files (the old address): %d", got)
	}
	if got := e.dav("GET", me, "ada", another()); got != 401 {
		t.Fatalf("a Mail password opened the API: %d", got)
	}
	// Someone else's name with it is refused everywhere.
	if got := e.dav("PROPFIND", cals, "bob@corp.example", another()); got != 401 {
		t.Fatalf("Ada's password under Bob's mailbox address: %d", got)
	}

	// Only the mailbox's owner's Mail password passes for a mailbox; the
	// account's own password never does; an unknown login is the same no.
	for name, try := range map[string][2]string{
		"Bob's Mail password for Ada's mailbox": {"ada@corp.example", bobMail},
		"Ada's Mail password for Bob's mailbox": {"bob@corp.example", another()},
		"the account's own password":            {"ada@corp.example", pw},
		"the username as the login":             {"ada", another()},
		"nobody's mailbox":                      {"nobody@corp.example", another()},
	} {
		if status, body, _ := mailAuth(t, srv, try[0], try[1], "smtp", "198.51.100.3"); status != 401 || body["error"] != "invalid" || len(body) != 1 {
			t.Fatalf("%s: %d %v", name, status, body)
		}
	}

	// The sign-in is in the audit log with its protocol and the
	// program's address: once a day per password, protocol and address,
	// however often the program asks.
	entries := func(protocol, ip string) int64 {
		return e.dbCount(`SELECT count(*) FROM audit_log WHERE action = $1 AND actor_id = $2 AND details->>'protocol' = $3 AND ip = $4
			AND details->>'method' = 'app_password' AND details->>'appPassword' = 'Phone'`, audit.SigninOK, ada.ID, protocol, ip)
	}
	for range 3 {
		if status, _, _ := mailAuth(t, srv, "ada@corp.example", mailSecret, "imap", "198.51.100.2"); status != 200 {
			t.Fatalf("a repeated sign-in: %d", status)
		}
	}
	if n := entries("imap", "198.51.100.2"); n != 1 {
		t.Fatalf("%d audit entries for four IMAP sign-ins from one address, want 1", n)
	}
	mailAuth(t, srv, "ada@corp.example", mailSecret, "imap", "2001:db8::7")
	mailAuth(t, srv, "ada@corp.example", mailSecret, "activesync", "198.51.100.2")
	if a, b := entries("imap", "2001:db8::7"), entries("activesync", "198.51.100.2"); a != 1 || b != 1 {
		t.Fatalf("a new address (%d entries) and a new protocol (%d) each make one entry", a, b)
	}
	// And Settings shows when and from where it was last used.
	for _, x := range must(t, a.do("GET", "/api/v1/me/security", nil), 200).body["appPasswords"].([]any) {
		if ap := x.(map[string]any); ap["name"] == "Phone" && (ap["lastUsedAt"] == nil || ap["lastUsedIp"] != "198.51.100.2") {
			t.Fatalf("last use of the Mail password: %v", ap)
		}
	}

	// Revoked: refused at the next question, for mail and for calendars.
	must(t, a.do("DELETE", fmt.Sprintf("/api/v1/me/app-passwords/%d", mailID), nil), 204)
	if status, body, _ := mailAuth(t, srv, "ada@corp.example", mailSecret, "imap", "198.51.100.2"); status != 401 || body["error"] != "invalid" {
		t.Fatalf("a revoked Mail password: %d %v", status, body)
	}
	if got := e.dav("PROPFIND", cals, "ada@corp.example", mailSecret); got != 401 {
		t.Fatalf("a revoked Mail password at calendars: %d", got)
	}
}

// A mail program signs in to a native mailbox only. An account's address
// is not enough: a shared or older mailbox's address (info@) can be
// confirmed by anyone who reads it, so Dee, whose account address is
// info@corp.example, never signs in to that mailbox with her Mail
// password, though it opens her own. Cy, with no native mailbox, is not
// offered Mail passwords at all, and neither is anyone while the channel
// is not set up.
func TestMailSigninNativeMailboxOnly(t *testing.T) {
	e, srv := channelEnv(t)
	dee := e.user("dee", false, "user")
	e.setNative(dee.ID, "dee@corp.example")
	e.setProfile("dee", "Dee", "info@corp.example")
	d := e.client()
	must(t, d.signin("dee", pw), 200)
	if must(t, d.do("GET", "/api/v1/me/security", nil), 200).body["mailScope"] != true {
		t.Fatal("Dee has a native mailbox and the channel is set up, but no Mail passwords are offered")
	}
	secret, login, _ := newAppPassword(t, d, "Phone", "mail")
	if login != "dee@corp.example" {
		t.Fatalf("the name to type: %q, want her native mailbox", login)
	}
	if status, body, _ := mailAuth(t, srv, "info@corp.example", secret, "imap", "198.51.100.9"); status != 401 || body["error"] != "invalid" {
		t.Fatalf("her Mail password at the mailbox her account address names: %d %v; want 401", status, body)
	}
	if status, body, _ := mailAuth(t, srv, "dee@corp.example", secret, "pop3", "198.51.100.9"); status != 200 || body["account"] != "dee@corp.example" {
		t.Fatalf("her native mailbox: %d %v", status, body)
	}

	e.user("cy", false, "user")
	e.setProfile("cy", "Cy", "cy@corp.example")
	c := e.client()
	must(t, c.signin("cy", pw), 200)
	if must(t, c.do("GET", "/api/v1/me/security", nil), 200).body["mailScope"] != false {
		t.Fatal("Cy has no native mailbox, but Mail passwords are offered")
	}
	if r := c.do("POST", "/api/v1/me/app-passwords", map[string]string{"name": "Phone", "scope": "mail"}); r.status != 422 {
		t.Fatalf("a Mail password without a native mailbox: %d %s", r.status, r.raw)
	}

	// Without the channel nobody is offered them.
	plain := newEnv(t)
	ada := plain.user("ada", false, "user")
	plain.setNative(ada.ID, "ada@corp.example")
	a := plain.client()
	must(t, a.signin("ada", pw), 200)
	if must(t, a.do("GET", "/api/v1/me/security", nil), 200).body["mailScope"] != false {
		t.Fatal("Mail passwords offered without the channel")
	}
	if r := a.do("POST", "/api/v1/me/app-passwords", map[string]string{"name": "Phone", "scope": "mail"}); r.status != 422 {
		t.Fatalf("a Mail password without the channel: %d %s", r.status, r.raw)
	}
}

// Wrong tries at a mail program's password are held back as every other
// app password's are (internal/auth/tries): the same wrong password
// earns a wait, a network's wrong tries reach its ceiling, and neither
// stops the right password.
func TestMailSigninLockout(t *testing.T) {
	e, srv := channelEnv(t)
	// (newEnv's ceiling is 30 wrong tries per network in 15 minutes.)
	ada := e.user("ada", false, "user")
	e.setNative(ada.ID, "ada@corp.example")
	a := e.client()
	must(t, a.signin("ada", pw), 200)
	secret, _, _ := newAppPassword(t, a, "Phone", "mail")

	// One wrong password, again and again (a phone with a revoked one):
	// two free tries, a minute's wait after the third.
	var status int
	var retry string
	for i := 1; i <= 3; i++ {
		status, _, retry = mailAuth(t, srv, "ada@corp.example", "aaaaa-bbbbb-ccccc-ddddd-eeeee", "imap", "203.0.113.50")
		if i < 3 && status != 401 {
			t.Fatalf("wrong try %d: %d", i, status)
		}
	}
	if status != 429 || retry != "60" {
		t.Fatalf("the third wrong try: %d, Retry-After %q; want 429 and 60", status, retry)
	}
	status, body, retry := mailAuth(t, srv, "ada@corp.example", "aaaaa-bbbbb-ccccc-ddddd-eeeee", "imap", "203.0.113.50")
	if status != 429 || body["error"] != "locked" || retry == "" || retry == "0" {
		t.Fatalf("while it waits: %d %v Retry-After %q", status, body, retry)
	}
	// It holds back only itself: the right password passes from there.
	if status, _, _ := mailAuth(t, srv, "ada@corp.example", secret, "imap", "203.0.113.50"); status != 200 {
		t.Fatalf("the right password beside a locked wrong one: %d", status)
	}

	// Many different wrong passwords from one network: its ceiling.
	seen429 := 0
	for i := range 32 {
		status, _, _ := mailAuth(t, srv, "ada@corp.example", fmt.Sprintf("guess-%d", i), "smtp", "203.0.113.99")
		if status == 429 {
			seen429 = i
			break
		}
		if status != 401 {
			t.Fatalf("guess %d: %d", i, status)
		}
	}
	if seen429 != 30 {
		t.Fatalf("the network's ceiling was reached at guess %d, want after 30", seen429)
	}
	// Another network is not held back, and the right password passes
	// even from the one that is.
	if status, _, _ := mailAuth(t, srv, "ada@corp.example", "another-guess", "smtp", "203.0.113.100"); status != 401 {
		t.Fatalf("another network: %d", status)
	}
	if status, _, _ := mailAuth(t, srv, "ada@corp.example", secret, "smtp", "203.0.113.99"); status != 200 {
		t.Fatalf("the right password from a network over its ceiling: %d", status)
	}
}

// 1,000 sign-in checks, as a busy mail server asks them: ten mailboxes'
// phones signing in over four protocols from changing addresses. An app
// password is stored as a SHA-256 (it is 125 random bits, so nothing
// slower is needed), which makes a check four statements (the mailbox's
// native owner, the password by its hash, the account, the touch) and,
// for the first of a day, the audit entry; nothing is cached. The
// budget is the channel's: a 95th percentile under 20 ms.
func TestMailSigninSpeed(t *testing.T) {
	e, srv := channelEnv(t)
	type box struct{ login, secret string }
	var boxes []box
	for i := range 10 {
		name := fmt.Sprintf("m%d", i)
		u := e.user(name, false, "user")
		login := name + "@corp.example"
		e.setNative(u.ID, login)
		c := e.client()
		must(t, c.signin(name, pw), 200)
		secret, _, _ := newAppPassword(t, c, "Phone", "mail")
		boxes = append(boxes, box{login, secret})
	}
	protocols := []string{"imap", "smtp", "activesync", "pop3"}
	n := 0
	one := func() {
		b := boxes[n%len(boxes)]
		// Every tenth check comes from an address not seen today, so it
		// also writes its audit entry.
		ip := fmt.Sprintf("198.51.100.%d", 1+n%4)
		if n%10 == 9 {
			ip = fmt.Sprintf("203.0.%d.%d", 113+n/2560, n/10%256)
		}
		if status, _, _ := mailAuth(t, srv, b.login, b.secret, protocols[n%len(protocols)], ip); status != 200 {
			t.Fatalf("check %d: %d", n, status)
		}
		n++
	}
	const runs = 1000
	start := time.Now()
	series := budget.Series(runs, 0, one)
	total := time.Since(start)
	slices.Sort(series)
	p50, p95, worst := series[runs/2], series[runs*95/100], series[runs-1]
	written := e.dbCount(`SELECT count(*) FROM audit_log WHERE action = $1 AND details->>'method' = 'app_password'`, audit.SigninOK)
	t.Logf("POST /internal/mail/auth over HTTP, %d checks one after another: %v in all (%.0f a second), p50 %v, p95 %v, slowest %v; %d audit entries; race detector %v",
		runs, total.Round(time.Millisecond), float64(runs)/total.Seconds(), p50.Round(10*time.Microsecond), p95.Round(10*time.Microsecond), worst.Round(10*time.Microsecond), written, budget.RaceOn)
	if written < 100 || written > 200 {
		t.Errorf("%d audit entries for 1,000 checks; want the first of each password, protocol and address only", written)
	}
	const max = 20 * time.Millisecond
	if !budget.RaceOn && p95 > max {
		t.Errorf("a sign-in check: p95 %v is over its budget of %v", p95, max)
	}
}

// TestThrottledTriesAuditedOnce: a mail program sending a revoked
// password all day is held back after its third try; the audit log says
// so once in the window, not once per try (200 tries, one row).
func TestThrottledTriesAuditedOnce(t *testing.T) {
	e, srv := channelEnv(t)
	ada := e.user("ada", false, "user")
	e.setNative(ada.ID, "ada@corp.example")
	held := 0
	for range 200 {
		if status, _, _ := mailAuth(t, srv, "ada@corp.example", "revoked-aaaa-bbbb-cccc-dddd", "imap", "203.0.113.70"); status == 429 {
			held++
		}
	}
	rows := e.dbCount(`SELECT count(*) FROM audit_log WHERE action = $1`, audit.SigninThrottled)
	if held < 190 || rows != 1 {
		t.Fatalf("%d of 200 tries held back, %d signin.throttled rows; want nearly all held back and one row", held, rows)
	}
	// Another network's held-back tries are their own row.
	for range 5 {
		mailAuth(t, srv, "ada@corp.example", "revoked-aaaa-bbbb-cccc-dddd", "imap", "198.51.100.70")
	}
	if rows := e.dbCount(`SELECT count(*) FROM audit_log WHERE action = $1`, audit.SigninThrottled); rows != 2 {
		t.Fatalf("%d signin.throttled rows after a second network; want 2", rows)
	}
}

// TestMailPasswordOpensNoFiles: a Mail password is refused at every door
// to files a device uses (the sync API, chunked uploads, the Nextcloud
// clients' OCS user call) where a Files and DAV password of the same
// person is let in.
func TestMailPasswordOpensNoFiles(t *testing.T) {
	e, _ := channelEnv(t)
	ada := e.user("ada", false, "user")
	e.setNative(ada.ID, "ada@corp.example")
	a := e.client()
	must(t, a.signin("ada", pw), 200)
	dav, _, _ := newAppPassword(t, a, "Laptop", "dav")
	// Each door with what its clients send besides the password (the
	// sync API's version and device, the OCS request mark).
	knock := func(method, path, secret string, header map[string]string, body string) int {
		t.Helper()
		req, _ := http.NewRequest(method, e.base+path, strings.NewReader(body))
		req.SetBasicAuth("ada", secret)
		req.Header.Set("Depth", "0")
		for k, v := range header {
			req.Header.Set(k, v)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	for _, door := range []struct {
		method, path string
		header       map[string]string
		body         string
	}{
		// A sync app's first call: registering its device.
		{"POST", "/api/v1/sync/devices", map[string]string{"X-Hearth-Sync-Api": "1", "User-Agent": "hearth-sync/0.0.1 (linux; test)", "Content-Type": "application/json"},
			`{"name":"Laptop","platform":"linux","client":"hearth-sync"}`},
		{"PROPFIND", "/remote.php/dav/uploads/ada/", nil, ""},
		{"GET", "/ocs/v2.php/cloud/user?format=json", map[string]string{"OCS-APIRequest": "true"}, ""},
	} {
		if got := knock(door.method, door.path, dav, door.header, door.body); got >= 300 {
			t.Fatalf("a Files and DAV password at %s %s: %d (the door should let it in)", door.method, door.path, got)
		}
		mail, _, _ := newAppPassword(t, a, "Phone", "mail")
		if got := knock(door.method, door.path, mail, door.header, door.body); got != 401 {
			t.Fatalf("a Mail password at %s %s: %d, want 401", door.method, door.path, got)
		}
	}
}

// TestMailSigninDisabledAndGuests: a disabled member's Mail password is
// refused like any wrong one, and is accepted again once the account is
// enabled; a guest owns no mailbox and is offered no Mail password.
func TestMailSigninDisabledAndGuests(t *testing.T) {
	e, srv := channelEnv(t)
	ctx := context.Background()
	ada := e.user("ada", false, "user")
	e.setNative(ada.ID, "ada@corp.example")
	a := e.client()
	must(t, a.signin("ada", pw), 200)
	secret, _, _ := newAppPassword(t, a, "Phone", "mail")
	if err := e.app.Users.SetDisabled(ctx, audit.Actor{Name: "test"}, ada.ID, true); err != nil {
		t.Fatal(err)
	}
	if status, body, _ := mailAuth(t, srv, "ada@corp.example", secret, "imap", "198.51.100.30"); status != 401 || body["error"] != "invalid" {
		t.Fatalf("a disabled member's Mail password: %d %v", status, body)
	}
	if err := e.app.Users.SetDisabled(ctx, audit.Actor{Name: "test"}, ada.ID, false); err != nil {
		t.Fatal(err)
	}
	if status, _, _ := mailAuth(t, srv, "ada@corp.example", secret, "imap", "198.51.100.30"); status != 200 {
		t.Fatalf("enabled again: %d", status)
	}

	gus := e.user("gus", false, "guest")
	e.setNative(gus.ID, "gus@corp.example")
	g := e.client()
	must(t, g.signin("gus", pw), 200)
	if must(t, g.do("GET", "/api/v1/me/security", nil), 200).body["mailScope"] != false {
		t.Fatal("a guest is offered Mail passwords")
	}
	if r := g.do("POST", "/api/v1/me/app-passwords", map[string]string{"name": "Phone", "scope": "mail"}); r.status != 422 && r.status != 403 {
		t.Fatalf("a guest's Mail password: %d %s", r.status, r.raw)
	}
}

// TestSprayedTriesAuditedOnce: a bot over its network's ceiling sending
// a different wrong password every time writes one signin.throttled row
// for the network, not one per password; the tries held back are counted
// into the network's next row, so their number is kept.
func TestSprayedTriesAuditedOnce(t *testing.T) {
	e, srv := channelEnv(t)
	ada := e.user("ada", false, "user")
	e.setNative(ada.ID, "ada@corp.example")
	held := 0
	for i := range 200 {
		if status, _, _ := mailAuth(t, srv, "ada@corp.example", fmt.Sprintf("spray-%03d-aaaa-bbbb", i), "smtp", "203.0.113.80"); status == 429 {
			held++
		}
	}
	rows := func() []map[string]any {
		t.Helper()
		r, err := e.app.Pool.Query(context.Background(), `SELECT details FROM audit_log WHERE action = $1 ORDER BY id`, audit.SigninThrottled)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		var out []map[string]any
		for r.Next() {
			var d map[string]any
			if err := r.Scan(&d); err != nil {
				t.Fatal(err)
			}
			out = append(out, d)
		}
		return out
	}
	// (newEnv's ceiling is 30 wrong tries per network.)
	if got := rows(); held != 170 || len(got) != 1 || got[0]["by"] != "network" {
		t.Fatalf("%d of 200 sprayed tries held back, rows %v; want 170 and one row for the network", held, got)
	}
	// The window's marker gone (as after the window), the next held-back
	// try writes the next row with the 169 held back since the first.
	if err := e.app.KV.Do(context.Background(), e.app.KV.B().Del().Key(kv.Prefix+"throttled-audit:net:203.0.113.80").Build()).Error(); err != nil {
		t.Fatal(err)
	}
	mailAuth(t, srv, "ada@corp.example", "spray-last-aaaa-bbbb", "smtp", "203.0.113.80")
	if got := rows(); len(got) != 2 || fmt.Sprint(got[1]["heldBack"]) != "169" {
		t.Fatalf("after the window: %v; want a second row carrying 169 held back", got)
	}
}
