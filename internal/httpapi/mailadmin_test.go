package httpapi_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/mailapp"
	"hearth/internal/mailprov"
	"hearth/internal/testenv"
)

// TestMailAdminNotConnected: without Hearth Mail's address and key the
// page says so and every change is refused; people who are not admins
// are refused before that.
func TestMailAdminNotConnected(t *testing.T) {
	e := newEnv(t)
	e.user("boss", true, "")
	e.user("pat", false, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	r := must(t, admin.do("GET", "/api/v1/admin/mail/domains", nil), 200)
	if r.body["connected"] != false || len(r.body["domains"].([]any)) != 0 || r.body["console"] != false {
		t.Fatal(r.raw)
	}
	if r := must(t, admin.do("POST", "/api/v1/admin/mail/domains", map[string]string{"name": "example.org"}), 409); r.code() != "mail_not_connected" {
		t.Fatal(r.raw)
	}
	pat := e.client()
	must(t, pat.signin("pat", pw), 200)
	must(t, pat.do("GET", "/api/v1/admin/mail/domains", nil), 403)
}

// TestMailAdmin: an admin's mail administration against the throwaway
// mail server (scripts/mail-server.sh, its admin's API key): a domain of
// its own (added, its DNS records, switched off and on, removed once
// empty), a mailbox (made, quota, aliases that become sending
// identities, a new password that keeps working), a group mailbox and
// its members, a mailing list; Hearth's own mailboxes (the key's
// account, a member's native mailbox) keep their passwords and are never
// deleted, and their domain is never switched off. Everything made on
// the shared server is removed, also when the test fails.
func TestMailAdmin(t *testing.T) {
	mailEnv := testenv.Mail(t, "MAIL_TEST_JMAP_URL", "MAIL_TEST_ADMIN_TOKEN")
	url, tok := mailEnv[0], mailEnv[1]
	e := newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20, ProvisionURL: url, ProvisionToken: tok}
	})
	ctx := context.Background()
	e.user("boss", true, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	remote := mailprov.NewClient(url, tok, nil)
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	dom := "adm-" + hex.EncodeToString(suffix) + ".test"

	// The page's top: connected, no console set up here, the server's own
	// domain marked as Hearth's (the key's account is on it).
	over := must(t, admin.do("GET", "/api/v1/admin/mail/domains", nil), 200)
	if over.body["connected"] != true || over.body["console"] != false {
		t.Fatal(over.raw)
	}
	if d := findBy(over.body["domains"], "name", "example.org"); d == nil || d["hearth"] != true || d["publish"] != "manual" {
		t.Fatalf("example.org: %v", d)
	}

	// A domain of the test's own.
	d := must(t, admin.do("POST", "/api/v1/admin/mail/domains", map[string]string{"name": " " + strings.ToUpper(dom) + " "}), 201)
	domID := d.body["id"].(string)
	t.Cleanup(func() { wipeDomain(t, remote, domID) })
	if d.body["name"] != dom || d.body["enabled"] != true || d.body["dkim"] != "automatic" || d.body["dns"] != "manual" || d.body["hearth"] != false {
		t.Fatal(d.raw)
	}
	t.Logf("a new domain has %v DKIM keys signing", d.body["dkimKeys"])
	if r := must(t, admin.do("POST", "/api/v1/admin/mail/domains", map[string]string{"name": dom}), 409); r.code() != "mail_taken" {
		t.Fatal(r.raw)
	}
	must(t, admin.do("POST", "/api/v1/admin/mail/domains", map[string]string{"name": "not a domain"}), 422)
	recs := must(t, admin.do("GET", "/api/v1/admin/mail/domains/"+domID+"/records", nil), 200)
	if mx := findBy(recs.body["records"], "type", "MX"); mx == nil || mx["name"] != dom || !strings.Contains(recs.body["zone"].(string), dom+". IN MX") {
		t.Fatalf("records: %s", recs.raw)
	}
	// The list of published records: a server that keeps one (Hearth Mail
	// since dns-publish) has an empty one for a new domain and a
	// confirmation for its removal; a server without the feature has
	// neither, and removing a domain there asks no confirmation of records
	// (dnsremoval.go).
	tracks := recs.body["tracksPublished"] == true
	if len(recs.body["published"].([]any)) != 0 || recs.body["removedWithDomain"] != false || (recs.body["confirm"] != nil) != tracks {
		t.Fatalf("published records: %s", recs.raw)
	}
	t.Logf("the server keeps the list of what it published: %v", tracks)

	// A mailbox: made, refused twice, then quota and aliases.
	base := "/api/v1/admin/mail/domains/" + domID
	must(t, admin.do("POST", base+"/mailboxes", map[string]any{"name": "bad name", "fullName": "", "password": "a-long-password-1", "quotaMb": 0}), 422)
	mb := must(t, admin.do("POST", base+"/mailboxes", map[string]any{"name": "Ann", "fullName": "Ann Example", "password": "a-long-password-1", "quotaMb": 100}), 201)
	annID, ann := mb.body["id"].(string), "ann@"+dom
	if mb.body["address"] != ann {
		t.Fatal(mb.raw)
	}
	testenv.MailLogin(t, ann, "a-long-password-1")
	must(t, admin.do("POST", base+"/mailboxes", map[string]any{"name": "ann", "fullName": "", "password": "a-long-password-1", "quotaMb": 0}), 409)
	must(t, admin.do("PUT", "/api/v1/admin/mail/mailboxes/"+annID, map[string]any{"fullName": "Ann E", "quotaMb": 200, "aliases": []string{"info@elsewhere.example"}}), 422)
	must(t, admin.do("PUT", "/api/v1/admin/mail/mailboxes/"+annID, map[string]any{"fullName": "Ann E", "quotaMb": 200, "aliases": []string{"Info@" + dom, "help@" + dom}}), 204)
	box := findBy(must(t, admin.do("GET", base+"/contents", nil), 200).body["mailboxes"], "address", ann)
	if box == nil || box["name"] != "Ann E" || box["quotaMb"] != float64(200) || len(box["aliases"].([]any)) != 2 || box["hearth"] != nil {
		t.Fatalf("mailbox: %v", box)
	}
	// The aliases are addresses Ann may send as: the server made them
	// identities.
	if ids := identities(t, url, ann, "a-long-password-1"); !ids["info@"+dom] || !ids["help@"+dom] || !ids[ann] {
		t.Fatalf("identities: %v", ids)
	}
	// A new password: the old one stops, the new one works.
	must(t, admin.do("PUT", "/api/v1/admin/mail/mailboxes/"+annID+"/password", map[string]string{"password": "short"}), 422)
	must(t, admin.do("PUT", "/api/v1/admin/mail/mailboxes/"+annID+"/password", map[string]string{"password": "a-new-password-22"}), 204)
	// (Hearth Mail takes it and signs nobody in with it: only Hearth's do.)
	if os.Getenv("MAIL_TEST_HEARTH_MAIL") == "" && (jmapStatus(url, ann, "a-new-password-22") != 200 || jmapStatus(url, ann, "a-long-password-1") == 200) {
		t.Fatal("the new password is not the one that works")
	}
	testenv.MailLogin(t, ann, "a-new-password-22")
	// Removing an alias keeps the other.
	must(t, admin.do("PUT", "/api/v1/admin/mail/mailboxes/"+annID, map[string]any{"fullName": "Ann E", "quotaMb": 0, "aliases": []string{"help@" + dom}}), 204)
	box = findBy(must(t, admin.do("GET", base+"/contents", nil), 200).body["mailboxes"], "address", ann)
	if al := box["aliases"].([]any); len(al) != 1 || al[0].(map[string]any)["address"] != "help@"+dom || box["quotaMb"] != float64(0) {
		t.Fatalf("after: %v", box)
	}

	// A group mailbox and its members.
	g := must(t, admin.do("POST", base+"/groups", map[string]any{"name": "ward", "fullName": "Ward", "quotaMb": 50}), 201)
	gid := g.body["id"].(string)
	must(t, admin.do("PUT", "/api/v1/admin/mail/groups/"+gid+"/members", map[string]any{"members": []string{"nobody@" + dom}}), 422)
	must(t, admin.do("PUT", "/api/v1/admin/mail/groups/"+gid+"/members", map[string]any{"members": []string{ann}}), 204)
	mem := must(t, admin.do("GET", "/api/v1/admin/mail/groups/"+gid+"/members", nil), 200).body["members"].([]any)
	if len(mem) != 1 || mem[0].(map[string]any)["address"] != ann {
		t.Fatalf("members: %v", mem)
	}
	// More members than the mail server takes questions at once (16).
	many, nurses := []string{ann}, []string{}
	for i := range 20 {
		name := fmt.Sprintf("nurse%d", i)
		id := must(t, admin.do("POST", base+"/mailboxes", map[string]any{"name": name, "fullName": name, "password": "a-long-password-5", "quotaMb": 0}), 201).body["id"].(string)
		many, nurses = append(many, name+"@"+dom), append(nurses, id)
	}
	for _, want := range [][]string{many, {ann}} {
		must(t, admin.do("PUT", "/api/v1/admin/mail/groups/"+gid+"/members", map[string]any{"members": want}), 204)
		if mem := must(t, admin.do("GET", "/api/v1/admin/mail/groups/"+gid+"/members", nil), 200).body["members"].([]any); len(mem) != len(want) {
			t.Fatalf("%d members, want %d", len(mem), len(want))
		}
	}
	for _, id := range nurses {
		must(t, admin.do("DELETE", "/api/v1/admin/mail/mailboxes/"+id, nil), 204)
	}
	must(t, admin.do("PUT", "/api/v1/admin/mail/groups/"+gid, map[string]any{"fullName": "Ward 4", "quotaMb": 60, "aliases": []string{"ward4@" + dom}}), 204)
	if gr := findBy(must(t, admin.do("GET", base+"/contents", nil), 200).body["groups"], "id", gid); gr == nil || gr["name"] != "Ward 4" || gr["quotaMb"] != float64(60) {
		t.Fatalf("group: %v", gr)
	}
	// A mailbox id is not a group's and the other way round.
	must(t, admin.do("PUT", "/api/v1/admin/mail/groups/"+annID, map[string]any{"fullName": "", "quotaMb": 0, "aliases": []string{}}), 404)
	must(t, admin.do("DELETE", "/api/v1/admin/mail/mailboxes/"+gid, nil), 404)

	// A mailing list.
	must(t, admin.do("POST", base+"/lists", map[string]any{"name": "all", "fullName": "", "recipients": []string{"Ann <x@y.org>"}}), 422)
	l := must(t, admin.do("POST", base+"/lists", map[string]any{"name": "all", "fullName": "Everyone", "recipients": []string{ann, "outside@example.net"}}), 201)
	lid := l.body["id"].(string)
	must(t, admin.do("PUT", "/api/v1/admin/mail/lists/"+lid, map[string]any{"fullName": "Everyone here", "aliases": []string{"everyone@" + dom}, "recipients": []string{ann}}), 204)
	if li := findBy(must(t, admin.do("GET", base+"/contents", nil), 200).body["lists"], "id", lid); li == nil || li["name"] != "Everyone here" || len(li["recipients"].([]any)) != 1 || len(li["aliases"].([]any)) != 1 {
		t.Fatalf("list: %v", li)
	}

	// Not empty: not removed. Switched off and on.
	if r := must(t, admin.do("DELETE", "/api/v1/admin/mail/domains/"+domID, nil), 409); r.code() != "mail_domain_not_empty" {
		t.Fatal(r.raw)
	}
	must(t, admin.do("PUT", "/api/v1/admin/mail/domains/"+domID+"/enabled", map[string]bool{"enabled": false}), 204)
	if d := findBy(must(t, admin.do("GET", "/api/v1/admin/mail/domains", nil), 200).body["domains"], "id", domID); d["enabled"] != false {
		t.Fatalf("off: %v", d)
	}
	must(t, admin.do("PUT", "/api/v1/admin/mail/domains/"+domID+"/enabled", map[string]bool{"enabled": true}), 204)

	// Hearth's own: the key's account...
	key, err := remote.KeyAccount(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if r := must(t, admin.do("PUT", "/api/v1/admin/mail/mailboxes/"+key+"/password", map[string]string{"password": "a-new-password-22"}), 409); r.code() != "mail_hearth_key" {
		t.Fatal(r.raw)
	}
	must(t, admin.do("DELETE", "/api/v1/admin/mail/mailboxes/"+key, nil), 409)
	if r := must(t, admin.do("PUT", "/api/v1/admin/mail/domains/"+findBy(over.body["domains"], "name", "example.org")["id"].(string)+"/enabled", map[string]bool{"enabled": false}), 409); r.code() != "mail_domain_hearth" {
		t.Fatal(r.raw)
	}
	// ... and a member's own mailbox: Ann becomes Hearth member Ann's
	// native mailbox.
	member := e.user("ann", false, "")
	mu := mailapp.User{ID: member.ID, Username: member.Username}
	native, err := e.app.Mail.SetNative(ctx, mu, url, ann, "a-new-password-22")
	if err != nil {
		t.Fatal(err)
	}
	// Mail Hearth sends for her (the Copilot's) goes out as her own
	// address, not an alias or her group's address, though the server
	// lists those as identities too.
	if from, err := e.app.Mail.SenderOf(ctx, mu, native.ID); err != nil || from.Identity.Email != ann || !from.Own["help@"+dom] || !from.Own["ward@"+dom] {
		t.Fatalf("sender: %+v %v", from, err)
	}
	box = findBy(must(t, admin.do("GET", base+"/contents", nil), 200).body["mailboxes"], "address", ann)
	if h, _ := box["hearth"].(map[string]any); h == nil || h["kind"] != "member" || h["person"] != "ann" {
		t.Fatalf("member's mailbox: %v", box)
	}
	if r := must(t, admin.do("PUT", "/api/v1/admin/mail/mailboxes/"+annID+"/password", map[string]string{"password": "another-password-3"}), 409); r.code() != "mail_hearth_member" {
		t.Fatal(r.raw)
	}
	must(t, admin.do("DELETE", "/api/v1/admin/mail/mailboxes/"+annID, nil), 409)
	if r := must(t, admin.do("PUT", "/api/v1/admin/mail/domains/"+domID+"/enabled", map[string]bool{"enabled": false}), 409); r.code() != "mail_domain_hearth" {
		t.Fatal(r.raw)
	}
	// Its name, quota and aliases are the admin's still; Hearth's sign-in
	// to it still works.
	must(t, admin.do("PUT", "/api/v1/admin/mail/mailboxes/"+annID, map[string]any{"fullName": "Ann", "quotaMb": 0, "aliases": []string{}}), 204)
	if jmapStatus(url, ann, "a-new-password-22") != 200 {
		t.Fatal("Hearth's sign-in to the member's mailbox broke")
	}
	if _, err := e.app.Users.Delete(ctx, audit.Actor{Name: "test"}, member.ID); err != nil {
		t.Fatal(err)
	}

	// Taken down again, through the page.
	must(t, admin.do("DELETE", "/api/v1/admin/mail/lists/"+lid, nil), 204)
	must(t, admin.do("DELETE", "/api/v1/admin/mail/groups/"+gid, nil), 204)
	must(t, admin.do("DELETE", "/api/v1/admin/mail/mailboxes/"+annID, nil), 204)
	must(t, admin.do("DELETE", "/api/v1/admin/mail/domains/"+domID, nil), 204)
	if d := findBy(must(t, admin.do("GET", "/api/v1/admin/mail/domains", nil), 200).body["domains"], "id", domID); d != nil {
		t.Fatalf("still there: %v", d)
	}
	var changes int
	if err := e.app.Pool.QueryRow(ctx, "SELECT count(*) FROM audit_log WHERE action = $1", audit.MailAdminChanged).Scan(&changes); err != nil || changes < 15 {
		t.Fatalf("audited %d %v", changes, err)
	}
}

// findBy is the object in a JSON list whose field has the value.
func findBy(list any, field string, value any) map[string]any {
	items, _ := list.([]any)
	for _, x := range items {
		if m, ok := x.(map[string]any); ok && m[field] == value {
			return m
		}
	}
	return nil
}

// jmapStatus is the answer to the mailbox's JMAP session with a
// password (the throwaway server takes them: HEARTH_MAIL_HTTP_BASIC_AUTH).
func jmapStatus(base, login, password string) int {
	req, _ := http.NewRequest("GET", base+"/jmap/session", nil)
	req.SetBasicAuth(login, password)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0
	}
	res.Body.Close()
	return res.StatusCode
}

// identities are the addresses a mailbox may send as (Identity/get).
func identities(t *testing.T, base, login, password string) map[string]bool {
	t.Helper()
	// The mailbox's own account id, from its session.
	sreq, _ := http.NewRequest("GET", base+"/jmap/session", nil)
	sreq.SetBasicAuth(login, password)
	sres, err := http.DefaultClient.Do(sreq)
	if err != nil {
		t.Fatal(err)
	}
	var sess struct {
		PrimaryAccounts map[string]string `json:"primaryAccounts"`
	}
	_ = json.NewDecoder(sres.Body).Decode(&sess)
	sres.Body.Close()
	acct, _ := json.Marshal(sess.PrimaryAccounts["urn:ietf:params:jmap:mail"])
	body := `{"using":["urn:ietf:params:jmap:core","urn:ietf:params:jmap:mail","urn:ietf:params:jmap:submission"],"methodCalls":[["Identity/get",{"accountId":` + string(acct) + `},"i"]]}`
	req, _ := http.NewRequest("POST", base+"/jmap/", strings.NewReader(body))
	req.SetBasicAuth(login, password)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var r struct {
		MethodResponses [][]json.RawMessage `json:"methodResponses"`
	}
	if err := json.NewDecoder(res.Body).Decode(&r); err != nil || len(r.MethodResponses) != 1 {
		t.Fatalf("identities: %v", err)
	}
	var got struct {
		List []struct {
			Email string `json:"email"`
		}
	}
	_ = json.Unmarshal(r.MethodResponses[0][1], &got)
	out := map[string]bool{}
	for _, i := range got.List {
		out[strings.ToLower(i.Email)] = true
	}
	return out
}

// wipeDomain removes a test's domain from the shared throwaway server
// with everything on it, whatever state a failed test left it in: the
// next test (and the next run's) must not find it.
func wipeDomain(t *testing.T, c *mailprov.Client, id string) {
	ctx := context.Background()
	var accts, keys struct{ IDs []string }
	_ = c.Call(ctx, "x:Account/query", map[string]any{"filter": map[string]any{"domainId": id}}, &accts)
	var lists struct {
		List []struct {
			ID       string `json:"id"`
			DomainID string `json:"domainId"`
		}
	}
	_ = c.Call(ctx, "x:MailingList/get", map[string]any{"ids": nil, "properties": []string{"domainId"}}, &lists)
	for _, l := range lists.List {
		if l.DomainID == id {
			_ = c.Call(ctx, "x:MailingList/set", map[string]any{"destroy": []string{l.ID}}, nil)
		}
	}
	if len(accts.IDs) > 0 {
		_ = c.Call(ctx, "x:Account/set", map[string]any{"destroy": accts.IDs}, nil)
	}
	// The keys and the domain, a few times over. Upstream's server
	// refuses to remove a domain that a DKIM key still names, and makes
	// the keys in queued tasks: one made after this listed them leaves
	// the domain behind. TestMailAdminDNS's domain was left so on GitHub
	// (upstream's server) on 2026-12-10, in one run of four; the refusal
	// was not printed then, and is now. Hearth Mail takes a domain's keys
	// with it and drops its queued tasks (its #313 and #327), so there
	// the first try does it.
	for try := 1; ; try++ {
		keys.IDs = nil
		_ = c.Call(ctx, "x:DkimSignature/query", map[string]any{"filter": map[string]any{"domainId": id}}, &keys)
		if len(keys.IDs) > 0 {
			_ = c.Call(ctx, "x:DkimSignature/set", map[string]any{"destroy": keys.IDs}, nil)
		}
		refused := c.Call(ctx, "x:Domain/set", map[string]any{"destroy": []string{id}}, nil)
		var left struct{ List []any }
		if err := c.Call(ctx, "x:Domain/get", map[string]any{"ids": []string{id}, "properties": []string{"name"}}, &left); err != nil || len(left.List) == 0 {
			return
		}
		if try == 6 {
			t.Errorf("the test domain %s is still on the mail server; its removal: %v", id, refused)
			return
		}
		t.Logf("the test domain %s was not removed at try %d (%d keys removed first): %v", id, try, len(keys.IDs), refused)
		time.Sleep(500 * time.Millisecond)
	}
}

// TestMailAdminDNS: automatic DNS publishing set up from Hearth against
// the throwaway mail server: a provider account connected with its token
// (a made-up one: nothing real is published), listed without the token
// ever coming back or reaching the audit log, a domain switched to
// publishing through it and back to manual, and the account removed only
// once no domain uses it. Everything made is removed.
func TestMailAdminDNS(t *testing.T) {
	mailEnv := testenv.Mail(t, "MAIL_TEST_JMAP_URL", "MAIL_TEST_ADMIN_TOKEN")
	url, tok := mailEnv[0], mailEnv[1]
	e := newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20, ProvisionURL: url, ProvisionToken: tok}
	})
	ctx := context.Background()
	e.user("boss", true, "")
	e.user("pat", false, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	remote := mailprov.NewClient(url, tok, nil)
	random := make([]byte, 20)
	_, _ = rand.Read(random)
	dom, token := "dns-"+hex.EncodeToString(random[:4])+".test", "tok-"+hex.EncodeToString(random[4:])

	// The page's top names the providers that can be connected,
	// Cloudflare first.
	over := must(t, admin.do("GET", "/api/v1/admin/mail/domains", nil), 200)
	if kinds := over.body["dnsKinds"].([]any); len(kinds) < 5 || kinds[0] != "Cloudflare" {
		t.Fatalf("kinds: %v", over.body["dnsKinds"])
	}

	// Refused: someone who is not an admin, a provider not on the list, no token.
	pat := e.client()
	must(t, pat.signin("pat", pw), 200)
	must(t, pat.do("POST", "/api/v1/admin/mail/dns-providers", map[string]string{"kind": "Cloudflare", "name": "x", "token": token}), 403)
	if r := must(t, admin.do("POST", "/api/v1/admin/mail/dns-providers", map[string]string{"kind": "Tsig", "name": "x", "token": token}), 422); r.code() != "mail_dns_kind" {
		t.Fatal(r.raw)
	}
	must(t, admin.do("POST", "/api/v1/admin/mail/dns-providers", map[string]string{"kind": "Cloudflare", "name": "x", "token": "   "}), 422)

	// Connected: the answer and the list name it, never its token.
	name := "Test " + hex.EncodeToString(random[:4])
	made := must(t, admin.do("POST", "/api/v1/admin/mail/dns-providers", map[string]string{"kind": "Cloudflare", "name": " " + name + " ", "token": " " + token + " "}), 201)
	provID := made.body["id"].(string)
	t.Cleanup(func() { _ = remote.Call(ctx, "x:DnsServer/set", map[string]any{"destroy": []string{provID}}, nil) })
	if made.body["kind"] != "Cloudflare" || made.body["name"] != name || strings.Contains(string(made.raw), token) {
		t.Fatal(made.raw)
	}
	over = must(t, admin.do("GET", "/api/v1/admin/mail/domains", nil), 200)
	if p := findBy(over.body["dnsProviders"], "id", provID); p == nil || p["kind"] != "Cloudflare" || p["name"] != name || len(p) != 3 {
		t.Fatalf("provider: %v", p)
	}
	if strings.Contains(string(over.raw), token) {
		t.Fatal("the token came back")
	}
	// What the server itself answers for the secret, to its own key (it
	// masks it): Hearth does not ask for it at all.
	var held struct {
		List []struct {
			Secret struct {
				Secret string `json:"secret"`
			} `json:"secret"`
		}
	}
	if err := remote.Call(ctx, "x:DnsServer/get", map[string]any{"ids": []string{provID}}, &held); err != nil || len(held.List) != 1 {
		t.Fatalf("the server's provider: %v %+v", err, held)
	}
	t.Logf("the server answers its own key the secret as %q", strings.Replace(held.List[0].Secret.Secret, token, "<the token>", 1))

	// A domain publishes through it, and goes back to manual.
	d := must(t, admin.do("POST", "/api/v1/admin/mail/domains", map[string]string{"name": dom}), 201)
	domID := d.body["id"].(string)
	t.Cleanup(func() {
		_ = remote.Call(ctx, "x:Domain/set", map[string]any{"update": map[string]any{domID: map[string]any{"dnsManagement": map[string]any{"@type": "Manual"}}}}, nil)
		wipeDomain(t, remote, domID)
	})
	must(t, admin.do("PUT", "/api/v1/admin/mail/domains/"+domID+"/dns", map[string]string{"provider": "nope"}), 404)
	must(t, pat.do("PUT", "/api/v1/admin/mail/domains/"+domID+"/dns", map[string]string{"provider": provID}), 403)
	must(t, admin.do("PUT", "/api/v1/admin/mail/domains/"+domID+"/dns", map[string]string{"provider": provID}), 204)
	got := findBy(must(t, admin.do("GET", "/api/v1/admin/mail/domains", nil), 200).body["domains"], "id", domID)
	if got == nil || got["dns"] != "automatic" || got["dnsProvider"] != provID || got["publish"] == "manual" {
		t.Fatalf("automatic: %v", got)
	}
	t.Logf("publishing with a made-up token stands at %v (%v)", got["publish"], got["publishError"])
	// Hearth Mail without internet (the throwaway server's default) cannot
	// reach the provider at all: it tries again (three more times over
	// some minutes, by its task settings) before it gives up, so for now
	// the domain waits. It is not called published, and not yet failed.
	// TestMailAdminDNSFailed is a provider's refusal, which fails at once.
	if os.Getenv("MAIL_TEST_HEARTH_MAIL") != "" && os.Getenv("MAIL_TEST_INTERNET") == "" && got["publish"] != "pending" {
		t.Fatalf("a provider that cannot be reached: %v (%v)", got["publish"], got["publishError"])
	}
	// In use: not removed.
	if r := must(t, admin.do("DELETE", "/api/v1/admin/mail/dns-providers/"+provID, nil), 409); r.code() != "mail_in_use" {
		t.Fatal(r.raw)
	}
	must(t, admin.do("PUT", "/api/v1/admin/mail/domains/"+domID+"/dns", map[string]string{"provider": ""}), 204)
	got = findBy(must(t, admin.do("GET", "/api/v1/admin/mail/domains", nil), 200).body["domains"], "id", domID)
	if got == nil || got["dns"] != "manual" || got["dnsProvider"] != nil || got["publish"] != "manual" {
		t.Fatalf("manual again: %v", got)
	}
	must(t, admin.do("DELETE", "/api/v1/admin/mail/dns-providers/"+provID, nil), 204)
	must(t, admin.do("DELETE", "/api/v1/admin/mail/dns-providers/"+provID, nil), 404)
	if p := findBy(must(t, admin.do("GET", "/api/v1/admin/mail/domains", nil), 200).body["dnsProviders"], "id", provID); p != nil {
		t.Fatalf("still listed: %v", p)
	}

	// Audited (connect, automatic, manual, remove), and the token is in none of it.
	var changes, leaked int
	if err := e.app.Pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE details->>'op' IN ('dns.provider.add','dns.provider.remove','domain.dns')),
		count(*) FILTER (WHERE details::text LIKE '%' || $2 || '%' OR target_name LIKE '%' || $2 || '%')
		FROM audit_log WHERE action = $1`, audit.MailAdminChanged, token).Scan(&changes, &leaked); err != nil || changes != 4 || leaked != 0 {
		t.Fatalf("audit: %d changes, %d with the token, %v", changes, leaked, err)
	}
}

// TestMailAdminDNSFailed: a DNS provider that refuses the publish. The
// domain's state is "failed" with the mail server's reason, which names
// what was refused and never carries the token. The provider is the real
// Cloudflare API (the server reaches no other address for it), given a
// made-up token and a made-up name under .test, which is nobody's zone:
// nothing real is asked for or published. Needs the throwaway server
// started with MAIL_TEST_INTERNET=cloudflare (scripts/mail-server.sh);
// without it the server reaches nothing and tries again for some minutes,
// "pending" meanwhile (TestMailAdminDNS).
func TestMailAdminDNSFailed(t *testing.T) {
	if os.Getenv("MAIL_TEST_INTERNET") != "cloudflare" {
		t.Skip("needs the throwaway mail server started with MAIL_TEST_INTERNET=cloudflare")
	}
	mailEnv := testenv.Mail(t, "MAIL_TEST_JMAP_URL", "MAIL_TEST_ADMIN_TOKEN")
	url, tok := mailEnv[0], mailEnv[1]
	e := newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20, ProvisionURL: url, ProvisionToken: tok}
	})
	ctx := context.Background()
	e.user("boss", true, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	remote := mailprov.NewClient(url, tok, nil)
	random := make([]byte, 20)
	_, _ = rand.Read(random)
	// The token is not of the shape of Cloudflare's on purpose: Cloudflare
	// refuses its form outright (400) for every record, and the task
	// fails at once. A well-formed wrong token is refused as a token
	// (403), but the server asks once per record, Cloudflare answers the
	// later ones "too many authentication failures" (429), and the server
	// takes that as worth trying again: the domain then waits for minutes
	// before it fails (seen 2026-12-05 on hearth-mail:4e65331abe3c;
	// docs/todo.md), and each try counts against the address it comes from.
	dom, token := "dnsfail-"+hex.EncodeToString(random[:4])+".test", "tok-"+hex.EncodeToString(random[4:])

	made := must(t, admin.do("POST", "/api/v1/admin/mail/dns-providers", map[string]string{"kind": "Cloudflare", "name": "Refused " + hex.EncodeToString(random[:4]), "token": token}), 201)
	provID := made.body["id"].(string)
	t.Cleanup(func() { _ = remote.Call(ctx, "x:DnsServer/set", map[string]any{"destroy": []string{provID}}, nil) })
	d := must(t, admin.do("POST", "/api/v1/admin/mail/domains", map[string]string{"name": dom}), 201)
	domID := d.body["id"].(string)
	t.Cleanup(func() {
		_ = remote.Call(ctx, "x:Domain/set", map[string]any{"update": map[string]any{domID: map[string]any{"dnsManagement": map[string]any{"@type": "Manual"}}}}, nil)
		wipeDomain(t, remote, domID)
	})
	must(t, admin.do("PUT", "/api/v1/admin/mail/domains/"+domID+"/dns", map[string]string{"provider": provID}), 204)

	// The server tries at once; the provider's refusal is final, so the
	// task ends failed instead of being tried again.
	var got map[string]any
	var raw string
	// If it does not, what the server's own task says goes into the log
	// (a provider that limits the rate instead of refusing is tried again
	// and waits: not the state this test is about).
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		r, err := remote.Batch(ctx,
			mailprov.Invocation{Method: "x:Task/query", ID: "q", Args: map[string]any{"filter": map[string]any{"@type": "DnsManagement"}}},
			mailprov.Invocation{Method: "x:Task/get", ID: "t", Args: map[string]any{"#ids": map[string]any{"resultOf": "q", "name": "x:Task/query", "path": "/ids"}}})
		t.Logf("the server's tasks: %s (%v)", strings.ReplaceAll(string(r["t"]), token, "<the token>"), err)
	})
	eventually(t, "the publish to fail", 2*time.Minute, func() bool {
		over := must(t, admin.do("GET", "/api/v1/admin/mail/domains", nil), 200)
		got, raw = findBy(over.body["domains"], "id", domID), string(over.raw)
		return got != nil && got["publish"] == "failed"
	})
	reason, _ := got["publishError"].(string)
	t.Logf("failed: %s", reason)
	// The provider's own words, once: not the server's sentence per
	// record with the provider's whole answer in each (mailadmin
	// publishReason).
	if !strings.Contains(reason, "Authorization") || strings.Contains(reason, "{") || len(reason) > 300 {
		t.Fatalf("the reason is not the provider's, said once: %q", reason)
	}
	if strings.Contains(raw, token) {
		t.Fatal("the token came back with the reason")
	}

	// Back to manual: nothing is published automatically, so nothing has failed.
	must(t, admin.do("PUT", "/api/v1/admin/mail/domains/"+domID+"/dns", map[string]string{"provider": ""}), 204)
	got = findBy(must(t, admin.do("GET", "/api/v1/admin/mail/domains", nil), 200).body["domains"], "id", domID)
	if got == nil || got["publish"] != "manual" || got["publishError"] != nil {
		t.Fatalf("manual again: %v", got)
	}
	must(t, admin.do("DELETE", "/api/v1/admin/mail/dns-providers/"+provID, nil), 204)
}

// A mailbox removed in Administration signs out, at once, everyone who
// had it connected: nothing of Hearth's (the push follower, the indexer)
// signs in to it again. Before, they went on trying; Hearth's own lockout
// then made the mail server answer "try again" instead of "refused", and
// it counted every try against Hearth's address until it banned it (the
// full run's mail part, 2026-12-06: all later mail failed). No follower
// runs here, so only the removal itself can mark the account.
func TestMailAdminRemovedMailboxSignsOut(t *testing.T) {
	mailEnv := testenv.Mail(t, "MAIL_TEST_JMAP_URL", "MAIL_TEST_ADMIN_TOKEN")
	url, tok := mailEnv[0], mailEnv[1]
	e := newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20, ProvisionURL: url, ProvisionToken: tok}
	})
	e.user("boss", true, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	e.user("pat", false, "")
	pat := e.client()
	must(t, pat.signin("pat", pw), 200)
	remote := mailprov.NewClient(url, tok, nil)
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	dom := "rmv-" + hex.EncodeToString(suffix) + ".test"
	domID := must(t, admin.do("POST", "/api/v1/admin/mail/domains", map[string]string{"name": dom}), 201).body["id"].(string)
	t.Cleanup(func() { wipeDomain(t, remote, domID) })
	box := must(t, admin.do("POST", "/api/v1/admin/mail/domains/"+domID+"/mailboxes", map[string]any{"name": "sam", "fullName": "Sam", "password": "a-long-password-2", "quotaMb": 0}), 201)
	testenv.MailLogin(t, "sam@"+dom, "a-long-password-2")
	must(t, pat.do("POST", "/api/v1/mail/accounts", map[string]string{"address": url, "username": "sam@" + dom, "secret": "a-long-password-2", "auth": "password"}), 201)

	must(t, admin.do("DELETE", "/api/v1/admin/mail/mailboxes/"+box.body["id"].(string), nil), 204)
	list := must(t, pat.do("GET", "/api/v1/mail/accounts", nil), 200).body["accounts"].([]any)
	if len(list) != 1 {
		t.Fatalf("accounts: %v", list)
	}
	if a := list[0].(map[string]any); a["needsSignIn"] != true || a["error"] != "Removed from the mail server" {
		t.Fatalf("the removed mailbox's account is still followed: %v", a)
	}
}
