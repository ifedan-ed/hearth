package imapjmap

// Tests against a real server in a container (scripts/test-imap.sh starts
// it and sets IMAPTEST_*): Dovecot for sending between test accounts
// (through the SMTP server in front of its LMTP), CONDSTORE, SPECIAL-USE,
// LMTP delivery and ManageSieve. Skipped without it; never pointed at a
// real mailbox.

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-smtp"

	"hearth/internal/jmap"
	"hearth/internal/testenv"
)

func env(t *testing.T, key string) string {
	t.Helper()
	v := os.Getenv(key)
	if v == "" {
		t.Skip(key + " not set; run scripts/test-imap.sh")
	}
	return v
}

func hostPort(t *testing.T, addr string) (string, int) {
	h, p, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	n, _ := strconv.Atoi(p)
	return h, n
}

// openTest opens a Conn for a test user.
func openTest(t *testing.T, imapAddr, smtpAddr, sieveAddr, user, pass string) *Conn {
	t.Helper()
	ih, ip := hostPort(t, imapAddr)
	cfg := Config{IMAP: Server{Host: ih, Port: ip, Security: None, Auth: Auth{Username: user, Password: pass}},
		Identities: []Identity{{Name: title(strings.Split(user, "@")[0]), Email: user, TextSignature: "-- \n" + user}}, AllowPrivate: true, Timeout: 30 * time.Second}
	if smtpAddr != "" {
		sh, sp := hostPort(t, smtpAddr)
		cfg.SMTP = Server{Host: sh, Port: sp, Security: None, Auth: Auth{Username: user, Password: pass}}
	} else {
		cfg.SMTP = Server{Host: "127.0.0.1", Port: 9, Security: None, Auth: Auth{Username: user, Password: pass}}
	}
	if sieveAddr != "" {
		vh, vp := hostPort(t, sieveAddr)
		cfg.Sieve = Server{Host: vh, Port: vp, Security: None, Auth: Auth{Username: user, Password: pass}}
	}
	c, err := New(cfg, &MemoryBlobs{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// run sends calls and fails the test on any error response.
func run(t *testing.T, c *Conn, calls ...jmap.Invocation) *jmap.Response {
	t.Helper()
	r, err := jmap.Run(context.Background(), c, jmap.Using, calls...)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range r.MethodResponses {
		if m.Name == "error" {
			t.Fatalf("%s: %s", m.ID, m.Args)
		}
	}
	return r
}

func get[T any](t *testing.T, r *jmap.Response, id string) T {
	t.Helper()
	var out T
	if err := r.Get(id, &out); err != nil {
		t.Fatalf("%s: %v", id, err)
	}
	return out
}

type mailboxList struct {
	State string         `json:"state"`
	List  []jmap.Mailbox `json:"list"`
}

// roles maps role to mailbox id.
func roles(t *testing.T, c *Conn) map[string]string {
	t.Helper()
	r := run(t, c, jmap.Call("Mailbox/get", map[string]any{"accountId": c.account}, "m"))
	out := map[string]string{}
	for _, m := range get[mailboxList](t, r, "m").List {
		if m.Role != "" {
			out[m.Role] = m.ID
		}
	}
	return out
}

// ensureFolders makes the role folders a server may start without (the
// Mailbox/set path; Dovecot's test setup makes most of them itself).
func ensureFolders(t *testing.T, c *Conn) map[string]string {
	have := roles(t, c)
	create := map[string]any{}
	for _, r := range []string{"drafts", "sent", "archive", "trash"} {
		if have[r] == "" {
			create[r] = map[string]any{"name": title(r), "role": r, "parentId": nil}
		}
	}
	if len(create) > 0 {
		run(t, c, jmap.Call("Mailbox/set", map[string]any{"accountId": c.account, "create": create}, "c"))
	}
	have = roles(t, c)
	for _, r := range []string{"inbox", "drafts", "sent", "archive", "trash"} {
		if have[r] == "" {
			t.Fatalf("no %s folder: %v", r, have)
		}
	}
	return have
}

// firstScreen is the web app's first request (Tidings' listCalls).
func firstScreen(c *Conn, inbox string, limit int) []jmap.Invocation {
	a := c.account
	return []jmap.Invocation{
		jmap.Call("Email/query", map[string]any{"accountId": a, "filter": map[string]any{"inMailbox": inbox}, "sort": []any{map[string]any{"property": "receivedAt", "isAscending": false}},
			"collapseThreads": true, "position": 0, "limit": limit, "calculateTotal": true}, "q"),
		jmap.Call("Email/get", map[string]any{"accountId": a, "#ids": jmap.Ref{ResultOf: "q", Name: "Email/query", Path: "/ids"}, "properties": []string{"threadId"}}, "t0"),
		jmap.Call("Thread/get", map[string]any{"accountId": a, "#ids": jmap.Ref{ResultOf: "t0", Name: "Email/get", Path: "/list/*/threadId"}}, "t"),
		jmap.Call("Email/get", map[string]any{"accountId": a, "#ids": jmap.Ref{ResultOf: "t", Name: "Thread/get", Path: "/list/*/emailIds"},
			"properties": []string{"id", "threadId", "mailboxIds", "keywords", "from", "to", "subject", "receivedAt", "preview", "hasAttachment", "size"}}, "e"),
	}
}

type queryResult struct {
	IDs   []string `json:"ids"`
	Total int      `json:"total"`
}

type emailList struct {
	State string       `json:"state"`
	List  []jmap.Email `json:"list"`
}

type emailFull struct {
	jmap.Email
	HasAttachment bool   `json:"hasAttachment"`
	Preview       string `json:"preview"`
}

// send has c write a message from its Drafts and submit it, filing it in
// Sent as the web app does (Tidings' outgoing.ts send()).
func send(t *testing.T, c *Conn, folders map[string]string, to, bcc []string, subject, text string, attach *jmap.Blob, inReplyTo []string) {
	t.Helper()
	addrs := func(list []string) []any {
		out := []any{}
		for _, a := range list {
			out = append(out, map[string]string{"email": a})
		}
		return out
	}
	email := map[string]any{
		"mailboxIds": map[string]bool{folders["drafts"]: true}, "keywords": map[string]bool{"$seen": true, "$draft": true},
		"from": []any{map[string]string{"name": "Sender", "email": c.cfg.Identities[0].Email}}, "to": addrs(to), "subject": subject,
		"bodyValues": map[string]any{"text": map[string]string{"value": text}, "html": map[string]string{"value": "<p>" + text + "</p>"}},
		"textBody":   []any{map[string]string{"partId": "text", "type": "text/plain"}}, "htmlBody": []any{map[string]string{"partId": "html", "type": "text/html"}},
	}
	if len(bcc) > 0 {
		email["bcc"] = addrs(bcc)
	}
	if inReplyTo != nil {
		email["inReplyTo"], email["references"] = inReplyTo, inReplyTo
	}
	if attach != nil {
		email["attachments"] = []any{map[string]any{"blobId": attach.BlobID, "type": attach.Type, "name": "notes.txt", "disposition": "attachment"}}
	}
	r := run(t, c,
		jmap.Call("Email/set", map[string]any{"accountId": c.account, "create": map[string]any{"draft": email}}, "e"),
		jmap.Call("EmailSubmission/set", map[string]any{"accountId": c.account, "create": map[string]any{"sub": map[string]any{"identityId": "i0", "emailId": "#draft"}},
			"onSuccessUpdateEmail": map[string]any{"#sub": map[string]any{"mailboxIds/" + folders["drafts"]: nil, "mailboxIds/" + folders["sent"]: true, "keywords/$draft": nil}}}, "s"))
	var sub jmap.SetResult
	if err := r.Get("s", &sub); err != nil || sub.Err() != nil || len(sub.Created) != 1 {
		t.Fatalf("submission: %v %v %s", err, sub.Err(), r.MethodResponses)
	}
	if len(r.MethodResponses) != 3 || r.MethodResponses[2].Name != "Email/set" {
		t.Fatalf("no implicit Email/set: %v", r.MethodResponses)
	}
}

// waitFor polls cond until it holds or 10 s passed.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func inboxIDs(t *testing.T, c *Conn, folders map[string]string) []string {
	r := run(t, c, jmap.Call("Email/query", map[string]any{"accountId": c.account, "filter": map[string]any{"inMailbox": folders["inbox"]}}, "q"))
	return get[queryResult](t, r, "q").IDs
}

func TestSending(t *testing.T) {
	imapAddr, smtpAddr := env(t, "IMAPTEST_DC_IMAP"), env(t, "IMAPTEST_DC_SMTP")
	// Fresh addresses per run: Dovecot keeps mail for the container's life.
	n := time.Now().UnixNano() % 1e6
	annAddr, bobAddr, catAddr := fmt.Sprintf("ann%d@example.org", n), fmt.Sprintf("bob%d@example.org", n), fmt.Sprintf("cat%d@example.org", n)
	ann := openTest(t, imapAddr, smtpAddr, "", annAddr, "pass")
	bob := openTest(t, imapAddr, smtpAddr, "", bobAddr, "pass")
	cat := openTest(t, imapAddr, smtpAddr, "", catAddr, "pass")
	af, bf, cf := ensureFolders(t, ann), ensureFolders(t, bob), roles(t, cat)
	ctx := context.Background()

	// Watch Ann's account from the start: new mail must be noticed within seconds.
	var mu sync.Mutex
	var changes []time.Time
	wctx, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		_ = ann.Watch(wctx, []string{"Email", "Mailbox"}, func(jmap.StateChange) {
			mu.Lock()
			changes = append(changes, time.Now())
			mu.Unlock()
		})
	}()
	time.Sleep(time.Second)
	before := get[emailList](t, run(t, ann, jmap.Call("Email/get", map[string]any{"accountId": ann.account, "ids": []string{}}, "g")), "g").State

	// Bob writes to Ann with an attachment, Bcc Cat.
	blob, err := bob.Upload(ctx, bob.account, "text/plain", strings.NewReader("line one\nline two\n"))
	if err != nil {
		t.Fatal(err)
	}
	sentAt := time.Now()
	send(t, bob, bf, []string{annAddr}, []string{catAddr}, "Quarterly notes", "Here are the notes.", &blob, nil)
	waitFor(t, "Ann's mail", func() bool { return len(inboxIDs(t, ann, af)) == 1 })
	waitFor(t, "the Watch callback", func() bool { mu.Lock(); defer mu.Unlock(); return len(changes) > 0 })
	mu.Lock()
	t.Logf("Watch noticed the delivery %v after sending", changes[0].Sub(sentAt).Round(time.Millisecond))
	mu.Unlock()
	if len(inboxIDs(t, cat, cf)) != 1 {
		t.Fatal("Cat (Bcc) got nothing")
	}

	// Email/changes from before the delivery names the new message.
	ch := get[jmap.Changes](t, run(t, ann, jmap.Call("Email/changes", map[string]any{"accountId": ann.account, "sinceState": before}, "c")), "c")
	ids := inboxIDs(t, ann, af)
	if len(ch.Created) != 1 || ch.Created[0] != ids[0] {
		t.Fatalf("changes: %+v, inbox %v", ch, ids)
	}

	// Bob's copy is in Sent, out of Drafts.
	r := run(t, bob, jmap.Call("Email/query", map[string]any{"accountId": bob.account, "filter": map[string]any{"inMailbox": bf["sent"]}}, "s"),
		jmap.Call("Email/query", map[string]any{"accountId": bob.account, "filter": map[string]any{"inMailbox": bf["drafts"]}}, "d"))
	if len(get[queryResult](t, r, "s").IDs) != 1 || len(get[queryResult](t, r, "d").IDs) != 0 {
		t.Fatal("Bob's message is not filed in Sent")
	}

	// The first screen: one request, the message with its conversation.
	r = run(t, ann, firstScreen(ann, af["inbox"], 50)...)
	q := get[queryResult](t, r, "q")
	list := get[struct{ List []emailFull }](t, r, "e").List
	if q.Total != 1 || len(list) != 1 || list[0].Subject != "Quarterly notes" || !list[0].HasAttachment || list[0].Preview != "Here are the notes." ||
		list[0].From[0].Email != bobAddr {
		t.Fatalf("first screen: %+v %+v", q, list)
	}
	orig := list[0]

	// Reading it: bodies, the attachment, and no Bcc in what Ann got.
	r = run(t, ann, jmap.Call("Email/get", map[string]any{"accountId": ann.account, "ids": []string{orig.ID}, "fetchTextBodyValues": true, "fetchHTMLBodyValues": true,
		"properties": []string{"id", "blobId", "bodyValues", "textBody", "htmlBody", "attachments", "messageId", "header:List-Unsubscribe:asURLs", "bcc"}}, "b"))
	full := get[emailList](t, r, "b").List[0]
	if len(full.TextBody) != 1 || full.BodyValues[full.TextBody[0].PartID].Value != "Here are the notes." || len(full.HTMLBody) != 1 || len(full.Attachments) != 1 {
		t.Fatalf("bodies: %+v", full)
	}
	if len(full.Bcc) != 0 {
		t.Fatal("the recipient sees the Bcc")
	}
	rc, typ, err := ann.Download(ctx, ann.account, full.Attachments[0].BlobID)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(rc)
	if string(data) != "line one\nline two\n" || !strings.HasPrefix(typ, "text/plain") {
		t.Fatalf("attachment: %q %s", data, typ)
	}
	rc, _, _ = ann.Download(ctx, ann.account, full.BlobID)
	whole, _ := io.ReadAll(rc)
	if bytes.Contains(whole, []byte(catAddr)) {
		t.Fatal("the delivered message carries the Bcc")
	}

	// Ann answers: her reply in Sent and Bob's message are one conversation.
	send(t, ann, af, []string{bobAddr}, nil, "Re: Quarterly notes", "Thanks!", nil, full.MessageID)
	r = run(t, ann, firstScreen(ann, af["inbox"], 50)...)
	threads := get[struct {
		List []struct {
			ID       string   `json:"id"`
			EmailIDs []string `json:"emailIds"`
		}
	}](t, r, "t").List
	if len(threads) != 1 || len(threads[0].EmailIDs) != 2 || threads[0].EmailIDs[0] != orig.ID {
		for _, f := range ann.acct.folders {
			for _, m := range f.msgs {
				t.Logf("%s uid=%d mid=%q irt=%q refs=%q", f.name, m.uid, m.messageID, m.inReplyTo, m.references)
			}
		}
		t.Fatalf("conversation: %+v", threads)
	}
	r = run(t, ann, jmap.Call("Email/query", map[string]any{"accountId": ann.account, "filter": map[string]any{"inThread": threads[0].ID}}, "q"))
	if len(get[queryResult](t, r, "q").IDs) != 2 {
		t.Fatal("inThread")
	}

	// Flags, and the change they make.
	st := get[emailList](t, run(t, ann, jmap.Call("Email/get", map[string]any{"accountId": ann.account, "ids": []string{}}, "g")), "g").State
	run(t, ann, jmap.Call("Email/set", map[string]any{"accountId": ann.account, "update": map[string]any{orig.ID: map[string]any{"keywords/$seen": true, "keywords/$flagged": true}}}, "u"))
	got := get[emailList](t, run(t, ann, jmap.Call("Email/get", map[string]any{"accountId": ann.account, "ids": []string{orig.ID}, "properties": []string{"keywords"}}, "g")), "g").List[0]
	if !got.Keywords["$seen"] || !got.Keywords["$flagged"] {
		t.Fatalf("keywords: %v", got.Keywords)
	}
	ch = get[jmap.Changes](t, run(t, ann, jmap.Call("Email/changes", map[string]any{"accountId": ann.account, "sinceState": st}, "c")), "c")
	if len(ch.Updated) != 1 || ch.Updated[0] != orig.ID {
		t.Fatalf("flag change: %+v", ch)
	}
	// Searches: words in the body (the server's SEARCH), subject, from.
	for _, f := range []map[string]any{{"text": "notes"}, {"subject": "quarterly"}, {"from": bobAddr}, {"hasKeyword": "$flagged"}} {
		r = run(t, ann, jmap.Call("Email/query", map[string]any{"accountId": ann.account, "filter": map[string]any{"operator": "AND",
			"conditions": []any{f, map[string]any{"inMailboxOtherThan": []string{af["trash"]}}}}}, "q"))
		if !contains(get[queryResult](t, r, "q").IDs, orig.ID) {
			t.Fatalf("search %v missed it", f)
		}
	}

	// Archive: moved by exact id; the old id is gone, a new one in Archive.
	run(t, ann, jmap.Call("Email/set", map[string]any{"accountId": ann.account, "update": map[string]any{orig.ID: map[string]any{
		"mailboxIds/" + af["inbox"]: nil, "mailboxIds/" + af["archive"]: true}}}, "m"))
	r = run(t, ann, jmap.Call("Email/query", map[string]any{"accountId": ann.account, "filter": map[string]any{"inMailbox": af["archive"]}}, "a"))
	if len(inboxIDs(t, ann, af)) != 0 || len(get[queryResult](t, r, "a").IDs) != 1 {
		t.Fatal("archive did not move it")
	}
	archived := get[queryResult](t, r, "a").IDs[0]

	// Drafts: saved, replaced (create + destroy in one request), discarded,
	// and only exactly that message is removed: another message that some
	// other client flagged \Deleted stays.
	other := annotherClientDeletes(t, imapAddr, annAddr, "pass", "Archive")
	draft := func(subject string) map[string]any {
		return map[string]any{"mailboxIds": map[string]bool{af["drafts"]: true}, "keywords": map[string]bool{"$draft": true, "$seen": true},
			"from": []any{map[string]string{"email": annAddr}}, "to": []any{map[string]string{"email": bobAddr}}, "subject": subject,
			"bodyValues": map[string]any{"t": map[string]string{"value": subject}}, "textBody": []any{map[string]string{"partId": "t", "type": "text/plain"}}}
	}
	r = run(t, ann, jmap.Call("Email/set", map[string]any{"accountId": ann.account, "create": map[string]any{"d": draft("first")}}, "s"))
	d1 := get[jmap.SetResult](t, r, "s").CreatedID("d")
	r = run(t, ann, jmap.Call("Email/set", map[string]any{"accountId": ann.account, "create": map[string]any{"d": draft("second")}, "destroy": []string{d1}}, "s"))
	res := get[jmap.SetResult](t, r, "s")
	d2 := res.CreatedID("d")
	if res.Err() != nil || len(res.Destroyed) != 1 || res.Destroyed[0] != d1 {
		t.Fatalf("replace: %+v", res)
	}
	r = run(t, ann, jmap.Call("Email/query", map[string]any{"accountId": ann.account, "filter": map[string]any{"inMailbox": af["drafts"]}}, "q"))
	if ids := get[queryResult](t, r, "q").IDs; len(ids) != 1 || ids[0] != d2 {
		t.Fatalf("drafts: %v", ids)
	}
	run(t, ann, jmap.Call("Email/set", map[string]any{"accountId": ann.account, "destroy": []string{d2, archived}}, "x"))
	if n := countMessages(t, imapAddr, annAddr, "pass", "Archive"); n != 1 {
		t.Fatalf("Archive holds %d: the other client's \\Deleted message (uid %d) must stay", n, other)
	}

	// Import: an uploaded message into the Inbox with its own date.
	raw := "From: dee@example.org\r\nTo: ann@example.org\r\nSubject: Imported\r\nMessage-ID: <imp1@example.org>\r\n\r\nfrom elsewhere\r\n"
	up, err := ann.Upload(ctx, ann.account, "message/rfc822", strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	when := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	r = run(t, ann, jmap.Call("Email/import", map[string]any{"accountId": ann.account, "emails": map[string]any{"i": map[string]any{
		"blobId": up.BlobID, "mailboxIds": map[string]bool{af["inbox"]: true}, "keywords": map[string]bool{"$seen": true}, "receivedAt": when}}}, "i"))
	imp := get[jmap.SetResult](t, r, "i").CreatedID("i")
	e := get[emailList](t, run(t, ann, jmap.Call("Email/get", map[string]any{"accountId": ann.account, "ids": []string{imp}, "properties": []string{"subject", "receivedAt", "keywords"}}, "g")), "g").List[0]
	if e.Subject != "Imported" || e.ReceivedAt != "2026-01-02T03:04:05Z" || !e.Keywords["$seen"] {
		t.Fatalf("imported: %+v", e)
	}
	// Unknown methods and filters answer as JMAP says.
	r, _ = jmap.Run(ctx, ann, jmap.Using, jmap.Call("Calendar/get", map[string]any{}, "x"), jmap.Call("Email/query", map[string]any{"filter": map[string]any{"colour": "red"}}, "y"))
	var me *jmap.MethodError
	if err := r.Get("x", nil); err == nil || !asMethod(err, &me) || me.Type != "unknownMethod" {
		t.Fatalf("unknown method: %v", err)
	}
	if err := r.Get("y", nil); !asMethod(err, &me) || me.Type != "unsupportedFilter" {
		t.Fatalf("unsupported filter: %v", err)
	}
}

func asMethod(err error, me **jmap.MethodError) bool {
	m, ok := err.(*jmap.MethodError)
	*me = m
	return ok
}

// rawClient signs in as another mail client would.
func rawClient(t *testing.T, addr, user, pass string) *imapclient.Client {
	t.Helper()
	c, err := imapclient.DialInsecure(addr, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Login(user, pass).Wait(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// annotherClientDeletes appends a message to folder and flags it \Deleted
// without expunging, as another client may leave one; returns its UID.
func annotherClientDeletes(t *testing.T, addr, user, pass, folder string) uint32 {
	c := rawClient(t, addr, user, pass)
	msg := "From: x@example.org\r\nSubject: keep me\r\n\r\nflagged by another client\r\n"
	cmd := c.Append(folder, int64(len(msg)), &imap.AppendOptions{Flags: []imap.Flag{imap.FlagDeleted}})
	_, _ = cmd.Write([]byte(msg))
	_ = cmd.Close()
	d, err := cmd.Wait()
	if err != nil {
		t.Fatal(err)
	}
	return uint32(d.UID)
}

func countMessages(t *testing.T, addr, user, pass, folder string) int {
	c := rawClient(t, addr, user, pass)
	d, err := c.Select(folder, nil).Wait()
	if err != nil {
		t.Fatal(err)
	}
	return int(d.NumMessages)
}

// lmtp delivers a message to a Dovecot user, as an MTA would.
func lmtp(t *testing.T, addr, to, msg string) {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	c := smtp.NewClientLMTP(conn)
	defer c.Close()
	if err := c.Hello("test"); err != nil {
		t.Fatal(err)
	}
	if err := c.Mail("sender@example.net", nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Rcpt(to, nil); err != nil {
		t.Fatal(err)
	}
	w, err := c.Data()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(w, msg)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestDovecot(t *testing.T) {
	imapAddr, sieveAddr, lmtpAddr := env(t, "IMAPTEST_DC_IMAP"), env(t, "IMAPTEST_DC_SIEVE"), env(t, "IMAPTEST_DC_LMTP")
	user := fmt.Sprintf("dc%d@example.org", time.Now().UnixNano()%1e6)
	c := openTest(t, imapAddr, "", sieveAddr, user, "pass")
	folders := roles(t, c) // SPECIAL-USE
	for _, r := range []string{"inbox", "sent", "drafts", "trash", "junk", "archive"} {
		if folders[r] == "" {
			t.Fatalf("no %s role: %v", r, folders)
		}
	}
	lmtp(t, lmtpAddr, user, "From: Ed <ed@example.net>\r\nTo: "+user+"\r\nSubject: Hello\r\nMessage-ID: <h1@example.net>\r\n\r\nFirst.\r\n")
	ids := inboxIDs(t, c, folders)
	if len(ids) != 1 {
		t.Fatalf("inbox: %v", ids)
	}
	// CONDSTORE: a flag set by another client shows in Email/changes.
	st := get[emailList](t, run(t, c, jmap.Call("Email/get", map[string]any{"accountId": c.account, "ids": []string{}}, "g")), "g").State
	raw := rawClient(t, imapAddr, user, "pass")
	if _, err := raw.Select("INBOX", nil).Wait(); err != nil {
		t.Fatal(err)
	}
	if err := raw.Store(imap.SeqSetNum(1), &imap.StoreFlags{Op: imap.StoreFlagsAdd, Flags: []imap.Flag{imap.FlagFlagged}}, nil).Close(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(recheckAfter + 100*time.Millisecond)
	ch := get[jmap.Changes](t, run(t, c, jmap.Call("Email/changes", map[string]any{"accountId": c.account, "sinceState": st}, "c")), "c")
	if len(ch.Updated) != 1 || ch.Updated[0] != ids[0] {
		t.Fatalf("CONDSTORE change: %+v", ch)
	}

	// Rules: the web app's Sieve script, active, files a delivery.
	script := "require [\"fileinto\"];\r\nif header :contains \"subject\" \"Report\" { fileinto \"Archive\"; stop; }\r\n"
	up, err := c.Upload(context.Background(), c.account, "application/sieve", strings.NewReader(script))
	if err != nil {
		t.Fatal(err)
	}
	r := run(t, c, jmap.Call("SieveScript/set", map[string]any{"accountId": c.account, "create": map[string]any{"t": map[string]any{"name": "tidings", "blobId": up.BlobID}},
		"onSuccessActivateScript": "#t"}, "s"))
	if get[jmap.SetResult](t, r, "s").Err() != nil {
		t.Fatal("script refused")
	}
	r = run(t, c, jmap.Call("SieveScript/get", map[string]any{"accountId": c.account}, "g"))
	scripts := get[struct {
		List []struct {
			Name     string `json:"name"`
			BlobID   string `json:"blobId"`
			IsActive bool   `json:"isActive"`
		}
	}](t, r, "g").List
	if len(scripts) != 1 || !scripts[0].IsActive {
		t.Fatalf("scripts: %+v", scripts)
	}
	rc, _, err := c.Download(context.Background(), c.account, scripts[0].BlobID)
	if err != nil {
		t.Fatal(err)
	}
	text, _ := io.ReadAll(rc)
	if !strings.Contains(string(text), "Report") {
		t.Fatal("script text")
	}
	lmtp(t, lmtpAddr, user, "From: ed@example.net\r\nTo: "+user+"\r\nSubject: Monthly Report\r\n\r\nNumbers.\r\n")
	r = run(t, c, jmap.Call("Email/query", map[string]any{"accountId": c.account, "filter": map[string]any{"inMailbox": folders["archive"]}}, "a"))
	if len(get[queryResult](t, r, "a").IDs) != 1 {
		for _, f := range c.acct.folders {
			t.Logf("%s %s msgs=%d dirty=%v checked=%v", f.name, f.role, len(f.msgs), f.dirty, f.checkedAt)
		}
		t.Fatalf("the rule did not file the report: %s", r.MethodResponses[0].Args)
	}
	// Out of office's dates, as the server judges them: the test itself
	// decides where mail goes instead of a reply. An hour either side of
	// now is within; the same day an hour from now, or until an hour ago,
	// is not.
	hour := func(n int) *time.Time { at := time.Now().Add(time.Duration(n) * time.Hour); return &at }
	for i, w := range []struct {
		from, to *time.Time
		away     bool
	}{{hour(-1), hour(1), true}, {hour(1), hour(2), false}, {hour(-2), hour(-1), false}, {nil, hour(1), true}, {hour(1), nil, false}} {
		script := "require [\"fileinto\", \"date\", \"relational\"];\r\nif allof(" + strings.Join(vacationWindow(vacation{FromDate: w.from, ToDate: w.to}), ", ") + ") { fileinto \"Archive\"; stop; }\r\n"
		up, err := c.Upload(context.Background(), c.account, "application/sieve", strings.NewReader(script))
		if err != nil {
			t.Fatal(err)
		}
		name := fmt.Sprintf("window%d", i)
		r := run(t, c, jmap.Call("SieveScript/set", map[string]any{"accountId": c.account, "create": map[string]any{"w": map[string]any{"name": name, "blobId": up.BlobID}},
			"onSuccessActivateScript": "#w"}, "s"))
		if err := get[jmap.SetResult](t, r, "s").Err(); err != nil {
			t.Fatalf("window %d refused: %v", i, err)
		}
		lmtp(t, lmtpAddr, user, "From: ed@example.net\r\nTo: "+user+"\r\nSubject: "+name+"\r\n\r\nHello.\r\n")
		in := func(folder string) []string {
			r := run(t, c, jmap.Call("Email/query", map[string]any{"accountId": c.account, "filter": map[string]any{"inMailbox": folders[folder], "subject": name}}, "a"))
			return get[queryResult](t, r, "a").IDs
		}
		away, here := in("archive"), in("inbox")
		if len(away)+len(here) != 1 || (len(away) == 1) != w.away {
			t.Errorf("window %d: away %v, want %v", i, away, w.away)
		}
		// Gone again: the steps below count messages.
		run(t, c, jmap.Call("Email/set", map[string]any{"accountId": c.account, "destroy": append(away, here...)}, "d"))
	}
	// Out of office: stored and read back.
	run(t, c, jmap.Call("VacationResponse/set", map[string]any{"accountId": c.account, "update": map[string]any{"singleton": map[string]any{
		"isEnabled": true, "subject": "Away", "textBody": "Back Monday."}}}, "v"))
	r = run(t, c, jmap.Call("VacationResponse/get", map[string]any{"accountId": c.account}, "v"))
	v := get[struct {
		List []vacation `json:"list"`
	}](t, r, "v").List
	if len(v) != 1 || !v[0].IsEnabled || *v[0].Subject != "Away" {
		t.Fatalf("vacation: %+v", v)
	}
	// Snooze's return, as Hearth's job does it: the message's own blob
	// imported into the Inbox with the time now, the old copy destroyed by
	// its exact id, in one request.
	e := get[emailList](t, run(t, c, jmap.Call("Email/get", map[string]any{"accountId": c.account, "ids": ids, "properties": []string{"blobId", "mailboxIds", "keywords", "receivedAt", "sentAt", "threadId", "from"}}, "g")), "g").List[0]
	r = run(t, c,
		jmap.Call("Email/import", map[string]any{"accountId": c.account, "emails": map[string]any{"back": map[string]any{
			"blobId": e.BlobID, "mailboxIds": map[string]bool{folders["inbox"]: true}, "keywords": map[string]bool{}, "receivedAt": time.Now().UTC()}}}, "i"),
		jmap.Call("Email/set", map[string]any{"accountId": c.account, "destroy": []string{e.ID}}, "d"))
	back := get[jmap.SetResult](t, r, "i").CreatedID("back")
	now := inboxIDs(t, c, folders)
	if get[jmap.SetResult](t, r, "d").Err() != nil || len(now) != 1 || now[0] != back {
		t.Fatalf("re-import: inbox %v, new %s, old %s, server has %d, %s", now, back, e.ID, countMessages(t, imapAddr, user, "pass", "INBOX"), r.MethodResponses[1].Args)
	}
	// Deactivate rules: the script stays, nothing is active.
	run(t, c, jmap.Call("SieveScript/set", map[string]any{"accountId": c.account, "onSuccessDeactivateScript": true}, "d"))
}

// TestFirstScreenSpeed measures the first screen on a 2,000-message
// Inbox: the first request (headers fetched into the cache) and the next
// (from the cache, one STATUS).
func TestFirstScreenSpeed(t *testing.T) {
	imapAddr := env(t, "IMAPTEST_DC_IMAP")
	user := fmt.Sprintf("big%d@example.org", time.Now().UnixNano()%1e6)
	raw := rawClient(t, imapAddr, user, "pass")
	const n = 2000
	start := time.Now()
	for i := 0; i < n; i++ {
		ref := ""
		if i%3 != 0 {
			ref = fmt.Sprintf("In-Reply-To: <m%d@example.net>\r\nReferences: <m%d@example.net>\r\n", i-i%3, i-i%3)
		}
		msg := fmt.Sprintf("From: Sender %d <s%d@example.net>\r\nTo: %s\r\nSubject: Message %d\r\nMessage-ID: <m%d@example.net>\r\n%sDate: %s\r\n\r\nBody of message %d, with a few words to preview.\r\n",
			i%40, i%40, user, i, i, ref, time.Now().Add(-time.Duration(n-i)*time.Minute).Format(time.RFC1123Z), i)
		cmd := raw.Append("INBOX", int64(len(msg)), &imap.AppendOptions{Time: time.Now().Add(-time.Duration(n-i) * time.Minute)})
		_, _ = cmd.Write([]byte(msg))
		_ = cmd.Close()
		if _, err := cmd.Wait(); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("seeded %d messages in %v", n, time.Since(start).Round(time.Millisecond))
	c := openTest(t, imapAddr, "", "", user, "pass")
	folders := roles(t, c)
	measure := func() time.Duration {
		start := time.Now()
		run(t, c, firstScreen(c, folders["inbox"], 50)...)
		return time.Since(start)
	}
	cold := measure()
	time.Sleep(recheckAfter + 100*time.Millisecond)
	warm := measure()
	cached := measure()
	r := run(t, c, firstScreen(c, folders["inbox"], 50)...)
	q := get[queryResult](t, r, "q")
	list := get[struct{ List []emailFull }](t, r, "e").List
	if len(q.IDs) != 50 || len(list) < 50 || list[0].Preview == "" {
		t.Fatalf("page: %d ids, %d emails", len(q.IDs), len(list))
	}
	t.Logf("first screen on %d messages (%d conversations): cold %v, after the recheck interval %v, within it %v",
		n, q.Total, cold.Round(time.Millisecond), warm.Round(time.Millisecond), cached.Round(time.Millisecond))
	if q.Total != n/3+boolInt(n%3 != 0) {
		t.Fatalf("conversations: %d", q.Total)
	}
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// title capitalises a word ("drafts" -> "Drafts").
func title(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// TestRequestFromWatch is Hearth's watcher: on every change it asks, on
// the same Conn and from inside the callback, for the folder counts and
// what arrived. That request must answer while Watch keeps following. On
// Dovecot (deliveries over LMTP) and, when scripts/mail-server.sh's
// MAIL_TEST_* are set, on the throwaway mail server's IMAP over STARTTLS
// (Hearth Mail by default; deliveries over its submission port).
func TestRequestFromWatch(t *testing.T) {
	t.Run("dovecot", func(t *testing.T) {
		imapAddr, lmtpAddr := env(t, "IMAPTEST_DC_IMAP"), env(t, "IMAPTEST_DC_LMTP")
		user := fmt.Sprintf("w%d@example.org", time.Now().UnixNano()%1e6)
		c := openTest(t, imapAddr, "", "", user, "pass")
		requestFromWatch(t, c, func(i int) {
			lmtp(t, lmtpAddr, user, fmt.Sprintf("From: ed@example.net\r\nTo: %s\r\nSubject: Ping %d\r\nMessage-ID: <p%d-%s>\r\n\r\nhi\r\n", user, i, i, user))
		})
	})
	t.Run("mailserver", func(t *testing.T) {
		mail := testenv.Mail(t, "MAIL_TEST_IMAP", "MAIL_TEST_SMTP", "MAIL_TEST_USERS")
		imapAddr, smtpAddr, users := mail[0], mail[1], strings.Fields(mail[2])
		to, toPass, _ := strings.Cut(users[2], ":")
		from, fromPass, _ := strings.Cut(users[0], ":")
		open := func(user, pass string) *Conn {
			ih, ip := hostPort(t, imapAddr)
			sh, sp := hostPort(t, smtpAddr)
			cfg := Config{IMAP: Server{Host: ih, Port: ip, Security: StartTLS, Auth: Auth{Username: user, Password: pass}},
				SMTP:       Server{Host: sh, Port: sp, Security: StartTLS, Auth: Auth{Username: user, Password: pass}},
				Identities: []Identity{{Email: user}}, AllowPrivate: true, Timeout: 30 * time.Second, TLS: &tls.Config{InsecureSkipVerify: true}}
			c, err := New(cfg, &MemoryBlobs{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { c.Close() })
			return c
		}
		c, sender := open(to, toPass), open(from, fromPass)
		sf := roles(t, sender)
		requestFromWatch(t, c, func(i int) {
			send(t, sender, sf, []string{to}, nil, fmt.Sprintf("Ping %d", i), "hi", nil, nil)
		})
	})
}

func requestFromWatch(t *testing.T, c *Conn, deliver func(int)) {
	r := run(t, c, jmap.Call("Mailbox/get", map[string]any{"accountId": c.account}, "m"),
		jmap.Call("Identity/get", map[string]any{"accountId": c.account}, "i"),
		jmap.Call("Email/get", map[string]any{"accountId": c.account, "ids": []string{}}, "g"))
	state := get[emailList](t, r, "g").State
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	got := make(chan []string, 16)
	go func() {
		_ = c.Watch(ctx, []string{"Email", "Mailbox"}, func(jmap.StateChange) {
			rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			resp, err := jmap.Run(rctx, c, jmap.Using,
				jmap.Call("Mailbox/get", map[string]any{"properties": []string{"id", "name", "role", "parentId", "unreadEmails", "totalEmails"}}, "m"),
				jmap.Call("Email/changes", map[string]any{"sinceState": state, "maxChanges": 500}, "c"),
				jmap.Call("Email/get", map[string]any{"#ids": jmap.Ref{ResultOf: "c", Name: "Email/changes", Path: "/created"},
					"properties": []string{"id", "threadId", "mailboxIds", "keywords", "from", "subject", "preview"}}, "n"))
			if err != nil {
				got <- []string{"error: " + err.Error()}
				return
			}
			var ch jmap.Changes
			if err := resp.Get("c", &ch); err != nil {
				got <- []string{"error: " + err.Error()}
				return
			}
			state = ch.NewState
			if len(ch.Created) > 0 {
				got <- ch.Created
			}
		})
	}()
	time.Sleep(time.Second)
	for i := 0; i < 3; i++ {
		start := time.Now()
		deliver(i)
		select {
		case created := <-got:
			if len(created) != 1 || strings.HasPrefix(created[0], "error") {
				t.Fatalf("delivery %d: %v", i, created)
			}
			t.Logf("delivery %d answered from inside Watch after %v", i, time.Since(start).Round(time.Millisecond))
		case <-time.After(20 * time.Second):
			t.Fatalf("delivery %d: no answer from inside Watch", i)
		}
	}
}

// TestWatchSignsOut: when Watch's context ends it leaves IDLE (DONE) and
// signs out (LOGOUT) before closing, as a client should, rather than
// dropping the socket mid-session. Some servers spin on a dropped session
// (GreenMail, which these tests used before, spun a core per such socket). Every byte
// the connector sends to Dovecot passes a recording proxy, so the test
// sees what was really said on the IDLE connection.
func TestWatchSignsOut(t *testing.T) {
	imapAddr := env(t, "IMAPTEST_DC_IMAP")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var mu sync.Mutex
	var sessions []*bytes.Buffer // what the client sent, per connection
	var open sync.WaitGroup
	go func() {
		for {
			in, err := ln.Accept()
			if err != nil {
				return
			}
			out, err := net.Dial("tcp", imapAddr)
			if err != nil {
				in.Close()
				continue
			}
			sent := &bytes.Buffer{}
			mu.Lock()
			sessions = append(sessions, sent)
			mu.Unlock()
			open.Add(1)
			go func() { _, _ = io.Copy(in, out); in.Close() }()
			go func() {
				defer open.Done()
				buf := make([]byte, 4096)
				for {
					n, err := in.Read(buf)
					if n > 0 {
						mu.Lock()
						sent.Write(buf[:n])
						mu.Unlock()
						_, _ = out.Write(buf[:n])
					}
					if err != nil {
						out.Close()
						return
					}
				}
			}()
		}
	}()

	user := fmt.Sprintf("so%d@example.org", time.Now().UnixNano()%1e6)
	c := openTest(t, ln.Addr().String(), "", "", user, "pass")
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Watch(ctx, []string{"Email", "Mailbox"}, func(jmap.StateChange) {}) }()
	// Wait until the watch connection is in IDLE, then end the watch.
	deadline := time.Now().Add(20 * time.Second)
	for {
		mu.Lock()
		idling := false
		for _, s := range sessions {
			idling = idling || strings.Contains(s.String(), " IDLE\r\n")
		}
		mu.Unlock()
		if idling {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the watch never started IDLE")
		}
		time.Sleep(50 * time.Millisecond)
	}
	stop()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Watch did not return after its context ended")
	}
	c.Close()
	open.Wait()
	mu.Lock()
	defer mu.Unlock()
	for i, s := range sessions {
		said := s.String()
		if strings.Contains(said, " IDLE\r\n") {
			if !strings.Contains(said, "DONE\r\n") || !strings.HasSuffix(said, " LOGOUT\r\n") {
				t.Fatalf("connection %d ended without DONE then LOGOUT; it sent:\n%s", i, said)
			}
			return
		}
	}
	t.Fatal("no IDLE connection recorded")
}

// TestWrongPassword: a refused IMAP sign-in is reported as such, never as
// a server failure: Watch (which the mail watcher holds) returns
// jmap.ErrUnauthorized, so Hearth asks for the mailbox's sign-in again
// rather than retrying, and a JMAP call gets the method error
// "forbidden". (The browser tests cannot try this on Hearth Mail, which bans an
// address after failed IMAP sign-ins.)
func TestWrongPassword(t *testing.T) {
	imapAddr := env(t, "IMAPTEST_DC_IMAP")
	c := openTest(t, imapAddr, "", "", fmt.Sprintf("wp%d@example.org", time.Now().UnixNano()%1e6), "not-the-password")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := c.Watch(ctx, []string{"Email"}, func(jmap.StateChange) {}); !errors.Is(err, jmap.ErrUnauthorized) {
		t.Fatalf("Watch: want ErrUnauthorized, got %v", err)
	}
	raw, err := c.Do(ctx, []byte(`{"using":[],"methodCalls":[["Mailbox/get",{"accountId":"`+c.account+`"},"m"]]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte(`"forbidden"`)) {
		t.Fatalf("Mailbox/get: want the method error forbidden, got %s", raw)
	}
}
