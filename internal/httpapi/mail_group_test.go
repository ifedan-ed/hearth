package httpapi_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"hearth/internal/app"
	"hearth/internal/config"
	"hearth/internal/events"
	"hearth/internal/mailapp"
)

// Group mailboxes through Hearth (internal/mailapp groups.go), against
// the throwaway Hearth Mail: what a member's web Mail does in a group
// mailbox goes through the member's own connection, with nothing stored
// for the group; what Hearth does by itself with mail stays out of it.

// member makes a Hearth person whose native mailbox is the test's
// mailbox at address, signed in; with the mailbox's id in Hearth.
func (b *groupBed) member(t *testing.T, name, address string) (*client, mailapp.User, int) {
	t.Helper()
	u := b.e.user(name, false, "")
	// Her name in Hearth, which a message she sends from a group mailbox
	// must give in its Sender (mailapp groupSenderRefusal).
	b.e.setProfile(name, strings.ToUpper(name[:1])+name[1:]+" Example", "")
	mu := mailapp.User{ID: u.ID, Username: u.Username}
	a, err := b.e.app.Mail.SetNative(context.Background(), mu, b.url, address, b.pw)
	if err != nil {
		t.Fatal(err)
	}
	c := b.e.client()
	must(t, c.signin(name, pw), 200)
	return c, mu, int(a.ID)
}

// groupIn is the group mailbox's JMAP account id in a session as Hearth
// hands it to the browser ("" when it is not listed).
func groupIn(session map[string]any, address string) string {
	accounts, _ := session["accounts"].(map[string]any)
	for id, a := range accounts {
		if asMap(a)["name"] == address {
			return id
		}
	}
	return ""
}

// forget drops what the event stream has brought so far, the events
// still waiting in it included: a test that clears only got would count
// an event sent before the step it checks (as one at the very moment a
// member is removed, while she still is one).
func forget(sub *events.Sub, got map[string]bool) {
	seen(sub, got, "", "")
	for k := range got {
		delete(got, k)
	}
}

// seen drains the person's event stream and says whether an event of
// the type whose data contains want has come.
func seen(sub *events.Sub, got map[string]bool, typ, want string) bool {
	for {
		select {
		case ev := <-sub.C:
			got[ev.Type+" "+string(ev.Data)] = true
		default:
			for k := range got {
				if strings.HasPrefix(k, typ+" ") && strings.Contains(k, want) {
					return true
				}
			}
			return false
		}
	}
}

// TestGroupMailboxes: a member's Mail in a group mailbox, through
// Hearth: the page brings it with the member's own session, its folders,
// mail, flags, moves and search go through the member's connection, its
// changes reach the member's event stream under the group's account,
// files are attached from and saved into Files, mail goes out from the
// group's address naming the member as Sender; and membership is the
// mail server's, followed at once: removed in Administration, the member
// is told, the session no longer lists it and every door refuses it;
// added again, it is back.
func TestGroupMailboxes(t *testing.T) {
	b := newGroupBed(t, func(c *config.Config) { c.Mailboxes.GroupMailboxes = true })
	e := b.e
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.app.Mail.Run(ctx)
	ann, annUser, acct := b.member(t, "ann", b.ann)
	cy := directAs(t, b.url, b.cy, b.pw)
	cyOwn := cy.session().PrimaryAccounts["urn:ietf:params:jmap:mail"]
	cyIdentity, _, _ := cy.identityOf(cyOwn, b.cy)
	run := fmt.Sprintf("h%d", time.Now().UnixNano()%1e9)

	// The page's own data lists the group mailbox: no request of its own.
	boot := must(t, ann.do("GET", "/api/v1/mail/boot", nil), 200).body
	if boot["groupMailboxes"] != true {
		t.Fatalf("boot: groupMailboxes %v", boot["groupMailboxes"])
	}
	session := asMap(asMap(boot["sessions"])[fmt.Sprint(acct)])
	g := groupIn(session, b.desk)
	own, _ := asMap(session["primaryAccounts"])["urn:ietf:params:jmap:mail"].(string)
	if g == "" || g == own {
		t.Fatalf("the page's session does not list the group mailbox: %v", session["accounts"])
	}
	if n := len(must(t, ann.do("GET", "/api/v1/mail/accounts", nil), 200).body["accounts"].([]any)); n != 1 {
		t.Fatalf("the group mailbox became a stored mailbox: %d accounts", n)
	}

	// Its folders, through the member's connection.
	gf := ann.boxes(acct, g)
	if gf["inbox"] == "" || gf["sent"] == "" || gf["drafts"] == "" {
		t.Fatalf("the group's folders: %v", gf)
	}

	// New mail for the group reaches the member's event stream as a change
	// in that group mailbox, and nothing else of Hearth's follows it.
	sub := e.app.Hub.Subscribe(annUser.ID, "")
	defer e.app.Hub.Unsubscribe(sub)
	got := map[string]bool{}
	time.Sleep(1500 * time.Millisecond) // the watcher's first look
	subject := "For the desk " + run
	sent := time.Now()
	if refusal := cy.send(cyOwn, cyIdentity, post{from: b.cy, to: b.desk, subject: subject}); refusal != "" {
		t.Fatal(refusal)
	}
	eventually(t, "the group mailbox's change on the member's event stream", 20*time.Second, func() bool {
		return seen(sub, got, "mail", fmt.Sprintf(`"shared":%q`, g))
	})
	t.Logf("a group mailbox's new mail on the member's event stream %v after it was sent", time.Since(sent).Round(time.Millisecond))
	var ids []string
	eventually(t, "the message in the group's Inbox through Hearth", 15*time.Second, func() bool {
		ids = ann.query(acct, g, gf["inbox"], subject)
		return len(ids) == 1
	})
	time.Sleep(time.Second)
	if seen(sub, got, "mail.new", run) || seen(sub, got, "mail.unread", `"unread":1`) {
		t.Fatalf("Hearth announced or counted a group mailbox's mail as the person's own: %v", got)
	}

	// Read, flag, move, and search inside the group mailbox.
	id := ids[0]
	r := ann.jm(acct,
		[]any{"Email/get", map[string]any{"accountId": g, "ids": ids, "properties": []string{"subject", "bodyValues", "textBody", "blobId"}, "fetchTextBodyValues": true}, "b"},
		[]any{"Email/set", map[string]any{"accountId": g, "update": map[string]any{id: map[string]any{"keywords/$seen": true, "keywords/$flagged": true}}}, "f"},
		[]any{"Mailbox/set", map[string]any{"accountId": g, "create": map[string]any{"d": map[string]any{"name": "Handled", "parentId": nil}}}, "c"},
		[]any{"Email/set", map[string]any{"accountId": g, "update": map[string]any{id: map[string]any{"mailboxIds/" + gf["inbox"]: nil, "mailboxIds/#d": true}}}, "m"},
		[]any{"Email/query", map[string]any{"accountId": g, "filter": map[string]any{"text": run}}, "q"})
	message := r["b"]["list"].([]any)[0].(map[string]any)
	if message["subject"] != subject || asMap(r["f"]["updated"])[id] == nil && r["f"]["notUpdated"] != nil || r["m"]["notUpdated"] != nil {
		t.Fatalf("read, flag, move: %v", r)
	}
	if found := r["q"]["ids"].([]any); len(found) != 1 || found[0] != id {
		t.Fatalf("search inside the group mailbox: %v", r["q"])
	}
	// The same words in the person's own mailbox: nothing (the search is
	// the open mailbox's).
	if mine := ann.jm(acct, []any{"Email/query", map[string]any{"accountId": own, "filter": map[string]any{"text": run}}, "q"})["q"]["ids"].([]any); len(mine) != 0 {
		t.Fatalf("the group's mail is in the member's own mailbox: %v", mine)
	}

	// Files: the message saved into the member's Files from the group
	// mailbox, and a file of theirs attached as a blob of the group's.
	blob := message["blobId"].(string)
	name := "desk-" + run + ".eml"
	save := map[string]string{"blobId": blob, "name": name, "folder": "/", "shared": g}
	if p := must(t, ann.do("POST", fmt.Sprintf("/api/v1/mail/accounts/%d/save-to-files", acct), save), 200).body["path"]; p != "/"+name {
		t.Fatalf("saved at %v", p)
	}
	attached := must(t, ann.do("POST", fmt.Sprintf("/api/v1/mail/accounts/%d/attach-file", acct), map[string]string{"path": "/" + name, "shared": g}), 200).body
	if attached["blobId"] == "" || attached["accountId"] != g {
		t.Fatalf("attached to %v, not the group mailbox %s: %v", attached["accountId"], g, attached)
	}
	// An account the session does not list is refused before the mail
	// server is asked.
	if r := must(t, ann.do("POST", fmt.Sprintf("/api/v1/mail/accounts/%d/attach-file", acct), map[string]string{"path": "/" + name, "shared": cyOwn}), 404); r.code() != "no_group_mailbox" {
		t.Fatal(r.raw)
	}
	// An upload and a download in the group mailbox, as the composer and
	// the reader make them.
	up := must(t, ann.do("POST", fmt.Sprintf("/api/v1/mail/accounts/%d/upload/%s", acct, g), []byte("a note for the desk")), 200).body
	if up["blobId"] == "" {
		t.Fatal("no upload into the group mailbox")
	}
	if dl := ann.do("GET", fmt.Sprintf("/api/v1/mail/accounts/%d/download/%s/%s?name=m.eml&type=message/rfc822", acct, g, blob), nil); dl.status != 200 || !strings.Contains(string(dl.raw), subject) {
		t.Fatalf("download from the group mailbox: %d", dl.status)
	}

	// Sent from the group's address with the upload attached, the member
	// named as Sender (what the composer sends): the recipient sees both,
	// and the copy is in the group's Sent.
	identities := ann.jm(acct, []any{"Identity/get", map[string]any{"accountId": g}, "i"})["i"]["list"].([]any)
	if len(identities) != 1 || asMap(identities[0])["email"] != b.desk {
		t.Fatalf("the group mailbox's identities: %v", identities)
	}
	reply := "Answer from the desk " + run
	out := ann.jm(acct,
		[]any{"Email/set", map[string]any{"accountId": g, "create": map[string]any{"d": map[string]any{
			"mailboxIds": map[string]bool{gf["drafts"]: true}, "keywords": map[string]bool{"$draft": true, "$seen": true},
			"from": []map[string]string{{"name": "Front desk", "email": b.desk}}, "sender": []map[string]string{{"name": "Ann Example", "email": b.ann}},
			"to": []map[string]string{{"email": b.cy}}, "subject": reply,
			"bodyValues": map[string]any{"t": map[string]string{"value": "Answered from the desk."}}, "textBody": []map[string]string{{"partId": "t", "type": "text/plain"}},
			"attachments": []map[string]any{{"blobId": up["blobId"], "type": "text/plain", "name": "note.txt", "disposition": "attachment"}}}}}, "e"},
		[]any{"EmailSubmission/set", map[string]any{"accountId": g, "create": map[string]any{"s": map[string]any{"identityId": asMap(identities[0])["id"], "emailId": "#d"}},
			"onSuccessUpdateEmail": map[string]any{"#s": map[string]any{"mailboxIds/" + gf["drafts"]: nil, "mailboxIds/" + gf["sent"]: true, "keywords/$draft": nil}}}, "s"})
	if asMap(out["e"]["created"])["d"] == nil || asMap(out["s"]["created"])["s"] == nil {
		t.Fatalf("not sent from the group mailbox: %v", out)
	}
	// Any other Sender is refused by Hearth: TestGroupSenderThroughHearth.
	var arrived []groupMail
	eventually(t, "the reply at the recipient", 20*time.Second, func() bool {
		arrived, _ = cy.find(cyOwn, reply)
		return len(arrived) == 1
	})
	if arrived[0].From != b.desk || arrived[0].Sender != b.ann {
		t.Fatalf("the recipient sees From %q Sender %q", arrived[0].From, arrived[0].Sender)
	}
	if kept := ann.query(acct, g, gf["sent"], reply); len(kept) != 1 {
		t.Fatalf("the copy is not in the group's Sent: %v", kept)
	}

	// Removed from the group in Administration: the member's Mail is told
	// at once, the session Hearth hands out no longer lists the mailbox,
	// and every door to it refuses.
	removed := time.Now()
	b.members(t, b.ben)
	eventually(t, "mail.accounts for the removed member", 5*time.Second, func() bool { return seen(sub, got, "mail.accounts", "") })
	told := time.Since(removed)
	fresh := must(t, ann.do("GET", fmt.Sprintf("/api/v1/mail/accounts/%d/session", acct), nil), 200).body
	if groupIn(fresh, b.desk) != "" {
		t.Fatalf("the session still lists the group mailbox %v after the removal", time.Since(removed))
	}
	t.Logf("removed: the member's Mail was told %v after the change began, and the session read then no longer lists the group mailbox", told.Round(time.Millisecond))
	refused := must(t, ann.do("POST", fmt.Sprintf("/api/v1/mail/accounts/%d/jmap", acct), map[string]any{
		"using": []string{"urn:ietf:params:jmap:core", "urn:ietf:params:jmap:mail"}, "methodCalls": []any{[]any{"Email/query", map[string]any{"accountId": g, "filter": map[string]any{"text": run}}, "q"}}}), 200)
	answer := refused.body["methodResponses"].([]any)[0].([]any)
	if answer[0] != "error" || asMap(answer[1])["type"] != "forbidden" {
		// The web app takes this refusal for "no longer available"
		// (web/src/screens/mail/core/client.ts GONE).
		t.Fatalf("the removed member's request in the group mailbox: %v", answer)
	}
	for _, door := range []resp{
		ann.do("POST", fmt.Sprintf("/api/v1/mail/accounts/%d/attach-file", acct), map[string]string{"path": "/" + name, "shared": g}),
		ann.do("POST", fmt.Sprintf("/api/v1/mail/accounts/%d/save-to-files", acct), save),
	} {
		if door.status != 404 || door.code() != "no_group_mailbox" {
			t.Fatalf("a removed member's file request: %d %s", door.status, door.raw)
		}
	}
	if up := ann.do("POST", fmt.Sprintf("/api/v1/mail/accounts/%d/upload/%s", acct, g), []byte("x")); up.status == 200 {
		t.Fatalf("a removed member uploaded into the group mailbox")
	}
	if dl := ann.do("GET", fmt.Sprintf("/api/v1/mail/accounts/%d/download/%s/%s", acct, g, blob), nil); dl.status == 200 {
		t.Fatalf("a removed member downloaded from the group mailbox")
	}
	// Her own mailbox works as before.
	if ann.boxes(acct, own)["inbox"] == "" {
		t.Fatal("the member's own mailbox stopped working")
	}
	// A later change in the group mailbox is no longer passed on to her.
	forget(sub, got)
	if refusal := cy.send(cyOwn, cyIdentity, post{from: b.cy, to: b.desk, subject: "After " + run}); refusal != "" {
		t.Fatal(refusal)
	}
	time.Sleep(3 * time.Second)
	if seen(sub, got, "mail", `"shared"`) {
		t.Fatalf("a removed member is still told of the group mailbox's changes: %v", got)
	}

	// Added again: told at once, listed again, and its changes pass on
	// again (the push stream was opened anew for it).
	added := time.Now()
	b.members(t, b.ann, b.ben)
	eventually(t, "mail.accounts for the added member", 5*time.Second, func() bool { return seen(sub, got, "mail.accounts", "") })
	if groupIn(must(t, ann.do("GET", fmt.Sprintf("/api/v1/mail/accounts/%d/session", acct), nil), 200).body, b.desk) != g {
		t.Fatal("the member added again does not have the group mailbox")
	}
	t.Logf("added: told and listed %v after the change began", time.Since(added).Round(time.Millisecond))
	time.Sleep(time.Second) // the stream opens again
	if refusal := cy.send(cyOwn, cyIdentity, post{from: b.cy, to: b.desk, subject: "Again " + run}); refusal != "" {
		t.Fatal(refusal)
	}
	eventually(t, "the group mailbox's changes passed on again", 20*time.Second, func() bool {
		return seen(sub, got, "mail", fmt.Sprintf(`"shared":%q`, g))
	})
}

// TestGroupSenderThroughHearth: a message made in a group mailbox
// through Hearth's proxy must name the member, exactly, as its Sender.
// Hearth Mail takes any Sender from a member (TestGroupMailboxOnServer),
// so each of these would otherwise go out as the group in someone else's
// name or in nobody's: another member's address, her own address under
// another member's name, no Sender, the key written with a JSON escape,
// and a Sender set as a raw header (top level, in another form, in a
// body part). Her own exact Sender is taken, and in her own mailbox
// nothing is looked into.
func TestGroupSenderThroughHearth(t *testing.T) {
	b := newGroupBed(t, func(c *config.Config) { c.Mailboxes.GroupMailboxes = true })
	ann, _, acct := b.member(t, "ann", b.ann)
	boot := must(t, ann.do("GET", "/api/v1/mail/boot", nil), 200).body
	session := asMap(asMap(boot["sessions"])[fmt.Sprint(acct)])
	g := groupIn(session, b.desk)
	own, _ := asMap(session["primaryAccounts"])["urn:ietf:params:jmap:mail"].(string)
	if g == "" {
		t.Fatal("the session does not list the group mailbox")
	}
	drafts := ann.boxes(acct, g)["drafts"]
	path := fmt.Sprintf("/api/v1/mail/accounts/%d/jmap", acct)
	// create is one Email/set create in account, its message's own
	// properties given as JSON text (so a key can be written escaped).
	create := func(account, props string) resp {
		return ann.do("POST", path, []byte(`{"using":["urn:ietf:params:jmap:core","urn:ietf:params:jmap:mail"],"methodCalls":[["Email/set",{"accountId":"`+
			account+`","create":{"d":{"mailboxIds":{"`+drafts+`":true},"from":[{"name":"Front desk","email":"`+b.desk+`"}],"subject":"Sender check",`+props+`}}},"e"]]}`))
	}
	ann0 := `"sender":[{"name":"Ann Example","email":"` + b.ann + `"}]`
	for name, props := range map[string]string{
		"another member":        `"sender":[{"name":"Ben Example","email":"` + b.ben + `"}]`,
		"another member's name": `"sender":[{"name":"Ben Example","email":"` + b.ann + `"}]`,
		"no sender":             `"keywords":{"$draft":true}`,
		"escaped key":           `"\u0073ender":[{"name":"Ben Example","email":"` + b.ben + `"}]`,
		"header form":           ann0 + `,"header:Sender":" Ben Example <` + b.ben + `>"`,
		"header as addresses":   ann0 + `,"header:Sender:asAddresses":[{"name":"Ben Example","email":"` + b.ben + `"}]`,
		"header in a body part": ann0 + `,"bodyValues":{"t":{"value":"x"}},"bodyStructure":{"partId":"t","type":"text/plain","header:Sender":" ` + b.ben + `"}`,
	} {
		if r := create(g, props); r.status != 403 || r.code() != "foreign_sender" {
			t.Errorf("%s: %d %s", name, r.status, r.raw)
		}
	}
	// Routes around Email/set's create, each read as the mail server
	// reads it: a message copied in from her own mailbox (where nothing
	// is checked) or imported whole; the same create id twice (the server
	// makes both, encoding/json keeps the last); "methodCalls" beside a
	// "methodcalls" that encoding/json would read instead; a create entry
	// Hearth cannot read beside a forged one.
	ben := `"sender":[{"name":"Ben Example","email":"` + b.ben + `"}]`
	head := `{"using":["urn:ietf:params:jmap:core","urn:ietf:params:jmap:mail"],`
	message := func(props string) string {
		return `{"mailboxIds":{"` + drafts + `":true},"from":[{"name":"Front desk","email":"` + b.desk + `"}],"subject":"Sender check",` + props + `}`
	}
	set := func(creates string) string {
		return `["Email/set",{"accountId":"` + g + `","create":{` + creates + `}},"e"]`
	}
	for name, c := range map[string]struct {
		body string
		code string
	}{
		"copied from her own mailbox": {head + `"methodCalls":[["Email/copy",{"fromAccountId":"` + own + `","accountId":"` + g + `","create":{"c":{"id":"x","mailboxIds":{"` + drafts + `":true}}}},"c"]]}`, "foreign_sender"},
		"imported whole":              {head + `"methodCalls":[["Email/import",{"accountId":"` + g + `","emails":{"i":{"blobId":"x","mailboxIds":{"` + drafts + `":true}}}},"i"]]}`, "foreign_sender"},
		"one create id twice":         {head + `"methodCalls":[` + set(`"d":`+message(ben)+`,"d":`+message(ann0)) + `]}`, "ambiguous_request"},
		"methodCalls in two cases":    {head + `"methodCalls":[` + set(`"d":`+message(ben)) + `],"methodcalls":[]}`, "ambiguous_request"},
		"an entry Hearth cannot read": {head + `"methodCalls":[` + set(`"d":`+message(ben)+`,"e":5`) + `]}`, "foreign_sender"},
	} {
		if r := ann.do("POST", path, []byte(c.body)); r.code() != c.code {
			t.Errorf("%s: %d %s", name, r.status, r.raw)
		}
	}
	// Exactly her: taken.
	if r := must(t, create(g, ann0), 200); !strings.Contains(string(r.raw), `"created"`) {
		t.Fatalf("her own Sender: %s", r.raw)
	}
	// Her own mailbox: not looked into (the mail server judges it).
	if r := create(own, `"keywords":{"$draft":true}`); r.status != 200 {
		t.Fatalf("a message in her own mailbox: %d %s", r.status, r.raw)
	}
}

// TestGroupMailboxesAcrossInstances: a change of a group's members made
// on one instance reaches the instance that holds the member's mailbox
// (its kept session and push stream): removed, she is no longer told of
// the group mailbox's changes; added again, she is, without waiting for
// a request of her own.
func TestGroupMailboxesAcrossInstances(t *testing.T) {
	b := newGroupBed(t, func(c *config.Config) { c.Mailboxes.GroupMailboxes = true })
	ann, annUser, acct := b.member(t, "ann", b.ann)
	boot := must(t, ann.do("GET", "/api/v1/mail/boot", nil), 200).body
	g := groupIn(asMap(asMap(boot["sessions"])[fmt.Sprint(acct)]), b.desk)
	if g == "" {
		t.Fatal("the session does not list the group mailbox")
	}
	// The second instance, on the same database and Valkey, follows the
	// mailboxes (the first runs no watcher); the members are changed
	// through the first.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	other, err := app.Open(ctx, b.e.cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	go other.Hub.Run(ctx)
	go other.Mail.Run(ctx)
	sub := b.e.app.Hub.Subscribe(annUser.ID, "")
	defer b.e.app.Hub.Unsubscribe(sub)
	got := map[string]bool{}
	cy := directAs(t, b.url, b.cy, b.pw)
	cyOwn := cy.session().PrimaryAccounts["urn:ietf:params:jmap:mail"]
	cyIdentity, _, _ := cy.identityOf(cyOwn, b.cy)
	send := func(subject string) {
		t.Helper()
		if refusal := cy.send(cyOwn, cyIdentity, post{from: b.cy, to: b.desk, subject: subject}); refusal != "" {
			t.Fatal(refusal)
		}
	}
	time.Sleep(1500 * time.Millisecond) // the other instance's first look
	send("Before")
	eventually(t, "the group mailbox's change from the other instance", 20*time.Second, func() bool {
		return seen(sub, got, "mail", fmt.Sprintf(`"shared":%q`, g))
	})

	b.members(t, b.ben)
	time.Sleep(time.Second)
	forget(sub, got)
	send("Removed")
	time.Sleep(3 * time.Second)
	if seen(sub, got, "mail", `"shared"`) {
		t.Fatalf("the other instance still passes on the group mailbox's changes to a removed member: %v", got)
	}

	b.members(t, b.ann, b.ben)
	time.Sleep(time.Second) // the stream opens again there
	send("Added again")
	eventually(t, "the group mailbox's changes passed on again by the other instance", 20*time.Second, func() bool {
		return seen(sub, got, "mail", fmt.Sprintf(`"shared":%q`, g))
	})
}

// TestGroupMailboxesChangedOnServer: a change of members made on the
// mail server itself (its own console or API), of which Hearth hears
// nothing but the server ending the member's push stream. Removed, she is
// told of the group mailbox no more (the session is read again with the
// stream, not judged by the copy from before); added again, its changes,
// including one made while the stream was being opened again, reach her.
//
// Needs a Hearth Mail build (MAIL_TEST_HEARTH_MAIL): ending a person's
// push streams when their groups change is Hearth Mail's own change
// (hearth-mail 7d7c39ac, "push ends when a person's groups change");
// upstream Inbuxa (GitHub's runs) keeps the stream open, so Hearth hears
// nothing of the removal there and has nothing to read the session again
// on.
func TestGroupMailboxesChangedOnServer(t *testing.T) {
	if os.Getenv("MAIL_TEST_HEARTH_MAIL") == "" {
		t.Skip("MAIL_TEST_HEARTH_MAIL not set: only Hearth Mail ends a member's push stream when their groups change on the server (scripts/test.sh with the default image, scripts/mail-image)")
	}
	b := newGroupBed(t, func(c *config.Config) { c.Mailboxes.GroupMailboxes = true })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go b.e.app.Mail.Run(ctx)
	ann, annUser, acct := b.member(t, "ann", b.ann)
	g := groupIn(asMap(asMap(must(t, ann.do("GET", "/api/v1/mail/boot", nil), 200).body["sessions"])[fmt.Sprint(acct)]), b.desk)
	if g == "" || b.ids["ann"] == "" {
		t.Fatalf("the group mailbox %q, ann's account %q", g, b.ids["ann"])
	}
	sub := b.e.app.Hub.Subscribe(annUser.ID, "")
	defer b.e.app.Hub.Unsubscribe(sub)
	got := map[string]bool{}
	cy := directAs(t, b.url, b.cy, b.pw)
	cyOwn := cy.session().PrimaryAccounts["urn:ietf:params:jmap:mail"]
	cyIdentity, _, _ := cy.identityOf(cyOwn, b.cy)
	send := func(subject string) {
		t.Helper()
		if refusal := cy.send(cyOwn, cyIdentity, post{from: b.cy, to: b.desk, subject: subject}); refusal != "" {
			t.Fatal(refusal)
		}
	}
	member := func(on bool) {
		t.Helper()
		var v any
		if on {
			v = true
		}
		if err := b.remote.Call(ctx, "x:Account/set", map[string]any{"update": map[string]any{
			b.ids["ann"]: map[string]any{"memberGroupIds/" + b.groupID: v}}}, nil); err != nil {
			t.Fatal(err)
		}
	}
	shared := fmt.Sprintf(`"shared":%q`, g)
	time.Sleep(1500 * time.Millisecond) // the watcher's first look
	send("Before")
	eventually(t, "the group mailbox's change", 20*time.Second, func() bool { return seen(sub, got, "mail", shared) })

	member(false)
	time.Sleep(3 * time.Second) // the stream ends and opens again
	forget(sub, got)
	send("Removed")
	time.Sleep(3 * time.Second)
	if seen(sub, got, "mail", `"shared"`) {
		t.Fatalf("removed on the mail server, she is still told of the group mailbox: %v", got)
	}

	// Added again, and mail to the group at once, while her stream is
	// being opened again.
	member(true)
	send("Back")
	eventually(t, "the group mailbox's change after she was added again", 20*time.Second, func() bool { return seen(sub, got, "mail", shared) })
}

// TestGroupMailboxesOff: without MAIL_GROUP_MAILBOXES nothing of this is
// there: the page says so, a group mailbox's changes are not passed on
// as such, a change of a group's members tells nobody's Mail, and the
// proxy is as it was before group mailboxes: the session route hands out
// the kept session, no Sender is looked into, and a blob request is the
// mail server's to answer.
func TestGroupMailboxesOff(t *testing.T) {
	b := newGroupBed(t)
	e := b.e
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ann, annUser, acct := b.member(t, "ann", b.ann)
	boot := must(t, ann.do("GET", "/api/v1/mail/boot", nil), 200).body
	if boot["groupMailboxes"] != false {
		t.Fatalf("boot: groupMailboxes %v", boot["groupMailboxes"])
	}
	g := groupIn(asMap(asMap(boot["sessions"])[fmt.Sprint(acct)]), b.desk)
	if g == "" {
		t.Skip("the mail server lists no group mailbox in the session")
	}
	// Members changed: the session route hands out the kept copy, which
	// still lists the group, as before group mailboxes (the mail server is
	// not asked again). Before the watcher runs, so that nothing else
	// reads the session in between.
	b.members(t, b.ben)
	if groupIn(must(t, ann.do("GET", fmt.Sprintf("/api/v1/mail/accounts/%d/session", acct), nil), 200).body, b.desk) != g {
		t.Fatal("the session route asked the mail server again with the setting off")
	}
	b.members(t, b.ann, b.ben)
	go e.app.Mail.Run(ctx)
	sub := e.app.Hub.Subscribe(annUser.ID, "")
	defer e.app.Hub.Unsubscribe(sub)
	got := map[string]bool{}
	time.Sleep(1500 * time.Millisecond)
	cy := directAs(t, b.url, b.cy, b.pw)
	cyOwn := cy.session().PrimaryAccounts["urn:ietf:params:jmap:mail"]
	cyIdentity, _, _ := cy.identityOf(cyOwn, b.cy)
	if refusal := cy.send(cyOwn, cyIdentity, post{from: b.cy, to: b.desk, subject: "Off"}); refusal != "" {
		t.Fatal(refusal)
	}
	time.Sleep(3 * time.Second)
	if seen(sub, got, "mail", `"shared"`) {
		t.Fatalf("a group mailbox's change was passed on with the setting off: %v", got)
	}
	// The proxy passes on what it always did: a Sender is not looked
	// into, and a blob request for an account the session does not list
	// is the mail server's to answer.
	jm := fmt.Sprintf("/api/v1/mail/accounts/%d/jmap", acct)
	for _, account := range []string{g, asMap(asMap(asMap(boot["sessions"])[fmt.Sprint(acct)])["primaryAccounts"])["urn:ietf:params:jmap:mail"].(string)} {
		r := ann.do("POST", jm, map[string]any{"using": []string{"urn:ietf:params:jmap:core", "urn:ietf:params:jmap:mail"},
			"methodCalls": []any{[]any{"Email/set", map[string]any{"accountId": account, "create": map[string]any{"d": map[string]any{
				"from": []map[string]string{{"email": b.desk}}, "sender": []map[string]string{{"email": b.ben}}, "subject": "Off"}}}, "e"}}})
		if r.status != 200 || r.code() == "foreign_sender" {
			t.Fatalf("a Sender was looked into with the setting off: %d %s", r.status, r.raw)
		}
	}
	if up := ann.do("POST", fmt.Sprintf("/api/v1/mail/accounts/%d/upload/%s", acct, cyOwn), []byte("x")); up.code() == "no_group_mailbox" {
		t.Fatalf("an upload was refused by Hearth with the setting off: %s", up.raw)
	}
	// Members changed: nobody's Mail is told.
	b.members(t, b.ben)
	time.Sleep(time.Second)
	if seen(sub, got, "mail.accounts", "") {
		t.Fatalf("mail.accounts with the setting off: %v", got)
	}
}

// TestGroupMailboxesStayOut: what Hearth does by itself with a person's
// mail never reaches a group mailbox they are a member of, with group
// mailboxes switched on: the search behind the top bar and the Copilot's
// search tool finds nothing of it, the Copilot's read tool does not open
// its messages, and neither drafts into it. (The content index's side of
// the same rule is mailsrc's TestIndexKeepsToOwnMailbox.) The owner has
// not decided that they should; until then this fails if they start to.
func TestGroupMailboxesStayOut(t *testing.T) {
	b := newGroupBed(t, func(c *config.Config) { c.Mailboxes.GroupMailboxes = true })
	ctx := context.Background()
	ann, annUser, acct := b.member(t, "ann", b.ann)
	cy := directAs(t, b.url, b.cy, b.pw)
	cyOwn := cy.session().PrimaryAccounts["urn:ietf:params:jmap:mail"]
	cyIdentity, _, _ := cy.identityOf(cyOwn, b.cy)
	word := fmt.Sprintf("quokka%d", time.Now().UnixNano()%1e9)
	// The same word in a message to the group and in one to Ann herself.
	for _, to := range []string{b.desk, b.ann} {
		if refusal := cy.send(cyOwn, cyIdentity, post{from: b.cy, to: to, subject: "About " + word + " for " + to}); refusal != "" {
			t.Fatal(refusal)
		}
	}
	session := must(t, ann.do("GET", fmt.Sprintf("/api/v1/mail/accounts/%d/session", acct), nil), 200).body
	g := groupIn(session, b.desk)
	own := asMap(session["primaryAccounts"])["urn:ietf:params:jmap:mail"].(string)
	var inGroup, inOwn []any
	eventually(t, "both messages", 20*time.Second, func() bool {
		r := ann.jm(acct,
			[]any{"Email/query", map[string]any{"accountId": g, "filter": map[string]any{"subject": word}}, "g"},
			[]any{"Email/query", map[string]any{"accountId": own, "filter": map[string]any{"subject": word}}, "o"})
		inGroup, inOwn = r["g"]["ids"].([]any), r["o"]["ids"].([]any)
		return len(inGroup) == 1 && len(inOwn) == 1
	})

	found, err := e2eSearch(ctx, b, annUser, word)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0] != inOwn[0] {
		t.Fatalf("the all-mail search found %v; the person's own message is %v, the group's %v", found, inOwn, inGroup)
	}
	// The Copilot's read tool: the group's message is not in her mail.
	// (Message ids are only unique within an account, so the group's id
	// may name a message of her own: what counts is what comes back.)
	if m, err := b.e.app.Mail.ReadMail(ctx, annUser, int64(acct), inGroup[0].(string)); err == nil && strings.Contains(m.Subject, b.desk) {
		t.Fatalf("the Copilot's read tool opened a group mailbox's message: %q", m.Subject)
	}
	if m, err := b.e.app.Mail.ReadMail(ctx, annUser, int64(acct), inOwn[0].(string)); err != nil || !strings.Contains(m.Subject, word+" for "+b.ann) {
		t.Fatalf("her own message: %v %v", m.Subject, err)
	}
	// And its sender is her own address, never the group's.
	from, err := b.e.app.Mail.SenderOf(ctx, annUser, int64(acct))
	if err != nil || from.Identity.Email != b.ann {
		t.Fatalf("Hearth's own mail for her goes out as %q: %v", from.Identity.Email, err)
	}
}

// e2eSearch is the all-mail search (the top bar's Mail group and the
// Copilot's search_mail): the ids found.
func e2eSearch(ctx context.Context, b *groupBed, u mailapp.User, q string) ([]any, error) {
	hits, err := b.e.app.Mail.SearchMail(ctx, u, q, 20)
	out := make([]any, len(hits))
	for i, h := range hits {
		out[i] = h.EmailID
	}
	return out, err
}
