package httpapi_test

import (
	"bytes"
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"hearth/internal/audit"
)

// Several mailboxes for one person (internal/mailprov assign.go,
// docs/mail-integration.md) against the throwaway Hearth Mail, with the
// mail domain on Hearth app passwords only (hearthAuthOnly) for the whole
// test: the switch never goes off for an assignment, a move or a
// connection.

// several is profileMail's Hearth and Nora, with the admin's session and
// the helpers the assignments need.
type several struct {
	*profileMail
	boss *client
}

func newSeveral(t *testing.T) *several {
	t.Helper()
	if os.Getenv("MAIL_TEST_HEARTH_MAIL") == "" {
		t.Skip("MAIL_TEST_HEARTH_MAIL not set: the hearthAuthOnly switch and sign-in with Hearth app passwords need a Hearth Mail build (scripts/test.sh with the default image, scripts/mail-image)")
	}
	p := newProfileMail(t, true)
	p.hearthAuthOnly(t, true)
	boss := p.e.client()
	must(t, boss.signin("boss", pw), 200)
	return &several{profileMail: p, boss: boss}
}

// mailbox makes a mailbox on the test's domain as an admin does in
// Administration, Mailboxes, and returns its id on the mail server.
func (s *several) mailbox(t *testing.T, name, password string) string {
	t.Helper()
	r := must(t, s.boss.do("POST", "/api/v1/admin/mail/domains/"+s.domainID+"/mailboxes",
		map[string]any{"name": name, "fullName": name, "password": password, "quotaMb": 0}), 201)
	return r.body["id"].(string)
}

// assign gives the mailbox to a person through the admin's API.
func (s *several) assign(t *testing.T, remoteID string, userID int64) map[string]any {
	t.Helper()
	return must(t, s.boss.do("PUT", "/api/v1/admin/mail/mailboxes/"+remoteID+"/owner", map[string]any{"userId": userID}), 200).body
}

// accounts is a person's mailboxes in their web Mail, by address.
func accountsOf(t *testing.T, c *client) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	for _, a := range must(t, c.do("GET", "/api/v1/mail/accounts", nil), 200).body["accounts"].([]any) {
		m := a.(map[string]any)
		out[strings.ToLower(m["username"].(string))] = m
	}
	return out
}

// mark is the account's externalId on the mail server.
func (s *several) mark(t *testing.T, remoteID string) string {
	t.Helper()
	a, ok, err := s.admin.Account(context.Background(), remoteID)
	if err != nil || !ok {
		t.Fatalf("account %s: %v %v", remoteID, ok, err)
	}
	if a.ExternalID == nil {
		return ""
	}
	return *a.ExternalID
}

// Hearth's answers to the mail server's sign-in question, as the tests
// compare them. A refusal is "invalid" (401) or, once the same wrong
// secret was sent a third time, "locked" (429): only a wrong try is ever
// held back, so both are a no.
const (
	yes = 200
	no  = 401
)

// says is hearthSays with both refusals read as no.
func (s *several) says(t *testing.T, login, secret string) int {
	t.Helper()
	got := s.hearthSays(t, login, secret)
	if got == 429 {
		return no
	}
	return got
}

// importNow runs the password import and fails on an error.
func (s *several) importNow(t *testing.T) {
	t.Helper()
	if _, err := s.e.app.MailProv.ImportPasswords(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// TestSeveralMailboxes: an admin assigns two further mailboxes to Nora
// with no password asked; both are in her web Mail and her phone profile
// at once; each mailbox's own password still signs in to it and to no
// other; her Mail app password opens all of them, one made for a single
// mailbox only that one; a move to another person takes all of it along
// and away from her; an unassigned mailbox is nobody's.
func TestSeveralMailboxes(t *testing.T) {
	ownPasswords(t)
	s := newSeveral(t)
	ctx := context.Background()
	nora := mustUser(t, s.e, "nora")
	const shopPw, socialPw = "the shop's own password 1", "the social one's password 2"
	shop, social := "shop@"+s.domain, "social@"+s.domain
	shopID, socialID := s.mailbox(t, "shop", shopPw), s.mailbox(t, "social", socialPw)

	// Nobody's yet: on a Hearth-checked domain Hearth is asked and knows
	// no owner, so even the right password is refused.
	if got := s.says(t, shop, shopPw); got != 401 {
		t.Fatalf("an unassigned mailbox's password: Hearth says %d, want 401", got)
	}
	// The list says so: no Hearth account.
	r := must(t, s.boss.do("GET", "/api/v1/admin/mail/domains/"+s.domainID+"/contents", nil), 200)
	unowned := 0
	for _, b := range r.body["mailboxes"].([]any) {
		if m := b.(map[string]any); m["notLinked"] == true {
			unowned++
		}
	}
	if unowned != 2 {
		t.Errorf("mailboxes without a Hearth account: %d, want 2: %s", unowned, r.raw)
	}

	// Assigned: no password given, the switch on throughout.
	got := s.assign(t, shopID, nora.ID)
	if got["connected"] != true || got["address"] != shop || got["person"] != "nora" {
		t.Fatalf("assigned: %v", got)
	}
	if got := s.assign(t, socialID, nora.ID); got["connected"] != true {
		t.Fatalf("assigned: %v", got)
	}
	if want := markFor(t, s.e, nora.ID); s.mark(t, shopID) != want || s.mark(t, socialID) != want {
		t.Errorf("marks: %q %q, want %q", s.mark(t, shopID), s.mark(t, socialID), want)
	}
	// Again is harmless.
	if got := s.assign(t, shopID, nora.ID); got["connected"] != true {
		t.Fatalf("assigned again: %v", got)
	}

	// In her web Mail, hers to hide but not to remove, the native one
	// still first; each opens (Hearth's own sign-in, asked of Hearth).
	boxes := accountsOf(t, s.web)
	for _, a := range []string{shop, social} {
		m := boxes[a]
		if m == nil || m["owned"] != true || m["native"] != false || m["needsSignIn"] != false {
			t.Fatalf("%s in Nora's Mail: %v", a, m)
		}
		id := itoa(int64(m["id"].(float64)))
		must(t, s.web.do("GET", "/api/v1/mail/accounts/"+id+"/session", nil), 200)
		must(t, s.web.do("DELETE", "/api/v1/mail/accounts/"+id, nil), 403)
	}
	if boxes[s.native]["native"] != true {
		t.Errorf("the native mailbox: %v", boxes[s.native])
	}
	if !s.hearthAnswered(shop, "jmap", 200) {
		t.Errorf("the mail server never asked Hearth about Hearth's own sign-in to %s", shop)
	}
	// Hidden and shown again, and put in another order.
	shopAcc := itoa(int64(boxes[shop]["id"].(float64)))
	if r := must(t, s.web.do("PATCH", "/api/v1/mail/accounts/"+shopAcc, map[string]any{"hidden": true}), 200); r.body["account"].(map[string]any)["hidden"] != true {
		t.Errorf("hidden: %s", r.raw)
	}
	must(t, s.web.do("PATCH", "/api/v1/mail/accounts/"+shopAcc, map[string]any{"hidden": false}), 200)
	nativeAcc := itoa(int64(boxes[s.native]["id"].(float64)))
	must(t, s.web.do("PATCH", "/api/v1/mail/accounts/"+nativeAcc, map[string]any{"hidden": true}), 403)
	var ids []any
	for _, a := range []string{social, shop, s.other, s.native} {
		ids = append(ids, boxes[a]["id"])
	}
	must(t, s.web.do("PUT", "/api/v1/mail/accounts/order", map[string]any{"ids": ids}), 204)
	var order []string
	for _, a := range must(t, s.web.do("GET", "/api/v1/mail/accounts", nil), 200).body["accounts"].([]any) {
		order = append(order, strings.ToLower(a.(map[string]any)["username"].(string)))
	}
	if want := []string{s.native, social, shop, s.other}; !slices.Equal(order, want) {
		t.Errorf("order: %v, want %v", order, want)
	}
	must(t, s.web.do("PUT", "/api/v1/mail/accounts/order", map[string]any{"ids": ids[:2]}), 400)

	// Each mailbox's own password is kept for it and opens it alone.
	s.importNow(t)
	for _, c := range []struct {
		login, secret string
		want          int
	}{{shop, shopPw, yes}, {social, socialPw, yes}, {shop, socialPw, no}, {social, shopPw, no}} {
		if got := s.says(t, c.login, c.secret); got != c.want {
			t.Errorf("%s with %q: Hearth says %d, want %d", c.login, c.secret, got, c.want)
		}
	}
	if got := s.jmapStatus(t, shop, shopPw); got != 200 {
		t.Errorf("%s signs in to the mail server with its own password: %d", shop, got)
	}

	// Nora's own Mail app password opens every mailbox she owns; one
	// made for the shop opens the shop only.
	sec := must(t, s.web.do("GET", "/api/v1/me/security", nil), 200)
	if got := sec.body["mailboxes"].([]any); len(got) != 3 || got[0] != s.native {
		t.Errorf("her mailboxes in Settings: %v", got)
	}
	all := must(t, s.web.do("POST", "/api/v1/me/app-passwords", map[string]any{"name": "Thunderbird", "scope": "mail"}), 200)
	if all.body["loginName"] != s.native {
		t.Errorf("login name: %v", all.body["loginName"])
	}
	one := must(t, s.web.do("POST", "/api/v1/me/app-passwords", map[string]any{"name": "Shop till", "scope": "mail", "mailbox": shop}), 200)
	if one.body["loginName"] != shop || one.body["appPassword"].(map[string]any)["mailbox"] != shop {
		t.Errorf("a password for one mailbox: %s", one.raw)
	}
	must(t, s.web.do("POST", "/api/v1/me/app-passwords", map[string]any{"name": "x", "scope": "mail", "mailbox": s.other}), 422)
	allSecret, oneSecret := all.body["secret"].(string), one.body["secret"].(string)
	for _, c := range []struct {
		login, secret string
		want          int
	}{{shop, allSecret, 200}, {social, allSecret, 200}, {s.native, allSecret, 200}, {shop, oneSecret, 200}, {social, oneSecret, 401}, {s.native, oneSecret, 401}} {
		if got := s.says(t, c.login, c.secret); got != c.want {
			t.Errorf("%s with an app password: Hearth says %d, want %d", c.login, got, c.want)
		}
	}
	// Hearth's own sign-ins are not in her list; the imported ones are.
	var names []string
	for _, a := range must(t, s.web.do("GET", "/api/v1/me/security", nil), 200).body["appPasswords"].([]any) {
		names = append(names, a.(map[string]any)["name"].(string))
	}
	slices.Sort(names)
	if want := []string{"Mail", "Mail", "Shop till", "Thunderbird"}; !slices.Equal(names, want) {
		t.Errorf("her app passwords: %v, want %v", names, want)
	}

	// The phone profile offers all she owns, ticked, the native first;
	// all three sign in with the profile's one Mail password, and the
	// native one alone carries calendars and contacts.
	r = must(t, s.app.do("GET", "/api/v1/native/dav-profile/mailboxes", nil), 200)
	var offered []string
	chosen := map[string]float64{}
	for _, b := range r.body["mailboxes"].([]any) {
		m := b.(map[string]any)
		offered = append(offered, m["address"].(string))
		if m["chosen"] == true {
			chosen[m["address"].(string)] = m["id"].(float64)
		}
	}
	if want := []string{s.native, social, shop, s.other}; !slices.Equal(offered, want) || len(chosen) != 4 {
		t.Fatalf("offered: %v (chosen %d), want %v all chosen", offered, len(chosen), want)
	}
	apID, body := s.download(t, "iPhone", chosen[s.native], chosen[shop], chosen[social])
	if got := s.scope(t, apID); got != "mail" {
		t.Errorf("the profile's password has scope %q, want mail", got)
	}
	phone := easPassword(body, s.native)
	if phone == "" || easPassword(body, shop) != phone || easPassword(body, social) != phone {
		t.Errorf("the profile's passwords differ: %q %q %q", phone, easPassword(body, shop), easPassword(body, social))
	}
	oneAccountOrDAV(t, body, s.native, s.native, shop, social)
	if got := s.devicePasswords(t, apID); len(got) != 0 {
		t.Errorf("passwords made on the mail server for owned mailboxes: %v", got)
	}
	if got := s.activeSync(t, shop, phone); got != 200 {
		t.Errorf("the phone signs in to %s: %d", shop, got)
	}

	// Moved to Omar: his at once, in his Mail, with its own password;
	// nothing of Nora's opens it any more, and it is out of her Mail.
	omar := s.e.user("omar", false, "")
	omarWeb := s.e.client()
	must(t, omarWeb.signin("omar", pw), 200)
	plan, err := s.e.app.MailProv.PlanMove(ctx, shop, omar.ID)
	if err != nil || plan.From != "nora" || plan.To != "omar" || plan.Password != "imported" || plan.FromLeft != 2 || plan.Problem != "" {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	if got := s.assign(t, shopID, omar.ID); got["connected"] != true || got["from"] != "nora" || got["person"] != "omar" {
		t.Fatalf("moved: %v", got)
	}
	if m := accountsOf(t, omarWeb)[shop]; m == nil || m["owned"] != true || m["native"] != true {
		t.Errorf("%s in Omar's Mail: %v", shop, m)
	}
	if _, still := accountsOf(t, s.web)[shop]; still {
		t.Errorf("%s is still in Nora's Mail", shop)
	}
	if s.mark(t, shopID) != markFor(t, s.e, omar.ID) {
		t.Errorf("the mark after the move: %q", s.mark(t, shopID))
	}
	for _, c := range []struct {
		what, login, secret string
		want                int
	}{{"its own password", shop, shopPw, 200}, {"Nora's Mail password", shop, allSecret, 401}, {"Nora's password for it", shop, oneSecret, 401},
		{"Nora's phone", shop, phone, 401}, {"Nora's Mail password on what she kept", social, allSecret, 200}} {
		if got := s.says(t, c.login, c.secret); got != c.want {
			t.Errorf("after the move, %s on %s: Hearth says %d, want %d", c.what, c.login, got, c.want)
		}
	}
	// Exercise the mail server's cached authorisation immediately. Hearth
	// alone cannot tell us whether a former owner's device was signed out.
	if got := s.activeSync(t, shop, phone); got != no {
		t.Errorf("former owner's phone after transfer: HTTP %d, want 401", got)
	}
	if got := s.activeSync(t, shop, shopPw); got != yes {
		t.Errorf("mailbox's own password after transfer: HTTP %d, want 200", got)
	}
	var name string
	if err := s.e.app.Pool.QueryRow(ctx, "SELECT name FROM app_passwords WHERE user_id = $1 AND password_hash IS NOT NULL", omar.ID).Scan(&name); err != nil || name != "Mail ("+shop+")" {
		t.Errorf("the imported password with Omar: %q %v", name, err)
	}

	// Unassigned: nobody's, out of Omar's Mail, its mark gone; the
	// mailbox and its mail stay on the server.
	must(t, s.boss.do("DELETE", "/api/v1/admin/mail/mailboxes/"+shopID+"/owner", nil), 204)
	if _, still := accountsOf(t, omarWeb)[shop]; still || s.mark(t, shopID) != "" {
		t.Errorf("after unassigning: in Omar's Mail %v, mark %q", still, s.mark(t, shopID))
	}
	if got := s.activeSync(t, shop, shopPw); got != no {
		t.Errorf("mailbox's own password after unassignment: HTTP %d, want 401", got)
	}
	if got := s.says(t, shop, shopPw); got != 401 {
		t.Errorf("an unassigned mailbox's password: Hearth says %d, want 401", got)
	}
	if _, ok, err := s.admin.Account(ctx, shopID); err != nil || !ok {
		t.Errorf("the unassigned mailbox on the server: %v %v", ok, err)
	}
	// Assigned again, its own password is asked for again and kept.
	s.assign(t, shopID, nora.ID)
	s.importNow(t)
	if got := s.says(t, shop, shopPw); got != 200 {
		t.Errorf("assigned again, its own password: Hearth says %d, want 200", got)
	}
}

// TestMailboxMovedAwaySurvivesItsPerson: a mailbox that had a mail-only
// person of its own is moved to the human who uses it, and the emptied
// person is deleted: the mailbox stays open, with its password, and is
// neither locked nor kept for deletion. A mailbox still with a deleted
// person is. And a mailbox whose account holds the mail server's
// administrators' role is assigned like any other.
func TestMailboxMovedAwaySurvivesItsPerson(t *testing.T) {
	ownPasswords(t)
	s := newSeveral(t)
	ctx := context.Background()
	nora := mustUser(t, s.e, "nora")
	const danPw, oldPw = "dan's own mail password 3", "a left-behind password 4"
	dan, old := "dan@"+s.domain, "old@"+s.domain
	danID, oldID := s.mailbox(t, "dan", danPw), s.mailbox(t, "old", oldPw)
	// dan@ is an administrator on the mail server, as two live mailboxes
	// were: Hearth's key (an administrator's here) manages it all the same.
	var set struct {
		NotUpdated map[string]any `json:"notUpdated"`
	}
	if err := s.admin.Call(ctx, "x:Account/set", map[string]any{"update": map[string]any{danID: map[string]any{"roles": map[string]any{"@type": "Admin"}}}}, &set); err != nil || len(set.NotUpdated) > 0 {
		t.Fatalf("making dan@ an administrator: %v %v", err, set.NotUpdated)
	}

	// A deleted member's mail is kept a week here, so what is kept shows.
	keep := map[string]any{"enabled": true, "domain": s.domain, "pattern": "first.last", "quotaMb": 100, "retentionDays": 7}
	must(t, s.boss.do("PUT", "/api/v1/admin/mail/provisioning", keep), 200)

	holder := s.e.user("mail-dan", false, "")
	s.assign(t, danID, holder.ID)
	s.assign(t, oldID, holder.ID)
	s.importNow(t)
	if got := s.says(t, dan, danPw); got != 200 {
		t.Fatalf("dan@ with its own password while mail-dan's: %d", got)
	}

	// Moved to Nora with the command (`hearth mail move`): the dry run
	// says what would happen and changes nothing; with apply it moves. A
	// mailbox that is not there is said so and the other still goes.
	plan := dan + ": mail-dan -> nora; its imported password moves with it; mail-dan keeps 1 mailboxes\n"
	missing := "nobody@" + s.domain + ": cannot move: not on the mail server\n"
	var dry bytes.Buffer
	err := s.e.app.MailProv.Move(ctx, audit.Actor{Name: "command line"}, nora.ID, []string{dan, "nobody@" + s.domain}, false, &dry)
	if want := "Dry run: nothing is changed. Add --apply to move.\n" + plan + missing; dry.String() != want || err == nil {
		t.Fatalf("the dry run: %v\n%s\nwant\n%s", err, dry.String(), want)
	}
	if s.mark(t, danID) != markFor(t, s.e, holder.ID) || accountsOf(t, s.web)[dan] != nil {
		t.Fatal("the dry run changed something")
	}
	var done bytes.Buffer
	err = s.e.app.MailProv.Move(ctx, audit.Actor{Name: "command line"}, nora.ID, []string{dan, "nobody@" + s.domain}, true, &done)
	if want := plan + "  moved; in nora's Mail\n" + missing; done.String() != want || err == nil || err.Error() != "1 of 2 mailboxes not moved" {
		t.Fatalf("the move: %v\n%s\nwant\n%s", err, done.String(), want)
	}
	// Again: nothing left to do.
	var again bytes.Buffer
	if err := s.e.app.MailProv.Move(ctx, audit.Actor{Name: "command line"}, nora.ID, []string{dan}, true, &again); err != nil || again.String() != dan+": already nora's\n" {
		t.Fatalf("the move again: %v\n%s", err, again.String())
	}
	if err := s.e.app.Users.DeleteNow(ctx, audit.Actor{Name: "test"}, holder.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.e.app.MailProv.Retained(ctx); err != nil {
		t.Fatal(err)
	}
	var kept, locked bool
	var owner *int64
	if err := s.e.app.Pool.QueryRow(ctx, "SELECT delete_at IS NOT NULL, locked, user_id FROM mail_provisioned WHERE address = $1", dan).Scan(&kept, &locked, &owner); err != nil {
		t.Fatal(err)
	}
	if kept || locked || owner == nil || *owner != nora.ID {
		t.Errorf("the moved mailbox after its old person's deletion: kept %v, locked %v, owner %v", kept, locked, owner)
	}
	if got := s.says(t, dan, danPw); got != 200 {
		t.Errorf("the moved mailbox's own password after the deletion: Hearth says %d, want 200", got)
	}
	if m := accountsOf(t, s.web)[dan]; m == nil || m["owned"] != true {
		t.Errorf("%s in Nora's Mail: %v", dan, m)
	}
	must(t, s.web.do("GET", "/api/v1/mail/accounts/"+itoa(int64(accountsOf(t, s.web)[dan]["id"].(float64)))+"/session", nil), 200)
	// The one left with the deleted person is kept and locked, as before.
	if err := s.e.app.Pool.QueryRow(ctx, "SELECT delete_at IS NOT NULL, locked, user_id FROM mail_provisioned WHERE address = $1", old).Scan(&kept, &locked, &owner); err != nil {
		t.Fatal(err)
	}
	if !kept || !locked || owner != nil {
		t.Errorf("the mailbox left with the deleted person: kept %v, locked %v, owner %v", kept, locked, owner)
	}
	if got := s.says(t, old, oldPw); got != 401 {
		t.Errorf("a deleted person's mailbox: Hearth says %d, want 401", got)
	}

	// A mailbox Hearth has no record of, connected by hand in a mail-only
	// person's Mail (as four were at the move): assigned to Nora, that
	// connection goes, and its own password signs in at once, with no
	// import run in between.
	const handPw = "connected by hand 5"
	hand := "hand@" + s.domain
	handID := s.mailbox(t, "hand", handPw)
	byHand := s.e.user("mail-hand", false, "")
	s.e.setNative(byHand.ID, hand)
	if p, err := s.e.app.MailProv.PlanMove(ctx, hand, nora.ID); err != nil || len(p.Held) != 1 || p.Held[0] != "mail-hand" || p.From != "" {
		t.Fatalf("the plan for a mailbox connected by hand: %+v %v", p, err)
	}
	if got := s.assign(t, handID, nora.ID); got["connected"] != true {
		t.Fatalf("assigned: %v", got)
	}
	if got := s.says(t, hand, handPw); got != 200 {
		t.Errorf("its own password right after the assignment: Hearth says %d, want 200", got)
	}
	if n := s.e.dbCount("SELECT count(*) FROM mail_accounts WHERE user_id = $1", byHand.ID); n != 0 {
		t.Errorf("the connection made by hand is still there (%d)", n)
	}

	// The reconcile leaves all of it as it is: the moved mailbox Nora's,
	// no mailbox made beside, nothing it calls a problem.
	keep["reconcile"] = true
	must(t, s.boss.do("PUT", "/api/v1/admin/mail/provisioning", keep), 200)
	rep, err := s.e.app.MailProv.Reconcile(ctx)
	if err != nil || rep.Refused != "" {
		t.Fatalf("reconcile: %+v %v", rep, err)
	}
	for _, p := range rep.Problems {
		if p.Address == dan {
			t.Errorf("the reconcile reports the moved mailbox: %+v", p)
		}
	}
	if s.mark(t, danID) != markFor(t, s.e, nora.ID) {
		t.Errorf("the moved mailbox's mark after a reconcile: %q", s.mark(t, danID))
	}
	var n int
	if err := s.e.app.Pool.QueryRow(ctx, "SELECT count(*) FROM mail_provisioned WHERE user_id = $1", nora.ID).Scan(&n); err != nil || n != 3 {
		t.Errorf("Nora's mailboxes after a reconcile: %d %v, want 3 (her own, dan@ and hand@)", n, err)
	}
}
