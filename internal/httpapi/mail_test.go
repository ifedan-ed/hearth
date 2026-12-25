package httpapi_test

import (
	"context"
	"crypto/tls"
	"fmt"
	"net/mail"
	"strings"
	"testing"
	"time"

	"hearth/internal/config"
	hmail "hearth/internal/mail"
	"hearth/internal/testenv"
)

// The mail API against a real JMAP server: a throwaway Hearth Mail
// (scripts/mail-server.sh) with three test mailboxes, never a live one.
// One Hearth person connects two of them and every feature that needs
// Hearth runs end to end: the proxy, push to the event stream, snooze,
// send later, remind if no reply (on the scheduler, to the second),
// invitations into Hearth Calendar with the answer mailed back,
// contacts, files, search.

type mailUser struct{ login, password string }

func mailTestEnv(t *testing.T) (string, []mailUser) {
	t.Helper()
	env := testenv.Mail(t, "MAIL_TEST_JMAP_URL", "MAIL_TEST_USERS")
	base := env[0]
	var users []mailUser
	for _, pair := range strings.Fields(env[1]) {
		l, p, _ := strings.Cut(pair, ":")
		users = append(users, mailUser{l, p})
	}
	if len(users) < 3 {
		t.Fatal("MAIL_TEST_USERS needs three accounts")
	}
	return base, users
}

// jm sends JMAP calls through Hearth's proxy and returns the responses
// by call id.
func (c *client) jm(acct int, calls ...[]any) map[string]map[string]any {
	c.e.t.Helper()
	r := c.do("POST", fmt.Sprintf("/api/v1/mail/accounts/%d/jmap", acct), map[string]any{
		"using": []string{"urn:ietf:params:jmap:core", "urn:ietf:params:jmap:mail", "urn:ietf:params:jmap:submission"}, "methodCalls": calls})
	must(c.e.t, r, 200)
	out := map[string]map[string]any{}
	for _, m := range r.body["methodResponses"].([]any) {
		inv := m.([]any)
		if inv[0] == "error" {
			c.e.t.Fatalf("JMAP error for %v: %v", inv[2], inv[1])
		}
		if _, dup := out[inv[2].(string)]; !dup {
			out[inv[2].(string)] = inv[1].(map[string]any)
		}
	}
	return out
}

// boxes is an account's mailbox ids by role (and by name for those
// without one).
func (c *client) boxes(acct int, jacct string) map[string]string {
	r := c.jm(acct, []any{"Mailbox/get", map[string]any{"accountId": jacct}, "m"})
	out := map[string]string{}
	for _, m := range r["m"]["list"].([]any) {
		mb := m.(map[string]any)
		if role, ok := mb["role"].(string); ok && role != "" {
			out[role] = mb["id"].(string)
		}
		out["name:"+mb["name"].(string)] = mb["id"].(string)
	}
	return out
}

// folder finds or makes a top-level folder by name.
func (c *client) folder(acct int, jacct, name string) string {
	if id := c.boxes(acct, jacct)["name:"+name]; id != "" {
		return id
	}
	r := c.jm(acct, []any{"Mailbox/set", map[string]any{"accountId": jacct, "create": map[string]any{"f": map[string]any{"name": name, "parentId": nil}}}, "c"})
	return r["c"]["created"].(map[string]any)["f"].(map[string]any)["id"].(string)
}

// eventually polls until ok or the deadline.
func eventually(t *testing.T, what string, d time.Duration, ok func() bool) {
	t.Helper()
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		if ok() {
			return
		}
		time.Sleep(150 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// query finds email ids in a mailbox matching a subject.
func (c *client) query(acct int, jacct, box, subject string) []string {
	f := map[string]any{"inMailbox": box}
	if subject != "" {
		f = map[string]any{"operator": "AND", "conditions": []any{map[string]any{"inMailbox": box}, map[string]any{"subject": subject}}}
	}
	r := c.jm(acct, []any{"Email/query", map[string]any{"accountId": jacct, "filter": f}, "q"})
	var ids []string
	for _, id := range r["q"]["ids"].([]any) {
		ids = append(ids, id.(string))
	}
	return ids
}

// send mails a plain message from one account through Hearth's proxy.
func (c *client) send(acct int, jacct, from, to, subject, body string) string {
	c.e.t.Helper()
	return c.sent(acct, jacct, from, to, subject, body)["id"].(string)
}

// sent is send with all the server says of the message it made.
func (c *client) sent(acct int, jacct, from, to, subject, body string) map[string]any {
	c.e.t.Helper()
	b := c.boxes(acct, jacct)
	ids := c.jm(acct, []any{"Identity/get", map[string]any{"accountId": jacct}, "i"})["i"]["list"].([]any)
	identity := ids[0].(map[string]any)["id"].(string)
	r := c.jm(acct,
		[]any{"Email/set", map[string]any{"accountId": jacct, "create": map[string]any{"d": map[string]any{
			"mailboxIds": map[string]bool{b["drafts"]: true}, "keywords": map[string]bool{"$draft": true, "$seen": true},
			"from": []map[string]string{{"email": from}}, "to": []map[string]string{{"email": to}}, "subject": subject,
			"bodyValues": map[string]any{"t": map[string]string{"value": body}}, "textBody": []map[string]string{{"partId": "t", "type": "text/plain"}}}}}, "e"},
		[]any{"EmailSubmission/set", map[string]any{"accountId": jacct, "create": map[string]any{"s": map[string]any{"identityId": identity, "emailId": "#d"}},
			"onSuccessUpdateEmail": map[string]any{"#s": map[string]any{"mailboxIds/" + b["drafts"]: nil, "mailboxIds/" + b["sent"]: true, "keywords/$draft": nil}}}, "s"})
	created, _ := r["e"]["created"].(map[string]any)
	if created == nil || r["s"]["created"] == nil {
		c.e.t.Fatalf("not sent: %v", r)
	}
	return created["d"].(map[string]any)
}

func TestMailAPI(t *testing.T) {
	base, users := mailTestEnv(t)
	e := newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.runJobs()
	go e.app.Mail.Run(ctx)

	// The test server lives across runs: every subject carries this run's
	// mark, so a run sees only its own mail.
	run := fmt.Sprintf("r%d", time.Now().UnixNano()%1e9)
	ada := e.user("ada", false, "user")
	e.user("gus", false, "guest")
	c := e.client()
	must(t, c.signin("ada", pw), 200)
	// Her Hearth address is her first mailbox's, as Maintainer's is his.
	e.setProfile("ada", "Ada Lovelace", users[0].login)

	// A guest has no mail.
	g := e.client()
	must(t, g.signin("gus", pw), 200)
	must(t, g.do("GET", "/api/v1/mail/accounts", nil), 403)

	// Wrong password: refused before anything is stored.
	r := c.do("POST", "/api/v1/mail/accounts", map[string]string{"address": base, "username": users[0].login, "secret": "wrong", "auth": "password"})
	if r.status != 400 || r.code() != "wrong_secret" {
		t.Fatalf("wrong password: %d %s", r.status, r.raw)
	}
	a1 := int(must(t, c.do("POST", "/api/v1/mail/accounts", map[string]string{"address": base, "username": users[0].login, "secret": users[0].password, "auth": "password"}), 201).body["account"].(map[string]any)["id"].(float64))
	a2 := int(must(t, c.do("POST", "/api/v1/mail/accounts", map[string]string{"address": base, "username": users[1].login, "secret": users[1].password, "auth": "password"}), 201).body["account"].(map[string]any)["id"].(float64))
	// Signing in again renews the same account instead of adding one.
	again := int(must(t, c.do("POST", "/api/v1/mail/accounts", map[string]string{"address": base, "username": users[0].login, "secret": users[0].password, "auth": "password"}), 201).body["account"].(map[string]any)["id"].(float64))
	if again != a1 {
		t.Fatalf("renewal made a new account: %d vs %d", again, a1)
	}
	if n := len(must(t, c.do("GET", "/api/v1/mail/accounts", nil), 200).body["accounts"].([]any)); n != 2 {
		t.Fatalf("%d accounts", n)
	}

	// The session as the browser gets it: Hearth's addresses, no push URL,
	// and no secret anywhere.
	sr := must(t, c.do("GET", fmt.Sprintf("/api/v1/mail/accounts/%d/session", a1), nil), 200)
	if sr.body["apiUrl"] != fmt.Sprintf("/api/v1/mail/accounts/%d/jmap", a1) || sr.body["eventSourceUrl"] != "" {
		t.Fatalf("session: %v %v", sr.body["apiUrl"], sr.body["eventSourceUrl"])
	}
	if strings.Contains(string(sr.raw), users[0].password) {
		t.Fatal("the session carries the password")
	}
	j1 := sr.body["primaryAccounts"].(map[string]any)["urn:ietf:params:jmap:mail"].(string)
	j2 := must(t, c.do("GET", fmt.Sprintf("/api/v1/mail/accounts/%d/session", a2), nil), 200).body["primaryAccounts"].(map[string]any)["urn:ietf:params:jmap:mail"].(string)
	b1 := c.boxes(a1, j1)
	if b1["inbox"] == "" {
		t.Fatalf("no inbox: %v", b1)
	}
	// Someone else's account is not found, through any route.
	e.user("bea", false, "user")
	other := e.client()
	must(t, other.signin("bea", pw), 200)
	must(t, other.do("POST", fmt.Sprintf("/api/v1/mail/accounts/%d/jmap", a1), map[string]any{"using": []string{}, "methodCalls": []any{}}), 404)
	must(t, other.do("GET", fmt.Sprintf("/api/v1/mail/accounts/%d/session", a1), nil), 404)

	// New mail reaches the event stream, counted and worth a notification.
	sub := e.app.Hub.Subscribe(ada.ID, "")
	defer e.app.Hub.Unsubscribe(sub)
	time.Sleep(1500 * time.Millisecond) // the watcher's first look at both accounts
	started := time.Now()
	c.send(a2, j2, users[1].login, users[0].login, "Hello from two"+" "+run, "Lunch on Thursday at 12:30 in the garden.")
	var newMail, unread bool
	eventually(t, "mail.new on the event stream", 15*time.Second, func() bool {
		for {
			select {
			case ev := <-sub.C:
				if ev.Type == "mail.new" && strings.Contains(string(ev.Data), run) {
					newMail = true
				}
				if ev.Type == "mail.unread" && strings.Contains(string(ev.Data), fmt.Sprintf(`"account":%d`, a1)) {
					unread = true
				}
			default:
				return newMail && unread
			}
		}
	})
	t.Logf("new mail on the event stream %v after it was sent", time.Since(started).Round(time.Millisecond))
	boot := must(t, c.do("GET", "/api/v1/mail/boot", nil), 200).body
	if fs := boot["firstScreens"].(map[string]any); len(fs) != 2 {
		t.Fatalf("first screens: %d", len(fs))
	}

	// Snooze: into Snoozed, back at its time to the Inbox, unread, on top.
	hello := c.query(a1, j1, b1["inbox"], "Hello from two"+" "+run)
	if len(hello) != 1 {
		t.Fatalf("hello: %v", hello)
	}
	snoozed := c.folder(a1, j1, "Snoozed")
	until := time.Now().Add(3 * time.Second).Truncate(time.Second)
	must(t, c.do("POST", fmt.Sprintf("/api/v1/mail/accounts/%d/snooze", a1), map[string]any{"emailIds": hello, "snoozedId": snoozed, "until": until, "subject": "Hello from two " + run}), 200)
	c.jm(a1, []any{"Email/set", map[string]any{"accountId": j1, "update": map[string]any{hello[0]: map[string]any{
		"mailboxIds/" + b1["inbox"]: nil, "mailboxIds/" + snoozed: true, "keywords/$seen": true}}}, "u"})
	timed := must(t, c.do("GET", fmt.Sprintf("/api/v1/mail/accounts/%d/timed", a1), nil), 200).body["timed"].([]any)
	if len(timed) != 1 || timed[0].(map[string]any)["kind"] != "snooze" {
		t.Fatalf("timed: %v", timed)
	}
	var back []string
	eventually(t, "the snoozed mail back in the Inbox", 15*time.Second, func() bool {
		back = c.query(a1, j1, b1["inbox"], "Hello from two"+" "+run)
		return len(back) == 1 && back[0] != hello[0]
	})
	t.Logf("snooze came back %v after its time", time.Since(until).Round(time.Millisecond))
	got := c.jm(a1, []any{"Email/get", map[string]any{"accountId": j1, "ids": []string{back[0], hello[0]}, "properties": []string{"keywords", "mailboxIds"}}, "g"})
	list := got["g"]["list"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["keywords"].(map[string]any)["$seen"] != nil {
		t.Fatalf("after snooze: %v (the old copy must be gone by its exact id, the new one unread)", got["g"])
	}
	notes := must(t, c.do("GET", "/api/v1/notifications", nil), 200).body["items"].([]any)
	if len(notes) == 0 || !strings.Contains(notes[0].(map[string]any)["subject"].(string), "Back from snooze") {
		t.Fatalf("notifications: %v", notes)
	}

	// Send later: a message waiting in Scheduled goes out at its time,
	// then sits in Sent; the reminder after it comes back unanswered.
	b2 := c.boxes(a2, j2)
	scheduled := c.folder(a2, j2, "Scheduled")
	ident := c.jm(a2, []any{"Identity/get", map[string]any{"accountId": j2}, "i"})["i"]["list"].([]any)[0].(map[string]any)["id"].(string)
	d := c.jm(a2, []any{"Email/set", map[string]any{"accountId": j2, "create": map[string]any{"d": map[string]any{
		"mailboxIds": map[string]bool{scheduled: true}, "keywords": map[string]bool{"$draft": true, "$seen": true},
		"from": []map[string]string{{"email": users[1].login}}, "to": []map[string]string{{"email": users[2].login}}, "subject": "Later please" + " " + run,
		"bodyValues": map[string]any{"t": map[string]string{"value": "Sent by the scheduler."}}, "textBody": []map[string]string{{"partId": "t", "type": "text/plain"}}}}}, "e"})
	later := d["e"]["created"].(map[string]any)["d"].(map[string]any)["id"].(string)
	at := time.Now().Add(3 * time.Second).Truncate(time.Second)
	remindAt := at.Add(3 * time.Second)
	must(t, c.do("POST", fmt.Sprintf("/api/v1/mail/accounts/%d/send-later", a2), map[string]any{"emailId": later, "identityId": ident, "at": at, "remindAt": remindAt, "subject": "Later please" + " " + run}), 200)
	eventually(t, "the scheduled mail in Sent", 15*time.Second, func() bool {
		return len(c.query(a2, j2, b2["sent"], "Later please"+" "+run)) == 1
	})
	t.Logf("send later went out %v after its time", time.Since(at).Round(time.Millisecond))
	if n := len(c.query(a2, j2, scheduled, "")); n != 0 {
		t.Fatalf("%d left in Scheduled", n)
	}
	eventually(t, "the unanswered message back with $remind", 20*time.Second, func() bool {
		ids := c.query(a2, j2, b2["inbox"], "Later please"+" "+run)
		if len(ids) != 1 {
			return false
		}
		g := c.jm(a2, []any{"Email/get", map[string]any{"accountId": j2, "ids": ids, "properties": []string{"keywords"}}, "g"})
		return g["g"]["list"].([]any)[0].(map[string]any)["keywords"].(map[string]any)["$remind"] == true
	})

	// An invitation from test2 to test1: the card, Accept into Hearth
	// Calendar, and the REPLY mailed back from test1.
	ics := fmt.Sprintf("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Test//EN\r\nMETHOD:REQUEST\r\nBEGIN:VEVENT\r\nUID:plan-%d@example.org\r\nDTSTAMP:20261120T090000Z\r\n"+
		"DTSTART:20270115T100000Z\r\nDTEND:20270115T110000Z\r\nSUMMARY:Planning %s\r\nLOCATION:https://meet.jit.si/hearth-plan\r\nSEQUENCE:0\r\n"+
		"ORGANIZER;CN=Test Two:mailto:%s\r\nATTENDEE;CN=Test One;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:%s\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n",
		time.Now().UnixNano(), run, users[1].login, users[0].login)
	raw, err := hmail.Compose(mail.Address{Name: "Test Two", Address: users[1].login}, &mail.Address{Address: users[0].login},
		hmail.Message{Subject: "Invitation: Planning " + run, Text: "Planning on 15 January", Calendar: []byte(ics), Method: "REQUEST"})
	if err != nil {
		t.Fatal(err)
	}
	up := c.do("POST", fmt.Sprintf("/api/v1/mail/accounts/%d/upload/%s", a2, j2), raw)
	blob := must(t, up, 200).body["blobId"].(string)
	c.jm(a2,
		[]any{"Email/import", map[string]any{"accountId": j2, "emails": map[string]any{"i": map[string]any{"blobId": blob, "mailboxIds": map[string]bool{b2["drafts"]: true}, "keywords": map[string]bool{"$draft": true}}}}, "im"},
		[]any{"EmailSubmission/set", map[string]any{"accountId": j2, "create": map[string]any{"s": map[string]any{"identityId": ident, "emailId": "#i"}},
			"onSuccessUpdateEmail": map[string]any{"#s": map[string]any{"mailboxIds/" + b2["drafts"]: nil, "mailboxIds/" + b2["sent"]: true, "keywords/$draft": nil}}}, "s"})
	var inviteID string
	eventually(t, "the invitation in test1's inbox", 15*time.Second, func() bool {
		ids := c.query(a1, j1, b1["inbox"], "Invitation: Planning"+" "+run)
		if len(ids) == 1 {
			inviteID = ids[0]
		}
		return inviteID != ""
	})
	parts := c.jm(a1, []any{"Email/get", map[string]any{"accountId": j1, "ids": []string{inviteID}, "properties": []string{"attachments"}}, "g"})
	var icsBlob string
	for _, p := range parts["g"]["list"].([]any)[0].(map[string]any)["attachments"].([]any) {
		pm := p.(map[string]any)
		if strings.HasPrefix(pm["type"].(string), "text/calendar") || strings.HasSuffix(fmt.Sprint(pm["name"]), ".ics") {
			icsBlob = pm["blobId"].(string)
		}
	}
	if icsBlob == "" {
		t.Fatalf("no calendar part: %v", parts)
	}
	inv := must(t, c.do("POST", fmt.Sprintf("/api/v1/mail/accounts/%d/invitation", a1), map[string]string{"blobId": icsBlob}), 200).body
	if inv["method"] != "REQUEST" || inv["title"] != "Planning "+run || inv["myStatus"] != "NEEDS-ACTION" || inv["url"] != "https://meet.jit.si/hearth-plan" || inv["calendar"] != nil {
		t.Fatalf("card: %v", inv)
	}
	ans := must(t, c.do("POST", fmt.Sprintf("/api/v1/mail/accounts/%d/invitation/respond", a1), map[string]any{"blobId": icsBlob, "answer": "ACCEPTED"}), 200).body
	if ans["to"] != users[1].login {
		t.Fatalf("answered %v", ans)
	}
	inv = must(t, c.do("POST", fmt.Sprintf("/api/v1/mail/accounts/%d/invitation", a1), map[string]string{"blobId": icsBlob}), 200).body
	if inv["calendar"] == nil || inv["calendar"].(map[string]any)["myStatus"] != "ACCEPTED" {
		t.Fatalf("in the calendar: %v", inv["calendar"])
	}
	views := must(t, c.do("GET", "/api/v1/pim/events?from=2027-01-15T00:00:00Z&to=2027-01-16T00:00:00Z", nil), 200).body["events"].([]any)
	if len(views) != 1 || views[0].(map[string]any)["title"] != "Planning "+run || views[0].(map[string]any)["myPartStat"] != "ACCEPTED" {
		t.Fatalf("Hearth Calendar: %v", views)
	}
	eventually(t, "the REPLY in test2's inbox", 15*time.Second, func() bool {
		return len(c.query(a2, j2, b2["inbox"], "Accepted: Planning "+run)) == 1
	})

	// Contacts: saved from a signature, known, suggested.
	must(t, c.do("PUT", "/api/v1/mail/contacts", map[string]string{"name": "Test Two", "email": users[1].login, "phone": "+44 20 7946 0000", "title": "Planner", "org": "Example Ltd"}), 200)
	known := must(t, c.do("GET", "/api/v1/mail/contacts/known?emails="+users[1].login+",nobody@example.org", nil), 200).body["known"].(map[string]any)
	if known[strings.ToLower(users[1].login)] != true || known["nobody@example.org"] != false {
		t.Fatalf("known: %v", known)
	}
	// The saved contact comes first, once; people mailed earlier in this
	// test follow as other contacts (docs/manual/user/contacts.md,
	// "Other contacts").
	sugg := must(t, c.do("GET", "/api/v1/mail/contacts?q=test", nil), 200).body["contacts"].([]any)
	if len(sugg) == 0 {
		t.Fatal("no suggestions")
	}
	if first := sugg[0].(map[string]any); first["kind"] != "contact" || !strings.EqualFold(first["email"].(string), users[1].login) {
		t.Fatalf("suggestions: %v", sugg)
	}
	for _, x := range sugg[1:] {
		if x := x.(map[string]any); x["kind"] != "other" || strings.EqualFold(x["email"].(string), users[1].login) {
			t.Fatalf("suggestions: %v", sugg)
		}
	}
	if r := must(t, c.do("PUT", "/api/v1/mail/contacts", map[string]string{"name": "Test Two", "email": users[1].login, "phone": "+44 20 7946 1111"}), 200); r.body["result"] != "updated" {
		t.Fatalf("second save: %v", r.body)
	}

	// Files: an attachment saved into Files, and a file attached from it.
	att := c.jm(a2, []any{"Email/get", map[string]any{"accountId": j2, "ids": []string{later}, "properties": []string{"blobId"}}, "g"})["g"]["list"].([]any)
	if len(att) == 1 {
		blobID := att[0].(map[string]any)["blobId"].(string)
		p := must(t, c.do("POST", fmt.Sprintf("/api/v1/mail/accounts/%d/save-to-files", a2), map[string]string{"blobId": blobID, "name": "later-" + run + ".eml", "folder": "/"}), 200).body["path"]
		if p != "/later-"+run+".eml" {
			t.Fatalf("saved at %v", p)
		}
		attached := must(t, c.do("POST", fmt.Sprintf("/api/v1/mail/accounts/%d/attach-file", a1), map[string]string{"path": "/later-" + run + ".eml"}), 200).body
		if attached["blobId"] == "" || attached["name"] != "later-"+run+".eml" {
			t.Fatalf("attached %v", attached)
		}
		link := must(t, c.do("POST", "/api/v1/mail/share-link", map[string]string{"path": "/later-" + run + ".eml"}), 200).body
		if !strings.Contains(link["url"].(string), "/s/") {
			t.Fatalf("link %v", link)
		}
	}

	// The top bar's search finds mail in every mailbox.
	found := must(t, c.do("GET", "/api/v1/mail/search?q="+run, nil), 200).body["results"].([]any)
	if len(found) == 0 {
		t.Fatalf("search: %v", found)
	}

	// Removing an account keeps the mail on the server and drops its jobs.
	must(t, c.do("DELETE", fmt.Sprintf("/api/v1/mail/accounts/%d", a2), nil), 204)
	if n := len(must(t, c.do("GET", "/api/v1/mail/accounts", nil), 200).body["accounts"].([]any)); n != 1 {
		t.Fatalf("%d accounts after removal", n)
	}
}

// An IMAP and SMTP account through Hearth's connector: the same JMAP
// through the same proxy, against the throwaway server's IMAP and
// submission ports (plain on loopback: test only).
func TestMailIMAPAccount(t *testing.T) {
	base, users := mailTestEnv(t)
	listeners := testenv.Mail(t, "MAIL_TEST_IMAP", "MAIL_TEST_SMTP")
	imapAddr, smtpAddr := listeners[0], listeners[1]
	e := newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The test server's certificate is its own, for a made-up name.
	e.app.Mail.TrustIMAPForTests(&tls.Config{InsecureSkipVerify: true})
	e.runJobs()
	watched := make(chan struct{})
	wctx, unwatch := context.WithCancel(ctx)
	go func() { e.app.Mail.Run(wctx); close(watched) }()
	ada := e.user("ada", false, "user")
	c := e.client()
	must(t, c.signin("ada", pw), 200)
	run := fmt.Sprintf("i%d", time.Now().UnixNano()%1e9)
	host, iport, _ := strings.Cut(imapAddr, ":")
	_, sport, _ := strings.Cut(smtpAddr, ":")
	var ip, sp int
	fmt.Sscan(iport, &ip)
	fmt.Sscan(sport, &sp)
	add := func(password string) resp {
		return c.do("POST", "/api/v1/mail/accounts/imap", map[string]any{"password": password, "imap": map[string]any{
			"host": host, "port": ip, "security": "starttls", "username": users[2].login,
			"smtpHost": host, "smtpPort": sp, "smtpSecurity": "starttls", "name": "Test Three", "email": users[2].login}})
	}
	// (A wrong IMAP password is not tried here: the server bans the address
	// after failed IMAP sign-ins, which would end the other tests. The
	// connector's own tests cover it on Dovecot: TestWrongPassword.)
	acct := int(must(t, add(users[2].password), 201).body["account"].(map[string]any)["id"].(float64))
	a1 := int(must(t, c.do("POST", "/api/v1/mail/accounts", map[string]string{"address": base, "username": users[0].login, "secret": users[0].password, "auth": "password"}), 201).body["account"].(map[string]any)["id"].(float64))

	sess := must(t, c.do("GET", fmt.Sprintf("/api/v1/mail/accounts/%d/session", acct), nil), 200).body
	j := sess["primaryAccounts"].(map[string]any)["urn:ietf:params:jmap:mail"].(string)
	j1 := must(t, c.do("GET", fmt.Sprintf("/api/v1/mail/accounts/%d/session", a1), nil), 200).body["primaryAccounts"].(map[string]any)["urn:ietf:params:jmap:mail"].(string)
	b := c.boxes(acct, j)
	if b["inbox"] == "" || b["sent"] == "" || b["drafts"] == "" {
		t.Fatalf("IMAP folders: %v", b)
	}
	// Sent from the IMAP account over SMTP, to the JMAP account...
	sub := e.app.Hub.Subscribe(ada.ID, "")
	defer e.app.Hub.Unsubscribe(sub)
	c.send(acct, j, users[2].login, users[0].login, "Over IMAP "+run, "Sent by the connector.")
	b1 := c.boxes(a1, j1)
	eventually(t, "the IMAP account's mail at the JMAP account", 15*time.Second, func() bool {
		return len(c.query(a1, j1, b1["inbox"], "Over IMAP "+run)) == 1
	})
	if len(c.query(acct, j, b["sent"], "Over IMAP "+run)) != 1 {
		t.Fatal("no copy in the IMAP account's Sent")
	}
	// ...and back, seen by the connector's IDLE through the watcher.
	started := time.Now()
	c.send(a1, j1, users[0].login, users[2].login, "Back to IMAP "+run, "Hello IMAP.")
	eventually(t, "mail.new for the IMAP account", 30*time.Second, func() bool {
		for {
			select {
			case ev := <-sub.C:
				if ev.Type == "mail.new" && strings.Contains(string(ev.Data), "Back to IMAP "+run) {
					return true
				}
			default:
				return false
			}
		}
	})
	t.Logf("IMAP new mail on the event stream %v after it was sent", time.Since(started).Round(time.Millisecond))
	ids := c.query(acct, j, b["inbox"], "Back to IMAP "+run)
	if len(ids) != 1 {
		t.Fatalf("IMAP inbox: %v", ids)
	}
	// Flags and exact-id deletes go through as for JMAP.
	c.jm(acct, []any{"Email/set", map[string]any{"accountId": j, "update": map[string]any{ids[0]: map[string]any{"keywords/$flagged": true}}}, "u"})
	g := c.jm(acct, []any{"Email/get", map[string]any{"accountId": j, "ids": ids, "properties": []string{"keywords"}}, "g"})
	if g["g"]["list"].([]any)[0].(map[string]any)["keywords"].(map[string]any)["$flagged"] != true {
		t.Fatal("flag not set")
	}
	c.jm(acct, []any{"Email/set", map[string]any{"accountId": j, "destroy": ids}, "d"})
	if n := len(c.query(acct, j, b["inbox"], "Back to IMAP "+run)); n != 0 {
		t.Fatalf("%d left after destroy", n)
	}

	// "Remind me if no reply": the message in Sent has another id than the
	// draft it was, on sending now as on sending later; without an answer
	// it comes back to the Inbox.
	now := c.sent(acct, j, users[2].login, users[0].login, "Unanswered "+run, "Are you coming?")
	names, _ := now["messageId"].([]any)
	if len(names) != 1 {
		t.Fatalf("the message made has no Message-ID: %v", now)
	}
	at := time.Now().Add(3 * time.Second).Truncate(time.Second)
	must(t, c.do("POST", fmt.Sprintf("/api/v1/mail/accounts/%d/remind", acct), map[string]any{"emailId": now["id"], "messageId": names[0], "at": at, "subject": "Unanswered " + run}), 200)
	scheduled := c.folder(acct, j, "Scheduled")
	ident := c.jm(acct, []any{"Identity/get", map[string]any{"accountId": j}, "i"})["i"]["list"].([]any)[0].(map[string]any)["id"].(string)
	made := c.jm(acct, []any{"Email/set", map[string]any{"accountId": j, "create": map[string]any{"d": map[string]any{
		"mailboxIds": map[string]bool{scheduled: true}, "keywords": map[string]bool{"$draft": true, "$seen": true},
		"from": []map[string]string{{"email": users[2].login}}, "to": []map[string]string{{"email": users[0].login}}, "subject": "Tomorrow " + run,
		"bodyValues": map[string]any{"t": map[string]string{"value": "Sent by the scheduler."}}, "textBody": []map[string]string{{"partId": "t", "type": "text/plain"}}}}}, "e"})
	later := made["e"]["created"].(map[string]any)["d"].(map[string]any)["id"].(string)
	must(t, c.do("POST", fmt.Sprintf("/api/v1/mail/accounts/%d/send-later", acct), map[string]any{"emailId": later, "identityId": ident, "at": at, "remindAt": at.Add(3 * time.Second), "subject": "Tomorrow " + run}), 200)
	for _, subject := range []string{"Unanswered ", "Tomorrow "} {
		eventually(t, subject+"back in the Inbox", 30*time.Second, func() bool { return len(c.query(acct, j, b["inbox"], subject+run)) == 1 })
	}

	// Mail that arrives while nobody watches the mailbox is announced when
	// somebody does again: its states end with the connection, so the
	// watcher looks by date.
	unwatch()
	<-watched
	e.app.Mail.Close()
	c.send(a1, j1, users[0].login, users[2].login, "Meanwhile "+run, "While you were away.")
	time.Sleep(2 * time.Second) // it lands
	go e.app.Mail.Run(ctx)
	eventually(t, "mail.new for what arrived meanwhile", 30*time.Second, func() bool {
		for {
			select {
			case ev := <-sub.C:
				if ev.Type == "mail.new" && strings.Contains(string(ev.Data), "Meanwhile "+run) {
					return true
				}
			default:
				return false
			}
		}
	})
}
