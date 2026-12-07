package httpapi_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/mailapp"
	"hearth/internal/pim"
	"hearth/internal/testenv/budget"
)

// Other contacts (docs/mail-integration.md, section 4), on a whole
// Hearth and its real database: sent mail's recipients recorded for the
// mailbox's owner, nothing for oneself or people already known, the
// ranking (directory, contacts, Other contacts) on the channel and in the
// web composer, contacts/known covering them, "Add to contacts" moving
// one into a real book, Delete, and the per-person switch. What feeds
// RecordSent (the watcher's sight of Sent, counted once) is
// mailapp's TestSentMailCountedOnce.

// sent records one sent message of a mailbox, as the watcher does when
// it sees the message in Sent: the mailbox's owner by the channel's rules,
// nothing for a mailbox that is nobody's.
func (e *env) sent(_ *httptest.Server, account string, recipients ...string) {
	e.t.Helper()
	ctx := context.Background()
	u, _, ok, err := e.app.Mail.MailboxOwner(ctx, account)
	if err != nil {
		e.t.Fatal(err)
	}
	if !ok {
		return
	}
	rs := make([]mailapp.Recipient, len(recipients))
	for i, r := range recipients {
		rs[i] = mailapp.Recipient{Email: r}
	}
	if err := e.app.Mail.RecordSent(ctx, u.ID, rs); err != nil {
		e.t.Fatal(err)
	}
}

// others is the person's Other contacts as "address:uses", and the switch.
func others(t *testing.T, c *client) (bool, []string) {
	t.Helper()
	body := must(t, c.do("GET", "/api/v1/mail/other-contacts", nil), 200).body
	var out []string
	for _, o := range body["contacts"].([]any) {
		m := o.(map[string]any)
		out = append(out, fmt.Sprintf("%s:%v", m["email"], m["uses"]))
	}
	return body["enabled"] == true, out
}

// peopleBrief is /internal/mail/people's answer as "kind:name <email>".
func peopleBrief(t *testing.T, srv *httptest.Server, account, q string) string {
	t.Helper()
	status, body := channelGet(t, srv, "/internal/mail/people", url.Values{"account": {account}, "q": {q}})
	if status != 200 {
		t.Fatalf("people %s %q: %d %v", account, q, status, body)
	}
	var s []string
	for _, p := range body["people"].([]any) {
		m := p.(map[string]any)
		s = append(s, fmt.Sprintf("%s:%s <%s>", m["kind"], m["name"], m["email"]))
	}
	return strings.Join(s, "; ")
}

func TestMailOtherContacts(t *testing.T) {
	e, srv := channelEnv(t)
	ctx := context.Background()

	// Ada: a native mailbox, an account address and a second mailbox.
	ada := e.setProfile(e.user("ada", false, "user").Username, "Ada Lovelace", "ada.private@example.org")
	e.setNative(ada.ID, "ada@corp.example")
	if _, err := e.app.Pool.Exec(ctx, `INSERT INTO mail_accounts (user_id, kind, auth, server, username, secret)
		VALUES ($1, 'imap', 'password', 'imap.example.com', 'Ada@Elsewhere.example', '\x00')`, ada.ID); err != nil {
		t.Fatal(err)
	}
	// Members Sara and Bob; Bob is the one with no Other contacts.
	e.setProfile(e.user("sara", false, "user").Username, "Sara Member", "sara@corp.example")
	e.setProfile(e.user("bob", false, "user").Username, "Bob Builder", "bob@corp.example")
	pada := pim.User{ID: ada.ID, Username: "ada"}
	e.putCard(pada, "sally", card("sally", "Sally Card", "EMAIL:sally@cards.example"))

	a := e.client()
	must(t, a.signin("ada", pw), 200)
	// Never set: on, and empty.
	if on, list := others(t, a); !on || len(list) != 0 {
		t.Fatalf("before any mail: %v %v", on, list)
	}

	// One message: new people are kept once each (case and repeats do not
	// count twice); a contact, a member, Ada's own addresses (the native
	// mailbox, the account's, the other mailbox) and what is not an
	// address are not.
	e.sent(srv, "Ada@corp.example",
		"Sam.Lee@Example.com", "sam.lee@example.com", "sally@cards.example", "sara@corp.example", "ada@corp.example",
		"ADA.private@example.org", "ada@elsewhere.example", "not an address", "two@at@example.com", "@example.com", "lisa@example.org")
	if _, list := others(t, a); !slices.Equal(list, []string{"lisa@example.org:1", "sam.lee@example.com:1"}) {
		t.Fatalf("after one message: %v", list)
	}
	// Counts: Lisa written to four more times, Sandra three times, Sam once more.
	for range 4 {
		e.sent(srv, "ada@corp.example", "lisa@example.org")
	}
	for range 3 {
		e.sent(srv, "ada@corp.example", "sandra@example.org")
	}
	e.sent(srv, "ada@corp.example", "sam.lee@example.com")
	// The most written to first.
	if _, list := others(t, a); !slices.Equal(list, []string{"lisa@example.org:5", "sandra@example.org:3", "sam.lee@example.com:2"}) {
		t.Fatalf("counted: %v", list)
	}
	// A mailbox Hearth does not know: nothing kept, and no failure.
	e.sent(srv, "stranger@corp.example", "kept@nowhere.example")
	var rows int
	if err := e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM mail_other_contacts WHERE email = 'kept@nowhere.example'`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("an unknown mailbox's recipients were kept: %d %v", rows, err)
	}

	// The ranking: directory, contacts, then Other contacts; among those,
	// an address starting with the words first (most written to first),
	// then one merely holding them.
	want := "person:Sara Member <sara@corp.example>; contact:Sally Card <sally@cards.example>; other: <sandra@example.org>; other: <sam.lee@example.com>; other: <lisa@example.org>"
	if got := peopleBrief(t, srv, "ada@corp.example", "sa"); got != want {
		t.Fatalf("q=sa:\n got %s\nwant %s", got, want)
	}
	// A word of the address: "lee" starts one after the dot.
	if got := peopleBrief(t, srv, "ada@corp.example", "lee"); got != "other: <sam.lee@example.com>" {
		t.Fatalf("q=lee: %s", got)
	}
	// The limit is shared: the directory and contacts fill it first.
	status, body := channelGet(t, srv, "/internal/mail/people", url.Values{"account": {"ada@corp.example"}, "q": {"sa"}, "limit": {"3"}})
	if status != 200 || len(body["people"].([]any)) != 3 || body["people"].([]any)[2].(map[string]any)["email"] != "sandra@example.org" {
		t.Fatalf("limit 3: %v", body)
	}
	// Bob does not see Ada's.
	if got := peopleBrief(t, srv, "bob@corp.example", "sa"); got != "person:Sara Member <sara@corp.example>" {
		t.Fatalf("Bob, q=sa: %s", got)
	}
	// The web composer: the same order, each with its kind.
	sugg := must(t, a.do("GET", "/api/v1/mail/contacts?q=sa", nil), 200).body["contacts"].([]any)
	var web []string
	for _, s := range sugg {
		m := s.(map[string]any)
		web = append(web, fmt.Sprintf("%s:%s", m["kind"], m["email"]))
	}
	if strings.Join(web, " ") != "person:sara@corp.example contact:sally@cards.example other:sandra@example.org other:sam.lee@example.com other:lisa@example.org" {
		t.Fatalf("the web composer: %v", web)
	}

	// contacts/known covers Other contacts, for their owner only.
	if got := channelKnown(t, srv, "ada@corp.example", "lisa@example.org", "stranger@example.net", "Sam.Lee@example.com"); !slices.Equal(got, []string{"lisa@example.org", "sam.lee@example.com"}) {
		t.Fatalf("known to Ada: %v", got)
	}
	if got := channelKnown(t, srv, "bob@corp.example", "lisa@example.org"); len(got) != 0 {
		t.Fatalf("Ada's Other contacts known to Bob: %v", got)
	}
	// The reader's "Add to contacts" stays about contacts: an Other
	// contact is still offered it.
	inBook := must(t, a.do("GET", "/api/v1/mail/contacts/known?emails=lisa@example.org", nil), 200).body["known"].(map[string]any)
	if inBook["lisa@example.org"] != false {
		t.Fatalf("an Other contact counted as in Contacts: %v", inBook)
	}

	// "Add to contacts" moves one into the address book.
	if r := must(t, a.do("PUT", "/api/v1/mail/contacts", map[string]string{"name": "", "email": "sam.lee@example.com"}), 200); r.body["result"] != "created" {
		t.Fatalf("add to contacts: %v", r.body)
	}
	if _, list := others(t, a); slices.Contains(list, "sam.lee@example.com:2") {
		t.Fatalf("still an Other contact after being added: %v", list)
	}
	if got := peopleBrief(t, srv, "ada@corp.example", "lee"); got != "contact:sam.lee@example.com <sam.lee@example.com>" {
		t.Fatalf("q=lee after adding: %s", got)
	}
	// One that became a contact elsewhere (a phone over CardDAV) leaves
	// at the next message to it, rather than being counted.
	e.putCard(pada, "sandra", card("sandra", "Sandra Phone", "EMAIL:Sandra@example.org"))
	e.sent(srv, "ada@corp.example", "sandra@example.org")
	if _, list := others(t, a); !slices.Equal(list, []string{"lisa@example.org:5"}) {
		t.Fatalf("after Sandra became a contact: %v", list)
	}

	// Delete forgets one; writing to it again keeps it again.
	must(t, a.do("DELETE", "/api/v1/mail/other-contacts/lisa@example.org", nil), 204)
	if _, list := others(t, a); len(list) != 0 {
		t.Fatalf("after Delete: %v", list)
	}
	must(t, a.do("DELETE", "/api/v1/mail/other-contacts/lisa@example.org", nil), 404)
	for range 5 {
		e.sent(srv, "ada@corp.example", "lisa@example.org")
	}

	// The switch: off deletes them, and keeps nothing while off.
	b := e.client()
	must(t, b.signin("bob", pw), 200)
	e.sent(srv, "bob@corp.example", "bobs.friend@example.net")
	off := must(t, a.do("PUT", "/api/v1/mail/other-contacts", map[string]bool{"enabled": false}), 200).body
	if off["enabled"] != false || len(off["contacts"].([]any)) != 0 {
		t.Fatalf("switched off: %v", off)
	}
	if err := e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM mail_other_contacts WHERE user_id = $1`, ada.ID).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("switched off, %d rows left (%v)", rows, err)
	}
	e.sent(srv, "ada@corp.example", "while.off@example.net", "lisa@example.org")
	if on, list := others(t, a); on || len(list) != 0 {
		t.Fatalf("an event while off: %v %v", on, list)
	}
	if got := channelKnown(t, srv, "ada@corp.example", "lisa@example.org"); len(got) != 0 {
		t.Fatalf("known while off: %v", got)
	}
	if got := peopleBrief(t, srv, "ada@corp.example", "lisa"); got != "" {
		t.Fatalf("suggested while off: %s", got)
	}
	// Bob's are untouched by Ada's switch.
	if _, list := others(t, b); !slices.Equal(list, []string{"bobs.friend@example.net:1"}) {
		t.Fatalf("Bob's after Ada switched off: %v", list)
	}
	// On again: empty, and filled from the next message.
	must(t, a.do("PUT", "/api/v1/mail/other-contacts", map[string]bool{"enabled": true}), 200)
	e.sent(srv, "ada@corp.example", "lisa@example.org")
	if on, list := others(t, a); !on || !slices.Equal(list, []string{"lisa@example.org:1"}) {
		t.Fatalf("on again: %v %v", on, list)
	}
}

// Autocomplete with a full Other contacts book: 5,000 people written to,
// 1,000 contacts and 500 members, every request over HTTP as the web
// composer (GET /api/v1/mail/contacts) and as Hearth Mail
// (/internal/mail/people) ask. Typing is answered at the 95th percentile
// under 30 ms on Hearth's side.
func TestMailOtherContactsSpeed(t *testing.T) {
	e, srv := channelEnv(t)
	ctx := context.Background()
	ada := e.user("ada", false, "user")
	e.setNative(ada.ID, "ada@corp.example")
	const others, contacts, members = 5000, 1000, 500
	if _, err := e.app.Pool.Exec(ctx, `INSERT INTO users (username, email, display_name, password_hash, webauthn_handle)
		SELECT 'm' || g, 'm' || g || '@corp.example', 'Member ' || g, 'x', sha256(('h' || g)::bytea) FROM generate_series(1, $1::int) g`, members); err != nil {
		t.Fatal(err)
	}
	// Spread like real ones: several domains, a few people written to
	// often, most once or twice.
	if _, err := e.app.Pool.Exec(ctx, `INSERT INTO mail_other_contacts (user_id, email, uses, last_used)
		SELECT $1, 'person' || g || '.' || (ARRAY['smith','okafor','nair','morgan'])[1 + g % 4] || '@' || (ARRAY['example.com','example.org','example.net'])[1 + g % 3],
		       1 + (g % 97 = 0)::int * 40 + g % 3, now() - make_interval(days => g % 400)
		FROM generate_series(1, $2::int) g`, ada.ID, others); err != nil {
		t.Fatal(err)
	}
	pada := pim.User{ID: ada.ID, Username: "ada"}
	for i := range contacts {
		e.putCard(pada, fmt.Sprintf("c%d", i), card(fmt.Sprintf("c%d", i), fmt.Sprintf("Contact Number%d", i),
			fmt.Sprintf("EMAIL:c%d@friends.example", i), "ORG:Example Ltd"))
	}
	a := e.client()
	must(t, a.signin("ada", pw), 200)
	// What people type: the start of a name (many Other contacts hold it),
	// a whole address, a word in the middle, a member, a contact, nothing found.
	typed := []string{"p", "pe", "person12", "person4321.okafor@example.org", "okafor", "smi", "m4", "contact", "c99@", "zzz", "example", "nair@"}
	run := func(name string, ask func(q string) int) {
		t.Helper()
		n := 0
		series := budget.Series(400, 8, func() {
			q := typed[n%len(typed)]
			n++
			if got := ask(q); q != "zzz" && got == 0 {
				t.Fatalf("%s q=%q: nothing found", name, q)
			}
		})
		slices.Sort(series)
		p50, p95, worst := series[200], series[380], series[399]
		t.Logf("%s, %d Other contacts, %d contacts, %d members: p50 %v, p95 %v, slowest %v (400 requests); race detector %v",
			name, others, contacts, members, p50.Round(10*time.Microsecond), p95.Round(10*time.Microsecond), worst.Round(10*time.Microsecond), budget.RaceOn)
		if limit := 30 * time.Millisecond; !budget.RaceOn && p95 > limit {
			t.Errorf("%s: p95 %v is over its budget of %v", name, p95, limit)
		}
	}
	run("web composer GET /api/v1/mail/contacts", func(q string) int {
		r := must(t, a.do("GET", "/api/v1/mail/contacts?limit=8&q="+url.QueryEscape(q), nil), 200)
		return len(r.body["contacts"].([]any))
	})
	run("channel GET /internal/mail/people", func(q string) int {
		_, body := channelGet(t, srv, "/internal/mail/people", url.Values{"account": {"ada@corp.example"}, "q": {q}})
		return len(body["people"].([]any))
	})
	// An Other contact is found by its start before the many holding the words.
	got := must(t, a.do("GET", "/api/v1/mail/contacts?limit=8&q=person12.", nil), 200).body["contacts"].([]any)
	if len(got) == 0 || !strings.HasPrefix(got[0].(map[string]any)["email"].(string), "person12.") {
		t.Fatalf("q=person12.: %v", got)
	}
}
