package httpapi_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/mailapp"
)

// TestMailPolicy: a group's mail policy, enforced on the server. Under
// "allowed domains only" a mailbox on another domain is refused when it
// is added, and one added before is switched off at its next use (its
// state says so, the person is told, nothing is removed); the native
// mailbox is never refused; "organisation mail only" allows none but
// it; the strictest of everyone's and the groups' wins; taking the
// policy away lets the mailbox work again. Against the throwaway JMAP
// server's test mailboxes (all on example.org).
func TestMailPolicy(t *testing.T) {
	base, users := mailTestEnv(t)
	e := newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20, OAuthClients: map[string]string{}}
	})
	ctx := context.Background()
	e.user("boss", true, "")
	nurse := e.user("nurse", false, "user")
	ward := groupID(t, e, "Ward 4")
	if err := e.app.Users.SetGroups(ctx, audit.Actor{Name: "test"}, nurse.ID, []int64{ward}); err != nil {
		t.Fatal(err)
	}
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	c := e.client()
	must(t, c.signin("nurse", pw), 200)
	add := func(i int) resp {
		return c.do("POST", "/api/v1/mail/accounts", map[string]string{"address": base, "username": users[i].login, "secret": users[i].password, "auth": "password"})
	}
	first := must(t, add(0), 201).body["account"].(map[string]any)
	id := int(first["id"].(float64))
	session := func() resp { return c.do("GET", fmt.Sprintf("/api/v1/mail/accounts/%d/session", id), nil) }
	must(t, session(), 200)

	// Allowed domains only, not example.org: the next add is refused, and
	// the mailbox already there is switched off at its next use.
	setPolicy(t, admin, ward, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "mailMode": "domains", "mailDomains": []string{"Hospital.org"}})
	if r := add(1); r.status != 403 || r.code() != "mail_policy" {
		t.Fatalf("added under the policy: %d %s", r.status, r.raw)
	}
	if r := session(); r.status != 403 || r.code() != "mail_policy" {
		t.Fatalf("used under the policy: %d %s", r.status, r.raw)
	}
	list := must(t, c.do("GET", "/api/v1/mail/accounts", nil), 200).body["accounts"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["error"] != "Switched off by your organisation" {
		t.Fatalf("state: %v", list)
	}
	if n := must(t, c.do("GET", "/api/v1/notifications", nil), 200).raw; !strings.Contains(string(n), "Your organisation switched off") {
		t.Fatalf("no notice: %s", n)
	}
	// The domain allowed: it works again.
	setPolicy(t, admin, ward, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "mailMode": "domains", "mailDomains": []string{"example.org"}})
	must(t, session(), 200)
	if l := must(t, c.do("GET", "/api/v1/mail/accounts", nil), 200).body["accounts"].([]any); l[0].(map[string]any)["error"] != "" {
		t.Fatalf("still off: %v", l)
	}
	// Everyone's "organisation mail only" is stricter than the group's.
	setPolicy(t, admin, 0, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "mailMode": "organisation"})
	must(t, session(), 403)
	// The native mailbox is never refused.
	u := mailapp.User{ID: nurse.ID, Username: nurse.Username}
	if _, err := e.app.Mail.SetNative(ctx, u, base, users[2].login, users[2].password); err != nil {
		t.Fatalf("native under the policy: %v", err)
	}
	// A list of domains needs one; a mode that does not exist is refused.
	must(t, admin.do("PUT", "/api/v1/admin/security/policies/0", map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "mailMode": "domains"}), 422)
	must(t, admin.do("PUT", "/api/v1/admin/security/policies/0", map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "mailMode": "nobody"}), 422)
	// No policy: back to work, nothing was removed.
	must(t, admin.do("DELETE", "/api/v1/admin/security/policies/0", nil), 204)
	must(t, admin.do("DELETE", "/api/v1/admin/security/policies/"+itoa(ward), nil), 204)
	must(t, session(), 200)
	if l := must(t, c.do("GET", "/api/v1/mail/accounts", nil), 200).body["accounts"].([]any); len(l) != 2 {
		t.Fatalf("mailboxes: %v", l)
	}
}

