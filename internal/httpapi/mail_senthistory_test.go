package httpapi_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"hearth/internal/config"
)

// Other contacts from mail sent before Hearth watched the mailbox
// (internal/mailapp senthistory.go), on a whole Hearth with its watcher
// and its jobs against the real mail server: a mailbox with a thousand
// sent messages is read once, the people written to are suggested in the
// composer, and a mailbox connected afterwards is read by itself. What is
// asked of the mail server (recipients only, never a body) is mailapp's
// TestSentHistoryReadsOnlyRecipients; here the time per thousand messages
// is printed (docs/performance.md, "Other contacts from sent mail").
func TestMailSentHistory(t *testing.T) {
	base, users := mailTestEnv(t)
	e := newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20, OAuthClients: map[string]string{}}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = e.app.Jobs.Run(ctx) }()
	go e.app.Mail.Run(ctx)

	// The test server lives across runs: this run's people carry its mark.
	run := fmt.Sprintf("r%d", time.Now().UnixNano()%1e9)
	ada := e.user("ada", false, "user")
	c := e.client()
	must(t, c.signin("ada", pw), 200)
	e.setProfile("ada", "Ada Lovelace", users[0].login)
	connect := func(u mailUser) int {
		return int(must(t, c.do("POST", "/api/v1/mail/accounts", map[string]string{"address": base, "username": u.login, "secret": u.password, "auth": "password"}), 201).body["account"].(map[string]any)["id"].(float64))
	}
	// read is how many sent messages the account's reading has seen, and
	// whether it is finished.
	read := func(account int) (int, bool) {
		var n int
		var done bool
		if err := e.app.Pool.QueryRow(ctx, `SELECT messages, done_at IS NOT NULL FROM mail_sent_history WHERE account_id = $1`, account).Scan(&n, &done); err != nil {
			return 0, false
		}
		return n, done
	}
	finished := func(account int) int {
		t.Helper()
		end := time.Now().Add(2 * time.Minute)
		for time.Now().Before(end) {
			if n, done := read(account); done {
				return n
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("mailbox %d: its sent mail was not read", account)
		return 0
	}

	// Other contacts off while the mailbox is filled: connecting reads
	// nothing then, and nothing is marked as read.
	must(t, c.do("PUT", "/api/v1/mail/other-contacts", map[string]bool{"enabled": false}), 200)
	a1 := connect(users[0])
	j1 := must(t, c.do("GET", fmt.Sprintf("/api/v1/mail/accounts/%d/session", a1), nil), 200).body["primaryAccounts"].(map[string]any)["urn:ietf:params:jmap:mail"].(string)
	sent := c.boxes(a1, j1)["sent"]
	if sent == "" {
		t.Fatal("no Sent folder")
	}

	// A thousand messages straight into Sent, as mail moved from another
	// server arrives: one person each, a day apart, the newest last made.
	const n = 1000
	first := time.Date(2023, 1, 1, 9, 0, 0, 0, time.UTC)
	who := func(i int) string { return fmt.Sprintf("p%04d.%s@example.net", i, run) }
	for from := 0; from < n; from += 100 {
		create := map[string]any{}
		for i := from; i < from+100; i++ {
			at := first.Add(time.Duration(i) * 24 * time.Hour).Format(time.RFC3339)
			create[fmt.Sprintf("m%d", i)] = map[string]any{
				"mailboxIds": map[string]bool{sent: true}, "keywords": map[string]bool{"$seen": true},
				"from": []map[string]string{{"email": users[0].login}}, "to": []map[string]string{{"name": fmt.Sprintf("Person %d", i), "email": who(i)}},
				"subject": fmt.Sprintf("Old mail %d %s", i, run), "sentAt": at, "receivedAt": at,
				"bodyValues": map[string]any{"t": map[string]string{"value": "Text nobody but its reader needs."}}, "textBody": []map[string]string{{"partId": "t", "type": "text/plain"}}}
		}
		r := c.jm(a1, []any{"Email/set", map[string]any{"accountId": j1, "create": create}, "e"})
		if made, _ := r["e"]["created"].(map[string]any); len(made) != 100 {
			t.Fatalf("filling Sent: %v", r["e"]["notCreated"])
		}
	}
	if _, done := read(a1); done {
		t.Fatal("read while Other contacts were off")
	}

	// Switched on: the folder is read, once.
	started := time.Now()
	must(t, c.do("PUT", "/api/v1/mail/other-contacts", map[string]bool{"enabled": true}), 200)
	messages := finished(a1)
	took := time.Since(started)
	if messages < n {
		t.Fatalf("%d sent messages read, %d were there", messages, n)
	}
	t.Logf("sent history: %d messages read in %v, %v per 1,000 (queued to finished, the real mail server)", messages, took.Round(time.Millisecond),
		(took * 1000 / time.Duration(messages)).Round(time.Millisecond))

	var kept, counted int
	var latest time.Time
	if err := e.app.Pool.QueryRow(ctx, `SELECT count(*), coalesce(max(uses), 0), coalesce(max(last_used), 'epoch') FROM mail_other_contacts
		WHERE user_id = $1 AND email LIKE '%.' || $2 || '@example.net'`, ada.ID, run).Scan(&kept, &counted, &latest); err != nil {
		t.Fatal(err)
	}
	if kept != n || counted != 1 {
		t.Fatalf("%d people kept (want %d), written to at most %d times (want 1)", kept, n, counted)
	}
	if want := first.Add((n - 1) * 24 * time.Hour); !latest.Equal(want) {
		t.Fatalf("the latest message's date: %v, want %v", latest, want)
	}
	// The composer suggests them, the latest written to first.
	sugg := must(t, c.do("GET", "/api/v1/mail/contacts?q=p099&limit=8", nil), 200).body["contacts"].([]any)
	if len(sugg) != 8 {
		t.Fatalf("suggestions for p099: %v", sugg)
	}
	if top := sugg[0].(map[string]any); top["email"] != who(999) || top["name"] != "Person 999" || top["kind"] != "other" {
		t.Fatalf("first suggestion: %v", top)
	}

	// A mailbox connected afterwards is read by itself.
	finished(connect(users[1]))
}
