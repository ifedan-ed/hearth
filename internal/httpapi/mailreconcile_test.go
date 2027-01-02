package httpapi_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/smtp"
	"os"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/mailapp"
	"hearth/internal/mailprov"
	"hearth/internal/testenv"
	"hearth/internal/users"
)

// tamper stands between Hearth and the throwaway mail server and, when
// asked, answers the directory's listing wrongly, the ways a server in
// trouble might: "short" returns half the accounts of the ids it listed;
// "half" lists half the accounts and says that is all there are; "empty"
// says the domain has none. Everything else passes through untouched,
// also the question by id (Client.Exists) that catches the last two.
type tamper struct {
	target string
	// self is the proxy's own address: the mail server's answers name
	// the server's address (its session's URLs), which is rewritten to
	// this one, so a mailbox Hearth connects stays on one server.
	self string
	mode atomic.Value // string
	// noAppPasswords refuses every app password Hearth asks to make, as
	// a key whose role may not make them is refused (the live server's
	// key until its role is widened).
	noAppPasswords atomic.Bool
	// refuseCreate refuses every account Hearth asks to make with a
	// refusal that is not a taken address (refusingCreate); creates
	// counts the refused tries.
	refuseCreate atomic.Bool
	creates      atomic.Int64
	// refuseLogin is the address whose own sign-in is refused.
	refuseLogin atomic.Value // string
	// asked records every request's method calls ("GET" for a request
	// without a body: the session), for a test that must see none.
	mu    sync.Mutex
	asked []string
}

// takeAsked is what was asked since the last call.
func (p *tamper) takeAsked() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := p.asked
	p.asked = nil
	return out
}

func (p *tamper) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	p.mu.Lock()
	if names := jmapMethods.FindAllString(string(body), -1); len(names) > 0 {
		p.asked = append(p.asked, strings.Join(names, " "))
	} else {
		p.asked = append(p.asked, r.Method+" "+r.URL.Path)
	}
	p.mu.Unlock()
	if p.noAppPasswords.Load() && bytes.Contains(body, []byte(`"x:AppPassword/set"`)) && bytes.Contains(body, []byte(`"create"`)) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"methodResponses":[["error",{"type":"forbidden","description":"not allowed for this key"},"0"]],"sessionState":"x"}`))
		return
	}
	if u, _, ok := r.BasicAuth(); ok && u == p.refuseLogin.Load() {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if p.refuseCreate.Load() {
		if out, ok := refusingCreate(body); ok {
			p.creates.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(out)
			return
		}
	}
	req, _ := http.NewRequestWithContext(r.Context(), r.Method, p.target+r.URL.RequestURI(), bytes.NewReader(body))
	req.Header = r.Header.Clone()
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	mode, _ := p.mode.Load().(string)
	if mode != "" && bytes.Contains(body, []byte(`"x:Account/query"`)) && bytes.Contains(body, []byte(`"calculateTotal"`)) {
		out = wrongListing(out, mode)
	}
	out = bytes.ReplaceAll(out, []byte(p.target), []byte(p.self))
	for k, v := range res.Header {
		if k != "Content-Length" {
			w.Header()[k] = v
		}
	}
	w.WriteHeader(res.StatusCode)
	_, _ = w.Write(out)
}

// jmapMethods finds the method names of a JMAP request's calls.
var jmapMethods = regexp.MustCompile(`"x:[A-Za-z]+/[a-z]+"`)

// wrongListing rewrites a directory page's answer (the query "q" and the
// get "g") as mode says.
func wrongListing(raw []byte, mode string) []byte {
	var r map[string]any
	if json.Unmarshal(raw, &r) != nil {
		return raw
	}
	keep := map[string]bool{}
	for _, m := range r["methodResponses"].([]any) {
		call := m.([]any)
		args := call[1].(map[string]any)
		switch call[2] {
		case "q":
			ids := args["ids"].([]any)
			half := ids[:len(ids)/2]
			if mode == "empty" {
				half = []any{}
			}
			for _, id := range half {
				keep[id.(string)] = true
			}
			if mode != "short" {
				args["ids"], args["total"] = half, len(half)
			}
		case "g":
			list := []any{}
			for _, a := range args["list"].([]any) {
				if keep[a.(map[string]any)["id"].(string)] {
					list = append(list, a)
				}
			}
			args["list"] = list
		}
	}
	out, _ := json.Marshal(r)
	return out
}

// reconcileEnv is a Hearth connected to the throwaway mail server
// through tamper, an admin signed in, and a domain of the test's own on
// the mail server, removed with everything on it when the test ends.
func reconcileEnv(t *testing.T) (e *env, admin *client, remote *mailprov.Client, proxy *tamper, dom, domID string) {
	t.Helper()
	url, tok := os.Getenv("MAIL_TEST_JMAP_URL"), os.Getenv("MAIL_TEST_ADMIN_TOKEN")
	if url == "" || tok == "" {
		t.Skip("needs the throwaway mail server (scripts/mail-server.sh) with its API key")
	}
	proxy = &tamper{target: url}
	front := httptest.NewServer(proxy)
	proxy.self = front.URL
	t.Cleanup(front.Close)
	e = newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20, ProvisionURL: front.URL, ProvisionToken: tok}
	})
	e.user("boss", true, "")
	admin = e.client()
	must(t, admin.signin("boss", pw), 200)
	remote = mailprov.NewClient(url, tok, nil)
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	dom = "rec-" + hex.EncodeToString(suffix) + ".test"
	domID = must(t, admin.do("POST", "/api/v1/admin/mail/domains", map[string]string{"name": dom}), 201).body["id"].(string)
	t.Cleanup(func() {
		// In pieces: the server takes at most 500 objects in one change,
		// and the speed test leaves 501.
		var q struct{ IDs []string }
		_ = remote.Call(context.Background(), "x:Account/query", map[string]any{"filter": map[string]any{"domainId": domID}}, &q)
		for i := 0; i+250 < len(q.IDs); i += 250 {
			_ = remote.Call(context.Background(), "x:Account/set", map[string]any{"destroy": q.IDs[i : i+250]}, nil)
		}
		wipeDomain(t, remote, domID)
	})
	return
}

// directoryOf is the mail server's own directory of the domain, read
// through its management API, by address.
func directoryOf(t *testing.T, remote *mailprov.Client, domID string) map[string]mailprov.DirAccount {
	t.Helper()
	list, err := remote.Directory(context.Background(), domID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]mailprov.DirAccount{}
	for _, a := range list {
		a.Used = 0 // moves by itself
		out[a.Address] = a
	}
	return out
}

func extOf(a mailprov.DirAccount) string {
	if a.ExternalID == nil {
		return ""
	}
	return *a.ExternalID
}

// TestMailReconcile: the plan's proof of step 2 (docs/mail-integration.md),
// each step matched against the mail server's own directory: mailboxes
// made for the people who have none, one from before provisioning linked
// by its exact address (and never by a name that looks alike), a repeat
// run that changes nothing, a name kept in step and the rename an admin
// then makes (the old address an alias that still receives, a taken
// address refused), an alias and a person's own quota from the admin
// page, the quota of the settings put back where it drifted, the group
// rule, a mailbox gone from the server made again, a gone person's
// mailbox kept and then removed, and the guards: a half-answered
// listing, and too many mailboxes missing, change nothing.
func TestMailReconcile(t *testing.T) {
	e, admin, remote, proxy, dom, domID := reconcileEnv(t)
	ctx := context.Background()
	boss := mustUser(t, e, "boss")
	// Each run's report goes to the log: the proof's numbers.
	run := func() mailprov.ReconcileReport {
		t.Helper()
		rep, err := e.app.MailProv.Reconcile(ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("reconcile: %d mailboxes, made %d, linked %d, names %d, quotas %d, addresses %d, kept %d, renames offered %d, not linked %d, refused %q, problems %d; %d ms, %d requests",
			rep.Mailboxes, rep.Made, rep.Linked, rep.Names, rep.Quotas, rep.Addresses, rep.Kept, rep.Renames, rep.NotLinked, rep.Refused, len(rep.Problems), rep.TookMS, rep.Requests)
		return rep
	}
	queued := func() int {
		t.Helper()
		var n int
		if err := e.app.Pool.QueryRow(ctx, "SELECT count(*) FROM jobs WHERE kind = 'mail.reconcile' AND key = 'change'").Scan(&n); err != nil {
			t.Fatal(err)
		}
		_, _ = e.app.Pool.Exec(ctx, "DELETE FROM jobs WHERE kind = 'mail.reconcile' AND key = 'change'")
		return n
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
		return mailapp.MailAccount{}
	}
	// opens says the person's native mailbox is at address and signs in
	// (its folders are read from the mail server).
	opens := func(u users.User, address string) {
		t.Helper()
		a := native(u)
		if a.Username != address {
			t.Fatalf("%s's native mailbox is %q, not %s", u.Username, a.Username, address)
		}
		if boxes, err := e.app.Mail.Mailboxes(ctx, mailapp.User{ID: u.ID, Username: u.Username}, a.ID); err != nil || len(boxes) == 0 {
			t.Fatalf("%s does not open: %d folders, %v", address, len(boxes), err)
		}
	}
	settings := func(body map[string]any) {
		t.Helper()
		full := reconcileOn(map[string]any{"enabled": true, "domain": dom, "pattern": "first.last", "quotaMb": 100, "retentionDays": 30})
		for k, v := range body {
			full[k] = v
		}
		must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", full), 200)
	}
	person := func(username, name, email string) users.User {
		t.Helper()
		e.user(username, false, "")
		return e.setProfile(username, name, email)
	}
	base := "/api/v1/admin/mail/domains/" + domID
	box := func(address string) map[string]any {
		t.Helper()
		return findBy(must(t, admin.do("GET", base+"/contents", nil), 200).body["mailboxes"], "address", address)
	}

	// Before provisioning: two mailboxes an admin made by hand, and
	// Hearth's people. Grace's Hearth address is her mailbox's; Old
	// Timer's name would give old.timer, which is somebody else's.
	const gracePw = "grace-own-password-1"
	must(t, admin.do("POST", base+"/mailboxes", map[string]any{"name": "grace", "fullName": "G. Hopper", "password": gracePw, "quotaMb": 0}), 201)
	testenv.MailLogin(t, "grace@"+dom, gracePw)
	must(t, admin.do("POST", base+"/mailboxes", map[string]any{"name": "old.timer", "fullName": "Somebody Else", "password": "another-password-1", "quotaMb": 0}), 201)
	ada := person("ada", "Ada Lovelace", "")
	bob := person("bob", "Bob Stone", "bob@elsewhere.example")
	grace := person("grace", "Grace Hopper", "Grace@"+dom)
	old := person("old", "Old Timer", "")
	e.user("gus", false, users.KindGuest)
	if off, err := e.app.MailProv.Reconcile(ctx); err != nil || !off.At.IsZero() {
		t.Fatalf("a reconcile while switched off: %+v %v", off, err)
	}

	// 1. Make and link. Switching it on asks for a run.
	settings(nil)
	if queued() != 1 {
		t.Fatal("saving the settings queued no reconcile")
	}
	rep := run()
	if rep.Made != 4 || rep.Linked != 1 || rep.NotLinked != 1 || rep.Mailboxes != 5 || rep.Refused != "" || len(rep.Problems) != 0 {
		t.Fatalf("first run: %+v", rep)
	}
	dir := directoryOf(t, remote, domID)
	for _, c := range []struct {
		u       users.User
		address string
		name    string
		quota   int64
	}{{boss, "boss@" + dom, "boss", 100}, {ada, "ada.lovelace@" + dom, "Ada Lovelace", 100}, {bob, "bob.stone@" + dom, "Bob Stone", 100},
		{old, "old.timer2@" + dom, "Old Timer", 100}, {grace, "grace@" + dom, "Grace Hopper", 0}} {
		a, ok := dir[c.address]
		if !ok || extOf(a) != markFor(t, e, c.u.ID) || a.QuotaMB() != c.quota || a.Description == nil || *a.Description != c.name {
			t.Fatalf("%s on the mail server: %+v", c.address, a)
		}
		opens(c.u, c.address)
	}
	// The look-alike is nobody's, and untouched; the guest has none.
	if a := dir["old.timer@"+dom]; extOf(a) != "" || *a.Description != "Somebody Else" {
		t.Fatalf("the look-alike was touched: %+v", a)
	}
	if len(dir) != 6 {
		t.Fatalf("%d accounts on the domain", len(dir))
	}
	// Grace's own password still signs in: linking replaced nothing.
	if jmapStatus(proxy.target, "grace@"+dom, gracePw) != 200 {
		t.Fatal("linking took Grace's own password away")
	}
	if b := box("old.timer@" + dom); b == nil || b["notLinked"] != true || b["hearth"] != nil {
		t.Fatalf("the look-alike on the admin page: %v", b)
	}
	if b := box("grace@" + dom); b == nil || b["notLinked"] != nil || b["hearth"].(map[string]any)["person"] != "Grace Hopper" {
		t.Fatalf("Grace on the admin page: %v", b)
	}
	// The page shows the run.
	if r := must(t, admin.do("GET", "/api/v1/admin/mail/provisioning", nil), 200).body["reconcile"].(map[string]any); r["made"] != float64(4) || r["linked"] != float64(1) || r["notLinked"] != float64(1) {
		t.Fatalf("the report on the page: %v", r)
	}

	// 2. Again: nothing changes, and nothing is asked per person.
	rep = run()
	if rep.Made+rep.Linked+rep.Names+rep.Quotas+rep.Addresses+rep.Kept+rep.Renames != 0 || rep.Mailboxes != 5 || rep.NotLinked != 1 || rep.Requests > 3 {
		t.Fatalf("a repeat run: %+v", rep)
	}
	if again := directoryOf(t, remote, domID); !reflect.DeepEqual(again, dir) {
		t.Fatalf("a repeat run changed the directory:\n%+v\n%+v", dir, again)
	}

	// 3. Rename. Ada's name changes: the mailbox's name follows at once,
	// the address is the admin's to change.
	ada = e.setProfile("ada", "Ada King", "")
	if queued() != 1 {
		t.Fatal("a changed name queued no reconcile")
	}
	rep = run()
	if rep.Names != 1 || rep.Renames != 1 || rep.Made != 0 {
		t.Fatalf("after the name changed: %+v", rep)
	}
	dir = directoryOf(t, remote, domID)
	if a := dir["ada.lovelace@"+dom]; a.Description == nil || *a.Description != "Ada King" {
		t.Fatalf("the name did not follow: %+v", a)
	}
	b := box("ada.lovelace@" + dom)
	if b["hearth"].(map[string]any)["renameTo"] != "ada.king" {
		t.Fatalf("no rename offered: %v", b)
	}
	adaID := b["id"].(string)
	// A taken address leaves the mailbox as it is.
	if r := must(t, admin.do("PUT", "/api/v1/admin/mail/mailboxes/"+adaID+"/address", map[string]string{"name": "grace"}), 409); r.code() != "mail_taken" {
		t.Fatal(r.raw)
	}
	if again := directoryOf(t, remote, domID); !reflect.DeepEqual(again, dir) {
		t.Fatal("a refused rename changed the directory")
	}
	if r := must(t, admin.do("PUT", "/api/v1/admin/mail/mailboxes/"+adaID+"/address", map[string]string{"name": "Ada.King"}), 200); r.body["address"] != "ada.king@"+dom {
		t.Fatal(r.raw)
	}
	dir = directoryOf(t, remote, domID)
	a, ok := dir["ada.king@"+dom]
	if !ok || a.ID != adaID || len(a.Aliases) != 1 || a.Aliases["0"].Name != "ada.lovelace" || !a.Aliases["0"].Enabled || extOf(a) != markFor(t, e, ada.ID) {
		t.Fatalf("after the rename: %+v", a)
	}
	opens(ada, "ada.king@"+dom)
	// Mail to the old address still has somewhere to go.
	if mx := os.Getenv("MAIL_TEST_MX"); mx != "" {
		asked := time.Now()
		for to, want := range map[string]bool{"ada.lovelace@" + dom: true, "ada.king@" + dom: true, "ada.nobody@" + dom: false} {
			if got := accepts(t, mx, to); got != want {
				t.Fatalf("the mail server accepts mail to %s: %v", to, got)
			}
		}
		t.Logf("the mail server takes mail for the old and the new address and refuses an unknown one (asked at its port 25 in %s)", time.Since(asked).Round(time.Second))
	} else {
		t.Log("MAIL_TEST_MX not set: delivery to the old address not asked of the server")
	}
	rep = run()
	if rep.Renames != 0 || rep.Names+rep.Addresses+rep.Made != 0 {
		t.Fatalf("after the rename: %+v", rep)
	}
	if b := box("ada.king@" + dom); b["hearth"].(map[string]any)["renameTo"] != nil {
		t.Fatalf("still offered: %v", b)
	}
	// An address changed in the mail server's own console: Hearth's
	// records follow at the next run.
	if _, err := remote.Update(ctx, map[string]map[string]any{dir["bob.stone@"+dom].ID: {"name": "bob.s"}}); err != nil {
		t.Fatal(err)
	}
	if rep = run(); rep.Addresses != 1 {
		t.Fatalf("an address changed on the server: %+v", rep)
	}
	opens(bob, "bob.s@"+dom)

	// 4. Alias and quota, from the admin's page for the person.
	bobID := box("bob.s@" + dom)["id"].(string)
	must(t, admin.do("PUT", "/api/v1/admin/mail/mailboxes/"+bobID, map[string]any{"fullName": "Bob Stone", "quotaMb": 250, "aliases": []string{"b@" + dom}}), 204)
	dir = directoryOf(t, remote, domID)
	if a := dir["bob.s@"+dom]; a.QuotaMB() != 250 || len(a.Aliases) != 1 || a.Aliases["0"].Name != "b" {
		t.Fatalf("alias and quota: %+v", a)
	}
	// The person's own quota is kept; the settings' quota moves the
	// others, and comes back where it drifted on the server.
	settings(map[string]any{"quotaMb": 200})
	queued()
	if rep = run(); rep.Quotas != 3 {
		t.Fatalf("a new quota in the settings: %+v", rep)
	}
	if _, err := remote.Update(ctx, map[string]map[string]any{adaID: {"quotas/maxDiskQuota": 5 << 20}}); err != nil {
		t.Fatal(err)
	}
	if rep = run(); rep.Quotas != 1 {
		t.Fatalf("a drifted quota: %+v", rep)
	}
	dir = directoryOf(t, remote, domID)
	for addr, want := range map[string]int64{"ada.king@" + dom: 200, "boss@" + dom: 200, "old.timer2@" + dom: 200, "bob.s@" + dom: 250, "grace@" + dom: 0} {
		if got := dir[addr].QuotaMB(); got != want {
			t.Fatalf("%s has %d MB, not %d", addr, got, want)
		}
	}
	// The alias removed; set to the settings' quota, Bob follows them.
	must(t, admin.do("PUT", "/api/v1/admin/mail/mailboxes/"+bobID, map[string]any{"fullName": "Bob Stone", "quotaMb": 200, "aliases": []string{}}), 204)
	settings(map[string]any{"quotaMb": 300})
	queued()
	if rep = run(); rep.Quotas != 4 {
		t.Fatalf("Bob follows the settings again: %+v", rep)
	}
	if a := directoryOf(t, remote, domID)["bob.s@"+dom]; a.QuotaMB() != 300 || len(a.Aliases) != 0 {
		t.Fatalf("Bob: %+v", a)
	}

	// 5. The group rule: only the group's members get a mailbox; joining
	// asks for a run.
	g := must(t, admin.do("POST", "/api/v1/admin/groups", map[string]string{"name": "Staff"}), 201)
	gid := int64(g.body["id"].(float64))
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", reconcileOn(map[string]any{"enabled": true, "domain": dom, "pattern": "first.last", "quotaMb": 300, "retentionDays": 30, "groupId": 999999})), 422)
	dee := person("dee", "Dee Day", "")
	eve := person("eve", "Eve Moon", "")
	settings(map[string]any{"quotaMb": 300, "groupId": gid})
	queued()
	if err := e.app.Users.SetGroups(ctx, audit.Actor{Name: "test"}, dee.ID, []int64{gid}); err != nil {
		t.Fatal(err)
	}
	if queued() != 1 {
		t.Fatal("joining the group queued no reconcile")
	}
	if rep = run(); rep.Made != 1 {
		t.Fatalf("the group's member: %+v", rep)
	}
	dir = directoryOf(t, remote, domID)
	if _, ok := dir["dee.day@"+dom]; !ok {
		t.Fatal("the group's member has no mailbox")
	}
	if _, ok := dir["eve.moon@"+dom]; ok || native(eve).ID != 0 {
		t.Fatal("someone outside the group got a mailbox")
	}
	// A new member outside the group gets none from the arrival's job.
	if err := e.app.MailProv.Provision(ctx, eve.ID); err != nil || native(eve).ID != 0 {
		t.Fatalf("provisioned outside the group: %v", err)
	}
	if err := e.app.Users.SetGroups(ctx, audit.Actor{Name: "test"}, eve.ID, []int64{gid}); err != nil {
		t.Fatal(err)
	}
	if rep = run(); rep.Made != 1 {
		t.Fatalf("after joining: %+v", rep)
	}
	opens(eve, "eve.moon@"+dom)
	settings(map[string]any{"quotaMb": 300})

	// 6. A mailbox deleted on the mail server is made again under its
	// address (one or two are; more is the guard's, below).
	if err := remote.Destroy(ctx, dir["old.timer2@"+dom].ID); err != nil {
		t.Fatal(err)
	}
	if rep = run(); rep.Made != 1 || rep.Refused != "" {
		t.Fatalf("a mailbox gone from the server: %+v", rep)
	}
	if a := directoryOf(t, remote, domID)["old.timer2@"+dom]; extOf(a) != markFor(t, e, old.ID) || a.QuotaMB() != 300 {
		t.Fatalf("made again: %+v", a)
	}
	opens(old, "old.timer2@"+dom)

	// 7. Remove. A departure keeps and locks the mailbox (as before);
	// a mailbox whose record was lost before its person was deleted is
	// found by the reconcile, kept the same way, and deleted when its
	// time is up. One with this Hearth's mark that no deletion explains
	// is left alone.
	if _, err := e.app.Users.Delete(ctx, audit.Actor{Name: "test"}, bob.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Pool.Exec(ctx, "DELETE FROM mail_provisioned WHERE user_id = $1", dee.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Users.Delete(ctx, audit.Actor{Name: "test"}, dee.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := remote.Create(ctx, mailprov.Account{Name: "stray", DomainID: domID, Password: "Aa1!a-long-password-9", ExternalID: markFor(t, e, 99999999), Description: "Stray"}); err != nil {
		t.Fatal(err)
	}
	rep = run()
	if rep.Kept != 1 || rep.NotLinked != 2 || rep.Refused != "" {
		t.Fatalf("a gone person's mailbox: %+v", rep)
	}
	if err := e.app.MailProv.Retained(ctx); err != nil {
		t.Fatal(err)
	}
	var kept, locked int
	if err := e.app.Pool.QueryRow(ctx, "SELECT count(*), count(*) FILTER (WHERE locked) FROM mail_provisioned WHERE user_id IS NULL AND delete_at > now() + interval '29 days'").Scan(&kept, &locked); err != nil || kept != 2 || locked != 2 {
		t.Fatalf("kept %d, locked %d, %v", kept, locked, err)
	}
	dir = directoryOf(t, remote, domID)
	for _, addr := range []string{"bob.s@" + dom, "dee.day@" + dom, "stray@" + dom} {
		if _, ok := dir[addr]; !ok {
			t.Fatalf("%s is gone from the mail server", addr)
		}
	}
	if b := box("dee.day@" + dom); b["hearth"].(map[string]any)["kind"] != "kept" {
		t.Fatalf("the kept mailbox on the admin page: %v", b)
	}
	if rep = run(); rep.Kept != 0 || rep.NotLinked != 2 {
		t.Fatalf("a repeat run after keeping: %+v", rep)
	}
	if _, err := e.app.Pool.Exec(ctx, "UPDATE mail_provisioned SET delete_at = now() - interval '1 minute' WHERE user_id IS NULL"); err != nil {
		t.Fatal(err)
	}
	if err := e.app.MailProv.Retained(ctx); err != nil {
		t.Fatal(err)
	}
	dir = directoryOf(t, remote, domID)
	if _, ok := dir["bob.s@"+dom]; ok {
		t.Fatal("a departed member's mailbox outlived its time")
	}
	if _, ok := dir["dee.day@"+dom]; ok {
		t.Fatal("a gone person's mailbox outlived its time")
	}
	if _, ok := dir["stray@"+dom]; !ok {
		t.Fatal("a mailbox no deletion explains was removed")
	}

	// 8. The guards. A listing that is cut short, in three ways, changes
	// nothing: no mailbox is made a second time, none is kept, and the
	// page says why.
	rows := func() (n int) {
		t.Helper()
		if err := e.app.Pool.QueryRow(ctx, "SELECT count(*) FROM mail_provisioned").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return
	}
	dir, before := directoryOf(t, remote, domID), rows()
	for _, mode := range []string{"short", "half", "empty"} {
		proxy.mode.Store(mode)
		rep, err := e.app.MailProv.Reconcile(ctx)
		proxy.mode.Store("")
		if !errors.Is(err, mailprov.ErrIncomplete) || rep.Refused != "listing" || rep.Made+rep.Kept+rep.Linked+rep.Names+rep.Quotas != 0 {
			t.Fatalf("%s listing: %+v %v", mode, rep, err)
		}
		if again := directoryOf(t, remote, domID); !reflect.DeepEqual(again, dir) || rows() != before {
			t.Fatalf("a %s listing changed something", mode)
		}
	}
	if r := must(t, admin.do("GET", "/api/v1/admin/mail/provisioning", nil), 200).body["reconcile"].(map[string]any); r["refused"] != "listing" {
		t.Fatalf("the refusal on the page: %v", r)
	}
	// More mailboxes really gone than the guard lets through (3 of 5):
	// nothing is made, the admins are told once.
	for _, addr := range []string{"ada.king@" + dom, "grace@" + dom, "eve.moon@" + dom} {
		if err := remote.Destroy(ctx, dir[addr].ID); err != nil {
			t.Fatal(err)
		}
	}
	dir = directoryOf(t, remote, domID)
	for i := 0; i < 2; i++ {
		rep = run()
		if rep.Refused != "missing" || len(rep.Problems) != 3 || rep.Made != 0 {
			t.Fatalf("too many missing: %+v", rep)
		}
	}
	if again := directoryOf(t, remote, domID); !reflect.DeepEqual(again, dir) {
		t.Fatal("a refused run changed the directory")
	}
	var told int
	if err := e.app.Pool.QueryRow(ctx, "SELECT count(*) FROM notifications WHERE user_id = $1 AND kind = 'server' AND subject = 'The mailbox check changed nothing (missing)'", boss.ID).Scan(&told); err != nil || told != 1 {
		t.Fatalf("the admin was told %d times, %v", told, err)
	}
	// And, earlier, in a plain sentence, of the mailbox that is nobody's.
	if err := e.app.Pool.QueryRow(ctx, "SELECT count(*) FROM notifications WHERE user_id = $1 AND kind = 'server' AND subject = '1 mailbox on the mail server has no Hearth account'", boss.ID).Scan(&told); err != nil || told != 1 {
		t.Fatalf("the admin was told of the mailbox without a Hearth account %d times, %v", told, err)
	}
	// Someone who is not an admin runs nothing.
	pat := e.client()
	e.user("pat", false, "")
	must(t, pat.signin("pat", pw), 200)
	must(t, pat.do("POST", "/api/v1/admin/mail/reconcile", nil), 403)
	must(t, admin.do("POST", "/api/v1/admin/mail/reconcile", nil), 202)
	if queued() != 1 {
		t.Fatal("the admin's button queued no reconcile")
	}
}

// TestMailReconcileUnconnected: a mailbox from before provisioning that
// Hearth links but cannot connect (the server refuses to make the app
// password Hearth signs in with) is one problem on the admin's page; it
// does not stop the run, so everyone else's mailbox is still made, and
// the next run that can connect it does.
func TestMailReconcileUnconnected(t *testing.T) {
	ownPasswords(t)
	e, admin, remote, proxy, dom, domID := reconcileEnv(t)
	ctx := context.Background()
	base := "/api/v1/admin/mail/domains/" + domID
	must(t, admin.do("POST", base+"/mailboxes", map[string]any{"name": "cat", "fullName": "C. Wood", "password": "cat-own-password-1", "quotaMb": 0}), 201)
	e.user("cat", false, "")
	cat := e.setProfile("cat", "Cat Wood", "cat@"+dom)
	e.user("dan", false, "")
	dan := e.setProfile("dan", "Dan Field", "")
	nativeOf := func(id int64, username string) string {
		t.Helper()
		list, err := e.app.Mail.Accounts(ctx, mailapp.User{ID: id, Username: username})
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range list {
			if a.Native {
				return a.Username
			}
		}
		return ""
	}
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", reconcileOn(map[string]any{"enabled": true, "domain": dom, "pattern": "first.last", "quotaMb": 100, "retentionDays": 30})), 200)

	proxy.noAppPasswords.Store(true)
	rep, err := e.app.MailProv.Reconcile(ctx)
	proxy.noAppPasswords.Store(false)
	t.Logf("app passwords refused: made %d, linked %d, problems %v, refused %q, err %v", rep.Made, rep.Linked, rep.Problems, rep.Refused, err)
	if err != nil || rep.Refused != "" || rep.Made != 2 || rep.Linked != 1 ||
		!reflect.DeepEqual(rep.Problems, []mailprov.ReconcileProblem{{Address: "cat@" + dom, Reason: "unconnected"}}) {
		t.Fatalf("a mailbox that does not connect stopped the run: %+v %v", rep, err)
	}
	dir := directoryOf(t, remote, domID)
	if a := dir["cat@"+dom]; extOf(a) != markFor(t, e, cat.ID) {
		t.Fatalf("cat's mailbox is not linked: %+v", a)
	}
	if got := nativeOf(dan.ID, "dan"); got != "dan.field@"+dom {
		t.Fatalf("dan's mailbox: %q", got)
	}
	if got := nativeOf(cat.ID, "cat"); got != "" {
		t.Fatalf("cat connected without an app password: %q", got)
	}
	// The arrival's job, tried again meanwhile, leaves the password cat's
	// mail programs use as it is.
	proxy.noAppPasswords.Store(true)
	if err := e.app.MailProv.Provision(ctx, cat.ID); err == nil {
		t.Fatal("cat connected without an app password")
	}
	proxy.noAppPasswords.Store(false)
	if got := basicStatus(t, "cat@"+dom, "cat-own-password-1"); got != 200 {
		t.Fatalf("cat's own password after the arrival's job: %d", got)
	}

	rep, err = e.app.MailProv.Reconcile(ctx)
	if err != nil || len(rep.Problems) != 0 || rep.Made+rep.Linked != 0 {
		t.Fatalf("the next run: %+v %v", rep, err)
	}
	if got := nativeOf(cat.ID, "cat"); got != "cat@"+dom {
		t.Fatalf("cat's mailbox after the next run: %q", got)
	}
}

// basicStatus is the mail server's answer to a mailbox's own password.
func basicStatus(t *testing.T, login, password string) int {
	t.Helper()
	req, _ := http.NewRequest("GET", os.Getenv("MAIL_TEST_JMAP_URL")+"/jmap/session", nil)
	req.SetBasicAuth(login, password)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

// One new mailbox that does not connect leaves the others to be made, and
// one moved to another domain in the mail server's console is followed
// there and stops no run.
func TestMailReconcileGoesOn(t *testing.T) {
	ownPasswords(t)
	e, admin, remote, proxy, dom, domID := reconcileEnv(t)
	ctx := context.Background()
	newPerson(e, "amy", "Amy Ash", "")
	newPerson(e, "bob", "Bob Birch", "")
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", reconcileOn(map[string]any{"enabled": true, "domain": dom, "pattern": "first.last", "quotaMb": 100, "retentionDays": 30})), 200)
	proxy.refuseLogin.Store("amy.ash@" + dom)
	rep := runReconcile(t, e)
	// Made: theirs and the administrator's.
	if rep.Made != 3 || !reflect.DeepEqual(rep.Problems, []mailprov.ReconcileProblem{{Address: "amy.ash@" + dom, Reason: "unconnected"}}) {
		t.Fatalf("with one that does not connect: %+v", rep)
	}
	proxy.refuseLogin.Store("")
	if rep = runReconcile(t, e); len(rep.Problems) != 0 {
		t.Fatalf("the next run: %+v", rep)
	}

	other := "moved-" + dom
	otherID := must(t, admin.do("POST", "/api/v1/admin/mail/domains", map[string]string{"name": other}), 201).body["id"].(string)
	t.Cleanup(func() { wipeDomain(t, remote, otherID) })
	box := directoryOf(t, remote, domID)["bob.birch@"+dom]
	var set struct {
		NotUpdated map[string]any `json:"notUpdated"`
	}
	if err := remote.Call(ctx, "x:Account/set", map[string]any{"update": map[string]any{box.ID: map[string]any{"domainId": otherID}}}, &set); err != nil || len(set.NotUpdated) > 0 {
		t.Fatalf("moving bob's mailbox: %v %v", err, set.NotUpdated)
	}
	if rep = runReconcile(t, e); rep.Addresses != 1 || rep.Made != 0 || rep.Refused != "" {
		t.Fatalf("after the move: %+v", rep)
	}
	if rep = runReconcile(t, e); rep.Addresses+rep.Made != 0 || rep.Refused != "" {
		t.Fatalf("the run after: %+v", rep)
	}
}

// accepts says whether the mail server takes mail for the address (RCPT
// at its port 25).
func accepts(t *testing.T, mx, to string) bool {
	t.Helper()
	c, err := smtp.Dial(mx)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Hello("test.example"); err != nil {
		t.Fatal(err)
	}
	if err := c.Mail("sender@elsewhere.example"); err != nil {
		t.Fatal(err)
	}
	return c.Rcpt(to) == nil
}

// TestMailReconcileSpeed measures a reconcile of 500 people against the
// throwaway mail server: with nothing to change, and with 50 changes
// (25 names, 25 quotas). The mail server is asked for the directory in
// pages and for the changes in one request, never once per person; the
// time and the requests are in the log.
func TestMailReconcileSpeed(t *testing.T) {
	e, admin, remote, _, dom, domID := reconcileEnv(t)
	ctx := context.Background()
	const people = 500
	// The people, their mailboxes on the mail server and Hearth's records
	// of them, as a year of provisioning would have left them.
	if _, err := e.app.Pool.Exec(ctx, `INSERT INTO users (username, display_name, password_hash, webauthn_handle)
		SELECT 'p' || n, 'Person ' || n, 'x', sha256(('p' || n)::bytea) FROM generate_series(1, $1) n`, people); err != nil {
		t.Fatal(err)
	}
	rows, err := e.app.Pool.Query(ctx, "SELECT id, username, display_name FROM users WHERE username ~ '^p[0-9]+$' ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	type one struct {
		id         int64
		user, name string
	}
	var list []one
	for rows.Next() {
		var o one
		if err := rows.Scan(&o.id, &o.user, &o.name); err != nil {
			t.Fatal(err)
		}
		list = append(list, o)
	}
	rows.Close()
	made := time.Now()
	ids := map[string]string{}
	for i := 0; i < len(list); i += 250 {
		create := map[string]any{}
		for _, o := range list[i:min(i+250, len(list))] {
			create[o.user] = map[string]any{"@type": "User", "name": o.user, "domainId": domID, "description": o.name,
				"credentials": map[string]any{"0": map[string]any{"@type": "Password", "secret": "Aa1!a-long-password-3"}},
				"quotas":      map[string]any{"maxDiskQuota": 100 << 20}, "aliases": map[string]any{}, "memberGroupIds": map[string]any{},
				"externalId": markFor(t, e, o.id)}
		}
		var r struct {
			Created map[string]struct{ ID string } `json:"created"`
		}
		if err := remote.Call(ctx, "x:Account/set", map[string]any{"create": create}, &r); err != nil {
			t.Fatal(err)
		}
		for k, v := range r.Created {
			ids[k] = v.ID
		}
	}
	t.Logf("%d mailboxes made on the mail server in %s", len(ids), time.Since(made).Round(time.Millisecond))
	for _, o := range list {
		addr := o.user + "@" + dom
		if _, err := e.app.Pool.Exec(ctx, "INSERT INTO mail_provisioned (user_id, address, remote_id, named_for) VALUES ($1, $2, $3, $4)", o.id, addr, ids[o.user], o.name); err != nil {
			t.Fatal(err)
		}
		if _, err := e.app.Pool.Exec(ctx, `INSERT INTO mail_accounts (user_id, kind, auth, server, username, secret, native)
			VALUES ($1, 'jmap', 'password', 'mail.test', $2, '\x00', true)`, o.id, addr); err != nil {
			t.Fatal(err)
		}
	}
	// The admin's own mailbox is made by the first run; that run is not
	// the one measured.
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", reconcileOn(map[string]any{"enabled": true, "domain": dom, "pattern": "username", "quotaMb": 100, "retentionDays": 30})), 200)
	rep, err := e.app.MailProv.Reconcile(ctx)
	if err != nil || rep.Made != 1 || rep.Mailboxes != people+1 || rep.Names+rep.Quotas+rep.Linked+rep.Kept+rep.Renames+rep.NotLinked != 0 {
		t.Fatalf("the first run: %+v %v", rep, err)
	}

	// Nothing to change.
	var best mailprov.ReconcileReport
	for i := 0; i < 5; i++ {
		rep, err = e.app.MailProv.Reconcile(ctx)
		if err != nil || rep.Made+rep.Names+rep.Quotas+rep.Linked+rep.Kept != 0 || rep.Mailboxes != people+1 {
			t.Fatalf("nothing to change: %+v %v", rep, err)
		}
		t.Logf("%d people, nothing to change: %d ms, %d requests to the mail server", people, rep.TookMS, rep.Requests)
		if i == 0 || rep.TookMS < best.TookMS {
			best = rep
		}
	}
	// 501 accounts are two pages of the server's 500, and the domain's id
	// is one request: never one per person.
	if best.Requests > 4 {
		t.Fatalf("%d requests for a run with nothing to change", best.Requests)
	}

	// 50 changes: 25 names in Hearth, 25 quotas moved on the mail server.
	if _, err := e.app.Pool.Exec(ctx, "UPDATE users SET display_name = display_name || ' Renamed' WHERE username ~ '^p[0-9]+$' AND id IN (SELECT id FROM users WHERE username ~ '^p[0-9]+$' ORDER BY id LIMIT 25)"); err != nil {
		t.Fatal(err)
	}
	drift := map[string]map[string]any{}
	for _, o := range list[100:125] {
		drift[ids[o.user]] = map[string]any{"quotas/maxDiskQuota": 7 << 20}
	}
	if refused, err := remote.Update(ctx, drift); err != nil || len(refused) != 0 {
		t.Fatalf("%v %v", refused, err)
	}
	rep, err = e.app.MailProv.Reconcile(ctx)
	if err != nil || rep.Names != 25 || rep.Quotas != 25 || rep.Made != 0 || len(rep.Problems) != 0 {
		t.Fatalf("50 changes: %+v %v", rep, err)
	}
	t.Logf("%d people, 50 changes: %d ms, %d requests to the mail server", people, rep.TookMS, rep.Requests)
	if rep.Requests > 5 {
		t.Fatalf("%d requests for 50 changes", rep.Requests)
	}
	// And they hold: the next run finds nothing.
	rep, err = e.app.MailProv.Reconcile(ctx)
	if err != nil || rep.Names+rep.Quotas != 0 {
		t.Fatalf("after the changes: %+v %v", rep, err)
	}
	dir := directoryOf(t, remote, domID)
	if a := dir[list[0].user+"@"+dom]; a.Description == nil || !strings.HasSuffix(*a.Description, " Renamed") {
		t.Fatalf("a name on the mail server: %+v", a)
	}
	if a := dir[list[100].user+"@"+dom]; a.QuotaMB() != 100 {
		t.Fatalf("a quota on the mail server: %+v", a)
	}
}
