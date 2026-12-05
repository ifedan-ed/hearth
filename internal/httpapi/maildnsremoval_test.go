package httpapi_test

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"net"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/mailprov"
	"hearth/internal/testenv"
)

// dnsStandIn is the throwaway DNS server beside a Hearth Mail test server
// (scripts/mailtest/dns.sh): where the mail server sends its updates, where
// the test asks, its key, its zones and its container.
type dnsStandIn struct {
	server, query, keyName, key, container string
	zones                                  []string
}

// standIn reads the mail server's and the stand-in's settings
// (testenv.Mail): skipped without them, but failed on a Hearth Mail
// server, beside which scripts/mail-server.sh always starts the stand-in
// (a skip there would look like a pass).
func standIn(t *testing.T) (url, tok string, ns dnsStandIn) {
	v := testenv.Mail(t, "MAIL_TEST_JMAP_URL", "MAIL_TEST_ADMIN_TOKEN", "MAIL_TEST_DNS_SERVER", "MAIL_TEST_DNS_QUERY",
		"MAIL_TEST_DNS_KEY_NAME", "MAIL_TEST_DNS_KEY", "MAIL_TEST_DNS_CONTAINER", "MAIL_TEST_DNS_ZONES")
	ns = dnsStandIn{v[2], v[3], v[4], v[5], v[6], strings.Fields(v[7])}
	if len(ns.zones) < 2 {
		t.Fatalf("the stand-in has too few zones: %v", ns.zones)
	}
	return v[0], v[1], ns
}

// resolver asks the stand-in, over TCP.
func (ns dnsStandIn) resolver() *net.Resolver {
	return &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", ns.query)
	}}
}

// notFound is an answer of no such records.
func notFound(t *testing.T, what string, err error) {
	t.Helper()
	var dnsErr *net.DNSError
	if err != nil && !(errors.As(err, &dnsErr) && dnsErr.IsNotFound) {
		t.Fatalf("asking the stand-in for %s: %v", what, err)
	}
}

// mx is the zone's MX records as the stand-in answers them now.
func (ns dnsStandIn) mx(t *testing.T, zone string) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got, err := ns.resolver().LookupMX(ctx, zone+".")
	notFound(t, zone+" MX", err)
	out := []string{}
	for _, m := range got {
		out = append(out, m.Host)
	}
	return out
}

// txt is a name's TXT values as the stand-in answers them now.
func (ns dnsStandIn) txt(t *testing.T, name string) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got, err := ns.resolver().LookupTXT(ctx, name+".")
	notFound(t, name+" TXT", err)
	return got
}

// change edits a zone as someone at the provider would: nsupdate in the
// stand-in's container, with its key. lines are nsupdate's update lines.
func (ns dnsStandIn) change(t *testing.T, zone string, lines ...string) {
	t.Helper()
	script := "server 127.0.0.1\nzone " + zone + "\n" + strings.Join(lines, "\n") + "\nsend\n"
	cmd := exec.Command("docker", "exec", "-i", ns.container, "nsupdate", "-y", "hmac-sha256:"+ns.keyName+":"+ns.key)
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("nsupdate: %v %s", err, out)
	}
}

// waitDNS asks until ok, up to a minute (the mail server's task manager
// runs a publish or a removal shortly after it is queued).
func waitDNS(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(300 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("waited a minute for %s", what)
}

// TestMailAdminDNSRemoval: what happens to the DNS records Hearth Mail
// published for a domain, against the server and a real DNS server
// standing in for a provider (BIND, TSIG updates; scripts/mailtest/dns.sh).
// Published records are listed with the domain; switching it to manual
// keeps them in the zone and on the list (mail keeps flowing), and
// removing it then would leave them; removing it with automatic DNS takes
// them out of the zone, but not a value of someone else at the same name
// or a record changed since. The removal goes ahead only as confirmed: a
// direct call without the confirmation, or with one for an earlier state,
// is refused with the records as they are. A removal waiting on a provider
// that cannot be reached shows why, and holds its provider account. A
// removal the provider refuses ends failed with the records it left and
// the reason in one line; it can be run again or put away, its records
// left in the zone. Everything is audited with the records, never the key.
func TestMailAdminDNSRemoval(t *testing.T) {
	url, tok, ns := standIn(t)
	e := newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20, OAuthClients: map[string]string{}, ProvisionURL: url, ProvisionToken: tok}
	})
	ctx := context.Background()
	e.user("boss", true, "")
	e.user("pat", false, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	pat := e.client()
	must(t, pat.signin("pat", pw), 200)
	remote := mailprov.NewClient(url, tok, nil)

	// The stand-in as a provider account. Hearth connects token providers
	// only, so it is made on the server directly; to Hearth it is one more
	// account a domain can publish through.
	tsigKey := func(secret string) map[string]any { return map[string]any{"@type": "Value", "secret": secret} }
	account := func(description string) string {
		t.Helper()
		var made struct {
			Created    map[string]struct{ ID string } `json:"created"`
			NotCreated map[string]any                 `json:"notCreated"`
		}
		if err := remote.Call(ctx, "x:DnsServer/set", map[string]any{"create": map[string]any{"s": map[string]any{
			"@type": "Tsig", "description": description, "host": ns.server, "port": 53, "protocol": "tcp",
			"keyName": ns.keyName, "key": tsigKey(ns.key), "tsigAlgorithm": "hmac-sha256"}}}, &made); err != nil || made.Created["s"].ID == "" {
			t.Fatalf("the stand-in's account: %v %v", err, made.NotCreated)
		}
		id := made.Created["s"].ID
		t.Cleanup(func() { _ = remote.Call(ctx, "x:DnsServer/set", map[string]any{"destroy": []string{id}}, nil) })
		return id
	}
	provID := account("Stand-in")
	setProvider := func(change map[string]any) {
		t.Helper()
		if err := remote.Call(ctx, "x:DnsServer/set", map[string]any{"update": map[string]any{provID: change}}, nil); err != nil {
			t.Fatalf("the stand-in's account: %v", err)
		}
	}

	type records struct {
		Records           []map[string]string `json:"records"`
		Published         []map[string]string `json:"published"`
		RemovedWithDomain bool                `json:"removedWithDomain"`
		TracksPublished   bool                `json:"tracksPublished"`
		Confirm           string              `json:"confirm"`
	}
	recordsOf := func(id string) records {
		t.Helper()
		var r records
		if err := json.Unmarshal(must(t, admin.do("GET", "/api/v1/admin/mail/domains/"+id+"/records", nil), 200).raw, &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	removals := func() []any {
		return must(t, admin.do("GET", "/api/v1/admin/mail/domains", nil), 200).body["dnsRemovals"].([]any)
	}
	removalOf := func(domain string) map[string]any { return findBy(removals(), "domain", domain) }
	publishState := func(id string) any {
		return findBy(must(t, admin.do("GET", "/api/v1/admin/mail/domains", nil), 200).body["domains"], "id", id)["publish"]
	}
	remove := func(id, confirm string) resp {
		return admin.do("DELETE", "/api/v1/admin/mail/domains/"+id+"?confirm="+confirm, nil)
	}
	// A domain of the zone's name, published through the stand-in: the
	// list names its MX record once the zone has it. Also what the
	// question would have said before the publish (nothing published).
	publish := func(zone string) (id string, r records, before string) {
		t.Helper()
		id = must(t, admin.do("POST", "/api/v1/admin/mail/domains", map[string]string{"name": zone}), 201).body["id"].(string)
		t.Cleanup(func() {
			_ = remote.Call(ctx, "x:Domain/set", map[string]any{"update": map[string]any{id: map[string]any{"dnsManagement": map[string]any{"@type": "Manual"}}}}, nil)
			wipeDomain(t, remote, id)
		})
		r = recordsOf(id)
		// A Hearth Mail build before dns-publish (the default test image
		// may be one) keeps no list: there is nothing of this to test. The
		// server says so itself; the image's name is not guessed from.
		if !r.TracksPublished {
			t.Skip("this mail server keeps no list of the records it published (Hearth Mail before dns-publish)")
		}
		if len(r.Published) != 0 || r.RemovedWithDomain || r.Confirm == "" {
			t.Fatalf("before any publish: %+v", r)
		}
		before = r.Confirm
		must(t, admin.do("PUT", "/api/v1/admin/mail/domains/"+id+"/dns", map[string]string{"provider": provID}), 204)
		waitDNS(t, zone+" published", func() bool {
			r = recordsOf(id)
			return slices.ContainsFunc(r.Published, func(p map[string]string) bool { return p["type"] == "MX" && p["name"] == zone }) &&
				len(ns.mx(t, zone)) > 0 && publishState(id) == "published"
		})
		if !r.RemovedWithDomain {
			t.Fatalf("automatic with records, yet not removed with the domain: %+v", r)
		}
		return id, r, before
	}

	// 1. Someone else's value at the domain's own name, before the
	// server publishes there.
	zone := ns.zones[0]
	ns.change(t, zone, "update add "+zone+". 60 TXT \"site-verification=someone-else\"")
	id, before, stale := publish(zone)
	t.Logf("%s: %d records published", zone, len(before.Published))
	if !slices.Contains(ns.txt(t, zone), "site-verification=someone-else") {
		t.Fatalf("the publish dropped someone else's value: %v", ns.txt(t, zone))
	}

	// 2. Not removed as it was not shown: no confirmation, or one from
	// before the publish (the question then said nothing would go). The
	// refusal carries the records as they are now.
	for name, confirm := range map[string]string{"none": "", "stale": stale} {
		r := must(t, remove(id, confirm), 409)
		details, _ := r.body["details"].(map[string]any)
		if r.code() != "mail_dns_records_changed" || details["removedWithDomain"] != true || details["confirm"] == stale || details["confirm"] == "" {
			t.Fatalf("%s confirmation: %s", name, r.raw)
		}
	}
	if len(ns.mx(t, zone)) == 0 || removalOf(zone) != nil {
		t.Fatal("a refused removal touched the zone")
	}
	// A confirmation names the provider account too: the same records,
	// moved to another account (the same stand-in under another name),
	// would be removed through that one; the old confirmation is refused.
	other := account("Stand-in two")
	underFirst := recordsOf(id).Confirm
	setDNS := func(provider string) {
		t.Helper()
		must(t, admin.do("PUT", "/api/v1/admin/mail/domains/"+id+"/dns", map[string]string{"provider": provider}), 204)
		waitDNS(t, zone+" published through "+provider, func() bool { return publishState(id) == "published" })
	}
	setDNS(other)
	if r := must(t, remove(id, underFirst), 409); r.code() != "mail_dns_records_changed" {
		t.Fatalf("a confirmation made under another account: %s", r.raw)
	}
	setDNS(provID)

	// 3. Manual: the records stay in the zone and on the list, now the
	// admin's (the DKIM task may have added its key's record since: it
	// publishes on its own); a removal now would leave them.
	must(t, admin.do("PUT", "/api/v1/admin/mail/domains/"+id+"/dns", map[string]string{"provider": ""}), 204)
	manual := recordsOf(id)
	if manual.RemovedWithDomain || !holds(manual.Published, before.Published) || manual.Confirm == before.Confirm {
		t.Fatalf("manual: %+v", manual)
	}
	if len(ns.mx(t, zone)) == 0 {
		t.Fatal("switching to manual took the MX record out of the zone")
	}
	// Removed so, as confirmed: everything stays in the zone, no removal
	// is queued, and the audit log names what was left.
	must(t, remove(id, manual.Confirm), 204)
	if len(ns.mx(t, zone)) == 0 || removalOf(zone) != nil {
		t.Fatal("a domain removed under manual DNS had its records removed, or a removal queued")
	}
	time.Sleep(2 * time.Second)
	if len(ns.mx(t, zone)) == 0 || removalOf(zone) != nil {
		t.Fatal("two seconds after a removal under manual DNS: records gone, or a removal queued")
	}

	// 4. The domain again, automatic; someone changes the DMARC record at
	// the provider; removed as confirmed: the server's records leave the
	// zone, the changed record and someone else's value stay.
	id, _, _ = publish(zone)
	ns.change(t, zone, "update delete _dmarc."+zone+". TXT", "update add _dmarc."+zone+". 60 TXT \"v=DMARC1; p=none\"")
	auto := recordsOf(id)
	if !auto.RemovedWithDomain {
		t.Fatalf("automatic again: %+v", auto)
	}
	must(t, remove(id, auto.Confirm), 204)
	waitDNS(t, zone+" taken out of the zone", func() bool { return len(ns.mx(t, zone)) == 0 && removalOf(zone) == nil })
	if got := ns.txt(t, zone); !slices.Equal(got, []string{"site-verification=someone-else"}) {
		t.Fatalf("%s TXT after the removal: %v", zone, got)
	}
	if got := ns.txt(t, "_dmarc."+zone); !slices.Equal(got, []string{"v=DMARC1; p=none"}) {
		t.Fatalf("the changed DMARC record after the removal: %v", got)
	}

	// 5. The provider cannot be reached: the removal waits, says why, and
	// holds its account.
	zone = ns.zones[1]
	id, _, _ = publish(zone)
	setProvider(map[string]any{"port": 5399})
	must(t, remove(id, recordsOf(id).Confirm), 204)
	var waiting map[string]any
	waitDNS(t, zone+"'s removal to wait", func() bool {
		waiting = removalOf(zone)
		return waiting != nil && waiting["state"] == "pending" && waiting["reason"] != nil
	})
	if !strings.HasPrefix(waiting["reason"].(string), "The DNS provider could not be reached") {
		t.Fatalf("waiting: %v", waiting)
	}
	if r := must(t, admin.do("DELETE", "/api/v1/admin/mail/dns-providers/"+provID, nil), 409); r.code() != "mail_dns_removing" {
		t.Fatalf("an account a removal waits on: %s", r.raw)
	}
	// A waiting removal is neither run again nor put away here.
	must(t, admin.do("POST", "/api/v1/admin/mail/dns-removals/"+waiting["id"].(string)+"/retry", nil), 409)
	must(t, admin.do("DELETE", "/api/v1/admin/mail/dns-removals/"+waiting["id"].(string), nil), 409)
	if err := remote.Call(ctx, "x:Task/set", map[string]any{"destroy": []string{waiting["id"].(string)}}, nil); err != nil {
		t.Fatal(err)
	}
	setProvider(map[string]any{"port": 53})

	// 6. A removal the provider refuses (a wrong key, final at once) ends
	// failed with what it left and why. BIND's answer to a wrong key is
	// read by the mail server's DNS library as a protocol error, so the
	// sentence is "refused the change", not "refused the credentials"
	// (docs/todo.md); both are final.
	id, before, _ = publish(zone)
	wrong := make([]byte, 32)
	_, _ = rand.Read(wrong)
	setProvider(map[string]any{"key": tsigKey(base64.StdEncoding.EncodeToString(wrong))})
	must(t, remove(id, recordsOf(id).Confirm), 204)
	var failed map[string]any
	waitDNS(t, zone+"'s removal to fail", func() bool {
		failed = removalOf(zone)
		return failed != nil && failed["state"] == "failed"
	})
	var left []map[string]string
	if raw, err := json.Marshal(failed["left"]); err != nil || json.Unmarshal(raw, &left) != nil {
		t.Fatalf("left: %v", failed["left"])
	}
	if !holds(left, before.Published) || !strings.HasPrefix(failed["reason"].(string), "The DNS provider refused") ||
		strings.Contains(failed["reason"].(string), "\n") || strings.Contains(failed["reason"].(string), zone+"/") {
		t.Fatalf("failed: %v (published %d)", failed, len(before.Published))
	}
	if len(ns.mx(t, zone)) == 0 {
		t.Fatal("the zone lost its MX record though the removal failed")
	}
	removalID := failed["id"].(string)
	// Someone who is not an admin does neither.
	must(t, pat.do("POST", "/api/v1/admin/mail/dns-removals/"+removalID+"/retry", nil), 403)
	must(t, pat.do("DELETE", "/api/v1/admin/mail/dns-removals/"+removalID, nil), 403)
	// The key fixed, run again: the records go.
	setProvider(map[string]any{"key": tsigKey(ns.key)})
	must(t, admin.do("POST", "/api/v1/admin/mail/dns-removals/"+removalID+"/retry", nil), 204)
	waitDNS(t, zone+" taken out after the retry", func() bool { return len(ns.mx(t, zone)) == 0 && removalOf(zone) == nil })
	must(t, admin.do("POST", "/api/v1/admin/mail/dns-removals/"+removalID+"/retry", nil), 404)

	// 7. Failed again, put away: the records stay in the zone and the list
	// no longer shows the removal.
	id, _, _ = publish(zone)
	setProvider(map[string]any{"key": tsigKey(base64.StdEncoding.EncodeToString(wrong))})
	must(t, remove(id, recordsOf(id).Confirm), 204)
	waitDNS(t, zone+"'s second removal to fail", func() bool {
		failed = removalOf(zone)
		return failed != nil && failed["state"] == "failed"
	})
	removalID = failed["id"].(string)
	must(t, admin.do("DELETE", "/api/v1/admin/mail/dns-removals/"+removalID, nil), 204)
	if removalOf(zone) != nil || len(ns.mx(t, zone)) == 0 {
		t.Fatal("put away: still listed, or its records were removed")
	}
	must(t, admin.do("DELETE", "/api/v1/admin/mail/dns-removals/"+removalID, nil), 404)
	setProvider(map[string]any{"key": tsigKey(ns.key)})

	// Audited: each removal with what it did to the records (removed with
	// the account, or left), the retry and the put-away with the records
	// and the reason; the key in none of it.
	rows, err := e.app.Pool.Query(ctx, `SELECT details FROM audit_log WHERE action = $1 AND details->>'op' IN
		('domain.remove','dns.removal.retry','dns.removal.dismiss') ORDER BY id`, audit.MailAdminChanged)
	if err != nil {
		t.Fatal(err)
	}
	var ops []string
	for rows.Next() {
		var raw []byte
		var d map[string]any
		if err := rows.Scan(&raw); err != nil || json.Unmarshal(raw, &d) != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), ns.key) || strings.Contains(string(raw), base64.StdEncoding.EncodeToString(wrong)) {
			t.Fatalf("a key in the audit log: %s", raw)
		}
		switch d["op"] {
		case "domain.remove":
			// The first went under manual DNS: left, through no account.
			if len(ops) == 0 {
				if d["dns"] != "left" || d["provider"] != nil || len(d["records"].([]any)) == 0 {
					t.Fatalf("domain.remove under manual DNS: %s", raw)
				}
			} else if d["dns"] != "removed" || d["provider"] != provID || len(d["records"].([]any)) == 0 {
				t.Fatalf("domain.remove: %s", raw)
			}
		case "dns.removal.retry", "dns.removal.dismiss":
			if d["reason"] == "" || d["reason"] == nil {
				t.Fatalf("%v: %s", d["op"], raw)
			}
			if d["op"] == "dns.removal.dismiss" && len(d["left"].([]any)) == 0 {
				t.Fatalf("dismiss: %s", raw)
			}
		}
		ops = append(ops, d["op"].(string))
	}
	if want := []string{"domain.remove", "domain.remove", "domain.remove", "domain.remove", "dns.removal.retry", "domain.remove", "dns.removal.dismiss"}; !slices.Equal(ops, want) {
		t.Fatalf("audited: %v", ops)
	}
}

// TestMailAdminDNSRemovalAccess: the removal's changes are an admin's with
// a fresh confirmation only. A group's admin is no admin here, and an old
// confirmation asks for the password again before anything reaches the
// mail server (none is needed for that).
func TestMailAdminDNSRemovalAccess(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.Sessions.Confirm = time.Second })
	ctx := context.Background()
	e.user("boss", true, "")
	lead := e.user("lead", false, "")
	group := groupID(t, e, "Ops")
	if err := e.app.Users.SetGroups(ctx, audit.Actor{Name: "test"}, lead.ID, []int64{group}); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Users.SetGroupAdmin(ctx, audit.Actor{Name: "test"}, group, lead.ID, true); err != nil {
		t.Fatal(err)
	}
	admin, groupAdmin := e.client(), e.client()
	must(t, admin.signin("boss", pw), 200)
	must(t, groupAdmin.signin("lead", pw), 200)
	changes := [][2]string{
		{"DELETE", "/api/v1/admin/mail/domains/d1?confirm=x"},
		{"POST", "/api/v1/admin/mail/dns-removals/t1/retry"},
		{"DELETE", "/api/v1/admin/mail/dns-removals/t1"},
		{"DELETE", "/api/v1/admin/mail/dns-providers/p1"},
	}
	for _, c := range changes {
		must(t, groupAdmin.do(c[0], c[1], nil), 403)
	}
	must(t, groupAdmin.do("GET", "/api/v1/admin/mail/domains/d1/records", nil), 403)
	time.Sleep(1100 * time.Millisecond)
	for _, c := range changes {
		if r := must(t, admin.do(c[0], c[1], nil), 403); r.code() != "confirm_required" {
			t.Fatalf("%s %s with an old confirmation: %s", c[0], c[1], r.raw)
		}
	}
}

// holds is whether every record of want is in list.
func holds(list, want []map[string]string) bool {
	for _, w := range want {
		if !slices.ContainsFunc(list, func(r map[string]string) bool { return maps.Equal(r, w) }) {
			return false
		}
	}
	return true
}
