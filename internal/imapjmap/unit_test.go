package imapjmap

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"

	"hearth/internal/jmap"
)

func TestPointer(t *testing.T) {
	var doc any
	_ = json.Unmarshal([]byte(`{"ids":["a","b"],"list":[{"threadId":"t1","emailIds":["a","c"]},{"threadId":"t2","emailIds":["b"]}]}`), &doc)
	for path, want := range map[string]string{
		"/ids":             `["a","b"]`,
		"/list/*/threadId": `["t1","t2"]`,
		"/list/*/emailIds": `["a","c","b"]`,
		"/list/1/threadId": `"t2"`,
	} {
		v, err := pointer(doc, path)
		got, _ := json.Marshal(v)
		if err != nil || string(got) != want {
			t.Errorf("%s: %s %v", path, got, err)
		}
	}
	if _, err := pointer(doc, "/nope"); err == nil {
		t.Error("a missing key resolves")
	}
}

func TestResultReferences(t *testing.T) {
	x := &exchange{decoded: map[string]any{}, created: map[string]string{}}
	x.responses = append(x.responses, jmap.Call("Email/query", map[string]any{"ids": []string{"e1", "e2"}}, "q"))
	args, err := x.resolveArgs(json.RawMessage(`{"accountId":"A","#ids":{"resultOf":"q","name":"Email/query","path":"/ids"}}`))
	if err != nil || string(args) != `{"accountId":"A","ids":["e1","e2"]}` {
		t.Fatalf("%s %v", args, err)
	}
	if _, err := x.resolveArgs(json.RawMessage(`{"#ids":{"resultOf":"z","name":"Email/query","path":"/ids"}}`)); err == nil {
		t.Fatal("a reference to no call resolves")
	}
	x.record(map[string]map[string]any{"draft": {"id": "E9"}})
	if id, ok := x.id("#draft"); !ok || id != "E9" {
		t.Fatal("creation id")
	}
	if _, ok := x.id("#other"); ok {
		t.Fatal("unknown creation id")
	}
}

func TestIDs(t *testing.T) {
	r := emailRef{folderID("INBOX"), 1700000000, 4242}
	back, ok := parseEmailID(r.id())
	if !ok || back != r {
		t.Fatalf("%v %v", back, ok)
	}
	ref, part, ok := parseBlobID(blobOf(r.id(), "2.1"))
	if !ok || ref != r || part != "2.1" {
		t.Fatal("blob id")
	}
	if _, _, ok := parseBlobID("u123"); ok {
		t.Fatal("an upload is not a message blob")
	}
	if n, ok := parseState("abc", stateString("abc", 7)); !ok || n != 7 {
		t.Fatal("state")
	}
	if _, ok := parseState("abc", stateString("other", 7)); ok {
		t.Fatal("another instance's state")
	}
}

func TestKeywords(t *testing.T) {
	kw, del := keywordsOf([]imap.Flag{imap.FlagSeen, imap.FlagDeleted, `\Recent`, "$Forwarded", "Work"})
	if !kw["$seen"] || !kw["$forwarded"] || !kw["work"] || !del || len(kw) != 3 {
		t.Fatalf("%v %v", kw, del)
	}
	if f, ok := flagOf("$seen"); !ok || f != imap.FlagSeen {
		t.Fatal("$seen")
	}
	if _, ok := flagOf("two words"); ok {
		t.Fatal("a keyword with a space")
	}
}

func TestFilterParsing(t *testing.T) {
	f, err := parseFilter(json.RawMessage(`{"operator":"AND","conditions":[{"text":"x"},{"inMailboxOtherThan":["fa","fb"]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if f.folderVerdict(&folder{id: "fa"}) != -1 || f.folderVerdict(&folder{id: "fc"}) != 0 {
		t.Fatal("inMailboxOtherThan")
	}
	g, _ := parseFilter(json.RawMessage(`{"inMailbox":"fa"}`))
	if g.folderVerdict(&folder{id: "fa"}) != 1 || g.folderVerdict(&folder{id: "fb"}) != -1 || !g.names("fa") {
		t.Fatal("inMailbox")
	}
	if _, err := parseFilter(json.RawMessage(`{"color":"red"}`)); err == nil || err.(*jmap.MethodError).Type != "unsupportedFilter" {
		t.Fatalf("unknown condition: %v", err)
	}
}

const multipartMail = "From: Ann <ann@example.org>\r\nTo: bob@example.org\r\nSubject: =?utf-8?q?Gr=C3=BC=C3=9Fe?=\r\nMessage-ID: <m1@example.org>\r\n" +
	"MIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=outer\r\n\r\n" +
	"--outer\r\nContent-Type: multipart/alternative; boundary=inner\r\n\r\n" +
	"--inner\r\nContent-Type: text/plain; charset=iso-8859-1\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\nHall=F6chen\r\n" +
	"--inner\r\nContent-Type: text/html; charset=utf-8\r\n\r\n<p>Hall&ouml;chen</p>\r\n--inner--\r\n" +
	"--outer\r\nContent-Type: application/pdf; name=a.pdf\r\nContent-Disposition: attachment; filename=a.pdf\r\nContent-Transfer-Encoding: base64\r\n\r\nJVBERi0=\r\n--outer--\r\n"

func TestParseStructure(t *testing.T) {
	p := parseMessage([]byte(multipartMail))
	text, html, atts := bodies(p.root)
	if len(text) != 1 || text[0].path != "1.1" || string(text[0].data) != "Hall\xf6chen" {
		t.Fatalf("text %+v", text)
	}
	if len(html) != 1 || html[0].path != "1.2" {
		t.Fatalf("html %+v", html)
	}
	if len(atts) != 1 || atts[0].name != "a.pdf" || string(atts[0].data) != "%PDF-" || atts[0].path != "2" {
		t.Fatalf("attachments %+v", atts)
	}
	v := bodyValue(text[0], 4)
	if v["value"] != "Hall" || v["isTruncated"] != true {
		t.Fatalf("truncated value %v", v)
	}
	if previewOf("<style>x{}</style><p>Hi &amp; bye</p>\n> quoted", true) != "Hi & bye" {
		t.Fatal("preview of HTML")
	}
	// The start of a newsletter ends inside its style sheet.
	if got := previewOf("<header>Hi</header> there<style>body{margin:0} .a{col", true); got != "Hi there" {
		t.Fatalf("preview of a start with an open style: %q", got)
	}
}

func TestBuildAndStrip(t *testing.T) {
	blobs := &MemoryBlobs{}
	c, err := New(Config{IMAP: Server{Host: "h", Port: 1, Security: TLS, Auth: Auth{Username: "u", Password: "p"}},
		SMTP:       Server{Host: "h", Port: 2, Security: TLS, Auth: Auth{Username: "u", Password: "p"}},
		Identities: []Identity{{Email: "ann@example.org"}}}, blobs)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	up, err := c.Upload(ctx, c.account, "text/csv", strings.NewReader("a,b\n"))
	if err != nil {
		t.Fatal(err)
	}
	e, bad := parseCreate(json.RawMessage(`{"mailboxIds":{"x":true},"from":[{"name":"Ann","email":"ann@example.org"}],
		"to":[{"email":"bob@example.org"}],"bcc":[{"email":"cat@example.org"}],"subject":"Numbers","inReplyTo":["q@example.org"],
		"bodyValues":{"t":{"value":"See attached."},"h":{"value":"<p>See attached.</p>"}},
		"textBody":[{"partId":"t","type":"text/plain"}],"htmlBody":[{"partId":"h","type":"text/html"}],
		"attachments":[{"blobId":"` + up.BlobID + `","type":"text/csv","name":"n.csv","disposition":"attachment"}]}`))
	if len(bad) > 0 {
		t.Fatal(bad)
	}
	raw, msgID, err := c.buildMessage(ctx, e)
	if err != nil {
		t.Fatal(err)
	}
	p := parseMessage(raw)
	text, html, atts := bodies(p.root)
	if len(text) != 1 || string(text[0].data) != "See attached." || len(html) != 1 || len(atts) != 1 || string(atts[0].data) != "a,b\n" {
		t.Fatalf("built message: %d %d %d", len(text), len(html), len(atts))
	}
	if p.header.Get("Bcc") == "" || !strings.Contains(p.header.Get("Message-Id"), msgID) || !strings.Contains(p.header.Get("In-Reply-To"), "q@example.org") {
		t.Fatal("headers")
	}
	stripped := withoutBcc(raw)
	if strings.Contains(string(stripped), "cat@example.org") || !strings.Contains(string(stripped), "bob@example.org") {
		t.Fatal("Bcc not stripped")
	}
	if len(stripped) >= len(raw) || !strings.HasSuffix(string(raw), string(stripped[len(stripped)-40:])) {
		t.Fatal("the body changed")
	}
	if _, bad := parseCreate(json.RawMessage(`{"colour":"red"}`)); len(bad) != 1 {
		t.Fatal("unknown property accepted")
	}
}

// TestBuildRelated: pictures in the text go with the HTML in
// multipart/related, files beside it in multipart/mixed around that, and
// a message with only pictures is multipart/related at the top.
func TestBuildRelated(t *testing.T) {
	blobs := &MemoryBlobs{}
	c, err := New(Config{IMAP: Server{Host: "h", Port: 1, Security: TLS, Auth: Auth{Username: "u", Password: "p"}},
		SMTP:       Server{Host: "h", Port: 2, Security: TLS, Auth: Auth{Username: "u", Password: "p"}},
		Identities: []Identity{{Email: "ann@example.org"}}}, blobs)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	pic, _ := c.Upload(ctx, c.account, "image/png", strings.NewReader("\x89PNG picture"))
	doc, _ := c.Upload(ctx, c.account, "text/csv", strings.NewReader("a,b\n"))
	build := func(attachments string) string {
		e, bad := parseCreate(json.RawMessage(`{"mailboxIds":{"x":true},"from":[{"email":"ann@example.org"}],"to":[{"email":"bob@example.org"}],"subject":"Plan",
			"bodyValues":{"t":{"value":"See the plan."},"h":{"value":"<p>See <img src=\"cid:p1@hearth\"></p>"}},
			"textBody":[{"partId":"t","type":"text/plain"}],"htmlBody":[{"partId":"h","type":"text/html"}],"attachments":[` + attachments + `]}`))
		if len(bad) > 0 {
			t.Fatal(bad)
		}
		raw, _, err := c.buildMessage(ctx, e)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	picture := `{"blobId":"` + pic.BlobID + `","type":"image/png","name":"plan.png","disposition":"inline","cid":"p1@hearth"}`
	file := `{"blobId":"` + doc.BlobID + `","type":"text/csv","name":"n.csv","disposition":"attachment"}`
	only := build(picture)
	head := only[:strings.Index(only, "\r\n\r\n")]
	if !strings.Contains(head, "multipart/related") || !strings.Contains(only, "Content-Id: <p1@hearth>") || !strings.Contains(only, "multipart/alternative") {
		t.Fatalf("pictures only:\n%s", only)
	}
	both := build(picture + "," + file)
	head = both[:strings.Index(both, "\r\n\r\n")]
	rel := strings.Index(both, "multipart/related")
	if !strings.Contains(head, "multipart/mixed") || rel == -1 || rel > strings.Index(both, "image/png") || strings.Index(both, "image/png") > strings.Index(both, "text/csv") {
		t.Fatalf("pictures and a file:\n%s", both)
	}
	p := parseMessage([]byte(both))
	text, html, atts := bodies(p.root)
	if len(text) != 1 || string(text[0].data) != "See the plan." || len(html) != 1 || len(atts) != 2 {
		t.Fatalf("read back: %d %d %d", len(text), len(html), len(atts))
	}
}

func TestVacationScript(t *testing.T) {
	// Away 20 December to 2 January in Lagos (UTC+1), as the web app sends
	// it: from their midnight, to the first moment after.
	var v vacation
	if err := json.Unmarshal([]byte(`{"isEnabled":true,"fromDate":"2026-12-19T23:00:00Z","toDate":"2027-01-02T23:00:00Z","subject":"Away","textBody":"Back in January."}`), &v); err != nil {
		t.Fatal(err)
	}
	s := vacationSieve(v)
	for _, want := range []string{`currentdate :zone "+0000" :value "ge" "iso8601" "2026-12-19T23:00:00"`, `currentdate :zone "+0000" :value "lt" "iso8601" "2027-01-02T23:00:00"`,
		`"fromDate":"2026-12-19T23:00:00Z"`, `:subject "Away"`, `"Back in January."`, vacationMark} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %q in\n%s", want, s)
		}
	}
	if strings.Contains(vacationSieve(vacation{}), "vacation :days") {
		t.Fatal("off still replies")
	}
}

func TestConfig(t *testing.T) {
	plain := Config{IMAP: Server{Host: "h", Port: 1, Security: None, Auth: Auth{Username: "u", Password: "p"}},
		SMTP: Server{Host: "h", Port: 2, Security: TLS, Auth: Auth{Username: "u", Password: "p"}}, Identities: []Identity{{Email: "a@b"}}}
	if err := plain.validate(); err == nil {
		t.Fatal("a password in the clear to a real server")
	}
	plain.AllowPrivate = true
	if err := plain.validate(); err != nil || plain.Timeout != time.Minute {
		t.Fatal(err)
	}
}

func TestThreads(t *testing.T) {
	c := &Conn{acct: newAccount()}
	now := time.Now()
	f := &folder{id: "fi", msgs: map[uint32]*message{
		1: {uid: 1, messageID: "a@x", received: now.Add(-3 * time.Hour)},
		2: {uid: 2, messageID: "b@x", inReplyTo: []string{"a@x"}, references: []string{"a@x"}, received: now.Add(-2 * time.Hour)},
		3: {uid: 3, messageID: "c@x", received: now},
		4: {uid: 4, received: now},
	}}
	s := &folder{id: "fs", msgs: map[uint32]*message{1: {uid: 1, messageID: "d@x", references: []string{"a@x", "b@x"}, received: now.Add(-time.Hour)}}}
	c.acct.folders = map[string]*folder{"fi": f, "fs": s}
	idx := c.threadsNow()
	id := func(f *folder, uid uint32) string { return emailRef{f.id, f.uidValidity, uid}.id() }
	t1 := idx.of[id(f, 1)]
	if idx.of[id(f, 2)] != t1 || idx.of[id(s, 1)] != t1 || idx.of[id(f, 3)] == t1 || len(idx.members[t1]) != 3 {
		t.Fatalf("threads: %+v", idx.members)
	}
	if idx.members[t1][0] != id(f, 1) {
		t.Fatal("oldest first")
	}
	if !strings.HasPrefix(idx.of[id(f, 4)], "t.") {
		t.Fatal("a message without Message-ID is on its own")
	}
}

// A request waiting for a busy account gives up with its context.
func TestDoRespectsContext(t *testing.T) {
	c, err := New(Config{IMAP: Server{Host: "h", Port: 1, Security: TLS, Auth: Auth{Username: "u", Password: "p"}},
		SMTP:       Server{Host: "h", Port: 2, Security: TLS, Auth: Auth{Username: "u", Password: "p"}},
		Identities: []Identity{{Email: "ann@example.org"}}}, &MemoryBlobs{})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.lock(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := c.Do(ctx, []byte(`{"using":[],"methodCalls":[["Core/echo",{},"0"]]}`)); err != context.DeadlineExceeded || time.Since(start) > time.Second {
		t.Fatalf("got %v after %v", err, time.Since(start))
	}
	c.unlock()
	if _, err := c.Do(context.Background(), []byte(`{"using":[],"methodCalls":[["Core/echo",{"a":1},"0"]]}`)); err != nil {
		t.Fatal(err)
	}
}
