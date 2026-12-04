package httpapi_test

import (
	"context"
	"os"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/mailapp"
	"hearth/internal/mailprov"
	"hearth/internal/users"
)

// TestMailProvisioning: with Hearth Mail connected and the settings
// switched on, an accepted invitation makes the member's mailbox on the
// mail server (the pattern's address, the quota, externalId) and
// connects it as their native mailbox; running it again makes nothing
// more; deleting the account locks the mailbox and keeps it for the
// retention period, then deletes it. Against the throwaway mail server
// (scripts/mail-server.sh, with its admin's API key); skipped without it.
func TestMailProvisioning(t *testing.T) {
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
	remote := mailprov.NewClient(url, tok, nil)

	// A domain the server does not host is refused; then switched on.
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", map[string]any{"enabled": true, "domain": "nowhere.example", "pattern": "first.last", "quotaMb": 100, "retentionDays": 0}), 422)
	r := must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", map[string]any{"enabled": true, "domain": "Example.org", "pattern": "first.last", "quotaMb": 100, "retentionDays": 0}), 200)
	if r.body["settings"].(map[string]any)["domain"] != "example.org" || r.body["status"].(map[string]any)["connected"] != true {
		t.Fatal(r.raw)
	}

	// accept invites an address and accepts it as name.
	in, err := e.app.Users.Inviter(ctx, users.User{ID: boss.ID, Username: "boss", IsAdmin: true})
	if err != nil {
		t.Fatal(err)
	}
	accept := func(email, name, username string) users.User {
		t.Helper()
		if _, err := e.app.Users.CreateInvite(ctx, in, users.NewInvite{Email: email, DisplayName: name, Days: 7}); err != nil {
			t.Fatal(err)
		}
		must(t, e.client().do("POST", "/api/v1/invite/accept", map[string]string{"token": inviteLink(t, mail), "username": username, "password": pw}), 200)
		return mustUser(t, e, username)
	}
	ada := accept("ada@hospital.org", "Ada Lovelace", "ada")
	// The acceptance queued the work; the jobs runner is not running in
	// this test, so it is done here.
	var queued int
	if err := e.app.Pool.QueryRow(ctx, "SELECT count(*) FROM jobs WHERE kind = 'mail.provision' AND key = $1", itoa(ada.ID)).Scan(&queued); err != nil || queued != 1 {
		t.Fatalf("queued %d %v", queued, err)
	}
	if err := e.app.MailProv.Provision(ctx, ada.ID); err != nil {
		t.Fatal(err)
	}
	native := func(u users.User) mailapp.MailAccount {
		t.Helper()
		list, err := e.app.Mail.Accounts(ctx, mailapp.User{ID: u.ID, Username: u.Username})
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range list {
			if a.Native {
				return a
			}
		}
		t.Fatalf("%s has no native mailbox", u.Username)
		return mailapp.MailAccount{}
	}
	if a := native(ada); a.Username != "ada.lovelace@example.org" || a.Error != "" {
		t.Fatalf("native: %+v", a)
	}
	remoteID, err := remote.ByExternalID(ctx, "hearth:"+itoa(ada.ID))
	if err != nil || remoteID == "" {
		t.Fatalf("on the server: %q %v", remoteID, err)
	}
	// Again: nothing new (the native mailbox is there).
	if err := e.app.MailProv.Provision(ctx, ada.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := e.app.Mail.Accounts(ctx, mailapp.User{ID: ada.ID}); len(list) != 1 {
		t.Fatalf("%d mailboxes", len(list))
	}
	// A second Ada Lovelace gets the next address.
	ada2 := accept("ada2@hospital.org", "Ada Lovelace", "ada2")
	if err := e.app.MailProv.Provision(ctx, ada2.ID); err != nil {
		t.Fatal(err)
	}
	if a := native(ada2); a.Username != "ada.lovelace2@example.org" {
		t.Fatalf("second: %+v", a)
	}

	// A legal hold on ada2 (O7) reaches her mailbox as the mail server's
	// own hold; released, it is released there.
	if err := e.app.Policies.PutHold(ctx, audit.Actor{Name: "test"}, ada2.ID, "Case 3"); err != nil {
		t.Fatal(err)
	}
	if err := e.app.MailProv.PlaceHolds(ctx, 0); err != nil {
		t.Fatal(err)
	}
	ref := "hearth:hold:" + itoa(ada2.ID)
	held, err := remote.HoldByReference(ctx, ref)
	if err != nil || held == "" {
		t.Fatalf("no hold on the mail server: %q %v", held, err)
	}
	if h := must(t, admin.do("GET", "/api/v1/admin/holds", nil), 200).body["holds"].([]any); len(h) != 1 || h[0].(map[string]any)["mailHeld"] != true {
		t.Fatalf("holds: %v", h)
	}
	if err := e.app.MailProv.PlaceHolds(ctx, 0); err != nil { // again: nothing new
		t.Fatal(err)
	}
	if err := e.app.Policies.ReleaseHold(ctx, audit.Actor{Name: "test"}, ada2.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.app.MailProv.ReleaseMailHold(ctx, held); err != nil {
		t.Fatal(err)
	}
	if again, err := remote.HoldByReference(ctx, ref); err != nil || again != "" {
		t.Fatalf("still held on the mail server: %q %v", again, err)
	}

	// Deleted with a retention of 30 days: kept, locked.
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", map[string]any{"enabled": true, "domain": "example.org", "pattern": "first.last", "quotaMb": 100, "retentionDays": 30}), 200)
	if _, err := e.app.Users.Delete(ctx, audit.Actor{Name: "test"}, ada.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.app.MailProv.Retained(ctx); err != nil {
		t.Fatal(err)
	}
	var locked bool
	var deleteAt time.Time
	if err := e.app.Pool.QueryRow(ctx, "SELECT locked, delete_at FROM mail_provisioned WHERE remote_id = $1", remoteID).Scan(&locked, &deleteAt); err != nil {
		t.Fatal(err)
	}
	if !locked || time.Until(deleteAt) < 29*24*time.Hour {
		t.Fatalf("kept: locked %v until %s", locked, deleteAt)
	}
	if id, _ := remote.ByExternalID(ctx, "hearth:"+itoa(ada.ID)); id != remoteID {
		t.Fatal("deleted before its time")
	}
	// Its time comes: deleted on the server and here.
	if _, err := e.app.Pool.Exec(ctx, "UPDATE mail_provisioned SET delete_at = now() - interval '1 minute' WHERE remote_id = $1", remoteID); err != nil {
		t.Fatal(err)
	}
	if err := e.app.MailProv.Retained(ctx); err != nil {
		t.Fatal(err)
	}
	if id, _ := remote.ByExternalID(ctx, "hearth:"+itoa(ada.ID)); id != "" {
		t.Fatal("still on the server")
	}
	// Retention 0: the next member's mailbox goes at the next round.
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", map[string]any{"enabled": true, "domain": "example.org", "pattern": "first.last", "quotaMb": 100, "retentionDays": 0}), 200)
	if _, err := e.app.Users.Delete(ctx, audit.Actor{Name: "test"}, ada2.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.app.MailProv.Retained(ctx); err != nil {
		t.Fatal(err)
	}
	if id, _ := remote.ByExternalID(ctx, "hearth:"+itoa(ada2.ID)); id != "" {
		t.Fatal("retention 0 kept it")
	}
	// Switched off: a new member gets nothing queued.
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", map[string]any{"enabled": false, "domain": "example.org", "pattern": "first.last", "quotaMb": 100, "retentionDays": 0}), 200)
	cy := accept("cy@hospital.org", "Cy", "cy")
	if err := e.app.Pool.QueryRow(ctx, "SELECT count(*) FROM jobs WHERE kind = 'mail.provision' AND key = $1", itoa(cy.ID)).Scan(&queued); err != nil || queued != 0 {
		t.Fatalf("queued while off: %d %v", queued, err)
	}
}
