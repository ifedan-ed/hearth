package httpapi_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/llm/llmtest"
)

// TestCopilotDraftReplies: with "Draft replies to new mail" on, a message
// that needs an answer gets a reply in Drafts, threaded to it and
// addressed to its sender, and nothing is sent; a newsletter gets none;
// with the switch off, new mail is left alone. Needs the throwaway mail
// server (scripts/test.sh starts it).
func TestCopilotDraftReplies(t *testing.T) {
	base, users := mailTestEnv(t)
	e := newCopilotEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20, OAuthClients: map[string]string{}}
	})
	// The watcher tells of new mail and the drafts are jobs: both run here.
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go e.app.Mail.Run(ctx)
	go func() { _ = e.app.Jobs.Run(ctx) }()
	run := fmt.Sprintf("d%d", time.Now().UnixNano()%1e9)
	connect := func(c *client, u mailUser) int {
		r := must(t, c.do("POST", "/api/v1/mail/accounts", map[string]string{"address": base, "username": u.login, "secret": u.password, "auth": "password"}), 201)
		return int(r.body["account"].(map[string]any)["id"].(float64))
	}
	jacct := func(c *client, acct int) string {
		r := must(t, c.do("GET", fmt.Sprintf("/api/v1/mail/accounts/%d/session", acct), nil), 200)
		return r.body["primaryAccounts"].(map[string]any)["urn:ietf:params:jmap:mail"].(string)
	}
	ada, adaID := e.person("ada")
	sam, _ := e.person("sam")
	a1, s3 := connect(ada, users[0]), connect(sam, users[2])
	ja, js := jacct(ada, a1), jacct(sam, s3)
	drafts := func(q string) []string { return ada.query(a1, ja, ada.boxes(a1, ja)["drafts"], q) }
	arrived := func(subject string) {
		eventually(t, subject+" to arrive", 20*time.Second, func() bool { return len(ada.query(a1, ja, ada.boxes(a1, ja)["inbox"], subject)) > 0 })
	}

	// Off (the default): new mail gets no draft.
	if v := must(t, ada.do("GET", "/api/v1/me/copilot", nil), 200).body["draftReplies"]; v != false {
		t.Fatalf("draftReplies default %v", v)
	}
	// Told by the watcher (mail.new) before the switch goes on.
	sub := e.app.Hub.Subscribe(adaID, "")
	defer e.app.Hub.Unsubscribe(sub)
	time.Sleep(1500 * time.Millisecond) // the watcher's first look
	sam.send(s3, js, users[2].login, users[0].login, "Before "+run, "Can we meet next week?")
	arrived("Before " + run)
	eventually(t, "the watcher to tell of it", 20*time.Second, func() bool {
		for {
			select {
			case ev := <-sub.C:
				if ev.Type == "mail.new" && strings.Contains(string(ev.Data), "Before "+run) {
					return true
				}
			default:
				return false
			}
		}
	})

	// On: a question gets a reply, a newsletter none.
	must(t, ada.do("PUT", "/api/v1/me/copilot", map[string]any{"draftReplies": true}), 200)
	sam.send(s3, js, users[2].login, users[0].login, "Meeting "+run, "Does Tuesday at 10 suit you?")
	sam.send(s3, js, users[2].login, users[0].login, "Newsletter "+run, "This week's newsletter: ten garden tips.")
	arrived("Newsletter " + run)
	eventually(t, "the drafted reply", 30*time.Second, func() bool { return len(drafts(run)) > 0 })
	// The newsletter came after: the lane of one has had time for it too.
	time.Sleep(2 * time.Second)
	if n := len(drafts(run)); n != 1 {
		t.Fatalf("%d drafts, want only the meeting's (none for the newsletter or mail from before the switch)", n)
	}
	got := ada.jm(a1, []any{"Email/get", map[string]any{"accountId": ja, "ids": drafts(run),
		"properties": []string{"subject", "to", "inReplyTo", "keywords", "preview"}}, "g"})["g"]["list"].([]any)[0].(map[string]any)
	if got["subject"] != "Re: Meeting "+run {
		t.Errorf("subject %v", got["subject"])
	}
	if to := got["to"].([]any)[0].(map[string]any)["email"]; to != users[2].login {
		t.Errorf("to %v", to)
	}
	if irt, _ := got["inReplyTo"].([]any); len(irt) != 1 {
		t.Errorf("not threaded: %v", got["inReplyTo"])
	}
	if kw := got["keywords"].(map[string]any); kw["$draft"] != true {
		t.Errorf("keywords %v", kw)
	}
	if !strings.Contains(got["preview"].(string), llmtest.DraftedReply[:12]) {
		t.Errorf("preview %v", got["preview"])
	}
	if n := len(ada.query(a1, ja, ada.boxes(a1, ja)["sent"], run)); n != 0 {
		t.Fatal("a reply was sent")
	}
}
