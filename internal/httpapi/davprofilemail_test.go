package httpapi_test

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"

	"hearth/internal/config"
	"hearth/internal/mailprov"
	"hearth/internal/users"
)

// TestDavProfileMail: with mail in profiles on, the profile offers the
// person's own Hearth Mail mailbox (chosen), carries it as an Exchange
// account whose password is an app password of that mailbox, refuses a
// mailbox not offered, and revoking the profile's access revokes the
// mailbox password on the mail server too. Off, nothing is offered.
// Against the throwaway mail server (scripts/mail-server.sh); skipped
// without it.
func TestDavProfileMail(t *testing.T) {
	url, tok := os.Getenv("MAIL_TEST_JMAP_URL"), os.Getenv("MAIL_TEST_ADMIN_TOKEN")
	if url == "" || tok == "" {
		t.Skip("needs the throwaway mail server (scripts/mail-server.sh) with its API key")
	}
	e := newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20, OAuthClients: map[string]string{}, ProvisionURL: url, ProvisionToken: tok}
	})
	ctx := context.Background()
	mail := &codeMail{}
	e.app.Users.SetMailer(mail, e.base)
	boss := e.user("boss", true, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	settings := map[string]any{"enabled": true, "domain": "example.org", "pattern": "first.last", "quotaMb": 100, "retentionDays": 0}
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", settings), 200)

	in, err := e.app.Users.Inviter(ctx, users.User{ID: boss.ID, Username: "boss", IsAdmin: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Users.CreateInvite(ctx, in, users.NewInvite{Email: "nora@hospital.org", DisplayName: "Nora Profile", Days: 7}); err != nil {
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
	remote := mailprov.NewClient(url, tok, nil)
	remoteID, err := remote.ByExternalID(ctx, "hearth:"+itoa(nora.ID))
	if err != nil || remoteID == "" {
		t.Fatalf("on the server: %q %v", remoteID, err)
	}
	t.Cleanup(func() { _ = remote.Destroy(context.Background(), remoteID) })
	a := e.appClient()
	must(t, a.signin("nora", pw), 200)

	// Off: nothing offered.
	if r := must(t, a.do("GET", "/api/v1/native/dav-profile/mailboxes", nil), 200); len(r.body["mailboxes"].([]any)) != 0 {
		t.Fatalf("offered while off: %s", r.raw)
	}
	settings["mailInProfile"] = true
	if r := must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", settings), 200); r.body["settings"].(map[string]any)["mailInProfile"] != true {
		t.Fatal(r.raw)
	}
	r := must(t, a.do("GET", "/api/v1/native/dav-profile/mailboxes", nil), 200)
	boxes := r.body["mailboxes"].([]any)
	if len(boxes) != 1 || boxes[0].(map[string]any)["address"] != "nora.profile@example.org" || boxes[0].(map[string]any)["chosen"] != true {
		t.Fatalf("offered: %s", r.raw)
	}
	boxID := boxes[0].(map[string]any)["id"].(float64)

	// A mailbox that is not offered is refused.
	must(t, a.do("POST", "/api/v1/native/dav-profile", map[string]any{"device": "iPhone", "mailboxes": []float64{boxID + 1000}}), 422)

	r = must(t, a.do("POST", "/api/v1/native/dav-profile", map[string]any{"device": "iPhone", "mailboxes": []float64{boxID}}), 201)
	apID := int64(r.body["id"].(float64))
	res, body := profileGet(t, r.body["url"].(string))
	if res.StatusCode != 200 {
		t.Fatalf("download: %d %s", res.StatusCode, body)
	}
	// The payload's fields are checked in internal/mobileconfig; here,
	// that the mailbox is in it.
	for _, want := range []string{"com.apple.eas.account", "<string>nora.profile@example.org</string>",
		"<string>localhost.dav.nora.mail.nora.profile@example.org</string>"} {
		if !strings.Contains(body, want) {
			t.Errorf("profile lacks %q", want)
		}
	}
	secret := between(body, "<key>Password</key>", "</string>")
	jmapAuth := func() int {
		t.Helper()
		req, _ := http.NewRequest("GET", strings.TrimRight(url, "/")+"/.well-known/jmap", nil)
		req.SetBasicAuth("nora.profile@example.org", secret)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if code := jmapAuth(); code != 200 {
		t.Fatalf("the profile's mail password signs in: %d (%q)", code, secret)
	}

	// Revoking the profile's access revokes its mail password.
	must(t, a.do("DELETE", "/api/v1/native/dav-accounts/"+itoa(apID), nil), 204)
	if err := e.app.MailProv.SweepDevicePasswords(ctx); err != nil {
		t.Fatal(err)
	}
	if code := jmapAuth(); code != 401 {
		t.Fatalf("after the revoke the mail password still answers %d", code)
	}
	var left int
	if err := e.app.Pool.QueryRow(ctx, "SELECT count(*) FROM mail_device_passwords").Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d rows left (%v)", left, err)
	}
}
