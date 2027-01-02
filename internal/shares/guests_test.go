package shares_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/shares"
	"hearth/internal/users"
)

// TestShareWithAddress: an address that is no account makes a guest and
// mails them where to sign in; the same address again is the same
// guest; a member's address is that member, without a mail; placeholder
// addresses are refused and never mailed; guests cannot invite.
func TestShareWithAddress(t *testing.T) {
	e := newEnv(t, true)
	dan := e.user("dan", "user")
	e.files.Mkdir(e.ctx, dan, "/Paper")
	e.files.Mkdir(e.ctx, dan, "/Data")

	sh, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Paper", Type: shares.TypeGuest, WithText: "Ada.Obi+review@Uni.example.ac.uk"})
	if err != nil {
		t.Fatal(err)
	}
	if sh.Type != shares.TypeUser || !sh.WithGuest {
		t.Fatalf("not a share with a guest: %+v", sh)
	}
	g, err := e.us.Get(e.ctx, sh.WithID)
	if err != nil || g.Kind != users.KindGuest || g.Email != "ada.obi+review@uni.example.ac.uk" || g.Username != "ada.obi-review@uni.example.ac.uk" {
		t.Fatalf("the guest: %+v %v", g, err)
	}
	if len(e.mail.sent) != 1 || e.mail.sent[0].To != "ada.obi+review@uni.example.ac.uk" ||
		!strings.Contains(e.mail.sent[0].Text, "https://hearth.test/files/shared?guest=ada.obi%2Breview%40uni.example.ac.uk") ||
		!strings.Contains(e.mail.sent[0].Text, "code sent to this address") {
		t.Fatalf("the invitation: %+v", e.mail.sent)
	}
	// The guest reads it.
	gu := files.User{ID: g.ID, Username: g.Username, Guest: true}
	if _, err := e.files.Stat(e.ctx, gu, "/Paper"); err != nil {
		t.Fatalf("the guest cannot see it: %v", err)
	}

	// The same address again: the same guest, mailed again.
	again, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Data", Type: shares.TypeGuest, WithText: "ada.obi+review@uni.example.ac.uk"})
	if err != nil || again.WithID != g.ID || len(e.mail.sent) != 2 {
		t.Fatalf("again: %+v %v (%d mails)", again, err, len(e.mail.sent))
	}

	// A member's address is the member: no guest, no mail.
	eve, err := e.us.Create(e.ctx, audit.Actor{}, users.NewUser{Username: "eve", Email: "eve@hospital.org", Password: "long enough password"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Paper", Type: shares.TypeGuest, WithText: "EVE@hospital.org"})
	if err != nil || m.WithID != eve.ID || m.WithGuest || len(e.mail.sent) != 2 {
		t.Fatalf("member: %+v %v (%d mails)", m, err, len(e.mail.sent))
	}

	// Placeholders: refused, no account made, nothing mailed.
	for _, a := range []string{"someone@example.com", "x@test.example", "nobody@localhost"} {
		if _, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Paper", Type: shares.TypeGuest, WithText: a}); err == nil {
			t.Fatalf("%s accepted", a)
		}
		if _, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Paper", Type: shares.TypeEmail, WithText: a}); !errors.Is(err, users.ErrPlaceholder) {
			t.Fatalf("link by mail to %s: %v", a, err)
		}
	}
	if len(e.mail.sent) != 2 {
		t.Fatalf("mailed a placeholder: %+v", e.mail.sent[2:])
	}
	// A guest invites nobody.
	if _, err := e.sh.Create(e.ctx, gu, shares.Request{Path: "/Paper", Type: shares.TypeGuest, WithText: "bo@uni.example.ac.uk"}); !errors.Is(err, shares.ErrGuest) {
		t.Fatalf("guest invited: %v", err)
	}
}

// TestShareWithAddressNoMail: with mail off nobody outside can be
// invited (they could never sign in), and no guest is left behind.
func TestShareWithAddressNoMail(t *testing.T) {
	e := newEnv(t, false)
	dan := e.user("dan", "user")
	e.files.Mkdir(e.ctx, dan, "/Paper")
	_, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Paper", Type: shares.TypeGuest, WithText: "ada@uni.example.ac.uk"})
	var f *fault.Error
	if !errors.As(err, &f) || f.Code != "mail_off" {
		t.Fatalf("mail off: %v", err)
	}
	if _, err := e.q.FindUserByLogin(e.ctx, "ada@uni.example.ac.uk"); err == nil {
		t.Fatal("a guest was made with mail off")
	}
}

// TestIdleGuests: a guest with no sign-in for the idle time is switched
// off and the people sharing with them told; members, recent guests and
// a guest invited again stay or come back.
func TestIdleGuests(t *testing.T) {
	e := newEnv(t, true)
	dan, old := e.user("dan", "user"), e.user("oldmember", "user")
	e.files.Mkdir(e.ctx, dan, "/Paper")
	sh, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Paper", Type: shares.TypeGuest, WithText: "ada@uni.example.ac.uk"})
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Paper", Type: shares.TypeGuest, WithText: "bo@uni.example.ac.uk"})
	if err != nil {
		t.Fatal(err)
	}
	// 0 switches nobody off.
	if n, err := e.us.SwitchOffIdleGuests(e.ctx, 0); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	// Ada last signed in 200 days ago, the old member not in a year.
	backdate(t, e, sh.WithID, 200*24*time.Hour)
	backdate(t, e, old.ID, 400*24*time.Hour)
	n, err := e.us.SwitchOffIdleGuests(e.ctx, 180*24*time.Hour)
	if err != nil || n != 1 {
		t.Fatalf("switched off %d: %v", n, err)
	}
	if u, _ := e.us.Get(e.ctx, sh.WithID); !u.Disabled {
		t.Fatal("ada is still on")
	}
	for _, id := range []int64{fresh.WithID, old.ID} {
		if u, _ := e.us.Get(e.ctx, id); u.Disabled {
			t.Fatalf("%s switched off", u.Username)
		}
	}
	notes, err := e.q.ListNotifications(e.ctx, store.ListNotificationsParams{UserID: dan.ID, Without: []string{}, Lim: 5})
	if err != nil || len(notes) == 0 || !strings.Contains(notes[0].Subject, "ada@uni.example.ac.uk") {
		t.Fatalf("dan was not told: %+v %v", notes, err)
	}
	// Shared with again: switched back on.
	e.files.Mkdir(e.ctx, dan, "/More")
	if _, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/More", Type: shares.TypeGuest, WithText: "ada@uni.example.ac.uk"}); err != nil {
		t.Fatal(err)
	}
	if u, _ := e.us.Get(e.ctx, sh.WithID); u.Disabled {
		t.Fatal("ada was not switched back on")
	}

	// Switched off by an admin, also after the round did, or deleted and
	// kept for a while: sharing is refused and opens nothing.
	boss := audit.Actor{Name: "boss"}
	refused := func(what string) {
		t.Helper()
		_, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/More", Type: shares.TypeGuest, WithText: "ada@uni.example.ac.uk"})
		if f, ok := fault.As(err); !ok || f.Code != "recipient_unknown" {
			t.Fatalf("%s: %v", what, err)
		}
		if u, _ := e.us.Get(e.ctx, sh.WithID); !u.Disabled {
			t.Fatalf("%s: switched back on by a member", what)
		}
	}
	backdate(t, e, sh.WithID, 200*24*time.Hour)
	if n, err := e.us.SwitchOffIdleGuests(e.ctx, 180*24*time.Hour); err != nil || n != 1 {
		t.Fatalf("switched off %d: %v", n, err)
	}
	if _, err := e.pool.Exec(e.ctx, "UPDATE users SET deleted_at = now() WHERE id = $1", sh.WithID); err != nil {
		t.Fatal(err)
	}
	refused("waiting to be deleted")
	if _, err := e.pool.Exec(e.ctx, "UPDATE users SET deleted_at = NULL WHERE id = $1", sh.WithID); err != nil {
		t.Fatal(err)
	}
	if err := e.us.SetDisabled(e.ctx, boss, sh.WithID, true); err != nil {
		t.Fatal(err)
	}
	refused("switched off by an admin")
}

// backdate sets an account's last sign-in (and making) that long ago.
func backdate(t *testing.T, e *env, id int64, ago time.Duration) {
	t.Helper()
	if _, err := e.pool.Exec(e.ctx, "UPDATE users SET last_login_at = now() - $2 * interval '1 second', created_at = now() - $2 * interval '1 second' WHERE id = $1",
		id, int64(ago.Seconds())); err != nil {
		t.Fatal(err)
	}
}
