package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/jobs"
	"hearth/internal/mailapp"
	"hearth/internal/mailprov"
	"hearth/internal/testenv"
	"hearth/internal/users"
)

// The cases of the independent review of step 2 (2026-12-05), each
// against the throwaway mail server: the reconcile waits for its own
// switch, links by native address before email, never touches another
// Hearth's mailboxes, keeps the quotas it finds, survives a domain
// change, keeps what it finds gone at least a week, never makes a
// mailbox beside an arrival's, and the admin page's smaller slips.

// reconcileQueued is how many reconciles a change asked for since the
// last call (and clears them: the tests run each one by hand).
func reconcileQueued(t *testing.T, e *env) int {
	t.Helper()
	ctx := context.Background()
	var n int
	if err := e.app.Pool.QueryRow(ctx, "SELECT count(*) FROM jobs WHERE kind = 'mail.reconcile' AND key = 'change'").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Pool.Exec(ctx, "DELETE FROM jobs WHERE kind = 'mail.reconcile' AND key = 'change'"); err != nil {
		t.Fatal(err)
	}
	return n
}

// runReconcile is one run that must not fail, logged as the proof's
// numbers.
func runReconcile(t *testing.T, e *env) mailprov.ReconcileReport {
	t.Helper()
	rep, err := e.app.MailProv.Reconcile(context.Background())
	if err != nil {
		t.Fatalf("reconcile: %v (%+v)", err, rep)
	}
	t.Logf("reconcile: %d mailboxes, made %d, linked %d, names %d, quotas %d, kept %d, not linked %d, refused %q, problems %v, links %v",
		rep.Mailboxes, rep.Made, rep.Linked, rep.Names, rep.Quotas, rep.Kept, rep.NotLinked, rep.Refused, rep.Problems, rep.Links)
	return rep
}

// newPerson is an account with a name and address, as the directory or
// an admin would leave it.
func newPerson(e *env, username, name, email string) users.User {
	e.user(username, false, "")
	return e.setProfile(username, name, email)
}

// problemsOf is a report's problems as "reason address", sorted.
func problemsOf(rep mailprov.ReconcileReport) []string {
	out := []string{}
	for _, p := range rep.Problems {
		out = append(out, p.Reason+" "+p.Address)
	}
	sort.Strings(out)
	return out
}

// TestMailReconcileOwnSwitch (review BLOCKER 1): a Hearth that had "a
// mailbox for every new member" on before the reconcile existed is
// deployed: nothing on the mail server changes, no run is asked for and
// the admin's button refuses, until an admin turns the reconcile's own
// switch on. New members' mailboxes are made as before.
func TestMailReconcileOwnSwitch(t *testing.T) {
	e, admin, remote, _, dom, domID := reconcileEnv(t)
	ctx := context.Background()
	base := "/api/v1/admin/mail/domains/" + domID
	must(t, admin.do("POST", base+"/mailboxes", map[string]any{"name": "kim", "fullName": "K", "password": "kim-own-password-1", "quotaMb": 0}), 201)
	newPerson(e, "kim", "Kim Ash", "kim@"+dom)
	newPerson(e, "lee", "Lee Hall", "")
	settings := map[string]any{"enabled": true, "domain": dom, "pattern": "first.last", "quotaMb": 100, "retentionDays": 30}
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", settings), 200)
	reconcileQueued(t, e)
	before := directoryOf(t, remote, domID)

	rep, err := e.app.MailProv.Reconcile(ctx)
	if err != nil || !rep.At.IsZero() {
		t.Fatalf("a reconcile with only new members' mailboxes on: %+v %v", rep, err)
	}
	e.setProfile("lee", "Lee Ward", "")
	if n := reconcileQueued(t, e); n != 0 {
		t.Fatalf("a changed name asked for %d reconciles while the switch is off", n)
	}
	must(t, admin.do("POST", "/api/v1/admin/mail/reconcile", nil), 409)
	var rows, reports int
	if err := e.app.Pool.QueryRow(ctx, "SELECT (SELECT count(*) FROM mail_provisioned), (SELECT count(*) FROM mail_reconcile)").Scan(&rows, &reports); err != nil || rows+reports != 0 {
		t.Fatalf("%d rows, %d reports, %v", rows, reports, err)
	}
	if again := directoryOf(t, remote, domID); !reflect.DeepEqual(again, before) {
		t.Fatalf("the mail server changed with the switch off:\n%v\n%v", before, again)
	}

	// A new member still gets theirs at arrival, as before.
	nia := newPerson(e, "nia", "Nia Cole", "")
	if err := e.app.MailProv.Provision(ctx, nia.ID); err != nil {
		t.Fatal(err)
	}
	if a, ok := directoryOf(t, remote, domID)["nia.cole@"+dom]; !ok || extOf(a) != markFor(t, e, nia.ID) {
		t.Fatalf("the new member's mailbox: %+v", a)
	}

	// The switch only beside new members' mailboxes.
	settings["enabled"] = false
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", reconcileOn(settings)), 422)
	// On: the members who were there are brought in.
	settings["enabled"] = true
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", reconcileOn(settings)), 200)
	if reconcileQueued(t, e) != 1 {
		t.Fatal("turning the switch on asked for no reconcile")
	}
	rep = runReconcile(t, e)
	if rep.Linked != 1 || rep.Made != 2 || len(rep.Problems) != 0 {
		t.Fatalf("switched on: %+v", rep)
	}
	must(t, admin.do("POST", "/api/v1/admin/mail/reconcile", nil), 202)
}

// TestMailReconcileNativeFirst (review BLOCKER 2, SHOULD 9): a mailbox
// that is Abe's native mailbox is never given to Bea because her Hearth
// email names it: Abe's is linked, Bea's address is a problem, and no
// mailbox is made for her beside it. Each link is an audit row and is
// listed on the page.
func TestMailReconcileNativeFirst(t *testing.T) {
	e, admin, remote, proxy, dom, domID := reconcileEnv(t)
	ctx := context.Background()
	base := "/api/v1/admin/mail/domains/" + domID
	const deskPw = "desk-own-password-1"
	must(t, admin.do("POST", base+"/mailboxes", map[string]any{"name": "desk", "fullName": "Desk", "password": deskPw, "quotaMb": 0}), 201)
	testenv.MailLogin(t, "desk@"+dom, deskPw)
	// Bea first, so that the first match by id order would be hers.
	bea := newPerson(e, "bea", "Bea Lund", "desk@"+dom)
	abe := newPerson(e, "abe", "Abe Ross", "")
	if _, err := e.app.Mail.SetNative(ctx, mailapp.User{ID: abe.ID, Username: "abe"}, proxy.self, "desk@"+dom, deskPw); err != nil {
		t.Fatal(err)
	}
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", reconcileOn(map[string]any{"enabled": true, "domain": dom, "pattern": "first.last", "quotaMb": 100, "retentionDays": 30})), 200)

	rep := runReconcile(t, e)
	dir := directoryOf(t, remote, domID)
	if a := dir["desk@"+dom]; extOf(a) != markFor(t, e, abe.ID) {
		t.Fatalf("desk@ is marked %q, not Abe's", extOf(a))
	}
	if _, ok := dir["bea.lund@"+dom]; ok {
		t.Fatal("a mailbox was made for Bea beside the address in doubt")
	}
	if got := problemsOf(rep); !reflect.DeepEqual(got, []string{"ambiguous desk@" + dom}) || rep.Linked != 1 {
		t.Fatalf("problems %v, linked %d", got, rep.Linked)
	}
	var owner int64
	if err := e.app.Pool.QueryRow(ctx, "SELECT user_id FROM mail_provisioned WHERE address = $1", "desk@"+dom).Scan(&owner); err != nil || owner != abe.ID {
		t.Fatalf("desk@ is recorded for %d (Abe %d, Bea %d): %v", owner, abe.ID, bea.ID, err)
	}
	var audited int
	if err := e.app.Pool.QueryRow(ctx, "SELECT count(*) FROM audit_log WHERE action = 'admin.mail_linked' AND target_id = $1 AND details->>'address' = $2",
		itoa(abe.ID), "desk@"+dom).Scan(&audited); err != nil || audited != 1 {
		t.Fatalf("%d audit rows for the link, %v", audited, err)
	}
	page := must(t, admin.do("GET", "/api/v1/admin/mail/provisioning", nil), 200).body["reconcile"].(map[string]any)
	if links, _ := json.Marshal(page["links"]); string(links) != `[{"address":"desk@`+dom+`","person":"Abe Ross"}]` {
		t.Fatalf("the links on the page: %s", links)
	}
	// Abe's own password still opens his mailbox: linking took nothing.
	if jmapStatus(proxy.target, "desk@"+dom, deskPw) != 200 {
		t.Fatal("linking changed the mailbox's password")
	}
}

// TestMailReconcileMarks (review BLOCKER 3): accounts on the domain
// with another Hearth's mark, or with an old mark ("hearth:<id>") that
// this Hearth never recorded, are reported and left exactly as they are
// (not adopted, locked or deleted, also when the id is a deleted
// person's here); old marks on accounts this Hearth recorded are moved
// to the new form.
func TestMailReconcileMarks(t *testing.T) {
	e, admin, remote, proxy, dom, domID := reconcileEnv(t)
	ctx := context.Background()
	const other = "0123456789abcdef0123456789abcdef" // another install
	gil := newPerson(e, "gil", "Gil Moss", "")
	gus := newPerson(e, "gus", "Gus Penn", "")
	hal := newPerson(e, "hal", "Hal Reed", "")
	ivy := newPerson(e, "ivy", "Ivy Holt", "")
	jo := newPerson(e, "jo", "Jo Lake", "")
	for _, id := range []int64{gil.ID, gus.ID} {
		if _, err := e.app.Users.Delete(ctx, audit.Actor{Name: "test"}, id); err != nil {
			t.Fatal(err)
		}
	}
	made := map[string]string{}
	create := func(name, ext string) {
		t.Helper()
		id, err := remote.Create(ctx, mailprov.Account{Name: name, DomainID: domID, Password: "Aa1!" + name + "-long-password", ExternalID: ext, Description: name})
		if err != nil {
			t.Fatal(err)
		}
		made[name] = id
		testenv.MailLogin(t, name+"@"+dom, "Aa1!"+name+"-long-password")
	}
	create("x1", oldMark(gil.ID))       // a deleted person's id here, no record: another Hearth's, perhaps
	create("x2", oldMark(hal.ID))       // an existing person's id, no record
	create("x3", markIn(other, gil.ID)) // another Hearth's, new form
	create("ivy.old", oldMark(ivy.ID))  // this Hearth's, made by arrival provisioning before the instance mark
	create("kept.old", oldMark(gus.ID)) // this Hearth's, kept since Gus left
	create("jo", markIn(other, jo.ID))  // recorded here, now another Hearth's
	for _, r := range []struct {
		user    *int64
		name    string
		keepFor string
	}{{&ivy.ID, "ivy.old", ""}, {nil, "kept.old", "30 days"}, {&jo.ID, "jo", ""}} {
		var until any
		if r.keepFor != "" {
			until = time.Now().Add(30 * 24 * time.Hour)
		}
		if _, err := e.app.Pool.Exec(ctx, "INSERT INTO mail_provisioned (user_id, address, remote_id, delete_at, locked) VALUES ($1, $2, $3, $4, $5)",
			r.user, r.name+"@"+dom, made[r.name], until, r.keepFor != ""); err != nil {
			t.Fatal(err)
		}
	}
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", reconcileOn(map[string]any{"enabled": true, "domain": dom, "pattern": "first.last", "quotaMb": 100, "retentionDays": 30})), 200)

	rep := runReconcile(t, e)
	want := []string{"foreign jo@" + dom, "foreign x3@" + dom, "unrecorded x1@" + dom, "unrecorded x2@" + dom}
	if got := problemsOf(rep); !reflect.DeepEqual(got, want) || rep.Kept != 0 || rep.Refused != "" {
		t.Fatalf("problems %v, kept %d, refused %q", got, rep.Kept, rep.Refused)
	}
	if err := e.app.MailProv.Retained(ctx); err != nil {
		t.Fatal(err)
	}
	dir := directoryOf(t, remote, domID)
	for name, ext := range map[string]string{"x1": oldMark(gil.ID), "x2": oldMark(hal.ID), "x3": markIn(other, gil.ID), "jo": markIn(other, jo.ID),
		"ivy.old": markFor(t, e, ivy.ID), "kept.old": markFor(t, e, gus.ID)} {
		if a, ok := dir[name+"@"+dom]; !ok || extOf(a) != ext {
			t.Fatalf("%s: %q, not %q (there: %v)", name, extOf(a), ext, ok)
		}
	}
	// Not locked: their own passwords still sign in.
	for _, name := range []string{"x1", "x2", "x3", "jo"} {
		if jmapStatus(proxy.target, name+"@"+dom, "Aa1!"+name+"-long-password") != 200 {
			t.Fatalf("%s@ was locked", name)
		}
	}
	// Hal has no mailbox made beside the one that may be his.
	if _, ok := dir["hal.reed@"+dom]; ok {
		t.Fatal("a mailbox was made for Hal beside an unrecorded mark of his id")
	}
	var halRows int
	if err := e.app.Pool.QueryRow(ctx, "SELECT count(*) FROM mail_provisioned WHERE user_id = $1", hal.ID).Scan(&halRows); err != nil || halRows != 0 {
		t.Fatalf("Hal: %d rows, %v", halRows, err)
	}
	// Again: the same problems, nothing more.
	if rep = runReconcile(t, e); !reflect.DeepEqual(problemsOf(rep), want) || rep.Made+rep.Linked+rep.Kept != 0 {
		t.Fatalf("a repeat run: %+v", rep)
	}
}

// TestMailReconcileKeepsQuotas (review SHOULD 4 and 5): a mailbox made
// before the reconcile existed, whose quota an admin set in the mail
// server's console, keeps it; so does one this Hearth made for someone
// and never recorded (adopted). Neither is reset to the settings', at
// the first run or any later one.
func TestMailReconcileKeepsQuotas(t *testing.T) {
	e, admin, remote, _, dom, domID := reconcileEnv(t)
	ctx := context.Background()
	settings := map[string]any{"enabled": true, "domain": dom, "pattern": "first.last", "quotaMb": 100, "retentionDays": 30}
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", settings), 200)
	ola := newPerson(e, "ola", "Ola Berg", "")
	if err := e.app.MailProv.Provision(ctx, ola.ID); err != nil {
		t.Fatal(err)
	}
	olaID := directoryOf(t, remote, domID)["ola.berg@"+dom].ID
	if _, err := remote.Update(ctx, map[string]map[string]any{olaID: {"quotas/maxDiskQuota": 777 << 20}}); err != nil {
		t.Fatal(err)
	}
	asBeforeQuotas(t, e, ola.ID)
	pia := newPerson(e, "pia", "Pia Dahl", "")
	if _, err := remote.Create(ctx, mailprov.Account{Name: "pia.dahl", DomainID: domID, Password: "Aa1!pia-long-password", QuotaBytes: 555 << 20,
		ExternalID: markFor(t, e, pia.ID), Description: "Pia Dahl"}); err != nil {
		t.Fatal(err)
	}
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", reconcileOn(settings)), 200)
	for i := 0; i < 2; i++ {
		rep := runReconcile(t, e)
		if rep.Quotas != 0 {
			t.Fatalf("run %d moved %d quotas", i+1, rep.Quotas)
		}
		dir := directoryOf(t, remote, domID)
		for addr, want := range map[string]int64{"ola.berg@" + dom: 777, "pia.dahl@" + dom: 555, "boss@" + dom: 100} {
			if got := dir[addr].QuotaMB(); got != want {
				t.Fatalf("run %d: %s has %d MB, not %d", i+1, addr, got, want)
			}
		}
	}
	for id, want := range map[int64]int32{ola.ID: 777, pia.ID: 555} {
		var own *int32
		if err := e.app.Pool.QueryRow(ctx, "SELECT quota_mb FROM mail_provisioned WHERE user_id = $1", id).Scan(&own); err != nil || own == nil || *own != want {
			t.Fatalf("user %d's own quota: %v, %v", id, own, err)
		}
	}
}

// TestMailReconcileDomainChange (review SHOULD 7): after the settings'
// domain changed, the mailboxes on the old one are neither "missing"
// (which refused every run) nor made again on the new one; a new member
// gets theirs on the new domain.
func TestMailReconcileDomainChange(t *testing.T) {
	e, admin, remote, _, dom, domID := reconcileEnv(t)
	ctx := context.Background()
	dom2 := "two-" + dom
	dom2ID := must(t, admin.do("POST", "/api/v1/admin/mail/domains", map[string]string{"name": dom2}), 201).body["id"].(string)
	t.Cleanup(func() { wipeDomain(t, remote, dom2ID) })
	newPerson(e, "quin", "Quin Fox", "")
	newPerson(e, "ros", "Ros Vale", "")
	settings := reconcileOn(map[string]any{"enabled": true, "domain": dom, "pattern": "first.last", "quotaMb": 100, "retentionDays": 30})
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", settings), 200)
	if rep := runReconcile(t, e); rep.Made != 3 {
		t.Fatalf("on the first domain: %+v", rep)
	}
	first := directoryOf(t, remote, domID)
	settings["domain"] = dom2
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", settings), 200)
	sam := newPerson(e, "sam", "Sam Gray", "")
	for i := 0; i < 2; i++ {
		rep, err := e.app.MailProv.Reconcile(ctx)
		if err != nil || rep.Refused != "" || len(rep.Problems) != 0 || rep.Made != 1-i {
			t.Fatalf("run %d after the domain changed: %+v %v", i+1, rep, err)
		}
	}
	if again := directoryOf(t, remote, domID); !reflect.DeepEqual(again, first) {
		t.Fatal("the old domain's mailboxes changed")
	}
	second := directoryOf(t, remote, dom2ID)
	if len(second) != 1 || extOf(second["sam.gray@"+dom2]) != markFor(t, e, sam.ID) {
		t.Fatalf("the new domain: %v", second)
	}
}

// TestMailReconcileKeepsAWeek (review SHOULD 8): with retention 0, a
// mailbox the reconcile finds gone (its person deleted, the keeping not
// recorded) is locked at once and kept at least seven days, not deleted
// within the hour.
func TestMailReconcileKeepsAWeek(t *testing.T) {
	e, admin, remote, _, dom, domID := reconcileEnv(t)
	ctx := context.Background()
	tia := newPerson(e, "tia", "Tia Rook", "")
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", reconcileOn(map[string]any{"enabled": true, "domain": dom, "pattern": "first.last", "quotaMb": 100, "retentionDays": 0})), 200)
	runReconcile(t, e)
	if _, err := e.app.Pool.Exec(ctx, "DELETE FROM mail_provisioned WHERE user_id = $1", tia.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Users.Delete(ctx, audit.Actor{Name: "test"}, tia.ID); err != nil {
		t.Fatal(err)
	}
	if rep := runReconcile(t, e); rep.Kept != 1 {
		t.Fatalf("the gone mailbox: %+v", rep)
	}
	if err := e.app.MailProv.Retained(ctx); err != nil {
		t.Fatal(err)
	}
	var week, locked bool
	if err := e.app.Pool.QueryRow(ctx, "SELECT delete_at > now() + interval '6 days 23 hours', locked FROM mail_provisioned WHERE address = $1", "tia.rook@"+dom).Scan(&week, &locked); err != nil || !week || !locked {
		t.Fatalf("kept a week %v, locked %v, %v", week, locked, err)
	}
	if _, ok := directoryOf(t, remote, domID)["tia.rook@"+dom]; !ok {
		t.Fatal("the mailbox was deleted at once")
	}
}

// TestMailProvisionBesideReconcile (review SHOULD 6): an arrival's
// mailbox waits for a reconcile that is running (both would make the
// person's mailbox: two of them), and only a taken address moves on to
// the next one: any other refusal is one try, not twenty addresses.
func TestMailProvisionBesideReconcile(t *testing.T) {
	e, admin, remote, proxy, dom, domID := reconcileEnv(t)
	ctx := context.Background()
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", map[string]any{"enabled": true, "domain": dom, "pattern": "first.last", "quotaMb": 100, "retentionDays": 30}), 200)
	uma := newPerson(e, "uma", "Uma Stark", "")
	conn, err := e.app.Pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	// The lock a reconcile holds for its run (mailprov reconcileLock).
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", int64(0x6d61696c7265636f)); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- e.app.MailProv.Provision(ctx, uma.ID) }()
	time.Sleep(1500 * time.Millisecond)
	_, early := directoryOf(t, remote, domID)["uma.stark@"+dom]
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_unlock($1)", int64(0x6d61696c7265636f)); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if early {
		t.Fatal("the arrival's mailbox was made while a reconcile held the lock")
	}
	if a, ok := directoryOf(t, remote, domID)["uma.stark@"+dom]; !ok || extOf(a) != markFor(t, e, uma.ID) {
		t.Fatalf("after the lock: %+v", a)
	}

	vic := newPerson(e, "vic", "Vic Lowe", "")
	proxy.refuseCreate.Store(true)
	err = e.app.MailProv.Provision(ctx, vic.ID)
	proxy.refuseCreate.Store(false)
	var se *mailprov.SetError
	if !errors.As(err, &se) || se.Type != "invalidProperties" || proxy.creates.Load() != 1 {
		t.Fatalf("a refusal that is not a taken address: %v after %d tries", err, proxy.creates.Load())
	}
}

// A new member whose email is a mailbox already on the domain is linked to
// it, and no second one is made for them.
func TestMailProvisionFindsTheirMailbox(t *testing.T) {
	e, admin, remote, _, dom, domID := reconcileEnv(t)
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", reconcileOn(map[string]any{"enabled": true, "domain": dom, "pattern": "first.last", "quotaMb": 100, "retentionDays": 30})), 200)
	must(t, admin.do("POST", "/api/v1/admin/mail/domains/"+domID+"/mailboxes", map[string]any{"name": "kim", "fullName": "K", "password": "kim-own-password-1", "quotaMb": 0}), 201)
	kim := newPerson(e, "kim", "Kim Ash", "kim@"+dom)
	reconcileQueued(t, e)
	if err := e.app.MailProv.Provision(context.Background(), kim.ID); err != nil {
		t.Fatal(err)
	}
	if dir := directoryOf(t, remote, domID); len(dir) != 1 {
		t.Fatalf("a second mailbox was made: %v", dir)
	}
	if n := reconcileQueued(t, e); n != 1 {
		t.Fatalf("%d reconciles asked for", n)
	}
	// The one made is the administrator's.
	if rep := runReconcile(t, e); rep.Linked != 1 || rep.Made != 1 {
		t.Fatalf("the reconcile: %+v", rep)
	}
	if a := directoryOf(t, remote, domID)["kim@"+dom]; extOf(a) != markFor(t, e, kim.ID) {
		t.Fatalf("kim's mailbox: %+v", a)
	}
}

// TestMailRenameAudited (review SHOULD 10): a rename the mail server
// made is in the audit log even when Hearth's records then fail to
// follow it.
func TestMailRenameAudited(t *testing.T) {
	e, admin, _, _, dom, domID := reconcileEnv(t)
	ctx := context.Background()
	newPerson(e, "wes", "Wes Hall", "")
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", reconcileOn(map[string]any{"enabled": true, "domain": dom, "pattern": "first.last", "quotaMb": 100, "retentionDays": 30})), 200)
	runReconcile(t, e)
	box := findBy(must(t, admin.do("GET", "/api/v1/admin/mail/domains/"+domID+"/contents", nil), 200).body["mailboxes"], "address", "wes.hall@"+dom)
	// A row already holds the new address: Hearth's records cannot
	// follow (mail_provisioned.address is unique).
	if _, err := e.app.Pool.Exec(ctx, "INSERT INTO mail_provisioned (user_id, address, remote_id, delete_at) VALUES (NULL, $1, 'elsewhere', now() + interval '30 days')", "wes.new@"+dom); err != nil {
		t.Fatal(err)
	}
	r := admin.do("PUT", "/api/v1/admin/mail/mailboxes/"+box["id"].(string)+"/address", map[string]string{"name": "wes.new"})
	t.Logf("rename whose records cannot follow: HTTP %d %s", r.status, r.raw)
	var n int
	if err := e.app.Pool.QueryRow(ctx, "SELECT count(*) FROM audit_log WHERE action = $1 AND details->>'op' = 'mailbox.rename' AND target_name = $2",
		audit.MailAdminChanged, "wes.new@"+dom).Scan(&n); err != nil || n != 1 {
		t.Fatalf("%d audit rows for the rename, %v", n, err)
	}
}

// TestMailAliasKeepsQuotaFree (review NOTE 13): saving a member's
// mailbox with only an alias changed does not pin the quota it showed as
// the person's own: the settings' new quota still reaches it.
func TestMailAliasKeepsQuotaFree(t *testing.T) {
	e, admin, remote, _, dom, domID := reconcileEnv(t)
	ctx := context.Background()
	xia := newPerson(e, "xia", "Xia Moor", "")
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", reconcileOn(map[string]any{"enabled": true, "domain": dom, "pattern": "first.last", "quotaMb": 100, "retentionDays": 30})), 200)
	runReconcile(t, e)
	// New settings the reconcile has not reached yet: the page still
	// shows 100 MB for her.
	if _, err := e.app.Pool.Exec(ctx, "UPDATE mail_provisioning SET quota_mb = 200"); err != nil {
		t.Fatal(err)
	}
	id := directoryOf(t, remote, domID)["xia.moor@"+dom].ID
	must(t, admin.do("PUT", "/api/v1/admin/mail/mailboxes/"+id, map[string]any{"fullName": "Xia Moor", "quotaMb": 100, "aliases": []string{"xm@" + dom}}), 204)
	var own *int32
	if err := e.app.Pool.QueryRow(ctx, "SELECT quota_mb FROM mail_provisioned WHERE user_id = $1", xia.ID).Scan(&own); err != nil || own != nil {
		t.Fatalf("an alias pinned the quota: %v %v", own, err)
	}
	runReconcile(t, e)
	if got := directoryOf(t, remote, domID)["xia.moor@"+dom].QuotaMB(); got != 200 {
		t.Fatalf("Xia has %d MB, not the settings' 200", got)
	}
}

// TestMailEmailChangeAsksReconcile (review NOTE 14): a person's own
// confirmed address change asks for a reconcile, as an admin's does (the
// address may link a mailbox).
func TestMailEmailChangeAsksReconcile(t *testing.T) {
	e, admin, _, _, dom, _ := reconcileEnv(t)
	mail := &codeMail{}
	e.app.Auth.SetGuestMailer(mail)
	newPerson(e, "yan", "Yan Shaw", "yan@elsewhere.example")
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", reconcileOn(map[string]any{"enabled": true, "domain": dom, "pattern": "first.last", "quotaMb": 100, "retentionDays": 30})), 200)
	c := e.client()
	must(t, c.signin("yan", pw), 200)
	must(t, c.do("PATCH", "/api/v1/me/profile", map[string]string{"displayName": "Yan Shaw", "email": "yan@" + dom}), 200)
	reconcileQueued(t, e)
	must(t, c.do("POST", "/api/v1/me/email/confirm", map[string]string{"code": mail.last(t)}), 200)
	if n := reconcileQueued(t, e); n != 1 {
		t.Fatalf("a confirmed address asked for %d reconciles", n)
	}
}

// refusingCreate answers an x:Account/set that creates accounts with
// every creation refused as invalidProperties (a property the server
// will not take: the same refusal for every address).
func refusingCreate(body []byte) ([]byte, bool) {
	if !bytes.Contains(body, []byte(`"x:Account/set"`)) || !bytes.Contains(body, []byte(`"create"`)) {
		return nil, false
	}
	var req struct {
		MethodCalls [][]json.RawMessage `json:"methodCalls"`
	}
	if json.Unmarshal(body, &req) != nil || len(req.MethodCalls) != 1 {
		return nil, false
	}
	var args struct {
		Create map[string]json.RawMessage `json:"create"`
	}
	var callID string
	_ = json.Unmarshal(req.MethodCalls[0][1], &args)
	_ = json.Unmarshal(req.MethodCalls[0][2], &callID)
	if len(args.Create) == 0 {
		return nil, false
	}
	refused := map[string]any{}
	for id := range args.Create {
		refused[id] = map[string]string{"type": "invalidProperties", "description": "refused by the test"}
	}
	out, _ := json.Marshal(map[string]any{"methodResponses": []any{[]any{"x:Account/set", map[string]any{"notCreated": refused}, callID}}, "sessionState": "x"})
	return out, true
}

// TestMailReconcileOffAtDeploy (review BLOCKER 1, the live site's
// state): new members' mailboxes on, Hearth Mail connected, the
// reconcile's switch off, as every Hearth that had provisioning on is
// after the deploy. With the job runner running as in production, the
// mail server is asked nothing of the reconcile's: not at start, not
// after a person is renamed, not after the settings are saved (only the
// domain check main already makes), not at the nightly job's tick. No
// run is queued and no report is written.
func TestMailReconcileOffAtDeploy(t *testing.T) {
	e, admin, _, proxy, dom, _ := reconcileEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	newPerson(e, "amy", "Amy Bell", "")
	settings := map[string]any{"enabled": true, "domain": dom, "pattern": "first.last", "quotaMb": 100, "retentionDays": 30}
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", settings), 200)
	// The alarm asks the mail server how it is, every minute.
	must(t, admin.do("PUT", "/api/v1/admin/mail/alarm", map[string]bool{"enabled": false}), 204)
	proxy.takeAsked()
	stopped := make(chan struct{})
	go func() { _ = e.app.Jobs.Run(ctx); close(stopped) }()
	defer func() { cancel(); <-stopped }()
	// settle waits out a change's delay, then fails on anything the mail
	// server was asked that the step allows not, and on a waiting run.
	settle := func(step string, allowed func(string) bool) {
		t.Helper()
		time.Sleep(4 * time.Second) // longer than a change's delay (3 s)
		asked := proxy.takeAsked()
		t.Logf("%s: %d requests to the mail server %v", step, len(asked), asked)
		for _, a := range asked {
			if !allowed(a) {
				t.Fatalf("%s: the mail server was asked %q", step, a)
			}
		}
		var waiting int
		if err := e.app.Pool.QueryRow(context.Background(), "SELECT count(*) FROM jobs WHERE kind = 'mail.reconcile' AND key = 'change'").Scan(&waiting); err != nil || waiting != 0 {
			t.Fatalf("%s: %d reconciles asked for, %v", step, waiting, err)
		}
	}
	nothing := func(string) bool { return false }
	settle("start", nothing)
	e.setProfile("amy", "Amy Webb", "")
	settle("a rename", nothing)
	settings["quotaMb"] = 200
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", settings), 200)
	// The save checks the domain is hosted, as on main: the session and
	// x:Domain/query, nothing of the accounts.
	settle("a settings save", func(a string) bool { return !strings.Contains(a, "x:Account") && !strings.Contains(a, "x:AppPassword") })
	// The nightly run's tick, made due now.
	if ok, err := e.app.Jobs.RunNow(context.Background(), "mail.reconcile", jobs.RecurringKey); err != nil || !ok {
		t.Fatalf("no nightly job waiting: %v %v", ok, err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		var ran int
		if err := e.app.Pool.QueryRow(context.Background(), "SELECT count(*) FROM jobs WHERE kind = 'mail.reconcile' AND state IN ('done', 'failed')").Scan(&ran); err != nil {
			t.Fatal(err)
		}
		if ran > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the nightly job did not run")
		}
		time.Sleep(200 * time.Millisecond)
	}
	settle("the nightly tick", nothing)
	var reports int
	if err := e.app.Pool.QueryRow(context.Background(), "SELECT count(*) FROM mail_reconcile").Scan(&reports); err != nil || reports != 0 {
		t.Fatalf("%d reconcile reports, %v", reports, err)
	}
}

// TestMailReconcileSharedNative (re-review SHOULD 2): a native mailbox
// address that two people have (Hearth allows it: native is unique per
// person only), also when one of them is a guest, and an email that is a
// guest's native address, link nobody. Each address is one problem, and
// no mailbox is made for those people beside it.
func TestMailReconcileSharedNative(t *testing.T) {
	e, admin, remote, _, dom, domID := reconcileEnv(t)
	ctx := context.Background()
	base := "/api/v1/admin/mail/domains/" + domID
	for _, name := range []string{"twin", "front", "hall"} {
		must(t, admin.do("POST", base+"/mailboxes", map[string]any{"name": name, "fullName": name, "password": name + "-own-password-1", "quotaMb": 0}), 201)
	}
	ann := newPerson(e, "ann", "Ann Dale", "")
	ben := newPerson(e, "ben", "Ben Dale", "")
	cal := newPerson(e, "cal", "Cal Rees", "front@"+dom)
	eve := newPerson(e, "eve", "Eve Hart", "")
	gia := e.user("gia", false, users.KindGuest)
	gil := e.user("gil", false, users.KindGuest)
	// Native mailboxes as an admin's `hearth mail native set` leaves them.
	native := func(userID int64, address string) {
		t.Helper()
		if _, err := e.app.Pool.Exec(ctx, `INSERT INTO mail_accounts (user_id, kind, auth, server, username, secret, native)
			VALUES ($1, 'jmap', 'password', 'mail.test', $2, '\x00', true)`, userID, address); err != nil {
			t.Fatal(err)
		}
	}
	native(ann.ID, "twin@"+dom)
	native(ben.ID, "twin@"+dom)
	native(gia.ID, "front@"+dom)
	native(gil.ID, "hall@"+dom)
	native(eve.ID, "hall@"+dom)
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", reconcileOn(map[string]any{"enabled": true, "domain": dom, "pattern": "first.last", "quotaMb": 100, "retentionDays": 30})), 200)

	rep := runReconcile(t, e)
	want := []string{"ambiguous front@" + dom, "ambiguous hall@" + dom, "ambiguous twin@" + dom}
	if got := problemsOf(rep); !reflect.DeepEqual(got, want) || rep.Linked != 0 {
		t.Fatalf("problems %v, linked %d", got, rep.Linked)
	}
	dir := directoryOf(t, remote, domID)
	for _, name := range []string{"twin", "front", "hall"} {
		if a := dir[name+"@"+dom]; extOf(a) != "" {
			t.Fatalf("%s@ was linked: %q", name, extOf(a))
		}
	}
	// Cal (whose email is the guest's mailbox) gets none made beside it.
	if _, ok := dir["cal.rees@"+dom]; ok {
		t.Fatalf("a mailbox was made for %s beside the address in doubt", cal.Username)
	}
	var rows int
	if err := e.app.Pool.QueryRow(ctx, "SELECT count(*) FROM mail_provisioned WHERE user_id = ANY($1)", []int64{ann.ID, ben.ID, cal.ID, eve.ID}).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("%d rows for the people in doubt, %v", rows, err)
	}
}

// TestMailProvisionOldMarkFirst (re-review SHOULD 4): an arrival's job
// retried across the deploy, whose first try made the account with the
// old mark ("hearth:<id>") and stopped before recording it, makes no
// second mailbox: it stops with the reason, and the account stays as it
// is for the reconcile to report.
func TestMailProvisionOldMarkFirst(t *testing.T) {
	e, admin, remote, _, dom, domID := reconcileEnv(t)
	ctx := context.Background()
	must(t, admin.do("PUT", "/api/v1/admin/mail/provisioning", map[string]any{"enabled": true, "domain": dom, "pattern": "first.last", "quotaMb": 100, "retentionDays": 30}), 200)
	ken := newPerson(e, "ken", "Ken Lowe", "")
	if _, err := remote.Create(ctx, mailprov.Account{Name: "ken.lowe", DomainID: domID, Password: "Aa1!ken-long-password", QuotaBytes: 100 << 20,
		ExternalID: oldMark(ken.ID), Description: "Ken Lowe"}); err != nil {
		t.Fatal(err)
	}
	err := e.app.MailProv.Provision(ctx, ken.ID)
	t.Logf("the retried arrival: %v", err)
	dir := directoryOf(t, remote, domID)
	if len(dir) != 1 || extOf(dir["ken.lowe@"+dom]) != oldMark(ken.ID) {
		t.Fatalf("the directory after the retry: %v", dir)
	}
	if err == nil || !strings.Contains(err.Error(), "old mark") {
		t.Fatalf("the job did not stop with the reason: %v", err)
	}
}
