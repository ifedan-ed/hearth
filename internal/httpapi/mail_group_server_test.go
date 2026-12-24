package httpapi_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"hearth/internal/config"
	"hearth/internal/mailprov"
	"hearth/internal/testenv"
)

// What Hearth Mail does with a group mailbox, proven on the throwaway
// server: the facts Hearth's web Mail is built on (docs/mail-integration.md,
// "Group mailboxes"). A group mailbox is made through Administration,
// Mailboxes with two members; everything after that is done by a member
// with the member's own sign-in, straight at the mail server over JMAP and
// IMAP, as any mail program would. Each fact is asserted where Hearth
// relies on it and written to the log as a line starting "FACT", so the
// log of a run is the report. When the server changes one of them, this
// test says which.

// direct is one mailbox's own sign-in at the mail server: no Hearth in
// between.
type direct struct {
	t     *testing.T
	base  string
	authz string
}

func directAs(t *testing.T, base, login, password string) *direct {
	req, _ := http.NewRequest("GET", base, nil)
	req.SetBasicAuth(login, password)
	return &direct{t: t, base: base, authz: req.Header.Get("Authorization")}
}

// directSession is the part of a JMAP session the proof reads.
type directSession struct {
	Capabilities map[string]json.RawMessage `json:"capabilities"`
	Accounts     map[string]struct {
		Name       string `json:"name"`
		IsPersonal bool   `json:"isPersonal"`
		IsReadOnly bool   `json:"isReadOnly"`
	} `json:"accounts"`
	PrimaryAccounts map[string]string `json:"primaryAccounts"`
	EventSourceURL  string            `json:"eventSourceUrl"`
	State           string            `json:"state"`
}

// session fetches the session now (never a kept copy: the proof measures
// how soon it changes).
func (d *direct) session() directSession {
	d.t.Helper()
	req, _ := http.NewRequest("GET", d.base+"/jmap/session", nil)
	req.Header.Set("Authorization", d.authz)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		d.t.Fatal(err)
	}
	defer res.Body.Close()
	var s directSession
	if res.StatusCode != 200 || json.NewDecoder(res.Body).Decode(&s) != nil {
		d.t.Fatalf("session: HTTP %d", res.StatusCode)
	}
	return s
}

// accountNamed is the id of the session's account with this name, or "".
func (s directSession) accountNamed(name string) string {
	for id, a := range s.Accounts {
		if strings.EqualFold(a.Name, name) {
			return id
		}
	}
	return ""
}

// answer is one method response: an error's type is in errType.
type answer struct {
	name    string
	args    map[string]any
	errType string
}

// call sends method calls and returns the answers by call id, with the
// response's sessionState; method errors come back, they do not fail the
// test (several facts are refusals).
func (d *direct) call(calls ...[]any) (map[string]answer, string) {
	d.t.Helper()
	body, _ := json.Marshal(map[string]any{"using": []string{"urn:ietf:params:jmap:core", "urn:ietf:params:jmap:mail", "urn:ietf:params:jmap:submission"}, "methodCalls": calls})
	req, _ := http.NewRequest("POST", d.base+"/jmap/", bytes.NewReader(body))
	req.Header.Set("Authorization", d.authz)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		d.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var r struct {
		MethodResponses [][]json.RawMessage `json:"methodResponses"`
		SessionState    string              `json:"sessionState"`
	}
	if res.StatusCode != 200 || json.Unmarshal(raw, &r) != nil {
		d.t.Fatalf("JMAP: HTTP %d %s", res.StatusCode, raw)
	}
	out := map[string]answer{}
	for _, m := range r.MethodResponses {
		var a answer
		var id string
		_ = json.Unmarshal(m[0], &a.name)
		_ = json.Unmarshal(m[1], &a.args)
		_ = json.Unmarshal(m[2], &id)
		if a.name == "error" {
			a.errType, _ = a.args["type"].(string)
		}
		if _, dup := out[id]; !dup {
			out[id] = a
		}
	}
	return out, r.SessionState
}

// folders are a JMAP account's mailbox ids by role and by "name:<name>".
func (d *direct) folders(acct string) map[string]string {
	d.t.Helper()
	r, _ := d.call([]any{"Mailbox/get", map[string]any{"accountId": acct}, "m"})
	out := map[string]string{}
	list, _ := r["m"].args["list"].([]any)
	for _, x := range list {
		m := x.(map[string]any)
		if role, _ := m["role"].(string); role != "" {
			out[role] = m["id"].(string)
		}
		out["name:"+m["name"].(string)] = m["id"].(string)
	}
	return out
}

// groupMail is one message as the proof reads it.
type groupMail struct {
	ID       string
	Boxes    map[string]bool
	Keywords map[string]bool
	From     string
	FromName string
	Sender   string
}

// find lists the account's messages with exactly this subject. The
// server's subject filter matches by words (Hearth Mail on PostgreSQL:
// "From the desk x" also finds "To the desk x"), so it only narrows the
// list and the subject is compared here.
func (d *direct) find(acct, subject string) ([]groupMail, string) {
	d.t.Helper()
	r, _ := d.call(
		[]any{"Email/query", map[string]any{"accountId": acct, "filter": map[string]any{"subject": subject}}, "q"},
		[]any{"Email/get", map[string]any{"accountId": acct, "#ids": map[string]any{"resultOf": "q", "name": "Email/query", "path": "/ids"},
			"properties": []string{"id", "mailboxIds", "keywords", "from", "sender", "subject"}}, "g"})
	if r["q"].errType != "" {
		return nil, r["q"].errType
	}
	var out []groupMail
	list, _ := r["g"].args["list"].([]any)
	for _, x := range list {
		m := x.(map[string]any)
		if m["subject"] != subject {
			continue
		}
		one := groupMail{ID: m["id"].(string), Boxes: map[string]bool{}, Keywords: map[string]bool{}}
		for k := range asMap(m["mailboxIds"]) {
			one.Boxes[k] = true
		}
		for k := range asMap(m["keywords"]) {
			one.Keywords[k] = true
		}
		if f, _ := m["from"].([]any); len(f) > 0 {
			one.From, _ = asMap(f[0])["email"].(string)
			one.FromName, _ = asMap(f[0])["name"].(string)
		}
		if s, _ := m["sender"].([]any); len(s) > 0 {
			one.Sender, _ = asMap(s[0])["email"].(string)
		}
		out = append(out, one)
	}
	return out, ""
}

func asMap(v any) map[string]any { m, _ := v.(map[string]any); return m }

// identityOf is the id of the account's sending identity with this
// address, and every address the account may send as.
func (d *direct) identityOf(acct, address string) (string, []string, string) {
	d.t.Helper()
	r, _ := d.call([]any{"Identity/get", map[string]any{"accountId": acct}, "i"})
	if r["i"].errType != "" {
		return "", nil, r["i"].errType
	}
	var id string
	var all []string
	list, _ := r["i"].args["list"].([]any)
	for _, x := range list {
		m := x.(map[string]any)
		email, _ := m["email"].(string)
		name, _ := m["name"].(string)
		all = append(all, name+" <"+email+">")
		if strings.EqualFold(email, address) {
			id = m["id"].(string)
		}
	}
	sort.Strings(all)
	return id, all, ""
}

// post is a message to send: sender, when set, goes out as the Sender
// header.
type post struct {
	from, fromName, sender, to, subject string
}

// send creates the message in the account's Drafts and submits it with
// the identity, filing it in Sent; the refusal, if any, comes back.
func (d *direct) send(acct, identity string, p post) string {
	d.t.Helper()
	f := d.folders(acct)
	if f["drafts"] == "" || f["sent"] == "" {
		return fmt.Sprintf("the account has no Drafts or Sent folder: %v", f)
	}
	from := map[string]string{"email": p.from}
	if p.fromName != "" {
		from["name"] = p.fromName
	}
	msg := map[string]any{
		"mailboxIds": map[string]bool{f["drafts"]: true}, "keywords": map[string]bool{"$draft": true, "$seen": true},
		"from": []any{from}, "to": []map[string]string{{"email": p.to}}, "subject": p.subject,
		"bodyValues": map[string]any{"t": map[string]string{"value": "A test message."}}, "textBody": []map[string]string{{"partId": "t", "type": "text/plain"}}}
	if p.sender != "" {
		msg["sender"] = []map[string]string{{"email": p.sender}}
	}
	r, _ := d.call(
		[]any{"Email/set", map[string]any{"accountId": acct, "create": map[string]any{"d": msg}}, "e"},
		[]any{"EmailSubmission/set", map[string]any{"accountId": acct, "create": map[string]any{"s": map[string]any{"identityId": identity, "emailId": "#d"}},
			"onSuccessUpdateEmail": map[string]any{"#s": map[string]any{"mailboxIds/" + f["drafts"]: nil, "mailboxIds/" + f["sent"]: true, "keywords/$draft": nil}}}, "s"})
	for _, id := range []string{"e", "s"} {
		if r[id].errType != "" {
			return id + ": " + r[id].errType + " " + fmt.Sprint(r[id].args["description"])
		}
		if nc := asMap(r[id].args["notCreated"]); len(nc) > 0 {
			return id + ": " + fmt.Sprint(nc)
		}
	}
	return ""
}

// tracer reads the mail server's live trace stream (GET /api/live/tracing
// with an admin's key): every event the server emits, debug ones too,
// which its log file (level info) leaves out.
type tracer struct {
	mu     sync.Mutex
	events []string
	stop   context.CancelFunc
}

func startTrace(t *testing.T, base, token string) *tracer {
	ctx, cancel := context.WithCancel(context.Background())
	tr := &tracer{stop: cancel}
	req, _ := http.NewRequestWithContext(ctx, "GET", base+"/api/live/tracing", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	if err != nil || res.StatusCode != 200 {
		code := 0
		if res != nil {
			code = res.StatusCode
			res.Body.Close()
		}
		t.Logf("FACT trace: the live trace stream did not open (HTTP %d, %v): no trace lines in this run", code, err)
		cancel()
		return tr
	}
	t.Cleanup(func() { cancel(); res.Body.Close() })
	go func() {
		sc := bufio.NewScanner(res.Body)
		sc.Buffer(make([]byte, 64<<10), 8<<20)
		for sc.Scan() {
			line := sc.Text()
			if !strings.HasPrefix(line, "data: [") {
				continue
			}
			var list []json.RawMessage
			if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &list) != nil {
				continue
			}
			tr.mu.Lock()
			for _, e := range list {
				tr.events = append(tr.events, string(e))
			}
			tr.mu.Unlock()
		}
	}()
	return tr
}

// traced are the event types worth quoting: what a member did in a
// mailbox, sign-ins, refusals, sends and audit records.
var traced = []string{"jmap.method-call", "jmap.forbidden", "jmap.account-not-found", "imap.select", "imap.fetch", "imap.store", "imap.move", "imap.copy",
	"security.audit-recorded", "queue.authenticated-message-queued", "auth.success", "imap.error", "jmap.error"}

// during runs fn and logs the trace events the server emitted meanwhile
// (those of traced, a few of each), under the action's name.
func (tr *tracer) during(t *testing.T, action string, fn func()) {
	tr.mu.Lock()
	from := len(tr.events)
	tr.mu.Unlock()
	fn()
	time.Sleep(700 * time.Millisecond) // the stream is asynchronous
	tr.mu.Lock()
	got := append([]string(nil), tr.events[from:]...)
	tr.mu.Unlock()
	shown := map[string]int{}
	for _, e := range got {
		for _, typ := range traced {
			if strings.Contains(e, `"`+typ+`"`) && shown[typ] < 4 {
				shown[typ]++
				t.Logf("TRACE %s: %s", action, e)
			}
		}
	}
	if len(shown) == 0 {
		t.Logf("TRACE %s: no event of %v (%d other events)", action, traced, len(got))
	}
}

// pushes follows a mailbox's JMAP push stream with its own sign-in and
// keeps what arrives.
type pushes struct {
	mu   sync.Mutex
	data []string
}

func (d *direct) follow(t *testing.T) *pushes {
	p := &pushes{}
	s := d.session()
	target := strings.NewReplacer("{types}", "*", "{closeafter}", "no", "{ping}", "30").Replace(s.EventSourceURL)
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", target, nil)
	req.Header.Set("Authorization", d.authz)
	req.Header.Set("Accept", "text/event-stream")
	res, err := http.DefaultClient.Do(req)
	if err != nil || res.StatusCode != 200 {
		cancel()
		t.Fatalf("push stream: %v", err)
	}
	t.Cleanup(func() { cancel(); res.Body.Close() })
	go func() {
		sc := bufio.NewScanner(res.Body)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			if line := sc.Text(); strings.HasPrefix(line, "data:") && strings.Contains(line, "changed") {
				p.mu.Lock()
				p.data = append(p.data, line)
				p.mu.Unlock()
			}
		}
	}()
	return p
}

// mentions counts the push events naming the account since mark.
func (p *pushes) mentions(acct string, mark int) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, d := range p.data[mark:] {
		if strings.Contains(d, `"`+acct+`"`) {
			n++
		}
	}
	return n
}

func (p *pushes) mark() int { p.mu.Lock(); defer p.mu.Unlock(); return len(p.data) }

// groupBed is a domain of the test's own on the throwaway server with
// three mailboxes (ann and ben, the members to be, and cy, an outsider)
// and a group mailbox "desk", all made through Administration, Mailboxes.
type groupBed struct {
	e        *env
	admin    *client
	url, dom string
	ann, ben string
	cy, desk string
	pw       string
	groupID  string
	// ids are the mail server's account ids of ann, ben and cy.
	ids        map[string]string
	remote     *mailprov.Client
	adminToken string
}

func newGroupBed(t *testing.T, tweak ...func(*config.Config)) *groupBed {
	url, tok := os.Getenv("MAIL_TEST_JMAP_URL"), os.Getenv("MAIL_TEST_ADMIN_TOKEN")
	if url == "" || tok == "" {
		t.Skip("needs the throwaway mail server (scripts/mail-server.sh) with its API key")
	}
	e := newEnv(t, append([]func(*config.Config){func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20, ProvisionURL: url, ProvisionToken: tok}
	}}, tweak...)...)
	e.user("boss", true, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	b := &groupBed{e: e, admin: admin, url: url, pw: "a-long-password-1", remote: mailprov.NewClient(url, tok, nil), adminToken: tok}
	b.dom = "grp-" + hex.EncodeToString(suffix) + ".test"
	d := must(t, admin.do("POST", "/api/v1/admin/mail/domains", map[string]string{"name": b.dom}), 201)
	domID := d.body["id"].(string)
	t.Cleanup(func() { wipeDomain(t, b.remote, domID) })
	base := "/api/v1/admin/mail/domains/" + domID
	b.ids = map[string]string{}
	for _, n := range []string{"ann", "ben", "cy"} {
		r := must(t, admin.do("POST", base+"/mailboxes", map[string]any{"name": n, "fullName": strings.ToUpper(n[:1]) + n[1:] + " Example", "password": b.pw, "quotaMb": 0}), 201)
		b.ids[n], _ = r.body["id"].(string)
		testenv.MailLogin(t, n+"@"+b.dom, b.pw)
	}
	b.ann, b.ben, b.cy, b.desk = "ann@"+b.dom, "ben@"+b.dom, "cy@"+b.dom, "desk@"+b.dom
	g := must(t, admin.do("POST", base+"/groups", map[string]any{"name": "desk", "fullName": "Front desk", "quotaMb": 0}), 201)
	b.groupID = g.body["id"].(string)
	b.members(t, b.ann, b.ben)
	// Before the domain is wiped: the group goes first, through
	// Administration (its members lose it, then it is deleted; a group
	// still linked to members is not destroyed with the domain's
	// accounts).
	t.Cleanup(func() { admin.do("DELETE", "/api/v1/admin/mail/groups/"+b.groupID, nil) })
	return b
}

// members sets the group's members through Hearth's Administration API.
func (b *groupBed) members(t *testing.T, addresses ...string) {
	t.Helper()
	must(t, b.admin.do("PUT", "/api/v1/admin/mail/groups/"+b.groupID+"/members", map[string]any{"members": addresses}), 204)
}

// TestGroupMailboxOnServer is the proof (the comment at the top).
func TestGroupMailboxOnServer(t *testing.T) {
	b := newGroupBed(t)
	ann, ben, cy := directAs(t, b.url, b.ann, b.pw), directAs(t, b.url, b.ben, b.pw), directAs(t, b.url, b.cy, b.pw)
	tr := startTrace(t, b.url, b.adminToken)
	run := fmt.Sprintf("g%d", time.Now().UnixNano()%1e9)

	// 1. The session: the group mailbox is an account the member can use.
	s := ann.session()
	g := s.accountNamed(b.desk)
	if g == "" {
		t.Fatalf("the member's session does not list the group mailbox: %+v", s.Accounts)
	}
	own := s.PrimaryAccounts["urn:ietf:params:jmap:mail"]
	if g == own || s.Accounts[g].IsPersonal || s.Accounts[g].IsReadOnly {
		t.Fatalf("the group account: %+v (own %s)", s.Accounts[g], own)
	}
	t.Logf("FACT session: a member's session lists the group mailbox as account %s, name %q, isPersonal=false, isReadOnly=false, beside the member's own (%s); Hearth's group id is %s", g, s.Accounts[g].Name, own, b.groupID)
	if out := cy.session().accountNamed(b.desk); out != "" {
		t.Fatal("someone who is not a member has the group mailbox in the session")
	}
	benOwn := ben.session().PrimaryAccounts["urn:ietf:params:jmap:mail"]

	// 2. Its folders and the member's rights in them.
	r, _ := ann.call([]any{"Mailbox/get", map[string]any{"accountId": g}, "m"})
	var names []string
	var rights any
	for _, x := range r["m"].args["list"].([]any) {
		m := x.(map[string]any)
		names = append(names, fmt.Sprint(m["name"]))
		if m["role"] == "inbox" {
			rights = m["myRights"]
		}
	}
	sort.Strings(names)
	gf := ann.folders(g)
	if gf["inbox"] == "" {
		t.Fatalf("the group mailbox has no Inbox: %v", names)
	}
	t.Logf("FACT folders: the group mailbox's folders for a member: %v; myRights on its Inbox: %v", names, rights)
	if asMap(rights)["mayShare"] != false || asMap(rights)["mayReadItems"] != true || asMap(rights)["mayAddItems"] != true {
		t.Errorf("a member's rights are no longer everything but sharing: %v", rights)
	}

	// 3. Mail to the group's address lands in the group mailbox, not in
	// the members' own inboxes.
	subject := "To the desk " + run
	cyOwn := cy.session().PrimaryAccounts["urn:ietf:params:jmap:mail"]
	cyID, _, _ := cy.identityOf(cyOwn, b.cy)
	if refusal := cy.send(cyOwn, cyID, post{from: b.cy, to: b.desk, subject: subject}); refusal != "" {
		t.Fatalf("mail to the group's address was not sent: %s", refusal)
	}
	var got []groupMail
	eventually(t, "the message in the group mailbox", 20*time.Second, func() bool {
		got, _ = ben.find(g, subject)
		return len(got) == 1 && got[0].Boxes[gf["inbox"]]
	})
	inOwn, _ := ben.find(benOwn, subject)
	t.Logf("FACT delivery: mail to %s is in the group mailbox's Inbox (1 copy); copies in a member's own mailbox: %d", b.desk, len(inOwn))
	id := got[0].ID

	// 4. Reading it, with the member's own sign-in.
	tr.during(t, "JMAP read by ben (Email/get with the body)", func() {
		r, _ := ben.call([]any{"Email/get", map[string]any{"accountId": g, "ids": []string{id}, "properties": []string{"subject", "bodyValues", "textBody", "keywords"}, "fetchTextBodyValues": true}, "b"})
		list, _ := r["b"].args["list"].([]any)
		if len(list) != 1 || asMap(list[0])["subject"] != subject {
			t.Fatalf("the member could not read the group's message: %+v", r["b"])
		}
	})

	// 5. Flags: one state for everyone, or one per member?
	tr.during(t, "JMAP flag by ben (Email/set keywords)", func() {
		r, _ := ben.call([]any{"Email/set", map[string]any{"accountId": g, "update": map[string]any{id: map[string]any{"keywords/$seen": true, "keywords/$flagged": true}}}, "s"})
		if r["s"].errType != "" || asMap(r["s"].args["notUpdated"])[id] != nil {
			t.Fatalf("the member could not flag the group's message: %+v", r["s"])
		}
	})
	seenByAnn, _ := ann.find(g, subject)
	if len(seenByAnn) != 1 {
		t.Fatalf("the other member does not see the message: %v", seenByAnn)
	}
	shared := seenByAnn[0].Keywords["$seen"] && seenByAnn[0].Keywords["$flagged"]
	t.Logf("FACT flags: after ben marked the message read and starred, ann sees keywords %v: read and star are %s", seenByAnn[0].Keywords, map[bool]string{true: "one state shared by all members", false: "kept per member"}[shared])
	if !shared {
		t.Errorf("read and star are no longer shared between members: Hearth's docs and manual say they are")
	}
	ben.call([]any{"Email/set", map[string]any{"accountId": g, "update": map[string]any{id: map[string]any{"keywords/$flagged": nil}}}, "s"})
	if after, _ := ann.find(g, subject); len(after) != 1 || after[0].Keywords["$flagged"] {
		t.Fatalf("the star was not cleared for the other member: %v", after)
	}

	// 6. Folders of the group: a member makes one and moves mail into it.
	r, _ = ben.call([]any{"Mailbox/set", map[string]any{"accountId": g, "create": map[string]any{"f": map[string]any{"name": "Done", "parentId": nil}}}, "c"})
	done, _ := asMap(asMap(r["c"].args["created"])["f"])["id"].(string)
	if done == "" {
		t.Fatalf("a member could not make a folder in the group mailbox: %+v", r["c"])
	}
	tr.during(t, "JMAP move by ben (Email/set mailboxIds)", func() {
		r, _ := ben.call([]any{"Email/set", map[string]any{"accountId": g, "update": map[string]any{id: map[string]any{"mailboxIds/" + gf["inbox"]: nil, "mailboxIds/" + done: true}}}, "s"})
		if r["s"].errType != "" || asMap(r["s"].args["notUpdated"])[id] != nil {
			t.Fatalf("the member could not move the group's message: %+v", r["s"])
		}
	})
	if moved, _ := ann.find(g, subject); len(moved) != 1 || !moved[0].Boxes[done] || moved[0].Boxes[gf["inbox"]] {
		t.Fatalf("the other member does not see the move: %v", moved)
	}
	t.Logf("FACT move: a member makes folders in the group mailbox and moves its mail; the other member sees both")

	// 7. Sending as the group. Which identities, from which account, and
	// what the recipient sees.
	ownIdentity, ownAll, _ := ann.identityOf(own, b.desk)
	groupIdentity, groupAll, refused := ann.identityOf(g, b.desk)
	t.Logf("FACT identities: ann's own account may send as %v; the group account's identities for ann: %v (refusal %q)", ownAll, groupAll, refused)
	if ownIdentity == "" {
		t.Errorf("the member's own account no longer has the group's address as an identity")
	}
	if groupIdentity == "" {
		t.Fatalf("the group account has no identity for its own address: Hearth sends the group's mail from it")
	}
	fromGroup := "From the desk " + run
	tr.during(t, "JMAP send by ann from the group account (EmailSubmission/set)", func() {
		if refusal := ann.send(g, groupIdentity, post{from: b.desk, fromName: "Front desk", to: b.cy, subject: fromGroup}); refusal != "" {
			t.Fatalf("a member could not send from the group mailbox: %s", refusal)
		}
	})
	var arrived []groupMail
	eventually(t, "the group's message at the recipient", 20*time.Second, func() bool {
		arrived, _ = cy.find(cyOwn, fromGroup)
		return len(arrived) == 1
	})
	t.Logf("FACT send: sent by ann from the group account: the recipient sees From %q <%s>, Sender %q (the server adds none)", arrived[0].FromName, arrived[0].From, arrived[0].Sender)
	if arrived[0].From != b.desk {
		t.Errorf("From is %s, not the group's address", arrived[0].From)
	}
	if sentCopy, _ := ben.find(g, fromGroup); len(sentCopy) != 1 || !sentCopy[0].Boxes[ann.folders(g)["sent"]] {
		t.Errorf("the copy is not in the group's Sent for the other member: %v", sentCopy)
	} else {
		t.Logf("FACT sent copy: the sent message is in the group mailbox's Sent, where every member sees it")
	}
	// With the member named in Sender (RFC 5322 3.6.2: the mailbox of the
	// agent who sent it, when that is not the author).
	withSender := "From the desk by Ann " + run
	refusal := ann.send(g, groupIdentity, post{from: b.desk, fromName: "Front desk", sender: b.ann, to: b.cy, subject: withSender})
	if refusal != "" {
		t.Logf("FACT sender: a message from the group with Sender: the member is refused: %s", refusal)
	} else {
		eventually(t, "the message with a Sender at the recipient", 20*time.Second, func() bool {
			arrived, _ = cy.find(cyOwn, withSender)
			return len(arrived) == 1
		})
		t.Logf("FACT sender: with the member set as Sender by the client, the recipient sees From <%s>, Sender <%s>; the group's Sent copy keeps it too", arrived[0].From, arrived[0].Sender)
		if arrived[0].Sender != b.ann {
			t.Errorf("the Sender header the client set did not reach the recipient: %q", arrived[0].Sender)
		}
		if kept, _ := ben.find(g, withSender); len(kept) != 1 || kept[0].Sender != b.ann {
			t.Errorf("the group's Sent copy does not name the member who sent it: %v", kept)
		}
	}
	// A Sender naming someone else: does the server check it?
	forged := "From the desk by Ben says Ann " + run
	if refusal := ann.send(g, groupIdentity, post{from: b.desk, sender: b.ben, to: b.cy, subject: forged}); refusal != "" {
		t.Logf("FACT sender check: a Sender naming another member is refused: %s", refusal)
	} else {
		t.Logf("FACT sender check: a Sender naming another member is accepted: the server does not check the Sender header, the client is trusted with it")
	}
	// And from the member's own account with the group's address (what
	// Hearth's composer could do before this change).
	fromOwn := "From the desk, own account " + run
	if refusal := ann.send(own, ownIdentity, post{from: b.desk, to: b.cy, subject: fromOwn}); refusal != "" {
		t.Logf("FACT send from own account as the group: refused: %s", refusal)
	} else {
		copies, _ := ben.find(g, fromOwn)
		t.Logf("FACT send from own account as the group: accepted; the sent copy is in the member's own Sent, copies in the group mailbox: %d", len(copies))
	}
	// Someone who is not a member cannot send as the group.
	if _, _, refused := cy.identityOf(g, b.desk); refused == "" {
		t.Errorf("someone who is not a member read the group account's identities")
	} else {
		t.Logf("FACT outsider: someone who is not a member is refused the group account: %s", refused)
	}

	// 8. IMAP with the member's own login.
	imapAddr := os.Getenv("MAIL_TEST_IMAP")
	var held *imapclient.Client
	groupInbox := ""
	if imapAddr == "" {
		t.Logf("FACT imap: NOT PROVEN in this run: the throwaway server has no plain IMAP listener (MAIL_TEST_IMAP)")
	} else {
		ic := imapLogin(t, imapAddr, b.ben, b.pw)
		if ns, err := ic.Namespace().Wait(); err == nil {
			t.Logf("FACT imap namespace: personal %v, other users %v, shared %v", ns.Personal, ns.Other, ns.Shared)
		} else {
			t.Logf("FACT imap namespace: %v", err)
		}
		list, err := ic.List("", "*", nil).Collect()
		if err != nil {
			t.Fatal(err)
		}
		var shown []string
		for _, l := range list {
			if strings.Contains(l.Mailbox, b.desk) {
				shown = append(shown, l.Mailbox)
				if strings.HasSuffix(l.Mailbox, "/Inbox") || strings.HasSuffix(l.Mailbox, "/INBOX") {
					groupInbox = l.Mailbox
				}
			}
		}
		sort.Strings(shown)
		t.Logf("FACT imap list: the group mailbox's folders for a member: %v", shown)
		if groupInbox == "" {
			t.Fatalf("the group's Inbox is not in the member's IMAP list: %v", shown)
		}
		viaIMAP := "To the desk over IMAP " + run
		if refusal := cy.send(cyOwn, cyID, post{from: b.cy, to: b.desk, subject: viaIMAP}); refusal != "" {
			t.Fatal(refusal)
		}
		eventually(t, "the second message in the group mailbox", 20*time.Second, func() bool {
			m, _ := ann.find(g, viaIMAP)
			return len(m) == 1
		})
		var uid imap.UID
		tr.during(t, "IMAP open and read by ben (SELECT, FETCH)", func() {
			if _, err := ic.Select(groupInbox, nil).Wait(); err != nil {
				t.Fatalf("SELECT %s: %v", groupInbox, err)
			}
			found, err := ic.UIDSearch(&imap.SearchCriteria{Header: []imap.SearchCriteriaHeaderField{{Key: "Subject", Value: viaIMAP}}}, nil).Wait()
			if err != nil || len(found.AllUIDs()) != 1 {
				t.Fatalf("SEARCH in the group's Inbox: %v %v", found, err)
			}
			uid = found.AllUIDs()[0]
			msgs, err := ic.Fetch(imap.UIDSetNum(uid), &imap.FetchOptions{Envelope: true, Flags: true, BodySection: []*imap.FetchItemBodySection{{Peek: true}}}).Collect()
			if err != nil || len(msgs) != 1 || msgs[0].Envelope.Subject != viaIMAP {
				t.Fatalf("FETCH: %v %v", msgs, err)
			}
		})
		tr.during(t, "IMAP flag by ben (STORE +FLAGS \\Flagged)", func() {
			if err := ic.Store(imap.UIDSetNum(uid), &imap.StoreFlags{Op: imap.StoreFlagsAdd, Flags: []imap.Flag{imap.FlagFlagged}}, nil).Close(); err != nil {
				t.Fatalf("STORE: %v", err)
			}
		})
		if m, _ := ann.find(g, viaIMAP); len(m) != 1 || !m[0].Keywords["$flagged"] {
			t.Errorf("a star set over IMAP is not seen by the other member over JMAP: %v", m)
		}
		doneName := strings.TrimSuffix(strings.TrimSuffix(groupInbox, "Inbox"), "INBOX") + "Done"
		tr.during(t, "IMAP move by ben (MOVE to Done)", func() {
			if _, err := ic.Move(imap.UIDSetNum(uid), doneName).Wait(); err != nil {
				t.Fatalf("MOVE to %s: %v", doneName, err)
			}
		})
		if m, _ := ann.find(g, viaIMAP); len(m) != 1 || !m[0].Boxes[done] {
			t.Errorf("a move over IMAP is not seen over JMAP: %v", m)
		}
		t.Logf("FACT imap: a member opens %q with the member's own login, reads, stars and moves (to %q); the other member sees it over JMAP", groupInbox, doneName)
		// A connection left open on the group's Inbox, for the removal.
		held = imapLogin(t, imapAddr, b.ben, b.pw)
		if _, err := held.Select(groupInbox, nil).Wait(); err != nil {
			t.Fatal(err)
		}
	}

	// 9. A member removed in Hearth: when does access end?
	stream := ben.follow(t)
	time.Sleep(500 * time.Millisecond)
	before := stream.mark()
	ann.call([]any{"Email/set", map[string]any{"accountId": g, "update": map[string]any{id: map[string]any{"keywords/$flagged": true}}}, "s"})
	eventually(t, "a push for the group mailbox on the member's stream", 10*time.Second, func() bool { return stream.mentions(g, before) > 0 })
	t.Logf("FACT push: a member's own push stream (EventSource) carries the group mailbox's changes, under the group's account id")
	_, stateBefore := ben.call([]any{"Mailbox/get", map[string]any{"accountId": benOwn, "ids": []string{}}, "m"})

	removed := time.Now()
	b.members(t, b.ann)
	took := time.Since(removed)
	var refusedAs string
	tr.during(t, "JMAP by ben after removal (Email/query on the group account)", func() {
		_, refusedAs = ben.find(g, subject)
	})
	first := time.Since(removed)
	if refusedAs == "" {
		// Not at once: how long, then?
		eventually(t, "the removed member refused", 15*time.Minute, func() bool {
			_, refusedAs = ben.find(g, subject)
			return refusedAs != ""
		})
		t.Errorf("a removed member kept JMAP access for %v: Hearth's docs say it ends at once", time.Since(removed).Round(time.Second))
	}
	_, stateAfter := ben.call([]any{"Mailbox/get", map[string]any{"accountId": benOwn, "ids": []string{}}, "m"})
	listed := ben.session().accountNamed(b.desk) != ""
	t.Logf("FACT removal JMAP: Hearth's change took %v; the removed member's first request on the group account (%v after the change began) is refused as %q; the session lists the group: %v; sessionState on the member's own requests before %q, after %q",
		took.Round(time.Millisecond), first.Round(time.Millisecond), refusedAs, listed, stateBefore, stateAfter)
	if listed {
		t.Errorf("the removed member's session still lists the group mailbox")
	}
	if stateBefore == stateAfter {
		t.Errorf("sessionState did not change with the membership: Hearth's kept session would not notice until it runs out")
	}
	if _, _, refused := ben.identityOf(g, b.desk); refused == "" {
		t.Errorf("the removed member still reads the group account's identities")
	}
	if id, all, _ := ben.identityOf(benOwn, b.desk); id != "" {
		t.Errorf("the removed member's own account still sends as the group: %v", all)
	}
	// The stream that was open before the removal.
	mark := stream.mark()
	ann.call([]any{"Email/set", map[string]any{"accountId": g, "update": map[string]any{id: map[string]any{"keywords/$flagged": nil}}}, "s"})
	time.Sleep(3 * time.Second)
	t.Logf("FACT removal push: on the removed member's push stream opened before the removal, events naming the group account after a later change: %d (an event carries state strings only, never mail)", stream.mentions(g, mark))
	// An upload to the group account.
	up, _ := http.NewRequest("POST", b.url+"/jmap/upload/"+g+"/", strings.NewReader("x"))
	up.Header.Set("Authorization", ben.authz)
	up.Header.Set("Content-Type", "text/plain")
	if res, err := http.DefaultClient.Do(up); err == nil {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 300))
		res.Body.Close()
		t.Logf("FACT removal upload: the removed member's upload to the group account's upload address answers HTTP %d %s", res.StatusCode, body)
	}
	// The same upload by someone who never was a member.
	up, _ = http.NewRequest("POST", b.url+"/jmap/upload/"+g+"/", strings.NewReader("x"))
	up.Header.Set("Authorization", cy.authz)
	up.Header.Set("Content-Type", "text/plain")
	if res, err := http.DefaultClient.Do(up); err == nil {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 300))
		res.Body.Close()
		t.Logf("FACT outsider upload: an upload to the group account's upload address by someone who never was a member answers HTTP %d %s", res.StatusCode, body)
	}
	if held != nil {
		// The open connection, the group's Inbox still selected.
		_, fetchErr := held.Fetch(imap.SeqSetNum(1), &imap.FetchOptions{Envelope: true}).Collect()
		storeErr := held.Store(imap.SeqSetNum(1), &imap.StoreFlags{Op: imap.StoreFlagsAdd, Flags: []imap.Flag{imap.FlagSeen}}, nil).Close()
		var selectErr error
		tr.during(t, "IMAP by ben after removal (SELECT the group's Inbox again)", func() {
			_, selectErr = held.Select(groupInbox, nil).Wait()
		})
		fresh := imapLogin(t, imapAddr, b.ben, b.pw)
		list, _ := fresh.List("", "*", nil).Collect()
		still := 0
		for _, l := range list {
			if strings.Contains(l.Mailbox, b.desk) {
				still++
			}
		}
		t.Logf("FACT removal IMAP: on a connection that had the group's Inbox open before the removal: FETCH err=%v, STORE err=%v, SELECT again err=%v; a new connection lists %d of the group's folders (%v after the change)",
			fetchErr, storeErr, selectErr, still, time.Since(removed).Round(time.Millisecond))
		if selectErr == nil || still != 0 {
			t.Errorf("the removed member can still open the group mailbox over IMAP")
		}
	}

	// 10. A member added: how soon?
	added := time.Now()
	b.members(t, b.ann, b.ben)
	back := ben.session().accountNamed(b.desk) != ""
	t.Logf("FACT added: %v after Hearth's change began the new member's session lists the group mailbox: %v", time.Since(added).Round(time.Millisecond), back)
	if !back {
		t.Errorf("a member added does not have the group mailbox at once")
	}

	// 11. The server's audit log: who did what in the group mailbox.
	auditLog(t, b)
}

// imapLogin signs in over the throwaway server's IMAP listener, with
// STARTTLS as a mail program does (the server takes no password on a
// clear connection; its certificate is its own, for a made-up name).
func imapLogin(t *testing.T, addr, login, password string) *imapclient.Client {
	t.Helper()
	c, err := imapclient.DialStartTLS(addr, &imapclient.Options{TLSConfig: &tls.Config{InsecureSkipVerify: true}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if err := c.Login(login, password).Wait(); err != nil {
		t.Fatalf("IMAP sign-in as %s: %v", login, err)
	}
	return c
}

// auditLog writes the server's audit records about the group's address
// (hearth-mail:AuditEvent, read with the admin's key) to the log.
func auditLog(t *testing.T, b *groupBed) {
	post := func(calls ...[]any) map[string]map[string]any {
		body, _ := json.Marshal(map[string]any{"using": []string{"urn:ietf:params:jmap:core", "urn:hearth-mail:jmap"}, "methodCalls": calls})
		req, _ := http.NewRequest("POST", b.url+"/jmap/", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+b.adminToken)
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		var r struct {
			MethodResponses [][]json.RawMessage `json:"methodResponses"`
		}
		if json.Unmarshal(raw, &r) != nil {
			t.Logf("FACT audit: the audit log did not answer: HTTP %d %.300s", res.StatusCode, raw)
			return nil
		}
		out := map[string]map[string]any{}
		for _, m := range r.MethodResponses {
			var name, id string
			var args map[string]any
			_ = json.Unmarshal(m[0], &name)
			_ = json.Unmarshal(m[1], &args)
			_ = json.Unmarshal(m[2], &id)
			if name == "error" {
				t.Logf("FACT audit: %s refused: %v", id, args)
			}
			out[id] = args
		}
		return out
	}
	// The admin's own account id, which the audit methods name.
	var own string
	if req, err := http.NewRequest("GET", b.url+"/jmap/session", nil); err == nil {
		req.Header.Set("Authorization", "Bearer "+b.adminToken)
		if res, err := http.DefaultClient.Do(req); err == nil {
			var s directSession
			_ = json.NewDecoder(res.Body).Decode(&s)
			res.Body.Close()
			for _, id := range s.PrimaryAccounts {
				own = id
			}
		}
	}
	r := post([]any{"hearth-mail:AuditEvent/query", map[string]any{"accountId": own, "limit": 200}, "q"})
	ids, _ := r["q"]["ids"].([]any)
	if len(ids) == 0 {
		t.Logf("FACT audit: the audit log returned no records (%v)", r["q"])
		return
	}
	g := post([]any{"hearth-mail:AuditEvent/get", map[string]any{"accountId": own, "ids": ids}, "g"})
	list, _ := g["g"]["list"].([]any)
	about := 0
	kinds := map[string]int{}
	for _, x := range list {
		raw, _ := json.Marshal(x)
		if !strings.Contains(string(raw), b.dom) {
			continue
		}
		about++
		rec := asMap(x)
		kind := fmt.Sprint(rec["action"]) + " " + fmt.Sprint(asMap(rec["target"])["kind"])
		kinds[kind]++
		// The sends as the group are the per-member records there are;
		// the rest (accounts made, members set) only counted.
		if strings.Contains(string(raw), "Sent as") || strings.Contains(string(raw), "EmailSubmission") {
			t.Logf("AUDIT %s", raw)
		}
	}
	t.Logf("FACT audit: %d audit records name this test's domain, by action and target: %v", about, kinds)
}
