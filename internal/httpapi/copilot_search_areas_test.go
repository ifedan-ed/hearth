package httpapi_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/copilot"
	copilotindex "hearth/internal/copilot/tools/index"
	"hearth/internal/pim"
)

// The Copilot's one search over the content index, against real Postgres,
// Qdrant and a throwaway mail server: it keeps out every area the person
// or their organisation switched off, mail and the calendar as well as
// files and notes.

// oneSearchEnv is Hearth with the index, the Copilot and mail, and two
// people with a mailbox each: ada (users[0]) and bob (users[1]).
type oneSearchEnv struct {
	*copilotEnv
	ada, bob  *client
	a1, b1    int
	ja, jb    string
	run       string
	mailUsers []mailUser
	adaID     int64
}

func newOneSearchEnv(t *testing.T) *oneSearchEnv {
	t.Helper()
	base, users := mailTestEnv(t)
	e, llm, _ := indexEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20, OAuthClients: map[string]string{}}
	})
	if _, err := e.app.Copilot.SetAdmin(context.Background(), copilot.CopilotAdmin{Enabled: true, Model: "standin"}); err != nil {
		t.Fatal(err)
	}
	ce := &copilotEnv{env: e, llm: llm}
	o := &oneSearchEnv{copilotEnv: ce, mailUsers: users,
		// The test mail server lives across runs: this run's word finds its own.
		run: fmt.Sprintf("qz%d", time.Now().UnixNano()%1e9)}
	o.ada, o.adaID = ce.person("ada")
	o.bob, _ = ce.person("bob")
	connect := func(c *client, u mailUser) int {
		r := must(t, c.do("POST", "/api/v1/mail/accounts", map[string]string{"address": base, "username": u.login, "secret": u.password, "auth": "password"}), 201)
		return int(r.body["account"].(map[string]any)["id"].(float64))
	}
	jacct := func(c *client, acct int) string {
		r := must(t, c.do("GET", fmt.Sprintf("/api/v1/mail/accounts/%d/session", acct), nil), 200)
		return r.body["primaryAccounts"].(map[string]any)["urn:ietf:params:jmap:mail"].(string)
	}
	o.a1, o.b1 = connect(o.ada, users[0]), connect(o.bob, users[1])
	o.ja, o.jb = jacct(o.ada, o.a1), jacct(o.bob, o.b1)
	return o
}

// kindsFound are the kinds of a search's hits, with the link of each.
func kindsFound(r resp) map[string]string {
	out := map[string]string{}
	for _, h := range r.body["hits"].([]any) {
		m := h.(map[string]any)
		out[m["kind"].(string)] = m["link"].(string)
	}
	return out
}

// copilotSearch runs the Copilot's search as c in a new chat, by words,
// and returns what the tool gave the model.
func (o *oneSearchEnv) copilotSearch(c *client, args string) string {
	o.t.Helper()
	tr := c.ask(0, "/tool search "+args)
	if tr.status != 200 {
		o.t.Fatalf("copilot search: %d %s", tr.status, tr.raw)
	}
	return o.toolResults(tr.chat())
}

// TestCopilotSearchKeepsAreasOut: the Copilot's one search leaves out the
// areas a person keeps it out of (Settings, Copilot) and those their
// organisation's policy does (Administration, Security), mail and the
// calendar included; asked for such a kind, it refuses. Before mail and
// the calendar joined the index only files and notes were left out.
func TestCopilotSearchKeepsAreasOut(t *testing.T) {
	o := newOneSearchEnv(t)
	ctx := context.Background()
	e, run := o.env, o.run
	o.ada.put("/Budget "+run+".txt", "The "+run+" budget for the year.")
	adaPIM, _ := e.app.PIM.UserByID(ctx, o.adaID)
	cals, _ := e.app.PIM.Collections(ctx, adaPIM, pim.KindCalendar)
	if _, err := e.app.PIM.CreateEvent(ctx, adaPIM, cals[0], pim.Event{Title: "Budget review " + run, Start: "2027-02-01T10:00:00", End: "2027-02-01T11:00:00", TimeZone: "UTC"}); err != nil {
		t.Fatal(err)
	}
	o.bob.send(o.b1, o.jb, o.mailUsers[1].login, o.mailUsers[0].login, "Budget figures "+run, "The "+run+" figures are attached.")
	eventually(t, "the message in ada's inbox", 30*time.Second, func() bool {
		return len(o.ada.query(o.a1, o.ja, o.ada.boxes(o.a1, o.ja)["inbox"], run)) == 1
	})
	if err := e.app.ContentMail.Changed(ctx, int64(o.a1)); err != nil {
		t.Fatal(err)
	}
	pimSettle(t, e)
	eventually(t, "all three indexed", 60*time.Second, func() bool {
		k := kindsFound(search(t, o.ada, run))
		return k["file"] != "" && k["mail"] != "" && k["event"] != ""
	})
	// Every kind the running index registers is under a switch or named
	// as under none: a source added without that decision fails here.
	for _, k := range e.app.Content.Kinds() {
		if !copilotindex.Placed(k) {
			t.Errorf("the index's kind %q is under no Copilot switch and not named as under none (tools/index areaOf, noSwitch)", k)
		}
	}
	file, msg, event := "Budget "+run+".txt", "Budget figures "+run, "Budget review "+run
	words := fmt.Sprintf(`{"query":%q,"match":"words"}`, run)
	check := func(what string, want, not []string) {
		t.Helper()
		got := o.copilotSearch(o.ada, words)
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Fatalf("%s: %q missing:\n%s", what, w, got)
			}
		}
		for _, n := range not {
			if strings.Contains(got, n) {
				t.Fatalf("%s: %q found:\n%s", what, n, got)
			}
		}
	}
	check("all on", []string{file, msg, event}, []string{"Not searched"})

	must(t, o.ada.do("PUT", "/api/v1/me/copilot", map[string]any{"mail": false}), 200)
	check("mail off", []string{file, event, "Not searched: their mail"}, []string{msg})
	if got := o.copilotSearch(o.ada, fmt.Sprintf(`{"query":%q,"match":"words","kind":"mail"}`, run)); strings.Contains(got, msg) || !strings.Contains(got, "out of their mail") {
		t.Fatalf("mail asked with mail off:\n%s", got)
	}
	must(t, o.ada.do("PUT", "/api/v1/me/copilot", map[string]any{"mail": true, "calendar": false}), 200)
	check("calendar off", []string{file, msg}, []string{event})
	must(t, o.ada.do("PUT", "/api/v1/me/copilot", map[string]any{"calendar": true, "files": false, "notes": false}), 200)
	check("files and notes off", []string{msg, event}, []string{file})
	must(t, o.ada.do("PUT", "/api/v1/me/copilot", map[string]any{"files": true, "notes": true}), 200)

	// The organisation's policy for everyone keeps mail out, whatever ada
	// chose.
	e.user("boss", true, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	setPolicy(t, admin, 0, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "aiOffAreas": []string{"mail"}})
	check("policy keeps mail out", []string{file, event, "Not searched: their mail"}, []string{msg})
	must(t, admin.do("DELETE", "/api/v1/admin/security/policies/0", nil), 204)
	check("policy gone", []string{file, msg, event}, nil)
}
