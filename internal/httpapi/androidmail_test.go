package httpapi_test

import (
	"fmt"
	"testing"
	"time"

	"hearth/internal/config"
)

// Settings, Set up Android: a phone's own Exchange setup (the Gmail app)
// is given the address, Hearth Mail's host and a Mail app password. The
// server's part: it names the host (MAIL_PROVISION_URL's, as the Apple
// profile does) only to a person who can sign in to mail, the password
// is made for mail only after a recent password confirmation, it signs
// in, and revoking it in App passwords ends it at the next sign-in.
func TestAndroidMailSetup(t *testing.T) {
	withHost := func(c *config.Config) {
		c.Sessions.Confirm = 1500 * time.Millisecond
		c.Mailboxes.ProvisionURL, c.Mailboxes.ProvisionToken = "https://Mail.Corp.Example", "provision-key"
	}
	e, srv := channelEnv(t, withHost)
	ada := e.user("ada", false, "user")
	e.setNative(ada.ID, "ada@corp.example")
	a := e.client()
	must(t, a.signin("ada", pw), 200)
	sec := must(t, a.do("GET", "/api/v1/me/security", nil), 200).body
	if sec["mailScope"] != true || sec["mailServer"] != "mail.corp.example" {
		t.Fatalf("the setup's server for a person with a native mailbox: mailScope %v, mailServer %v; want mail.corp.example", sec["mailScope"], sec["mailServer"])
	}

	// Made only after the password is confirmed again.
	time.Sleep(1600 * time.Millisecond)
	ask := map[string]string{"name": "Pixel", "scope": "mail"}
	if r := must(t, a.do("POST", "/api/v1/me/app-passwords", ask), 403); r.code() != "confirm_required" {
		t.Fatalf("a Mail password from a session not confirmed lately: %s", r.code())
	}
	must(t, a.do("POST", "/api/v1/auth/confirm", map[string]string{"password": pw}), 200)
	r := must(t, a.do("POST", "/api/v1/me/app-passwords", ask), 200)
	made := r.body["appPassword"].(map[string]any)
	secret := r.body["secret"].(string)
	if made["scope"] != "mail" || r.body["loginName"] != "ada@corp.example" {
		t.Fatalf("the setup's password: scope %v, address %v", made["scope"], r.body["loginName"])
	}
	if status, body, _ := mailAuth(t, srv, "ada@corp.example", secret, "activesync", "198.51.100.4"); status != 200 || body["account"] != "ada@corp.example" {
		t.Fatalf("the phone signs in with it: %d %v", status, body)
	}

	// It is an ordinary entry in App passwords, and revoking it there
	// ends it.
	listed := false
	for _, x := range must(t, a.do("GET", "/api/v1/me/security", nil), 200).body["appPasswords"].([]any) {
		if ap := x.(map[string]any); ap["name"] == "Pixel" && ap["scope"] == "mail" {
			listed = true
		}
	}
	if !listed {
		t.Fatal("the setup's password is not in App passwords")
	}
	must(t, a.do("DELETE", fmt.Sprintf("/api/v1/me/app-passwords/%d", int64(made["id"].(float64))), nil), 204)
	if status, body, _ := mailAuth(t, srv, "ada@corp.example", secret, "activesync", "198.51.100.4"); status != 401 {
		t.Fatalf("a revoked setup password: %d %v", status, body)
	}

	// Not offered to a person without a native mailbox.
	e.user("cy", false, "user")
	c := e.client()
	must(t, c.signin("cy", pw), 200)
	if s := must(t, c.do("GET", "/api/v1/me/security", nil), 200).body; s["mailServer"] != nil {
		t.Fatalf("the setup offered without a native mailbox: %v", s["mailServer"])
	}

	// Not offered without the channel: the same rule as the Mail choice.
	plain := newEnv(t, withHost)
	pa := plain.user("ada", false, "user")
	plain.setNative(pa.ID, "ada@corp.example")
	p := plain.client()
	must(t, p.signin("ada", pw), 200)
	if s := must(t, p.do("GET", "/api/v1/me/security", nil), 200).body; s["mailScope"] != false || s["mailServer"] != nil {
		t.Fatalf("the setup offered without the channel: mailScope %v, mailServer %v", s["mailScope"], s["mailServer"])
	}

	// With the channel but without Hearth Mail's address there is no host
	// to give: Mail passwords stay, the setup is not offered.
	nohost, _ := channelEnv(t)
	na := nohost.user("ada", false, "user")
	nohost.setNative(na.ID, "ada@corp.example")
	n := nohost.client()
	must(t, n.signin("ada", pw), 200)
	if s := must(t, n.do("GET", "/api/v1/me/security", nil), 200).body; s["mailScope"] != true || s["mailServer"] != nil {
		t.Fatalf("without MAIL_PROVISION_URL: mailScope %v, mailServer %v", s["mailScope"], s["mailServer"])
	}
}
