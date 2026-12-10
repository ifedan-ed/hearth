package httpapi_test

import (
	"context"
	"fmt"
	"net/http"
	"net/smtp"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/pim"
)

// gtube is the standard test line every spam filter files as spam. Hearth
// Mail's filter matches it as the whole subject (GTUBE_TEST, 1000 points);
// it is in the body too, for filters that look there.
const gtube = "XJS*C4JDBQADN1.NSBN3*2IDNEN*GTUBE-STANDARD-ANTI-UBE-TEST-EMAIL*C.34X"

// The channel's proof against a real Hearth Mail (docs/mail-integration.md,
// section 10, step 1): the mail server asks this Hearth whether a sender
// is someone the recipient knows, and files mail its spam filter would
// put in Junk into the Inbox when Hearth says yes.
//
// It runs whenever the mail server is a Hearth Mail build
// (MAIL_TEST_HEARTH_MAIL, which scripts/mail-server.sh sets for one; the
// default image, scripts/mail-image, is one), started by scripts/test.sh
// pointed at the address and key in MAIL_TEST_HEARTH_URL and
// MAIL_TEST_HEARTH_KEY, where this test serves Hearth's internal
// listener. Against another JMAP server (MAIL_TEST_IMAGE naming Inbuxa or
// Stalwart) or none it is skipped and says so; with a Hearth Mail build
// that has no channel it fails, never passes.
//
// The senders are outside the server: Hearth Mail asks about a sender
// only when it is verified (a From domain that passed DMARC, or a
// signed-in sender), and runs its spam filter only on mail that is not
// signed in. So the test mail comes in on port 25 (MAIL_TEST_MX) from
// @example.net, whose SPF and DMARC the test server's DNS stand-in
// publishes (scripts/mail-server.sh): DMARC passes on SPF, as for a
// well-run domain on the internet.
func TestMailChannelEndToEnd(t *testing.T) {
	if os.Getenv("MAIL_TEST_HEARTH_MAIL") == "" {
		t.Skip("MAIL_TEST_HEARTH_MAIL not set: the channel's proof needs a Hearth Mail build (scripts/test.sh with the default image, scripts/mail-image)")
	}
	base, users := mailTestEnv(t)
	hearthURL, keyFile, mxAddr := os.Getenv("MAIL_TEST_HEARTH_URL"), os.Getenv("MAIL_TEST_HEARTH_KEY"), os.Getenv("MAIL_TEST_MX")
	if hearthURL == "" || keyFile == "" || mxAddr == "" {
		t.Fatalf("MAIL_TEST_HEARTH_URL (%q), MAIL_TEST_HEARTH_KEY (%q) and MAIL_TEST_MX (%q) must all be set: start the mail server through scripts/test.sh", hearthURL, keyFile, mxAddr)
	}
	rawKey, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	key := strings.TrimSpace(string(rawKey))
	at, err := url.Parse(hearthURL)
	if err != nil || at.Host == "" {
		t.Fatalf("MAIL_TEST_HEARTH_URL %q: %v", hearthURL, err)
	}
	e := newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20, OAuthClients: map[string]string{}}
		c.MailChannel = config.MailChannel{Listen: at.Host, Key: key}
	})

	// This Hearth's channel answers the mail server (the package's
	// standing listener, mailchannel_standing_test.go), noting what is
	// asked.
	var mu sync.Mutex
	var asked []string
	channel := e.app.MailChannelHandler()
	lendChannel(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		channel.ServeHTTP(w, r)
	}))
	questions := func() string {
		mu.Lock()
		defer mu.Unlock()
		return fmt.Sprintf("%d requests reached Hearth's channel: %v", len(asked), asked)
	}

	// A wrong key is refused on Hearth's side.
	req, _ := http.NewRequest("GET", hearthURL+"/internal/mail/contacts/known?account=a@example.org&emails=b@example.org", nil)
	req.Header.Set("Authorization", "Bearer "+key+"x")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Fatalf("a wrong key: %d, want 401", res.StatusCode)
	}

	// The recipient: a Hearth member whose native mailbox is the second
	// test mailbox, with the first test mailbox's address in her contacts.
	// Two outside senders, new to the server on every run (Hearth Mail
	// remembers an answer for five minutes per mailbox and sender).
	run := fmt.Sprint(time.Now().UnixNano())
	friend, rcpt, stranger := "friend-"+run+"@example.net", users[1], "stranger-"+run+"@example.net"
	ada := e.user("ada", false, "user")
	c := e.client()
	must(t, c.signin("ada", pw), 200)
	acct := int(must(t, c.do("POST", "/api/v1/mail/accounts", map[string]string{"address": base, "username": rcpt.login, "secret": rcpt.password, "auth": "password"}), 201).body["account"].(map[string]any)["id"].(float64))
	if _, err := e.app.Pool.Exec(context.Background(), `UPDATE mail_accounts SET native = true WHERE id = $1`, acct); err != nil {
		t.Fatal(err)
	}
	e.putCard(pim.User{ID: ada.ID, Username: "ada"}, "friend", card("friend", "A Friend", "EMAIL:"+strings.ToUpper(friend)))
	jacct := must(t, c.do("GET", fmt.Sprintf("/api/v1/mail/accounts/%d/session", acct), nil), 200).body["primaryAccounts"].(map[string]any)["urn:ietf:params:jmap:mail"].(string)
	boxes := c.boxes(acct, jacct)
	inbox, junk := boxes["inbox"], boxes["junk"]
	if inbox == "" || junk == "" {
		t.Fatalf("the recipient's Inbox and Junk: %v", boxes)
	}
	from := func(box, sender string) int {
		r := c.jm(acct, []any{"Email/query", map[string]any{"accountId": jacct, "filter": map[string]any{"operator": "AND",
			"conditions": []any{map[string]any{"inMailbox": box}, map[string]any{"from": sender}}}}, "q"})
		return len(r["q"]["ids"].([]any))
	}
	// spamHeaders are the filter's own headers on a sender's test messages
	// in a mailbox, for the failure messages: they say how it scored them.
	spamHeaders := func(box, sender string) []string {
		r := c.jm(acct, []any{"Email/query", map[string]any{"accountId": jacct, "filter": map[string]any{"operator": "AND",
			"conditions": []any{map[string]any{"inMailbox": box}, map[string]any{"from": sender}}}}, "q"},
			[]any{"Email/get", map[string]any{"accountId": jacct, "#ids": map[string]any{"resultOf": "q", "name": "Email/query", "path": "/ids"}, "properties": []string{"headers"}}, "g"})
		var out []string
		for _, m := range r["g"]["list"].([]any) {
			for _, h := range m.(map[string]any)["headers"].([]any) {
				if name := h.(map[string]any)["name"].(string); strings.HasPrefix(strings.ToLower(name), "x-spam") {
					out = append(out, name+":"+h.(map[string]any)["value"].(string))
				}
			}
		}
		return out
	}
	// Counted before: the server may hold mail of an earlier run.
	inboxFriend, junkFriend, inboxStranger, junkStranger := from(inbox, friend), from(junk, friend), from(inbox, stranger), from(junk, stranger)

	// A stranger's spam first: it must go to Junk, which also shows that
	// this server's filter scores the test mail at all.
	deliver(t, mxAddr, stranger, rcpt.login)
	eventually(t, "the stranger's spam in the recipient's mailbox", 30*time.Second, func() bool {
		return from(junk, stranger)+from(inbox, stranger) > junkStranger+inboxStranger
	})
	if from(junk, stranger) != junkStranger+1 || from(inbox, stranger) != inboxStranger {
		t.Fatalf("spam from a sender who is no contact was not filed in Junk (Junk %d -> %d, Inbox %d -> %d): the server did not score it as spam (its headers say how it did). The filter's headers in the Inbox: %q. %s",
			junkStranger, from(junk, stranger), inboxStranger, from(inbox, stranger), spamHeaders(inbox, stranger), questions())
	}

	// The same spam from someone in her contacts: the Inbox.
	deliver(t, mxAddr, friend, rcpt.login)
	eventually(t, "the friend's mail in the recipient's mailbox", 30*time.Second, func() bool {
		return from(junk, friend)+from(inbox, friend) > junkFriend+inboxFriend
	})
	if from(inbox, friend) != inboxFriend+1 || from(junk, friend) != junkFriend {
		t.Fatalf("spam from a sender in the recipient's Hearth contacts was not filed in the Inbox (Inbox %d -> %d, Junk %d -> %d). %s (none: the Hearth Mail build has no channel). The filter's headers in Junk: %q",
			inboxFriend, from(inbox, friend), junkFriend, from(junk, friend), questions(), spamHeaders(junk, friend))
	}
	// And Hearth was asked about both senders for that mailbox: the
	// stranger's Junk is Hearth's "not known", not a skipped question.
	mu.Lock()
	defer mu.Unlock()
	askedAbout := func(sender string) bool {
		for _, q := range asked {
			u, _ := url.Parse(strings.SplitN(q, " ", 2)[1])
			if u.Path == "/internal/mail/contacts/known" && strings.EqualFold(u.Query().Get("account"), rcpt.login) &&
				strings.Contains(strings.ToLower(u.Query().Get("emails")), strings.ToLower(sender)) {
				return true
			}
		}
		return false
	}
	if !askedAbout(friend) || !askedAbout(stranger) {
		t.Fatalf("Hearth was not asked about both senders for this mailbox (friend %v, stranger %v): %v", askedAbout(friend), askedAbout(stranger), asked)
	}
	t.Logf("a contact's spam-scored mail went to the Inbox and a stranger's to Junk; Hearth's channel answered %d requests: %v", len(asked), asked)
}

// deliver sends the spam test message from an outside sender to the
// test server's port 25, as another mail server would: no sign-in, no
// TLS (the test server's port is on this machine).
func deliver(t *testing.T, addr, from, to string) {
	t.Helper()
	c, err := smtp.Dial(addr)
	if err != nil {
		t.Fatalf("port 25 at %s: %v", addr, err)
	}
	defer c.Close()
	msg := "From: " + from + "\r\nTo: " + to + "\r\nSubject: " + gtube + "\r\nDate: " + time.Now().Format(time.RFC1123Z) +
		"\r\nMessage-ID: <" + fmt.Sprint(time.Now().UnixNano()) + "@client.example.net>\r\n\r\nThe spam filter's test message.\r\n" + gtube + "\r\n"
	steps := []func() error{
		func() error { return c.Hello("client.example.net") },
		func() error { return c.Mail(from) },
		func() error { return c.Rcpt(to) },
		func() error {
			w, err := c.Data()
			if err == nil {
				if _, err = w.Write([]byte(msg)); err == nil {
					err = w.Close()
				}
			}
			return err
		},
		c.Quit,
	}
	for i, step := range steps {
		if err := step(); err != nil {
			t.Fatalf("delivering from %s to %s, step %d: %v", from, to, i+1, err)
		}
	}
}
