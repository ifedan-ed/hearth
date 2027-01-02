package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/mailapp"
	"hearth/internal/mailprov"
)

// TestDavProfileWeb: web Settings makes the same phone profile as the
// native app, from a signed-in browser whose password was confirmed
// recently: a one-time link answering the profile with the media type
// iOS installs from, carrying contacts and calendars on a fresh app
// password; the link works once; revoking that password in App
// passwords stops both an unopened link and the downloaded profile; an
// old confirmation is asked again, and an app password cannot make one.
func TestDavProfileWeb(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.Sessions.Confirm = 1500 * time.Millisecond })
	e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)

	r := must(t, c.do("POST", "/api/v1/me/dav-profile", map[string]string{"device": "iPhone"}), 201)
	link, _ := r.body["url"].(string)
	id := int64(r.body["id"].(float64))
	if !strings.HasPrefix(link, e.base+"/api/v1/native/dav-profile/") || r.body["expiresIn"] != float64(600) {
		t.Fatalf("answer: %s", r.raw)
	}
	// The app password it made shows in App passwords, as the app's does.
	sec := must(t, c.do("GET", "/api/v1/me/security", nil), 200)
	if !strings.Contains(string(sec.raw), `"Contacts and calendars (iPhone)"`) {
		t.Fatalf("app passwords: %s", sec.raw)
	}

	res, body := profileGet(t, link)
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "application/x-apple-aspen-config" ||
		res.Header.Get("Content-Disposition") != `attachment; filename="Hearth.mobileconfig"` || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("download: %d %v", res.StatusCode, res.Header)
	}
	for _, want := range []string{"com.apple.carddav.account", "com.apple.caldav.account", "<string>/remote.php/dav/principals/users/dan/</string>"} {
		if !strings.Contains(body, want) {
			t.Errorf("profile lacks %s", want)
		}
	}
	secret := between(body, "<key>CalDAVPassword</key>", "</string>")
	if code, _ := davCall(t, "PROPFIND", e.base+"/remote.php/dav/", "dan", secret, davPropfind, map[string]string{"Depth": "0"}); code != 207 {
		t.Fatalf("profile's password at DAV: %d", code)
	}
	// Single use.
	if res, body := profileGet(t, link); res.StatusCode != 404 || !strings.Contains(body, "This link has expired") {
		t.Fatalf("second download: %d %s", res.StatusCode, body)
	}

	// Revoked in App passwords: the installed profile stops at once.
	must(t, c.do("DELETE", "/api/v1/me/app-passwords/"+itoa(id), nil), 204)
	if code, _ := davCall(t, "PROPFIND", e.base+"/remote.php/dav/", "dan", secret, davPropfind, map[string]string{"Depth": "0"}); code != 401 {
		t.Fatalf("revoked profile's password at DAV: %d", code)
	}
	// And a link not yet opened opens nothing.
	r = must(t, c.do("POST", "/api/v1/me/dav-profile", map[string]string{"device": "iPad"}), 201)
	must(t, c.do("DELETE", "/api/v1/me/app-passwords/"+itoa(int64(r.body["id"].(float64))), nil), 204)
	if res, _ := profileGet(t, r.body["url"].(string)); res.StatusCode != 404 {
		t.Fatalf("revoked password's link: %d", res.StatusCode)
	}

	// An app password never makes a profile (it is a browser's).
	ap := e.client()
	ap.basic = []string{"dan", secret}
	if r := ap.do("POST", "/api/v1/me/dav-profile", map[string]string{"device": "x"}); r.status != 401 && r.status != 403 {
		t.Fatalf("an app password: %d %s", r.status, r.raw)
	}

	// An old confirmation is asked again before a new profile.
	time.Sleep(1600 * time.Millisecond)
	if r := must(t, c.do("POST", "/api/v1/me/dav-profile", map[string]string{"device": "iPhone"}), 403); r.code() != "confirm_required" {
		t.Fatalf("old confirmation: %s", r.raw)
	}
	must(t, c.do("POST", "/api/v1/auth/confirm", map[string]string{"password": pw}), 200)
	must(t, c.do("POST", "/api/v1/me/dav-profile", map[string]string{"device": "iPhone"}), 201)
}

// mailboxEnv is a Hearth connected to a stand-in for Hearth Mail's
// management API, an admin boss and dan, the stand-in's address (where
// dan's mailboxes live), and add, which links a mailbox in dan's web
// Mail. The offered list is read from Hearth's own records; the stand-in
// only answers whether a domain is checked with Hearth only (no: it hosts
// no domain), which decides whether a mailbox other than the native one
// is offered (mailprov profilemail.go).
func mailboxEnv(t *testing.T) (*env, string, func(server, user, auth string, native bool)) {
	t.Helper()
	mail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/jmap/session" {
			_, _ = io.WriteString(w, `{"capabilities":{"urn:ietf:params:jmap:core":{"maxObjectsInGet":500,"maxObjectsInSet":500},"urn:hearth-mail:jmap":{}},"primaryAccounts":{}}`)
			return
		}
		var in struct {
			MethodCalls [][]json.RawMessage `json:"methodCalls"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		var out [][]any
		for _, c := range in.MethodCalls {
			var name, id string
			_ = json.Unmarshal(c[0], &name)
			_ = json.Unmarshal(c[2], &id)
			out = append(out, []any{name, map[string]any{"ids": []string{}, "list": []any{}}, id})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"methodResponses": out})
	}))
	t.Cleanup(mail.Close)
	e := newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20,
			ProvisionURL: mail.URL, ProvisionToken: "token"}
	})
	e.user("boss", true, "")
	dan := e.user("dan", false, "user")
	return e, mail.URL, func(server, user, auth string, native bool) {
		t.Helper()
		if _, err := e.app.Pool.Exec(context.Background(), `INSERT INTO mail_accounts (user_id, kind, auth, server, username, secret, native, position)
			VALUES ($1, 'jmap', $2, $3, $4, '\x00', $5, 0)`, dan.ID, auth, server, user, native); err != nil {
			t.Fatal(err)
		}
	}
}

// offeredBoxes is the mailboxes a profile may carry, as c reads them at
// path (the app's or web Settings').
func offeredBoxes(t *testing.T, c *client, path string) []map[string]any {
	t.Helper()
	r := must(t, c.do("GET", path, nil), 200)
	var out []map[string]any
	for _, m := range r.body["mailboxes"].([]any) {
		out = append(out, m.(map[string]any))
	}
	return out
}

// TestDavProfileMailboxesAllTicked: every mailbox the person linked in
// web Mail that lives on Hearth Mail with a password comes ticked, their
// own first, for the app and web Settings alike; past twenty the rest
// come unticked; other mailboxes (another server, a sign-in through the
// provider's page) are never offered.
func TestDavProfileMailboxesAllTicked(t *testing.T) {
	e, host, add := mailboxEnv(t)
	add(host, "team@example.org", "password", false)
	add("https://imap.other.test", "dan@other.test", "password", false)
	add(host, "oauth@example.org", "oauth", false)
	add(host, "dan@example.org", "password", true)
	add(host, "shared@example.org", "password", false)
	// Switched on explicitly, so this test is about the ticks only.
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", map[string]any{"enabled": false, "domain": "example.org", "pattern": "first.last",
		"quotaMb": 0, "retentionDays": 30, "mailInProfile": true}), 200)

	a := e.appClient()
	must(t, a.signin("dan", pw), 200)
	got := offeredBoxes(t, a, "/api/v1/native/dav-profile/mailboxes")
	var addrs []string
	for _, m := range got {
		addrs = append(addrs, m["address"].(string))
		if m["chosen"] != true {
			t.Errorf("%s not ticked", m["address"])
		}
	}
	if strings.Join(addrs, " ") != "dan@example.org team@example.org shared@example.org" {
		t.Fatalf("offered: %v", addrs)
	}

	// Past twenty: offered, unticked.
	for i := range 20 {
		add(host, fmt.Sprintf("box%02d@example.org", i), "password", false)
	}
	got = offeredBoxes(t, a, "/api/v1/native/dav-profile/mailboxes")
	chosen := 0
	for i, m := range got {
		if m["chosen"] == true {
			chosen++
			if i >= 20 {
				t.Errorf("%s ticked at %d", m["address"], i)
			}
		}
	}
	if len(got) != 23 || chosen != 20 || got[0]["address"] != "dan@example.org" {
		t.Fatalf("%d offered, %d ticked, first %v", len(got), chosen, got[0]["address"])
	}

	// Web Settings offers exactly the same.
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	if web := offeredBoxes(t, c, "/api/v1/me/dav-profile/mailboxes"); fmt.Sprint(web) != fmt.Sprint(got) {
		t.Fatalf("web offers %v, the app %v", web, got)
	}
}

// A mailbox that is not the person's own, and that no longer takes the
// password they connected it with, gets no new one for a phone: neither
// when Mail knows it is signed out, nor when it does not know it yet.
func TestDavProfileMailboxLockedOut(t *testing.T) {
	const address = "info@example.org"
	var changed atomic.Bool
	var made atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if _, _, basic := r.BasicAuth(); basic && changed.Load() {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, `{"capabilities":{"urn:ietf:params:jmap:core":{"maxObjectsInGet":500,"maxObjectsInSet":500},"urn:ietf:params:jmap:mail":{},"urn:hearth-mail:jmap":{}},
				"accounts":{"A":{"name":"info@example.org","isPersonal":true}},"primaryAccounts":{"urn:ietf:params:jmap:mail":"A","urn:hearth-mail:jmap":"admin"},
				"username":"info@example.org","apiUrl":"/jmap/","downloadUrl":"/d/{accountId}/{blobId}/{name}?type={type}","uploadUrl":"/u/{accountId}",
				"eventSourceUrl":"/e?types={types}&closeafter={closeafter}&ping={ping}","state":"s"}`)
			return
		}
		body, _ := io.ReadAll(r.Body)
		answer := `["x",{"ids":[],"list":[]},"0"]`
		switch {
		case bytes.Contains(body, []byte("x:Domain/query")):
			answer = `["x:Domain/query",{"ids":["domain"]},"0"]`
		case bytes.Contains(body, []byte("x:Account/query")):
			answer = `["x:Account/query",{"ids":["info"]},"0"]`
		case bytes.Contains(body, []byte("x:Account/get")):
			answer = `["x:Account/get",{"list":[{"id":"info","@type":"User","name":"info","domainId":"domain"}]},"0"]`
		case bytes.Contains(body, []byte("x:AppPassword/set")):
			made.Add(1)
			answer = `["x:AppPassword/set",{"created":{"p":{"id":"new","secret":"fixture"}}},"0"]`
		}
		_, _ = io.WriteString(w, `{"methodResponses":[`+answer+`]}`)
	}))
	defer srv.Close()
	e := newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20, ProvisionURL: srv.URL, ProvisionToken: "token"}
	})
	dan := e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	r := must(t, c.do("POST", "/api/v1/mail/accounts", map[string]string{"address": srv.URL, "username": address, "secret": "what dan typed", "auth": "password"}), 201)
	box := int64(r.body["account"].(map[string]any)["id"].(float64))
	profile := func() error {
		t.Helper()
		var ap int64
		if err := e.app.Pool.QueryRow(t.Context(), `INSERT INTO app_passwords(user_id,name,token_hash) VALUES ($1,'Profile',sha256(gen_random_uuid()::text::bytea)) RETURNING id`, dan.ID).Scan(&ap); err != nil {
			t.Fatal(err)
		}
		_, err := e.app.MailProv.DeviceMailboxes(t.Context(), mailapp.User{ID: dan.ID}, mailprov.ProfilePassword{ID: ap, Scope: "dav"}, []int64{box}, "iPhone")
		return err
	}
	if err := profile(); err != nil || made.Load() != 1 {
		t.Fatalf("while the password is right: %v, %d made", err, made.Load())
	}
	changed.Store(true)
	for _, when := range []string{"not noticed yet", "signed out"} {
		if err := profile(); !errors.Is(err, mailprov.ErrNotOffered) || made.Load() != 1 {
			t.Fatalf("%s: %v, %d made", when, err, made.Load())
		}
		if got := offeredBoxes(t, c, "/api/v1/me/dav-profile/mailboxes"); len(got) != 0 {
			t.Fatalf("%s: offered %v", when, got)
		}
	}
}

// TestMailInProfileDefaultOn: mail in phone profiles is on with nothing
// saved (a new install): the admin page says so and the person's mailbox
// is offered. An admin can switch it off, and then nothing is offered;
// a save that leaves the switch out keeps it as it is.
func TestMailInProfileDefaultOn(t *testing.T) {
	e, host, add := mailboxEnv(t)
	add(host, "dan@example.org", "password", true)
	a := e.appClient()
	must(t, a.signin("dan", pw), 200)
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)

	if r := must(t, admin.do("GET", "/api/v1/admin/mail/provisioning", nil), 200); r.body["settings"].(map[string]any)["mailInProfile"] != true {
		t.Fatalf("default: %s", r.raw)
	}
	if got := offeredBoxes(t, a, "/api/v1/native/dav-profile/mailboxes"); len(got) != 1 {
		t.Fatalf("offered by default: %v", got)
	}
	off := map[string]any{"enabled": false, "domain": "example.org", "pattern": "first.last", "quotaMb": 0, "retentionDays": 30, "mailInProfile": false}
	if r := must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", off), 200); r.body["settings"].(map[string]any)["mailInProfile"] != false {
		t.Fatalf("switched off: %s", r.raw)
	}
	if got := offeredBoxes(t, a, "/api/v1/native/dav-profile/mailboxes"); len(got) != 0 {
		t.Fatalf("offered while off: %v", got)
	}
	// A save that leaves the switch out keeps it as it is, never reads
	// as off (or on).
	delete(off, "mailInProfile")
	if r := must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", off), 200); r.body["settings"].(map[string]any)["mailInProfile"] != false {
		t.Fatalf("a save without the switch: %s", r.raw)
	}
}

// The owner made two profiles. The first is installed, and the second
// loses its chosen mailbox before the one-time link is opened.
func TestDavProfileMailboxGoneBeforeDownload(t *testing.T) {
	e, host, add := mailboxEnv(t)
	add(host, "dan@example.org", "password", true)
	web := e.client()
	must(t, web.signin("dan", pw), 200)
	app := e.appClient()
	must(t, app.signin("dan", pw), 200)
	issued := must(t, web.do("POST", "/api/v1/me/dav-profile", map[string]string{"device": "Mac"}), 201)
	if res, _ := profileGet(t, issued.body["url"].(string)); res.StatusCode != 200 {
		t.Fatalf("first profile: %d", res.StatusCode)
	}
	offered := offeredBoxes(t, web, "/api/v1/me/dav-profile/mailboxes")
	if len(offered) != 1 {
		t.Fatalf("offered %d mailboxes", len(offered))
	}
	box := int64(offered[0]["id"].(float64))
	r := must(t, web.do("POST", "/api/v1/me/dav-profile", map[string]any{"device": "iPhone", "mailboxes": []int64{box}}), 201)
	path := func(id any) string { return "/api/v1/native/dav-accounts/" + itoa(int64(id.(float64))) }
	must(t, app.do("GET", path(r.body["id"]), nil), 200)
	if cmd, err := e.app.Pool.Exec(t.Context(), "DELETE FROM mail_accounts WHERE id=$1", box); err != nil || cmd.RowsAffected() != 1 {
		t.Fatalf("remove mailbox: %v", err)
	}
	for i := range 2 {
		res, _ := profileGet(t, r.body["url"].(string))
		if res.StatusCode != 404 {
			t.Fatalf("attempt %d: %d", i+1, res.StatusCode)
		}
	}
	must(t, app.do("GET", path(issued.body["id"]), nil), 200)
	if got := app.do("GET", path(r.body["id"]), nil).status; got != 404 {
		t.Errorf("the undelivered profile left an app password behind: status %d, want 404", got)
	}
}
