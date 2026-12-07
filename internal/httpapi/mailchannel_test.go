package httpapi_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/pim"
	"hearth/internal/testenv/budget"
)

// The channel Hearth Mail calls (internal/mailchannel), on a whole Hearth
// and its real database: whose mailbox an address is, who a person
// knows, the ranking of suggested recipients, busy times, and that the
// public listener serves none of it. The door's own rules (the key, the
// parameters) are in internal/mailchannel's tests.

const channelKey = "test-channel-key-0123456789abcdef"

// channelEnv is a Hearth with the channel set up, and the channel's
// listener as serve starts it.
func channelEnv(t *testing.T, tweak ...func(*config.Config)) (*env, *httptest.Server) {
	t.Helper()
	e := newEnv(t, append(tweak, func(c *config.Config) { c.MailChannel = config.MailChannel{Listen: "127.0.0.1:0", Key: channelKey} })...)
	h := e.app.MailChannelHandler()
	if h == nil {
		t.Fatal("the channel is set up but has no handler")
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return e, srv
}

// channelGet asks the channel with the key and reads the JSON answer.
func channelGet(t *testing.T, srv *httptest.Server, path string, query url.Values) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest("GET", srv.URL+path+"?"+query.Encode(), nil)
	req.Header.Set("Authorization", "Bearer "+channelKey)
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("%s: not JSON: %q", path, raw)
	}
	return res.StatusCode, body
}

// known asks contacts/known and returns the list.
func channelKnown(t *testing.T, srv *httptest.Server, account string, emails ...string) []string {
	t.Helper()
	status, body := channelGet(t, srv, "/internal/mail/contacts/known", url.Values{"account": {account}, "emails": {strings.Join(emails, ",")}})
	if status != 200 {
		t.Fatalf("contacts/known for %s: %d %v", account, status, body)
	}
	out := []string{}
	for _, v := range body["known"].([]any) {
		out = append(out, v.(string))
	}
	return out
}

// setNative makes address the user's native mailbox, as provisioning and
// `hearth mail native` leave it (the row only: no mail server is asked).
func (e *env) setNative(userID int64, address string) {
	e.t.Helper()
	_, err := e.app.Pool.Exec(context.Background(), `INSERT INTO mail_accounts (user_id, kind, auth, server, username, secret, native)
		VALUES ($1, 'jmap', 'password', 'https://mail.corp.example', $2, '\x00', true)`, userID, address)
	if err != nil {
		e.t.Fatal(err)
	}
}

// card is a vCard with these lines after the name.
func card(uid, name string, lines ...string) []byte {
	return []byte("BEGIN:VCARD\r\nVERSION:3.0\r\nUID:" + uid + "\r\nFN:" + name + "\r\n" + strings.Join(lines, "\r\n") + "\r\nEND:VCARD\r\n")
}

// putCard stores a card in the person's first address book.
func (e *env) putCard(u pim.User, uid string, data []byte) pim.Collection {
	e.t.Helper()
	ctx := context.Background()
	books, err := e.app.PIM.Collections(ctx, u, pim.KindAddressBook)
	if err != nil || len(books) == 0 {
		e.t.Fatalf("address books of %s: %v %v", u.Username, books, err)
	}
	if _, _, err := e.app.PIM.PutObject(ctx, u, books[0], uid+".vcf", data, pim.Put{}); err != nil {
		e.t.Fatal(err)
	}
	return books[0]
}

func TestMailChannelKnownAndPeople(t *testing.T) {
	e, srv := channelEnv(t)
	ctx := context.Background()
	// Ada: a native mailbox, and another address as her account's.
	ada := e.user("ada", false, "user")
	e.setProfile("ada", "Ada Lovelace", "ada.private@example.org")
	e.setNative(ada.ID, "Ada@corp.example")
	// Bob: known by his account's address only.
	bob := e.setProfile(e.user("bob", false, "user").Username, "Bob Builder", "bob@corp.example")
	// Cy: a native mailbox and no account address.
	cy := e.user("cy", false, "user")
	e.setNative(cy.ID, "cy@corp.example")
	// Dora is disabled, Gus a guest: neither is in the directory.
	dora := e.setProfile(e.user("dora", false, "user").Username, "Dora Bo", "dora@corp.example")
	if err := e.app.Users.SetDisabled(ctx, audit.Actor{Name: "test"}, dora.ID, true); err != nil {
		t.Fatal(err)
	}
	e.user("gus@elsewhere.example", false, "guest")

	pada, pbob := pim.User{ID: ada.ID, Username: "ada"}, pim.User{ID: bob.ID, Username: "bob"}
	photo := "PHOTO;ENCODING=b;TYPE=JPEG:" + base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", 300)))
	e.putCard(pada, "grace", card("grace", "Grace Hopper", "EMAIL;TYPE=work:Grace@Navy.example", "EMAIL:g.hopper@home.example", photo))
	// A note quoting an address makes nobody a contact.
	e.putCard(pada, "noter", card("noter", "Note Taker", "EMAIL:taker@example.org", "NOTE:write to noted@example.org about Bo"))
	// Bob is also in Ada's contacts, under another name.
	e.putCard(pada, "bobby", card("bobby", "Bobby", "EMAIL:bob@corp.example"))
	// Bob's address book, shared with Ada.
	shared := e.putCard(pbob, "bo", card("bo", "Bo Shared", "EMAIL:bo@shared.example"))
	if _, err := e.app.PIM.ShareWith(ctx, pbob, shared.ID, "user", ada.ID, false); err != nil {
		t.Fatal(err)
	}

	all := []string{"GRACE@navy.example", "g.hopper@home.example", "noted@example.org", "bob@corp.example", "cy@corp.example", "dora@corp.example",
		"gus@elsewhere.example", "bo@shared.example", "nobody@example.net", "grace@navy.example"}
	// Her own contacts (both addresses of one card), the shared book, and
	// members by either kind of address; lower case, in the order asked,
	// each once.
	want := []string{"grace@navy.example", "g.hopper@home.example", "bob@corp.example", "cy@corp.example", "bo@shared.example"}
	if got := channelKnown(t, srv, "ada@CORP.example", all...); !slices.Equal(got, want) {
		t.Fatalf("known to Ada by her native mailbox:\n got %v\nwant %v", got, want)
	}
	// The account's address finds her too, when it is nobody's native mailbox.
	if got := channelKnown(t, srv, "ada.private@example.org", all...); !slices.Equal(got, want) {
		t.Fatalf("known to Ada by her account's address: %v", got)
	}
	// Bob has his own book and the directory, not Ada's contacts.
	if got := channelKnown(t, srv, "bob@corp.example", all...); !slices.Equal(got, []string{"bob@corp.example", "cy@corp.example", "bo@shared.example"}) {
		t.Fatalf("known to Bob: %v", got)
	}
	// Nobody's mailbox, a disabled member's, a guest's: the empty answer.
	for _, account := range []string{"stranger@corp.example", "dora@corp.example", "gus@elsewhere.example", "ada", "not an address"} {
		if got := channelKnown(t, srv, account, all...); len(got) != 0 {
			t.Fatalf("account %q: %v", account, got)
		}
	}
	// A native mailbox wins over an account address: Cy's native address
	// given to Bob as his account's still names Cy.
	e.setProfile("bob", "Bob Builder", "cy@corp.example")
	if got := channelKnown(t, srv, "cy@corp.example", "bo@shared.example", "ada@corp.example"); !slices.Equal(got, []string{"ada@corp.example"}) {
		t.Fatalf("Cy's native mailbox answered as someone else: %v", got)
	}
	e.setProfile("bob", "Bob Builder", "bob@corp.example")

	// Suggested recipients: members first, then contacts; one entry per
	// address (Bob the member, not "Bobby" the card); the disabled member
	// and the note are not found.
	people := func(q url.Values) []map[string]any {
		t.Helper()
		status, body := channelGet(t, srv, "/internal/mail/people", q)
		if status != 200 {
			t.Fatalf("people %v: %d %v", q, status, body)
		}
		var out []map[string]any
		for _, p := range body["people"].([]any) {
			out = append(out, p.(map[string]any))
		}
		return out
	}
	brief := func(list []map[string]any) string {
		var s []string
		for _, p := range list {
			s = append(s, fmt.Sprintf("%s:%s <%s>", p["kind"], p["name"], p["email"]))
		}
		return strings.Join(s, "; ")
	}
	got := brief(people(url.Values{"account": {"ada@corp.example"}, "q": {"Bo"}}))
	if got != "person:Bob Builder <bob@corp.example>; contact:Bo Shared <bo@shared.example>" {
		t.Fatalf("q=Bo: %s", got)
	}
	if got := brief(people(url.Values{"account": {"ada@corp.example"}, "q": {"bo"}, "limit": {"1"}})); got != "person:Bob Builder <bob@corp.example>" {
		t.Fatalf("limit 1: %s", got)
	}
	// By address, and a word of the name; a member's address is their
	// native mailbox's.
	if got := brief(people(url.Values{"account": {"ada@corp.example"}, "q": {"cy@"}})); got != "person:cy <cy@corp.example>" {
		t.Fatalf("q=cy@: %s", got)
	}
	if got := brief(people(url.Values{"account": {"bob@corp.example"}, "q": {"lovel"}})); got != "person:Ada Lovelace <ada@corp.example>" {
		t.Fatalf("q=lovel: %s", got)
	}
	// Both of a card's addresses are offered. A picture is not (photo is
	// empty): the mail server could not fetch it without the person's
	// session, and the path would name the address book.
	hop := people(url.Values{"account": {"ada@corp.example"}, "q": {"hopper"}})
	if len(hop) != 2 || hop[0]["email"] != "grace@navy.example" || hop[1]["email"] != "g.hopper@home.example" || hop[0]["photo"] != "" {
		t.Fatalf("q=hopper: %v", hop)
	}
	if got := people(url.Values{"account": {"ada@corp.example"}, "q": {"noted"}}); len(got) != 0 {
		t.Fatalf("a note's words suggested someone: %v", got)
	}
	if got := people(url.Values{"account": {"ada@corp.example"}, "q": {""}}); len(got) != 0 {
		t.Fatalf("nothing typed: %v", got)
	}

	// Busy times of a member, from their calendar.
	b := e.client()
	must(t, b.signin("bob", pw), 200)
	cals := must(t, b.do("GET", "/api/v1/pim/collections?kind=calendar", nil), 200).body["collections"].([]any)
	cal := int(cals[0].(map[string]any)["id"].(float64))
	must(t, b.do("POST", fmt.Sprintf("/api/v1/pim/calendars/%d/events", cal), map[string]any{
		"title": "Planning", "start": "2027-01-15T10:00:00", "end": "2027-01-15T11:30:00", "timeZone": "Europe/Berlin"}), 201)
	withBusy := people(url.Values{"account": {"ada@corp.example"}, "q": {"bo"}, "availability": {"2027-01-15T00:00:00Z,2027-01-16T00:00:00Z"}})
	busy, _ := withBusy[0]["busy"].([]any)
	if len(busy) != 1 || busy[0].(map[string]any)["start"] != "2027-01-15T09:00:00Z" || busy[0].(map[string]any)["end"] != "2027-01-15T10:30:00Z" {
		t.Fatalf("Bob's busy times: %v", withBusy[0])
	}
	if strings.Contains(fmt.Sprint(withBusy), "Planning") {
		t.Fatalf("busy times tell what the event is: %v", withBusy)
	}
	if _, has := withBusy[1]["busy"]; has {
		t.Fatalf("a contact has busy times: %v", withBusy[1])
	}

	// The web composer asks the same ranking (decisions.md, 2026-12-07):
	// the member Bob first, as the directory names him, then the contact.
	a := e.client()
	must(t, a.signin("ada", pw), 200)
	sugg := must(t, a.do("GET", "/api/v1/mail/contacts?q=bo", nil), 200).body["contacts"].([]any)
	if len(sugg) != 2 || sugg[0].(map[string]any)["email"] != "bob@corp.example" || sugg[0].(map[string]any)["kind"] != "person" ||
		sugg[1].(map[string]any)["email"] != "bo@shared.example" || sugg[1].(map[string]any)["kind"] != "contact" {
		t.Fatalf("the web composer's suggestions: %v", sugg)
	}
	// And its "in your contacts" stays about contacts: a member who is no
	// contact is not one.
	inBook := must(t, a.do("GET", "/api/v1/mail/contacts/known?emails=cy@corp.example,Grace@navy.example", nil), 200).body["known"].(map[string]any)
	if inBook["cy@corp.example"] != false || inBook["grace@navy.example"] != true {
		t.Fatalf("in your contacts: %v", inBook)
	}
}

// Suggestions rank strong matches (a word of a name, a username or an
// address starting with what was typed) of the directory and the
// contacts before weak ones (the letters inside a name), never offer the
// person their own address, and leave the web composer's contacts
// alone: eight members whose names merely hold "an" do not push out the
// contact whose name starts with it.
func TestMailSuggestionsRanking(t *testing.T) {
	e, srv := channelEnv(t)
	for i := range 8 {
		e.setProfile(e.user(fmt.Sprintf("j%d", i), false, "user").Username, fmt.Sprintf("Joanna %c", 'A'+i), fmt.Sprintf("j%d@corp.example", i))
	}
	// Ada after them: the web composer's index is kept 30 seconds per
	// account id in the process (mailapp addressIndex), and the first
	// accounts of other tests' fresh databases share the low ids.
	ada := e.user("ada", false, "user")
	e.setProfile("ada", "Ada Lovelace", "ada.private@example.org")
	e.setNative(ada.ID, "ada@corp.example")
	pada := pim.User{ID: ada.ID, Username: "ada"}
	e.putCard(pada, "anders", card("anders", "Anders Berg", "EMAIL:anders@example.org"))
	// A card of her own, with her own address: never suggested to her.
	e.putCard(pada, "me", card("me", "Ada at home", "EMAIL:ada.private@example.org"))

	a := e.client()
	must(t, a.signin("ada", pw), 200)
	web := must(t, a.do("GET", "/api/v1/mail/contacts?q=an&limit=8", nil), 200).body["contacts"].([]any)
	if len(web) == 0 || web[0].(map[string]any)["email"] != "anders@example.org" {
		t.Fatalf("the web composer, q=an: %v; want the contact Anders first", web)
	}
	status, body := channelGet(t, srv, "/internal/mail/people", url.Values{"account": {"ada@corp.example"}, "q": {"an"}, "limit": {"8"}})
	list, _ := body["people"].([]any)
	if status != 200 || len(list) != 8 || list[0].(map[string]any)["email"] != "anders@example.org" || list[1].(map[string]any)["kind"] != "person" {
		t.Fatalf("people q=an: %d %v; want Anders (strong) before the eight Joannas (weak)", status, list)
	}
	// Her own addresses: neither her member row nor her own card.
	_, body = channelGet(t, srv, "/internal/mail/people", url.Values{"account": {"ada@corp.example"}, "q": {"ada"}})
	if got, _ := body["people"].([]any); len(got) != 0 {
		t.Fatalf("Ada was offered her own addresses: %v", got)
	}
	// Nor her native mailbox through a card when her own row is not what
	// was found ("work" matches the card's name, not her).
	e.putCard(pada, "work", card("work", "Work inbox", "EMAIL:ada@corp.example"))
	_, body = channelGet(t, srv, "/internal/mail/people", url.Values{"account": {"ada@corp.example"}, "q": {"work"}})
	if got, _ := body["people"].([]any); len(got) != 0 {
		t.Fatalf("Ada was offered her native mailbox through a card: %v", got)
	}
	// Names match as Unicode lower-cases them: "Öz" finds Özil.
	e.setProfile(e.user("mesut", false, "user").Username, "Mesut Özil", "mesut@corp.example")
	_, body = channelGet(t, srv, "/internal/mail/people", url.Values{"account": {"ada@corp.example"}, "q": {"Öz"}})
	if got, _ := body["people"].([]any); len(got) != 1 || got[0].(map[string]any)["email"] != "mesut@corp.example" {
		t.Fatalf("q=Öz: %v; want Mesut Özil", got)
	}
}

// A lookalike is not the address it imitates: the Kelvin sign (U+212A)
// lower-cases to "k" in Unicode, so "\u212aim@..." must neither be a
// known sender because kim@... is a contact, nor name kim@...'s mailbox.
func TestMailChannelLookalikeAddress(t *testing.T) {
	e, srv := channelEnv(t)
	ada := e.user("ada", false, "user")
	e.setNative(ada.ID, "ada@corp.example")
	kim := e.user("kim", false, "user")
	e.setNative(kim.ID, "kim@corp.example")
	e.putCard(pim.User{ID: ada.ID, Username: "ada"}, "kim", card("kim", "Kim", "EMAIL:kim@example.org"))
	if got := channelKnown(t, srv, "ada@corp.example", "KIM@example.org", "\u212aim@example.org", "\u212aim@corp.example"); !slices.Equal(got, []string{"kim@example.org"}) {
		t.Fatalf("known: %v; want the plain address only", got)
	}
	if got := channelKnown(t, srv, "\u212aim@corp.example", "ada@corp.example"); len(got) != 0 {
		t.Fatalf("a lookalike of Kim's mailbox was answered as Kim's: %v", got)
	}
	// The other way round: a lookalike stored (Kel's mailbox begins with
	// the Kelvin sign) is not the plain address asked, though the
	// database's lower() makes them one.
	kel := e.user("kel", false, "user")
	e.setNative(kel.ID, "\u212ael@corp.example")
	if got := channelKnown(t, srv, "ada@corp.example", "kel@corp.example"); len(got) != 0 {
		t.Fatalf("a stored lookalike made the plain address known: %v", got)
	}
	if got := channelKnown(t, srv, "kel@corp.example", "ada@corp.example"); len(got) != 0 {
		t.Fatalf("the plain address was answered as the lookalike mailbox's owner: %v", got)
	}
	if got := channelKnown(t, srv, "\u212ael@corp.example", "ada@corp.example"); !slices.Equal(got, []string{"ada@corp.example"}) {
		t.Fatalf("the lookalike mailbox itself is Kel's: %v", got)
	}
}

// Two members holding one address as their native mailbox is a mistake
// in the setup: the address is then nobody's, never one of them by luck.
func TestMailChannelSharedNativeAddressIsNobodys(t *testing.T) {
	e, srv := channelEnv(t)
	one, two := e.user("one", false, "user"), e.user("two", false, "user")
	e.setNative(one.ID, "office@corp.example")
	e.putCard(pim.User{ID: one.ID, Username: "one"}, "f", card("f", "Friend", "EMAIL:friend@example.org"))
	if got := channelKnown(t, srv, "office@corp.example", "friend@example.org"); len(got) != 1 {
		t.Fatalf("one owner: %v", got)
	}
	e.setNative(two.ID, "OFFICE@corp.example")
	if got := channelKnown(t, srv, "office@corp.example", "friend@example.org"); len(got) != 0 {
		t.Fatalf("two owners, and one was picked: %v", got)
	}
}

// The public listener serves nothing below /internal/, with the key or
// without, whether or not the channel is set up; and the channel's
// listener serves nothing else.
func TestInternalPathsNeverOnThePublicListener(t *testing.T) {
	e, srv := channelEnv(t)
	e.user("ada", false, "user")
	for _, path := range []string{"/internal/mail/contacts/known?account=a@b.c&emails=a@b.c", "/internal/mail/people?account=a@b.c&q=a", "/internal/mail/auth", "/internal/", "/internal/anything"} {
		for _, method := range []string{"GET", "POST"} {
			req, _ := http.NewRequest(method, e.base+path, nil)
			req.Header.Set("Authorization", "Bearer "+channelKey)
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := io.ReadAll(res.Body)
			res.Body.Close()
			if res.StatusCode != 404 || strings.Contains(string(raw), "<html") {
				t.Fatalf("%s %s on the public listener: %d %.80s", method, path, res.StatusCode, raw)
			}
		}
	}
	for _, path := range []string{"/", "/healthz", "/api/v1/boot", "/remote.php/dav/"} {
		if status, _ := channelGet(t, srv, path, nil); status != 404 {
			t.Fatalf("%s on the channel's listener: %d", path, status)
		}
	}
	// Without the settings there is no handler to serve.
	if h := newEnv(t).app.MailChannelHandler(); h != nil {
		t.Fatal("a channel without its settings")
	}
}

// The spam filter asks contacts/known while mail is delivered, with 300
// ms to spare: the budget is a 95th percentile under 20 ms on Hearth's
// side, with an address book of 2,000 contacts (some with photos) and a
// directory of 500 members. Every request is a sender not asked about
// before (the mail server caches answers for five minutes), so nothing
// here may depend on a warm cache of the person's contacts.
func TestMailChannelKnownSpeed(t *testing.T) {
	e, srv := channelEnv(t)
	ctx := context.Background()
	ada := e.user("ada", false, "user")
	e.setNative(ada.ID, "ada@corp.example")
	const contacts, members = 2000, 500
	if _, err := e.app.Pool.Exec(ctx, `INSERT INTO users (username, email, display_name, password_hash, webauthn_handle)
		SELECT 'm' || g, 'm' || g || '@corp.example', 'Member ' || g, 'x', sha256(('h' || g)::bytea) FROM generate_series(1, $1::int) g`, members); err != nil {
		t.Fatal(err)
	}
	pada := pim.User{ID: ada.ID, Username: "ada"}
	// Every tenth card carries a 60 KB picture, as phones store them.
	photo := "PHOTO;ENCODING=b;TYPE=JPEG:" + base64.StdEncoding.EncodeToString([]byte(strings.Repeat("p", 45000)))
	for i := range contacts {
		lines := []string{fmt.Sprintf("EMAIL;TYPE=work:c%d@friends.example", i), fmt.Sprintf("EMAIL;TYPE=home:c%d@home.example", i),
			fmt.Sprintf("TEL:+44 20 7946 %04d", i), "ORG:Example Ltd", "NOTE:met at the conference"}
		if i%10 == 0 {
			lines = append(lines, photo)
		}
		e.putCard(pada, fmt.Sprintf("c%d", i), card(fmt.Sprintf("c%d", i), fmt.Sprintf("Contact Number%d", i), lines...))
	}
	n := 0
	one := func() {
		// In turn: a contact (with and without a photo), a member, a stranger.
		var sender string
		switch n % 4 {
		case 0:
			sender = fmt.Sprintf("c%d@friends.example", (n*10)%contacts)
		case 1:
			sender = fmt.Sprintf("c%d@home.example", (n*7+3)%contacts)
		case 2:
			sender = fmt.Sprintf("m%d@corp.example", 1+n%members)
		default:
			sender = fmt.Sprintf("stranger%d@elsewhere.example", n)
		}
		got := channelKnown(t, srv, "ada@corp.example", sender)
		if (n%4 == 3) != (len(got) == 0) {
			t.Fatalf("%s: %v", sender, got)
		}
		n++
	}
	const runs = 400
	series := budget.Series(runs, 8, one)
	slices.Sort(series)
	p50, p95, worst := series[runs/2], series[runs*95/100], series[runs-1]
	// The most one request may ask: 50 addresses.
	var fifty []string
	for i := range 50 {
		fifty = append(fifty, fmt.Sprintf("c%d@friends.example", i*37%contacts))
	}
	many := budget.Series(100, 2, func() {
		if got := channelKnown(t, srv, "ada@corp.example", fifty...); len(got) != 50 {
			t.Fatalf("50 addresses: %d known", len(got))
		}
	})
	slices.Sort(many)
	t.Logf("contacts/known, %d contacts and %d members, over HTTP: one sender p50 %v, p95 %v, slowest %v (%d requests); 50 senders p50 %v, p95 %v (100 requests); race detector %v",
		contacts, members, p50.Round(10*time.Microsecond), p95.Round(10*time.Microsecond), worst.Round(10*time.Microsecond), runs,
		many[50].Round(10*time.Microsecond), many[95].Round(10*time.Microsecond), budget.RaceOn)
	// Under the race detector the figures are only reported (budget's rule).
	const max = 20 * time.Millisecond
	if !budget.RaceOn && p95 > max {
		t.Errorf("contacts/known: p95 %v is over its budget of %v", p95, max)
	}
	if !budget.RaceOn && many[95] > max {
		t.Errorf("contacts/known with 50 addresses: p95 %v is over its budget of %v", many[95], max)
	}
}
