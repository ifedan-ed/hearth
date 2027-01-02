package httpapi_test

import (
	"context"
	"net/http"
	"os"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/mailapp"
)

// On a mail server that checks its mailboxes' own passwords: disabling a
// person shuts their mailbox to a phone's password too, and enabling opens
// it to the same password and connects their web Mail again. A mailbox
// left signed out is connected by the next check as well.
func TestMailDisabledPerson(t *testing.T) {
	ownPasswords(t)
	e, admin, remote, _, dom, domID := reconcileEnv(t)
	ctx := context.Background()
	e.user("dan", false, "")
	dan := e.setProfile("dan", "Dan Field", "")
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", reconcileOn(map[string]any{"enabled": true, "domain": dom, "pattern": "first.last", "quotaMb": 100, "retentionDays": 30})), 200)
	if _, err := e.app.MailProv.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	address := "dan.field@" + dom
	box := directoryOf(t, remote, domID)[address]
	phone, err := remote.CreateAppPassword(ctx, box.ID, "Phone")
	if err != nil {
		t.Fatal(err)
	}
	signIn := func() int {
		t.Helper()
		req, _ := http.NewRequest("GET", os.Getenv("MAIL_TEST_JMAP_URL")+"/jmap/session", nil)
		req.SetBasicAuth(address, phone.Secret)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	signedOut := func() bool {
		t.Helper()
		list, err := e.app.Mail.Accounts(ctx, mailapp.User{ID: dan.ID, Username: "dan"})
		if err != nil || len(list) != 1 {
			t.Fatalf("%d accounts: %v", len(list), err)
		}
		return list[0].NeedsSignIn
	}
	// The mail server refused web Mail's sign-in meanwhile.
	refused := func() {
		t.Helper()
		if _, err := e.app.Pool.Exec(ctx, `UPDATE mail_accounts SET needs_signin = true WHERE user_id = $1`, dan.ID); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(30 * time.Second); !ok(); time.Sleep(200 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal(what)
			}
		}
	}
	if got := signIn(); got != 200 {
		t.Fatalf("the phone before: %d", got)
	}
	e.runJobs()
	if err := e.app.Users.SetDisabled(ctx, audit.Actor{}, dan.ID, true); err != nil {
		t.Fatal(err)
	}
	// (401 from Hearth Mail, 403 from the servers it comes from.)
	wait("a disabled person's phone still signs in", func() bool { got := signIn(); return got == 401 || got == 403 })
	refused()
	if err := e.app.Users.SetDisabled(ctx, audit.Actor{}, dan.ID, false); err != nil {
		t.Fatal(err)
	}
	wait("the phone does not sign in after enabling", func() bool { return signIn() == 200 })
	wait("web Mail stays signed out after enabling", func() bool { return !signedOut() })

	refused()
	if _, err := e.app.MailProv.Reconcile(ctx); err != nil || signedOut() {
		t.Fatalf("the check left the mailbox signed out: %v", err)
	}

	// Another mailbox assigned to them while they are disabled is shut too;
	// left without an account, it opens to the password an admin gives it.
	const oldPw, newPw = "shop-own-password-1", "shop-new-password-2"
	shop := "shop@" + dom
	id := must(t, admin.do("POST", "/api/v1/admin/mail/domains/"+domID+"/mailboxes", map[string]any{"name": "shop", "fullName": "Shop", "password": oldPw, "quotaMb": 0}), 201).body["id"].(string)
	if err := e.app.Users.SetDisabled(ctx, audit.Actor{}, dan.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := basicStatus(t, shop, oldPw); got != 200 {
		t.Fatalf("the shop's mailbox before: %d", got)
	}
	if _, err := e.app.MailProv.Assign(ctx, audit.Actor{}, id, dan.ID); err != nil {
		t.Fatal(err)
	}
	if got := basicStatus(t, shop, oldPw); got != 401 && got != 403 {
		t.Fatalf("a mailbox assigned to a disabled person: %d", got)
	}
	if err := e.app.MailProv.Unassign(ctx, audit.Actor{}, id); err != nil {
		t.Fatal(err)
	}
	must(t, admin.do("PUT", "/api/v1/admin/mail/mailboxes/"+id+"/password", map[string]string{"password": newPw}), 204)
	if got := basicStatus(t, shop, newPw); got != 200 {
		t.Fatalf("the unassigned mailbox with its new password: %d", got)
	}
}
