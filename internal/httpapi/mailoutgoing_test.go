package httpapi_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/smtp"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/mailprov"
	"hearth/internal/testenv"
)

// relayed is a message the stand-in relay took (scripts/mailtest/relay).
type relayed struct {
	User, From, Data string
	To               []string
}

// startRelay runs the stand-in relay beside the throwaway mail server, on
// Docker's bridge, and gives its address there and what it has taken.
func startRelay(t *testing.T, user, password string) (string, func() []relayed) {
	t.Helper()
	dir := t.TempDir()
	build := exec.Command("go", "build", "-o", filepath.Join(dir, "relay"), "hearth/scripts/mailtest/relay")
	build.Env = append(build.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building the relay: %v: %s", err, out)
	}
	docker := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("docker", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("docker %s: %v: %s", args[0], err, out)
		}
		return strings.TrimSpace(string(out))
	}
	name := fmt.Sprintf("hearth-relay-%d", time.Now().UnixNano())
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", name).Run() })
	// The image is the one the mail server's own stand-ins run in.
	docker("create", "--name", name, "--memory", "64m", "python:3.13-slim", "/relay", "-user", user, "-password", password)
	docker("cp", filepath.Join(dir, "relay"), name+":/relay")
	docker("start", name)
	logs := func() []string { return strings.Split(docker("logs", name), "\n") }
	eventually(t, "the relay started", 30*time.Second, func() bool { return logs()[0] == "ready" })
	return docker("inspect", "-f", `{{(index .NetworkSettings.Networks "bridge").IPAddress}}`, name), func() []relayed {
		out := []relayed{}
		for _, line := range logs()[1:] {
			var m relayed
			if json.Unmarshal([]byte(line), &m) == nil {
				out = append(out, m)
			}
		}
		return out
	}
}

// sendAs sends one message through the mail server's submission port, as
// a mail program does.
func sendAs(t *testing.T, addr string, from mailUser, to, subject string) {
	t.Helper()
	c, err := smtp.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	host, _, _ := strings.Cut(addr, ":")
	step := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("sending %q: %s: %v", subject, what, err)
		}
	}
	step("starttls", c.StartTLS(&tls.Config{InsecureSkipVerify: true})) //nolint:gosec // the throwaway server's own certificate
	step("login", c.Auth(smtp.PlainAuth("", from.login, from.password, host)))
	step("from", c.Mail(from.login))
	step("to", c.Rcpt(to))
	w, err := c.Data()
	step("data", err)
	fmt.Fprintf(w, "From: <%s>\r\nTo: <%s>\r\nSubject: %s\r\nMessage-ID: <%d@example.org>\r\nDate: %s\r\n\r\nHello\r\n",
		from.login, to, subject, time.Now().UnixNano(), time.Now().Format(time.RFC1123Z))
	step("end", w.Close())
}

// received is each message in a mailbox with exactly these words in its
// subject or text, over JMAP. It reads the newest messages rather than
// searching: a search leaves out common words, so "Relay between" found an
// earlier "Relay local" too, and the wait for one message ended before it
// came or, when both were found at once, never.
func received(t *testing.T, base string, box mailUser, words string) []string {
	t.Helper()
	ask := func(method, url string, body any, out any) {
		t.Helper()
		raw, _ := json.Marshal(body)
		req, _ := http.NewRequest(method, url, bytes.NewReader(raw))
		req.SetBasicAuth(box.login, box.password)
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			t.Fatalf("%s: HTTP %d: %v", url, res.StatusCode, err)
		}
	}
	var session struct{ PrimaryAccounts map[string]string }
	ask("GET", base+"/jmap/session", nil, &session)
	var r struct{ MethodResponses [][]json.RawMessage }
	acct := session.PrimaryAccounts["urn:ietf:params:jmap:mail"]
	ask("POST", base+"/jmap/", map[string]any{"using": []string{"urn:ietf:params:jmap:core", "urn:ietf:params:jmap:mail"}, "methodCalls": []any{
		[]any{"Email/query", map[string]any{"accountId": acct, "sort": []any{map[string]any{"property": "receivedAt", "isAscending": false}}, "limit": 50}, "q"},
		[]any{"Email/get", map[string]any{"accountId": acct, "#ids": map[string]any{"resultOf": "q", "name": "Email/query", "path": "/ids"},
			"properties": []string{"subject", "bodyValues"}, "fetchTextBodyValues": true}, "g"}}}, &r)
	var found struct {
		List []struct {
			Subject    string
			BodyValues map[string]struct{ Value string }
		}
	}
	if len(r.MethodResponses) != 2 || json.Unmarshal(r.MethodResponses[1][1], &found) != nil {
		t.Fatalf("the mailbox: %s", r.MethodResponses)
	}
	out := []string{}
	for _, m := range found.List {
		text := m.Subject + "\n"
		for _, part := range m.BodyValues {
			text += part.Value
		}
		if strings.Contains(text, words) {
			out = append(out, text)
		}
	}
	return out
}

// TestMailAdminOutgoing: Administration, Mailboxes, Outgoing mail against
// a real Hearth Mail and a stand-in relay. With a relay for all domains, a
// message to an outside address arrives at it with the login and one to
// another mailbox here does not; with one for a chosen domain, that
// domain's mail arrives at it and another's goes directly; a relay without
// TLS is given nothing; routing set by hand is replaced only when asked;
// and without relays the server's routing is as it was, nothing of them
// left.
func TestMailAdminOutgoing(t *testing.T) {
	mailEnv := testenv.Mail(t, "MAIL_TEST_ADMIN_TOKEN", "MAIL_TEST_SMTP")
	tok, submission := mailEnv[0], mailEnv[1]
	url, boxes := mailTestEnv(t)
	e := newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20, ProvisionURL: url, ProvisionToken: tok}
	})
	ctx := context.Background()
	e.user("boss", true, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	remote := mailprov.NewClient(url, tok, nil)

	// The server's own routing, whole.
	strategy := func() map[string]any {
		t.Helper()
		var r struct{ List []map[string]any }
		if err := remote.Call(ctx, "x:MtaOutboundStrategy/get", map[string]any{"ids": []string{"singleton"}}, &r); err != nil || len(r.List) != 1 {
			t.Fatalf("the routing: %v %v", r, err)
		}
		return r.List[0]
	}
	// The relays' objects there, by name.
	ours := func(object string) map[string]string {
		t.Helper()
		var r struct{ List []struct{ ID, Name string } }
		if err := remote.Call(ctx, object+"/get", map[string]any{"ids": nil}, &r); err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, x := range r.List {
			if strings.HasPrefix(x.Name, "hearth-relay") {
				out[x.Name] = x.ID
			}
		}
		return out
	}
	const path = "/api/v1/admin/mail/outgoing"
	const user, secret, relayOne = "relay-user", "relay-Secret-41", "hearth-relay-1"
	type body = map[string]any
	save := func(status int, relays ...body) resp {
		t.Helper()
		return must(t, admin.do("PUT", path, body{"relays": append([]body{}, relays...)}), status)
	}
	with := func(b body, more body) body {
		out := maps.Clone(b)
		maps.Copy(out, more)
		return out
	}
	before := strategy()
	t.Cleanup(func() { admin.do("PUT", path, body{"relays": []body{}, "replace": true}) })
	if r := must(t, admin.do("GET", path, nil), 200); len(r.body["relays"].([]any)) != 0 || r.body["rules"] != nil || !slices.Contains(r.body["domains"].([]any), any("example.org")) {
		t.Fatalf("a new server: %s", r.raw)
	}

	addr, taken := startRelay(t, user, secret)
	relay := func(port int) body {
		return body{"server": addr, "port": port, "security": "starttls", "username": user, "password": secret}
	}
	all := body{"allDomains": true}

	// Test connection says what is wrong, in plain words.
	for port, says := range map[int]string{2587: "The certificate of " + addr + " is not valid", 2588: "port 2588 does not offer STARTTLS", 2589: "port 2589 refused the connection"} {
		r := must(t, admin.do("POST", path+"/test", relay(port)), 201)
		if r.body["connected"] != false || !strings.Contains(fmt.Sprint(r.body["error"]), says) {
			t.Errorf("testing port %d: %s", port, r.raw)
		}
	}

	// Refused before anything is written.
	for says, change := range map[string]body{
		"Server: a name":                  {"server": "https://smtp.example.org", "allDomains": true},
		"Port: from 1 to 65535":           {"port": 0, "allDomains": true},
		"Password: needed with a user":    {"password": "", "allDomains": true},
		"User name: needed with a passwo": {"username": "", "allDomains": true},
		"Choose the domains of":           {"allDomains": false},
		"Not a domain of the mail server": {"allDomains": false, "domains": []string{"elsewhere.test"}},
	} {
		if r := save(422, with(relay(2587), change)); !strings.Contains(string(r.raw), says) {
			t.Errorf("%v: %s", change, r.raw)
		}
	}
	if !reflect.DeepEqual(strategy(), before) || len(ours("x:MtaRoute")) != 0 {
		t.Fatal("a refused save wrote")
	}

	// A relay that offers no TLS is given neither the login nor the mail:
	// the sender gets it back.
	bounced := func(box mailUser, to string) string {
		t.Helper()
		eventually(t, "the message to "+to+" came back", 30*time.Second, func() bool { return len(received(t, url, box, to)) > 0 })
		return received(t, url, box, to)[0]
	}
	save(204, with(relay(2588), all))
	sendAs(t, submission, boxes[0], "ada@unsafe.test", "Relay unsafe")
	bounced(boxes[0], "ada@unsafe.test")
	if got := taken(); len(got) != 0 {
		t.Fatalf("sent without TLS: %+v", got)
	}

	// The right port, the password kept; another server does not get it.
	kept := with(relay(2587), body{"name": relayOne, "password": "", "allDomains": true})
	save(204, kept)
	got := must(t, admin.do("GET", path, nil), 200)
	if want := []any{body{"name": relayOne, "server": addr, "port": 2587.0, "security": "starttls", "username": user, "hasPassword": true, "allDomains": true, "domains": []any{}}}; !reflect.DeepEqual(got.body["relays"], want) || strings.Contains(string(got.raw), secret) {
		t.Fatalf("the saved relay: %s", got.raw)
	}
	if r := save(422, with(kept, body{"server": "smtp.example.org"})); !strings.Contains(string(r.raw), "type it again") {
		t.Fatal(string(r.raw))
	}

	// The stand-in's certificate is its own: let the mail server take it.
	if err := remote.Call(ctx, "x:MtaRoute/set", body{"update": body{ours("x:MtaRoute")[relayOne]: body{"allowInvalidCerts": true}}}, nil); err != nil {
		t.Fatal(err)
	}
	sendAs(t, submission, boxes[0], boxes[1].login, "Relay local")
	eventually(t, "the local message arrived", 30*time.Second, func() bool { return len(received(t, url, boxes[1], "Relay local")) == 1 })
	sendAs(t, submission, boxes[0], "ada@outside.test", "Relay outside")
	arrived := func(n int, from mailUser, to string) {
		t.Helper()
		eventually(t, "the message to "+to+" arrived at the relay", 30*time.Second, func() bool { return len(taken()) >= n })
		m := taken()
		if last := m[len(m)-1]; len(m) != n || last.User != user || last.From != from.login || !slices.Equal(last.To, []string{to}) || !strings.Contains(last.Data, "Hello") {
			t.Fatalf("at the relay: %+v", m)
		}
	}
	arrived(1, boxes[0], "ada@outside.test")

	// A second domain with a mailbox: the relay is for it alone, and
	// example.org's mail goes directly.
	dom := fmt.Sprintf("relay-%x.test", time.Now().UnixNano())
	d := must(t, admin.do("POST", "/api/v1/admin/mail/domains", body{"name": dom}), 201)
	t.Cleanup(func() { wipeDomain(t, remote, d.body["id"].(string)) })
	second := mailUser{"ben@" + dom, "a-long-password-1"}
	must(t, admin.do("POST", "/api/v1/admin/mail/domains/"+d.body["id"].(string)+"/mailboxes", body{"name": "ben", "fullName": "Ben", "password": second.password, "quotaMb": 0}), 201)
	testenv.MailLogin(t, second.login, second.password)
	save(204, with(kept, body{"allDomains": false, "domains": []string{dom}}))
	if r := must(t, admin.do("GET", path, nil), 200).body["relays"].([]any); len(r) != 1 || r[0].(body)["allDomains"] != false || !reflect.DeepEqual(r[0].(body)["domains"], []any{dom}) {
		t.Fatalf("for one domain: %v", r)
	}
	sendAs(t, submission, second, "bea@outside.test", "Relay chosen")
	arrived(2, second, "bea@outside.test")
	sendAs(t, submission, second, boxes[1].login, "Relay between")
	eventually(t, "the message between the domains arrived", 30*time.Second, func() bool { return len(received(t, url, boxes[1], "Relay between")) == 1 })
	// Directly, the server looks outside.test up itself; the tests' DNS has
	// no such name, and the message comes back saying so.
	sendAs(t, submission, boxes[0], "cy@direct.test", "Relay not chosen")
	if why := bounced(boxes[0], "cy@direct.test"); !strings.Contains(why, "failed to lookup 'direct.test'") {
		t.Fatalf("not sent directly: it came back with %q", why)
	}
	if n := len(taken()); n != 2 {
		t.Fatalf("the relay has %d messages, want 2: %+v", n, taken())
	}
	// Two relays: the chosen domain's, and one for all the others.
	save(204, with(kept, body{"allDomains": false, "domains": []string{dom}}), with(relay(2588), all))
	if r := must(t, admin.do("GET", path, nil), 200).body["relays"].([]any); len(r) != 2 || r[1].(body)["name"] != "hearth-relay-2" || r[1].(body)["allDomains"] != true {
		t.Fatalf("two relays: %v", r)
	}

	// None: the routing as it was, nothing of the relays left.
	save(204)
	if now := strategy(); !reflect.DeepEqual(now, before) {
		t.Fatalf("back to direct: %v, was %v", now, before)
	}
	if left, strict := ours("x:MtaRoute"), ours("x:MtaTlsStrategy"); len(left)+len(strict) != 0 {
		t.Fatalf("still on the server: %v %v", left, strict)
	}

	// Routing set by hand is shown, and replaced only when asked.
	hand := body{"match": body{"0": body{"if": "rcpt_domain == 'example.net'", "then": "'mx'"}}, "else": "'local'"}
	if err := remote.Call(ctx, "x:MtaOutboundStrategy/set", body{"update": body{"singleton": body{"route": hand}}}, nil); err != nil {
		t.Fatal(err)
	}
	if r := must(t, admin.do("GET", path, nil), 200); !reflect.DeepEqual(r.body["rules"], []any{"rcpt_domain == 'example.net': 'mx'", "else: 'local'"}) {
		t.Fatalf("set by hand: %s", r.raw)
	}
	if r := save(409, with(relay(2587), all)); r.code() != "mail_route_custom" {
		t.Fatal(string(r.raw))
	}
	if !reflect.DeepEqual(strategy()["route"], any(hand)) {
		t.Fatal("routing set by hand was overwritten")
	}
	must(t, admin.do("PUT", path, body{"relays": []body{}, "replace": true}), 204)
	if !reflect.DeepEqual(strategy(), before) {
		t.Fatal("replaced, the routing is not the server's default")
	}

	// Audited, never with the password.
	var saves int
	var said string
	if err := e.app.Pool.QueryRow(ctx, `SELECT count(*), string_agg(details::text, ' ') FROM audit_log WHERE action = $1 AND details->>'op' = 'outgoing.set'`,
		audit.MailAdminChanged).Scan(&saves, &said); err != nil {
		t.Fatal(err)
	}
	if saves != 6 || strings.Contains(said, secret) || !strings.Contains(said, addr) || !strings.Contains(said, dom) {
		t.Fatalf("audited %d: %s", saves, said)
	}
}

// TestMailAdminOutgoingAccess: an admin's alone, Save and Test connection
// with a fresh confirmation.
func TestMailAdminOutgoingAccess(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.Sessions.Confirm = time.Second })
	e.user("boss", true, "")
	e.user("pat", false, "")
	admin, pat := e.client(), e.client()
	must(t, admin.signin("boss", pw), 200)
	must(t, pat.signin("pat", pw), 200)
	const path = "/api/v1/admin/mail/outgoing"
	relay := map[string]any{"server": "smtp.example.org", "port": 587, "security": "starttls"}
	direct := map[string]any{"relays": []any{}}
	must(t, pat.do("GET", path, nil), 403)
	must(t, pat.do("PUT", path, direct), 403)
	must(t, pat.do("POST", path+"/test", relay), 403)
	for _, r := range []resp{admin.do("GET", path, nil), admin.do("PUT", path, direct), admin.do("POST", path+"/test", relay)} {
		if must(t, r, 409); r.code() != "mail_not_connected" {
			t.Fatal(string(r.raw))
		}
	}
	time.Sleep(1100 * time.Millisecond)
	for _, r := range []resp{admin.do("PUT", path, direct), admin.do("POST", path+"/test", relay)} {
		if must(t, r, 403); r.code() != "confirm_required" {
			t.Fatalf("with an old confirmation: %s", r.raw)
		}
	}
}
