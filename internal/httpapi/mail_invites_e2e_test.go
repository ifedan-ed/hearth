package httpapi_test

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-ical"

	"hearth/internal/config"
	"hearth/internal/pim"
)

// Invitations through a real mail server (docs/mail-integration.md,
// sections 3 and 4; decisions.md, "One sender of invitations"): Ada's
// own mailbox (the first test mailbox, her native one) sends her
// invitation; it reaches Bob's mailbox (the second, a Hearth person who
// is reached only by mail there), from her address, with the iMIP part,
// and a copy is in her Sent. Bob accepts from the mail's card, which
// mails his REPLY to her mailbox. Ada's Sent mail makes Bob's address one
// of her Other contacts.
//
// What only Hearth Mail does is checked when the server is a Hearth Mail
// build (MAIL_TEST_HEARTH_MAIL): it tags delivered iTIP mail $itip, so
// the invitation lands in Bob's calendar unanswered by itself, and Bob's
// answer lands on Ada's event without anyone opening it. Another JMAP
// server tags nothing; those two checks are skipped there and the test
// says so.
func TestMailInvitationsEndToEnd(t *testing.T) {
	base, users := mailTestEnv(t)
	hearthMail := os.Getenv("MAIL_TEST_HEARTH_MAIL") != ""
	e := newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20, OAuthClients: map[string]string{}}
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go e.app.Mail.Run(ctx)
	go func() { _ = e.app.Jobs.Run(ctx) }()
	run := fmt.Sprintf("i%d", time.Now().UnixNano()%1e9)

	ada, bob := e.user("ada", false, "user"), e.user("bob", false, "user")
	a, b := e.client(), e.client()
	must(t, a.signin("ada", pw), 200)
	must(t, b.signin("bob", pw), 200)
	connect := func(c *client, u mailUser) int {
		r := must(t, c.do("POST", "/api/v1/mail/accounts", map[string]string{"address": base, "username": u.login, "secret": u.password, "auth": "password"}), 201)
		return int(r.body["account"].(map[string]any)["id"].(float64))
	}
	jacct := func(c *client, acct int) string {
		r := must(t, c.do("GET", fmt.Sprintf("/api/v1/mail/accounts/%d/session", acct), nil), 200)
		return r.body["primaryAccounts"].(map[string]any)["urn:ietf:params:jmap:mail"].(string)
	}
	a1, b2 := connect(a, users[0]), connect(b, users[1])
	// Ada's is her own Hearth Mail mailbox (as `hearth mail native` sets).
	if _, err := e.app.Pool.Exec(ctx, `UPDATE mail_accounts SET native = true WHERE id = $1`, a1); err != nil {
		t.Fatal(err)
	}
	ja, jb := jacct(a, a1), jacct(b, b2)
	aBoxes, bBoxes := a.boxes(a1, ja), b.boxes(b2, jb)
	time.Sleep(1500 * time.Millisecond) // the watcher's first look at both

	pa, err := e.app.PIM.UserByID(ctx, ada.ID)
	if err != nil || pa.Mailbox != strings.ToLower(users[0].login) {
		t.Fatalf("Ada's mailbox %q (%v)", pa.Mailbox, err)
	}
	cal, err := e.app.PIM.DefaultCalendar(ctx, pa)
	if err != nil {
		t.Fatal(err)
	}
	day := time.Now().Add(72 * time.Hour).UTC().Format("2006-01-02")
	title := "Plan " + run
	ev, err := e.app.PIM.CreateEvent(ctx, pa, cal, pim.Event{Title: title, Start: day + "T09:00:00", End: day + "T10:00:00", TimeZone: "UTC",
		Attendees: []pim.Attendee{{Email: users[1].login, Name: "Bob"}}})
	if err != nil {
		t.Fatal(err)
	}

	// The invitation reaches Bob's mailbox from Ada's, with its iMIP part.
	var got []string
	eventually(t, "the invitation in Bob's Inbox", 30*time.Second, func() bool {
		got = b.query(b2, jb, bBoxes["inbox"], title)
		return len(got) > 0
	})
	msg := b.jm(b2, []any{"Email/get", map[string]any{"accountId": jb, "ids": got,
		"properties": []string{"from", "subject", "keywords", "attachments"}, "bodyProperties": []string{"blobId", "type"}}, "g"})["g"]["list"].([]any)[0].(map[string]any)
	if from := msg["from"].([]any)[0].(map[string]any)["email"].(string); !strings.EqualFold(from, users[0].login) {
		t.Fatalf("from %q, want Ada's mailbox", from)
	}
	if msg["subject"] != "Invitation: "+title {
		t.Errorf("subject %v", msg["subject"])
	}
	blob := ""
	for _, p := range msg["attachments"].([]any) {
		part := p.(map[string]any)
		if typ := strings.ToLower(part["type"].(string)); strings.HasPrefix(typ, "text/calendar") || (blob == "" && typ == "application/ics") {
			blob = part["blobId"].(string)
		}
	}
	if blob == "" {
		t.Fatalf("no calendar part: %v", msg["attachments"])
	}
	inv := must(t, b.do("POST", fmt.Sprintf("/api/v1/mail/accounts/%d/invitation", b2), map[string]string{"blobId": blob}), 200).body
	if inv["method"] != "REQUEST" || !strings.EqualFold(inv["organizer"].(map[string]any)["email"].(string), users[0].login) {
		t.Fatalf("the card: %v", inv)
	}
	eventually(t, "a copy in Ada's Sent", 20*time.Second, func() bool { return len(a.query(a1, ja, aBoxes["sent"], title)) > 0 })

	uid := ""
	if c, err := e.app.PIM.Object(ctx, pa, cal, ev.URI); err == nil {
		if parsed, err := pim.ParseICS([]byte(c.Data)); err == nil {
			for _, ch := range parsed.Children {
				if ch.Name == ical.CompEvent {
					uid = ch.Props.Get(ical.PropUID).Value
				}
			}
		}
	}
	pb, _ := e.app.PIM.UserByID(ctx, bob.ID)
	if hearthMail {
		// Hearth Mail tagged it $itip: in Bob's calendar by itself, not
		// answered (Ada is a member, so someone Bob knows).
		if kw, _ := msg["keywords"].(map[string]any); kw["$itip"] != true {
			t.Fatalf("Hearth Mail did not tag the invitation: %v", kw)
		}
		eventually(t, "the invitation in Bob's calendar", 30*time.Second, func() bool {
			cs, err := e.app.PIM.CopiesOf(ctx, bob.ID, uid)
			return err == nil && len(cs) == 1 && strings.Contains(cs[0].Data, "PARTSTAT=NEEDS-ACTION")
		})
	} else {
		t.Log("not Hearth Mail: nothing tags $itip, so arrival into Bob's calendar and Ada's automatic answer are not checked")
	}

	// Bob accepts on the card: his REPLY goes to Ada's mailbox.
	must(t, b.do("POST", fmt.Sprintf("/api/v1/mail/accounts/%d/invitation/respond", b2), map[string]any{"blobId": blob, "answer": "ACCEPTED"}), 200)
	if cs, _ := e.app.PIM.CopiesOf(ctx, pb.ID, uid); len(cs) != 1 {
		t.Fatalf("Bob's copies after accepting: %d", len(cs))
	}
	eventually(t, "Bob's answer in Ada's Inbox", 30*time.Second, func() bool { return len(a.query(a1, ja, aBoxes["inbox"], title)) > 0 })
	if hearthMail {
		eventually(t, "Bob's answer on Ada's event", 30*time.Second, func() bool {
			o, err := e.app.PIM.Object(ctx, pa, cal, ev.URI)
			return err == nil && strings.Contains(strings.ReplaceAll(o.Data, "\r\n ", ""), "PARTSTAT=ACCEPTED")
		})
	}

	// Ada's Sent mail made Bob's address one of her Other contacts.
	eventually(t, "Bob's address in Ada's Other contacts", 20*time.Second, func() bool {
		_, list := others(t, a)
		return slices.ContainsFunc(list, func(s string) bool { return strings.HasPrefix(s, strings.ToLower(users[1].login)+":") })
	})
}
