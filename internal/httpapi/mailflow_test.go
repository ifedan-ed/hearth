package httpapi_test

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/smtp"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/mailprov"
	"hearth/internal/testenv"
)

// flowEnv is a Hearth whose mail administration is the throwaway mail
// server's, signed in as its admin.
func flowEnv(t *testing.T, url, tok string) (*env, *client) {
	t.Helper()
	e := newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20, ProvisionURL: url, ProvisionToken: tok}
	})
	e.user("boss", true, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	return e, admin
}

// flowMark is a few letters of its own for a test's addresses.
func flowMark(t *testing.T) string {
	t.Helper()
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

// mailSoon asks until ok, up to a minute: the mail server works through its
// queue and writes its records after it has answered.
func mailSoon(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("waited a minute for %s", what)
}

// sendMail hands one message to the mail server; auth: as a person's mail
// program does, over TLS.
func sendMail(t *testing.T, addr string, auth smtp.Auth, from string, to []string, subject string) error {
	c, err := smtp.Dial(addr)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.Hello("client.example.net"); err != nil {
		return err
	}
	if auth != nil {
		if err := c.StartTLS(&tls.Config{InsecureSkipVerify: true}); err != nil { //nolint:gosec // the throwaway server's own certificate
			return err
		}
		if err := c.Auth(auth); err != nil {
			return err
		}
	}
	if err := c.Mail(from); err != nil {
		return err
	}
	for _, a := range to {
		if err := c.Rcpt(a); err != nil {
			_ = c.Quit()
			return err
		}
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "From: %s\r\nTo: %s\r\nSubject: %s\r\nMessage-ID: <%s@test>\r\n\r\nHello\r\n", from, strings.Join(to, ", "), subject, flowMark(t)); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

// TestMailFlowQueueAndTracks: real mail through the throwaway mail
// server. One message to a server that never answers waits, says why, is
// tried now and cancelled; what happened to each message is found by
// address and day, with the refusals, the spam and no subject anywhere;
// a look is in the audit log.
func TestMailFlowQueueAndTracks(t *testing.T) {
	// Hearth Mail alone: with it comes the DNS that knows late.example.net.
	v := testenv.Mail(t, "MAIL_TEST_JMAP_URL", "MAIL_TEST_ADMIN_TOKEN", "MAIL_TEST_SMTP", "MAIL_TEST_USERS", "MAIL_TEST_MX", "MAIL_TEST_HEARTH_MAIL")
	e, admin := flowEnv(t, v[0], v[1])
	login, secret, _ := strings.Cut(strings.Fields(v[3])[0], ":")
	host, _, _ := net.SplitHostPort(v[2])
	mark := flowMark(t)
	late, gone := "late-"+mark+"@late.example.net", "gone-"+mark+"@nowhere.invalid"
	if err := sendMail(t, v[2], smtp.PlainAuth("", login, secret, host), login, []string{"test2@example.org", late, gone}, "Secret "+mark); err != nil {
		t.Fatal(err)
	}

	// Waiting: only the one that got no answer, with a reason and a next try.
	var m map[string]any
	waiting := func() map[string]any {
		for _, x := range must(t, admin.do("GET", "/api/v1/admin/mail/waiting", nil), 200).body["messages"].([]any) {
			if findBy(x.(map[string]any)["recipients"], "address", late) != nil {
				return x.(map[string]any)
			}
		}
		return nil
	}
	mailSoon(t, "the message to be tried and wait", func() bool {
		m = waiting()
		if m == nil {
			return false
		}
		r := findBy(m["recipients"], "address", late)
		return r["state"] == "waiting" && r["reason"] != nil && r["tries"].(float64) > 0
	})
	r := findBy(m["recipients"], "address", late)
	t.Logf("waiting: %v", m)
	if m["from"] != login || r["nextTry"] == nil || r["givesUp"] == nil || findBy(m["recipients"], "address", gone)["state"] != "refused" ||
		findBy(m["recipients"], "address", "test2@example.org")["state"] != "delivered" {
		t.Fatalf("%v", m)
	}
	id := m["id"].(string)

	// Messages: found by the sender, by a recipient and by a domain, on
	// today and not on another day.
	day := time.Now().Truncate(24 * time.Hour)
	look := func(address string, from time.Time) resp {
		t.Helper()
		return must(t, admin.do("POST", "/api/v1/admin/mail/tracks", map[string]any{"address": address, "from": from, "until": from.Add(48 * time.Hour)}), 200)
	}
	track := func(address string) map[string]any {
		r := look(address, day)
		if strings.Contains(string(r.raw), "Secret") {
			t.Fatalf("a subject came along: %s", r.raw)
		}
		for _, x := range r.body["messages"].([]any) {
			if findBy(x.(map[string]any)["recipients"], "address", late) != nil {
				return x.(map[string]any)
			}
		}
		return nil
	}
	results := func(m map[string]any) map[string]any {
		out := map[string]any{}
		for _, r := range m["recipients"].([]any) {
			out[r.(map[string]any)["address"].(string)] = r.(map[string]any)["result"]
		}
		return out
	}
	var found map[string]any
	mailSoon(t, "the message on record", func() bool {
		found = track(late)
		return found != nil && results(found)[gone] == "refused" && results(found)["test2@example.org"] == "delivered"
	})
	t.Logf("track: %v", found)
	if steps := found["steps"].([]any); steps[0].(map[string]any)["what"] != "received" {
		t.Fatalf("not in turn: %v", steps)
	}
	if got := results(found); got[late] != "waiting" {
		t.Fatalf("%v", got)
	}
	if first := found["recipients"].([]any)[0].(map[string]any)["address"]; first != late {
		t.Fatalf("%v before the address looked for", first)
	}
	if w := findBy(found["recipients"], "address", gone); w["answer"] == nil {
		t.Fatalf("refused without a word: %v", w)
	}
	if track(login) == nil || track("late.example.net") == nil {
		t.Fatal("not found by its sender or a domain")
	}
	if list := look(late, day.Add(-72*time.Hour)).body["messages"].([]any); len(list) != 0 {
		t.Fatalf("found on another day: %v", list)
	}
	must(t, admin.do("POST", "/api/v1/admin/mail/tracks", map[string]any{"address": "nobody", "from": day, "until": day.Add(time.Hour)}), 422)
	must(t, admin.do("POST", "/api/v1/admin/mail/tracks", map[string]any{"address": late, "from": day, "until": day.Add(-time.Hour)}), 422)
	if n := e.dbCount("SELECT count(*) FROM audit_log WHERE action = $1 AND target_name = $2", audit.MailTracked, late); n < 1 {
		t.Fatal("the look is not in the audit log")
	}

	// Try now, then cancel: gone from the queue, and a second cancel says so.
	must(t, admin.do("POST", "/api/v1/admin/mail/waiting/"+id+"/try", nil), 204)
	must(t, admin.do("DELETE", "/api/v1/admin/mail/waiting/"+id, nil), 204)
	mailSoon(t, "the message to leave the queue", func() bool { return waiting() == nil })
	if r := must(t, admin.do("DELETE", "/api/v1/admin/mail/waiting/"+id, nil), 404); r.code() != "mail_not_waiting" {
		t.Fatal(r.raw)
	}

	// From outside: an unknown address is refused by name, spam is marked.
	outside, unknown := "out-"+mark+"@example.net", "nobody-"+mark+"@example.org"
	if err := sendMail(t, v[4], nil, outside, []string{unknown}, "x"); err == nil {
		t.Fatal("an unknown address was taken")
	}
	if err := sendMail(t, v[4], nil, outside, []string{"test3@example.org"}, "XJS*C4JDBQADN1.NSBN3*2IDNEN*GTUBE-STANDARD-ANTI-UBE-TEST-EMAIL*C.34X"); err != nil {
		t.Fatal(err)
	}
	mailSoon(t, "the outside mail on record", func() bool {
		all := map[string]any{}
		for _, x := range look(outside, day).body["messages"].([]any) {
			for a, r := range results(x.(map[string]any)) {
				all[a] = r
			}
		}
		return all[unknown] == "refused" && all["test3@example.org"] == "spam"
	})

	// People who are not admins see none of it.
	e.user("pat", false, "")
	pat := e.client()
	must(t, pat.signin("pat", pw), 200)
	for _, p := range []string{"waiting", "blocked", "alarm"} {
		must(t, pat.do("GET", "/api/v1/admin/mail/"+p, nil), 403)
	}
	must(t, pat.do("POST", "/api/v1/admin/mail/tracks", map[string]any{"address": late, "from": day, "until": day.Add(time.Hour)}), 403)
}

// TestMailFlowBlocked: an address the mail server shuts out is listed
// with its reason, let in, and always allowed; the allowed list loses it
// again.
func TestMailFlowBlocked(t *testing.T) {
	v := testenv.Mail(t, "MAIL_TEST_JMAP_URL", "MAIL_TEST_ADMIN_TOKEN")
	e, admin := flowEnv(t, v[0], v[1])
	ctx := context.Background()
	remote := mailprov.NewClient(v[0], v[1], nil)
	block := func(address, reason string, until time.Time) {
		t.Helper()
		if err := remote.Call(ctx, "x:BlockedIp/set", map[string]any{"create": map[string]any{"b": map[string]any{"address": address, "reason": reason,
			"expiresAt": until.UTC().Format(time.RFC3339)}}}, nil); err != nil {
			t.Fatal(err)
		}
	}
	list := func() map[string]any { return must(t, admin.do("GET", "/api/v1/admin/mail/blocked", nil), 200).body }
	block("203.0.113.7", "authFailure", time.Now().Add(time.Hour))
	block("203.0.113.8", "rcptToFailure", time.Now().Add(time.Hour))
	b := findBy(list()["blocked"], "address", "203.0.113.7")
	if b == nil || b["reason"] != "password" || b["until"] == nil {
		t.Fatalf("%v", b)
	}
	must(t, admin.do("DELETE", "/api/v1/admin/mail/blocked/"+b["id"].(string), nil), 204)
	must(t, admin.do("DELETE", "/api/v1/admin/mail/blocked/"+b["id"].(string), nil), 404)
	must(t, admin.do("POST", "/api/v1/admin/mail/allowed", map[string]any{"address": "0.0.0.0/0"}), 422)
	must(t, admin.do("POST", "/api/v1/admin/mail/allowed", map[string]any{"address": "203.0.113.8", "note": "The scanner"}), 204)
	if r := must(t, admin.do("POST", "/api/v1/admin/mail/allowed", map[string]any{"address": "203.0.113.8"}), 409); r.code() != "mail_taken" {
		t.Fatal(r.raw)
	}
	now := list()
	a := findBy(now["allowed"], "address", "203.0.113.8")
	if a == nil || a["note"] != "The scanner" || findBy(now["blocked"], "address", "203.0.113.8") != nil || findBy(now["blocked"], "address", "203.0.113.7") != nil {
		t.Fatalf("%v", now)
	}
	must(t, admin.do("DELETE", "/api/v1/admin/mail/allowed/"+a["id"].(string), nil), 204)
	if findBy(list()["allowed"], "address", "203.0.113.8") != nil {
		t.Fatal("still allowed")
	}
	if n := e.dbCount("SELECT count(*) FROM audit_log WHERE action = $1", audit.MailAdminChanged); n != 3 {
		t.Fatalf("audited %d", n)
	}
}

// TestMailFlowCheck: a domain's records looked up in the stand-in DNS:
// none there, each point that needs one is wrong and names the exact
// record; put there as named, they are good; one changed, it is wrong
// again.
func TestMailFlowCheck(t *testing.T) {
	url, tok, ns := standIn(t)
	e, admin := flowEnv(t, url, tok)
	e.app.MailAdmin.SetResolver(ns.resolver())
	remote := mailprov.NewClient(url, tok, nil)
	zone := ns.zones[len(ns.zones)-1]
	id := must(t, admin.do("POST", "/api/v1/admin/mail/domains", map[string]string{"name": zone}), 201).body["id"].(string)
	t.Cleanup(func() { wipeDomain(t, remote, id) })
	// The server makes two, one after the other.
	mailSoon(t, "the domain's signing keys", func() bool {
		d := findBy(must(t, admin.do("GET", "/api/v1/admin/mail/domains", nil), 200).body["domains"], "id", id)
		return d["dkimKeys"].(float64) > 1
	})
	check := func() map[string]map[string]any {
		t.Helper()
		r := must(t, admin.do("POST", "/api/v1/admin/mail/domains/"+id+"/check", nil), 200)
		out := map[string]map[string]any{}
		for _, p := range r.body["points"].([]any) {
			p := p.(map[string]any)
			out[p["point"].(string)] = p
		}
		if len(out) != 9 {
			t.Fatalf("%d points: %s", len(out), r.raw)
		}
		return out
	}
	quoted := func(s string) string {
		parts := []string{}
		for len(s) > 200 {
			parts, s = append(parts, `"`+s[:200]+`"`), s[200:]
		}
		return strings.Join(append(parts, `"`+s+`"`), " ")
	}
	was := check()
	lines := []string{}
	for _, p := range []string{"mx", "spf", "dkim", "dmarc"} {
		set, _ := was[p]["set"].([]any)
		if was[p]["verdict"] != "bad" || len(set) == 0 {
			t.Fatalf("%s without records: %v", p, was[p])
		}
		for _, r := range set {
			r := r.(map[string]any)
			value := r["value"].(string)
			if r["type"] == "TXT" {
				value = quoted(value)
			}
			line := "update add " + r["name"].(string) + ". 60 " + r["type"].(string) + " " + value
			lines = append(lines, line)
			t.Cleanup(func() { ns.change(t, zone, "update delete "+r["name"].(string)+". "+r["type"].(string)) })
		}
	}
	ns.change(t, zone, lines...)
	now := check()
	for _, p := range []string{"mx", "dkim", "dmarc"} {
		if now[p]["verdict"] != "ok" || len(now[p]["set"].([]any)) != 0 {
			t.Errorf("%s with its record: %v", p, now[p])
		}
	}
	// What the mail server says of its own address: it has none others
	// could see here, so SPF is not judged either.
	t.Logf("spf %v, reverse %v, lists %v", now["spf"], now["reverse"], now["blocklists"])
	if now["spf"]["verdict"] == "bad" {
		t.Errorf("spf with its record: %v", now["spf"])
	}
	ns.change(t, zone, "update delete "+zone+". MX", "update add "+zone+". 60 MX 10 elsewhere.example.")
	if p := check()["mx"]; p["verdict"] != "bad" || !strings.Contains(p["text"].(string), "elsewhere.example") {
		t.Errorf("mail led elsewhere: %v", p)
	}
}

// TestMailFlowAlarm: a mail server that stops answering is told to every
// administrator once, under the bell and by mail, and once when it is
// back; a person who is no administrator hears nothing. Switched off,
// nothing is told.
func TestMailFlowAlarm(t *testing.T) {
	v := testenv.Mail(t, "MAIL_TEST_JMAP_URL", "MAIL_TEST_ADMIN_TOKEN", "MAIL_TEST_HEARTH_MAIL")
	e, admin := flowEnv(t, v[0], v[1])
	ctx := context.Background()
	mail := &codeMail{}
	e.app.MailAdmin.SetMailer(mail)
	e.setProfile("boss", "Boss", "boss@example.org")
	e.user("pat", false, "")
	e.setProfile("pat", "Pat", "pat@example.org")
	told := func() []string {
		rows, err := e.app.Pool.Query(ctx, "SELECT u.username || ': ' || n.subject FROM notifications n JOIN users u ON u.id = n.user_id WHERE n.link = '/admin/mailboxes?tab=flow' ORDER BY n.id")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		out := []string{}
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		return out
	}
	start := time.Now()
	watch := func(min int) {
		t.Helper()
		if err := e.app.MailAdmin.Watch(ctx, start.Add(time.Duration(min)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	state := func() map[string]any { return must(t, admin.do("GET", "/api/v1/admin/mail/alarm", nil), 200).body }
	if s := state(); s["enabled"] != true || s["mails"] != true || len(s["troubles"].([]any)) != 0 {
		t.Fatalf("before the first look: %v", s)
	}
	watch(0)
	if s := state(); len(s["troubles"].([]any)) != 0 {
		t.Fatalf("a healthy server: %v", s)
	}
	// Away: a client that reaches nothing takes the server's place.
	dead, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	away := "http://" + dead.Addr().String()
	_ = dead.Close()
	live := e.app.MailAdmin.SetClient(mailprov.NewClient(away, v[1], nil))
	for m := 1; m <= 10; m++ {
		watch(m)
	}
	want := []string{"boss: Hearth Mail does not answer: no mail comes in or goes out"}
	if got := told(); !slices.Equal(got, want) || len(mail.sent) != 1 || !strings.Contains(mail.sent[0].Text, "does not answer") {
		t.Fatalf("told %v, mailed %d", got, len(mail.sent))
	}
	if s := state()["troubles"].([]any); len(s) != 1 || s[0].(map[string]any)["kind"] != "down" {
		t.Fatalf("%v", s)
	}
	if r := must(t, admin.do("GET", "/api/v1/admin/mail/waiting", nil), 502); r.code() != "mail_unavailable" {
		t.Fatal(r.raw)
	}
	// Back.
	e.app.MailAdmin.SetClient(live)
	for m := 11; m <= 16; m++ {
		watch(m)
	}
	want = append(want, "boss: Hearth Mail answers again")
	if got := told(); !slices.Equal(got, want) || len(mail.sent) != 2 {
		t.Fatalf("told %v, mailed %d", got, len(mail.sent))
	}
	// Off: another outage is nobody's news.
	must(t, admin.do("PUT", "/api/v1/admin/mail/alarm", map[string]bool{"enabled": false}), 204)
	e.app.MailAdmin.SetClient(mailprov.NewClient(away, v[1], nil))
	for m := 20; m <= 30; m++ {
		watch(m)
	}
	if got := told(); len(got) != 2 || state()["enabled"] != false {
		t.Fatalf("told while off: %v", got)
	}
}

// boxIn makes a mailbox on the server's own domain for a test and removes
// it after.
func boxIn(t *testing.T, admin *client, domain, name string) (id, address string) {
	t.Helper()
	dom := findBy(must(t, admin.do("GET", "/api/v1/admin/mail/domains", nil), 200).body["domains"], "name", domain)["id"].(string)
	m := must(t, admin.do("POST", "/api/v1/admin/mail/domains/"+dom+"/mailboxes", map[string]any{"name": name, "fullName": name, "password": "a-long-password-1", "quotaMb": 0}), 201)
	id, address = m.body["id"].(string), m.body["address"].(string)
	testenv.MailLogin(t, address, "a-long-password-1")
	t.Cleanup(func() { admin.do("DELETE", "/api/v1/admin/mail/mailboxes/"+id, nil) })
	return id, address
}

// folderCounts is how many messages a mailbox has in each folder, by role.
func folderCounts(t *testing.T, url, login, secret string) map[string]int {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url+"/jmap/", strings.NewReader(`{"using":["urn:ietf:params:jmap:core","urn:ietf:params:jmap:mail"],"methodCalls":[["Mailbox/get",{"accountId":"`+accountOf(t, url, login, secret)+`","ids":null},"0"]]}`))
	if err != nil {
		t.Fatal(err)
	}
	req.SetBasicAuth(login, secret)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out struct {
		MethodResponses [][3]json.RawMessage `json:"methodResponses"`
	}
	var got struct {
		List []struct {
			Role  string `json:"role"`
			Total int    `json:"totalEmails"`
		} `json:"list"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil || len(out.MethodResponses) != 1 {
		t.Fatalf("%s: %v", login, err)
	}
	if err := json.Unmarshal(out.MethodResponses[0][1], &got); err != nil {
		t.Fatal(err)
	}
	n := map[string]int{}
	for _, m := range got.List {
		n[m.Role] = m.Total
	}
	return n
}

// accountOf is a mailbox's own JMAP account id.
func accountOf(t *testing.T, url, login, secret string) string {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url+"/jmap/session", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.SetBasicAuth(login, secret)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var s struct {
		Primary map[string]string `json:"primaryAccounts"`
	}
	if err := json.NewDecoder(res.Body).Decode(&s); err != nil {
		t.Fatal(err)
	}
	return s.Primary["urn:ietf:params:jmap:mail"]
}

// TestMailForwardAndCatchAll: mail to an unknown address reaches the
// catch-all's mailbox, and is refused again without one; a mailbox's mail
// goes on to another with and without a copy, and its owner is shown
// where to. (A Hearth Mail without forwarding says so and offers none.)
func TestMailForwardAndCatchAll(t *testing.T) {
	v := testenv.Mail(t, "MAIL_TEST_JMAP_URL", "MAIL_TEST_ADMIN_TOKEN", "MAIL_TEST_MX")
	e, admin := flowEnv(t, v[0], v[1])
	mark := flowMark(t)
	const secret = "a-long-password-1"
	annID, ann := boxIn(t, admin, "example.org", "ann-"+mark)
	_, bob := boxIn(t, admin, "example.org", "bob-"+mark)
	dom := findBy(must(t, admin.do("GET", "/api/v1/admin/mail/domains", nil), 200).body["domains"], "name", "example.org")["id"].(string)
	inbox := func(login string) int { return folderCounts(t, v[0], login, secret)["inbox"] }
	from, unknown := "out-"+mark+"@example.net", "zz-"+mark+"@example.org"

	catchAll := func(address string, status int) {
		t.Helper()
		must(t, admin.do("PUT", "/api/v1/admin/mail/domains/"+dom+"/catch-all", map[string]string{"address": address}), status)
	}
	t.Cleanup(func() {
		admin.do("PUT", "/api/v1/admin/mail/domains/"+dom+"/catch-all", map[string]string{"address": ""})
	})
	catchAll("nobody-"+mark+"@example.org", 422)
	catchAll(bob, 204)
	if d := findBy(must(t, admin.do("GET", "/api/v1/admin/mail/domains", nil), 200).body["domains"], "id", dom); d["catchAll"] != bob {
		t.Fatalf("%v", d)
	}
	if err := sendMail(t, v[2], nil, from, []string{unknown}, "caught"); err != nil {
		t.Fatal(err)
	}
	mailSoon(t, "the mail to an unknown address", func() bool { return inbox(bob) == 1 })
	catchAll("", 204)
	if err := sendMail(t, v[2], nil, from, []string{"yy-" + unknown}, "refused"); err == nil {
		t.Fatal("an unknown address was taken without a catch-all")
	}

	forward := func(to string, keep bool) resp {
		return admin.do("PUT", "/api/v1/admin/mail/mailboxes/"+annID+"/forward", map[string]any{"to": to, "keepCopy": keep})
	}
	contents := func() resp { return must(t, admin.do("GET", "/api/v1/admin/mail/domains/"+dom+"/contents", nil), 200) }
	if contents().body["canForward"] != true {
		if r := must(t, forward(bob, true), 409); r.code() != "mail_no_forwarding" {
			t.Fatal(r.raw)
		}
		t.Skip("this Hearth Mail cannot forward a mailbox (before admin-screens)")
	}
	must(t, forward("not an address", true), 422)
	must(t, forward(ann, true), 422)
	must(t, forward(bob, true), 204)
	if m := findBy(contents().body["mailboxes"], "address", ann); m["forward"].(map[string]any)["to"] != bob {
		t.Fatalf("%v", m)
	}
	if err := sendMail(t, v[2], nil, from, []string{ann}, "both"); err != nil {
		t.Fatal(err)
	}
	mailSoon(t, "the mail in both", func() bool { return inbox(ann) == 1 && inbox(bob) == 2 })
	must(t, forward(bob, false), 204)
	if err := sendMail(t, v[2], nil, from, []string{ann}, "on only"); err != nil {
		t.Fatal(err)
	}
	mailSoon(t, "the mail sent on", func() bool { return inbox(bob) == 3 })
	if n := inbox(ann); n != 1 {
		t.Fatalf("%d messages where no copy stays", n)
	}

	// Its owner sees it, and nobody else.
	owner := e.user("ann", false, "")
	must(t, admin.do("PUT", "/api/v1/admin/mail/mailboxes/"+annID+"/owner", map[string]any{"userId": owner.ID}), 200)
	person := e.client()
	must(t, person.signin("ann", pw), 200)
	if f := must(t, person.do("GET", "/api/v1/mail/forwards", nil), 200).body["forwards"].([]any); len(f) != 1 || f[0].(map[string]any)["to"] != bob || f[0].(map[string]any)["keepCopy"] != false {
		t.Fatalf("%v", f)
	}
	if f := must(t, admin.do("GET", "/api/v1/mail/forwards", nil), 200).body["forwards"].([]any); len(f) != 0 {
		t.Fatalf("%v", f)
	}
	must(t, admin.do("DELETE", "/api/v1/admin/mail/mailboxes/"+annID+"/owner", nil), 204)
	must(t, forward("", false), 204)
	if m := findBy(contents().body["mailboxes"], "address", ann); m["forward"] != nil {
		t.Fatalf("%v", m)
	}
}

// TestMailSpamForEveryone: the strength is the server's own score; a
// blocked sender is refused for every mailbox, by address and by domain,
// and one never to be spam reaches the Inbox with a message that is.
func TestMailSpamForEveryone(t *testing.T) {
	v := testenv.Mail(t, "MAIL_TEST_JMAP_URL", "MAIL_TEST_ADMIN_TOKEN", "MAIL_TEST_MX")
	_, admin := flowEnv(t, v[0], v[1])
	mark := flowMark(t)
	const secret = "a-long-password-1"
	_, ann := boxIn(t, admin, "example.org", "ann-"+mark)
	spam := func() map[string]any { return must(t, admin.do("GET", "/api/v1/admin/mail/spam", nil), 200).body }
	if s := spam(); s["strength"] != "normal" {
		t.Fatalf("%v", s)
	}
	t.Cleanup(func() { admin.do("PUT", "/api/v1/admin/mail/spam", map[string]string{"strength": "normal"}) })
	for _, s := range []string{"strict", "off", "lenient", "normal"} {
		must(t, admin.do("PUT", "/api/v1/admin/mail/spam", map[string]string{"strength": s}), 204)
		if got := spam()["strength"]; got != s {
			t.Fatalf("%s, wanted %s", got, s)
		}
	}
	list := func(sender string, blocked bool) resp {
		return admin.do("POST", "/api/v1/admin/mail/spam/senders", map[string]any{"sender": sender, "blocked": blocked})
	}
	bad, good := "bad-"+mark+"@example.net", "good-"+mark+"@example.net"
	remove := func(name, sender string) {
		if s := findBy(spam()[name], "sender", sender); s != nil {
			admin.do("DELETE", "/api/v1/admin/mail/spam/senders/"+s["id"].(string), nil)
		}
	}
	t.Cleanup(func() { remove("blocked", bad); remove("allowed", good) })
	must(t, list("example.org", true), 422)
	must(t, list(strings.ToUpper(bad), true), 204)
	must(t, list(bad, true), 409)
	must(t, list(bad, false), 409)
	must(t, list(good, false), 204)
	if err := sendMail(t, v[2], nil, bad, []string{ann}, "hello"); err == nil {
		t.Fatal("a blocked sender's mail was taken")
	}
	const gtube = "XJS*C4JDBQADN1.NSBN3*2IDNEN*GTUBE-STANDARD-ANTI-UBE-TEST-EMAIL*C.34X"
	count := func() map[string]int { return folderCounts(t, v[0], ann, secret) }
	if err := sendMail(t, v[2], nil, "other-"+mark+"@example.net", []string{ann}, gtube); err != nil {
		t.Fatal(err)
	}
	mailSoon(t, "the spam in Junk", func() bool { return count()["junk"] == 1 })
	if err := sendMail(t, v[2], nil, good, []string{ann}, gtube); err != nil {
		t.Fatal(err)
	}
	mailSoon(t, "the allowed sender's mail in the Inbox", func() bool { return count()["inbox"] == 1 })
	remove("blocked", bad)
	if err := sendMail(t, v[2], nil, bad, []string{ann}, "hello again"); err != nil {
		t.Fatalf("refused after it was taken off the list: %v", err)
	}
}

// TestMailDeletedPutBack: kept once switched on; a message deleted for
// good is listed without its subject, except to its own reader, and comes
// back into its folder.
func TestMailDeletedPutBack(t *testing.T) {
	v := testenv.Mail(t, "MAIL_TEST_JMAP_URL", "MAIL_TEST_ADMIN_TOKEN", "MAIL_TEST_MX")
	e, admin := flowEnv(t, v[0], v[1])
	mark := flowMark(t)
	const secret = "a-long-password-1"
	id, ann := boxIn(t, admin, "example.org", "ann-"+mark)
	kept := func() any {
		return must(t, admin.do("GET", "/api/v1/admin/mail/deleted-mail", nil), 200).body["days"]
	}
	if kept() != float64(0) {
		t.Fatalf("kept from the start: %v days", kept())
	}
	t.Cleanup(func() { admin.do("PUT", "/api/v1/admin/mail/deleted-mail", map[string]int{"days": 0}) })
	must(t, admin.do("PUT", "/api/v1/admin/mail/deleted-mail", map[string]int{"days": 14}), 204)
	if kept() != float64(14) {
		t.Fatalf("%v days", kept())
	}
	from := "out-" + mark + "@example.net"
	for range 3 {
		if err := sendMail(t, v[2], nil, from, []string{ann}, "Secret "+mark); err != nil {
			t.Fatal(err)
		}
	}
	inbox := func() int { return folderCounts(t, v[0], ann, secret)["inbox"] }
	mailSoon(t, "three messages", func() bool { return inbox() == 3 })
	destroyAll(t, v[0], ann, secret)
	if inbox() != 0 {
		t.Fatal("not deleted")
	}
	deleted := func() resp {
		return must(t, admin.do("GET", "/api/v1/admin/mail/mailboxes/"+id+"/deleted", nil), 200)
	}
	// The server keeps each in a task of its own, after it has answered.
	mailSoon(t, "three deleted messages kept", func() bool { return len(deleted().body["messages"].([]any)) == 3 })
	r := deleted()
	list := r.body["messages"].([]any)
	if len(list) != 3 || r.body["total"] != float64(3) || strings.Contains(string(r.raw), "Secret") || !strings.Contains(list[0].(map[string]any)["from"].(string), from) {
		t.Fatalf("%s", r.raw)
	}
	back := func(ids []string) float64 {
		return must(t, admin.do("POST", "/api/v1/admin/mail/mailboxes/"+id+"/deleted/restore", map[string]any{"messages": ids}), 200).body["asked"].(float64)
	}
	if n := back([]string{list[0].(map[string]any)["id"].(string)}); n != 1 {
		t.Fatalf("asked for %v", n)
	}
	mailSoon(t, "one message back", func() bool { return inbox() == 1 && len(deleted().body["messages"].([]any)) == 2 })
	if n := back([]string{}); n != 2 {
		t.Fatalf("asked for %v", n)
	}
	mailSoon(t, "all messages back", func() bool { return inbox() == 3 && len(deleted().body["messages"].([]any)) == 0 })
	if n := e.dbCount("SELECT count(*) FROM audit_log WHERE action = $1 AND details->>'op' = 'deleted.list'", audit.MailAdminChanged); n < 1 {
		t.Fatal("the look is not in the audit log")
	}
	// The administrator's own mailbox shows its subjects.
	destroyAll(t, v[0], ann, secret)
	boss := mustUser(t, e, "boss")
	must(t, admin.do("PUT", "/api/v1/admin/mail/mailboxes/"+id+"/owner", map[string]any{"userId": boss.ID}), 200)
	mailSoon(t, "the subjects of one's own", func() bool { return strings.Count(string(deleted().raw), "Secret "+mark) == 3 })
	must(t, admin.do("DELETE", "/api/v1/admin/mail/mailboxes/"+id+"/owner", nil), 204)
}

// destroyAll deletes every message of a mailbox for good.
func destroyAll(t *testing.T, url, login, secret string) {
	t.Helper()
	acct := accountOf(t, url, login, secret)
	req, err := http.NewRequest(http.MethodPost, url+"/jmap/", strings.NewReader(`{"using":["urn:ietf:params:jmap:core","urn:ietf:params:jmap:mail"],"methodCalls":[["Email/query",{"accountId":"`+acct+`"},"q"],
		["Email/set",{"accountId":"`+acct+`","#destroy":{"resultOf":"q","name":"Email/query","path":"/ids"}},"s"]]}`))
	if err != nil {
		t.Fatal(err)
	}
	req.SetBasicAuth(login, secret)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("deleting: HTTP %d", res.StatusCode)
	}
}
