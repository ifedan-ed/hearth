package httpapi_test

import (
	"context"
	"strings"
	"testing"

	"hearth/internal/pim"
)

// Calendar events, tasks and contacts in the content index
// (internal/index/pimsrc; docs/plans/one-index.md, step b), through the
// search API against real Postgres: what is made is found with its kind,
// link and place; what changes is read again, what is deleted is
// forgotten; and nobody finds what they may not read.

// pimHits are a search's hits as maps.
func pimHits(r resp) []map[string]any {
	var out []map[string]any
	for _, h := range r.body["hits"].([]any) {
		out = append(out, h.(map[string]any))
	}
	return out
}

// oneHit is the single hit a search must have.
func oneHit(t *testing.T, r resp) map[string]any {
	t.Helper()
	hs := pimHits(r)
	if len(hs) != 1 {
		t.Fatalf("want one hit, got %d: %s", len(hs), r.raw)
	}
	return hs[0]
}

// noHit fails when a search found anything.
func noHit(t *testing.T, what string, r resp) {
	t.Helper()
	if n := len(pimHits(r)); n != 0 {
		t.Fatalf("%s: found %d: %s", what, n, r.raw)
	}
}

// pimSettle queues what the hook noted and waits for the index.
func pimSettle(t *testing.T, e *env) {
	t.Helper()
	e.app.ContentPIM.Flush()
	settle(t, e)
}

func sp(s string) *string { return &s }

func TestIndexCalendarTasksContacts(t *testing.T) {
	e, _, _ := indexEnv(t)
	ctx := context.Background()
	e.user("alice", false, "user")
	e.user("bob", false, "user")
	al, bo := e.client(), e.client()
	must(t, al.signin("alice", pw), 200)
	must(t, bo.signin("bob", pw), 200)
	alice, err := e.app.PIM.UserByID(ctx, e.idOf("alice"))
	if err != nil {
		t.Fatal(err)
	}
	bob, _ := e.app.PIM.UserByID(ctx, e.idOf("bob"))
	P := e.app.PIM
	cals, err := P.Collections(ctx, alice, pim.KindCalendar)
	if err != nil || len(cals) == 0 {
		t.Fatal(err, cals)
	}
	cal := cals[0]
	books, _ := P.Collections(ctx, alice, pim.KindAddressBook)
	book := books[0]

	ev, err := P.CreateEvent(ctx, alice, cal, pim.Event{Title: "Kestrel budget review", Location: "Room Wolframite",
		Description: "Agree the quartzline figures before the board meets.", Start: "2026-12-03T14:00:00", End: "2026-12-03T15:00:00", TimeZone: "Europe/London"})
	if err != nil {
		t.Fatal(err)
	}
	secret, err := P.CreateEvent(ctx, alice, cal, pim.Event{Title: "Dentist zirconword", Class: "PRIVATE",
		Start: "2026-12-04T09:00:00", End: "2026-12-04T09:30:00", TimeZone: "Europe/London"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := P.CreateTask(ctx, alice, cal, pim.TaskEdit{Summary: sp("Order feldsparite samples"), Description: sp("Ask Harlow for the micaschist quote."), Due: sp("2026-12-10")})
	if err != nil {
		t.Fatal(err)
	}
	con, err := P.CreateContact(ctx, alice, book, pim.Contact{FN: "Ottoline Varga", Org: "Gneissworks Ltd", Note: "Met at the tourmaline fair.",
		Emails: []pim.Typed{{Type: "work", Value: "Ottoline@Gneissworks.example"}}, Phones: []pim.Typed{{Type: "mobile", Value: "+44 7700 900123"}}})
	if err != nil {
		t.Fatal(err)
	}
	pimSettle(t, e)

	// Each is found by its words, with its kind, place, link and the
	// reference its own Copilot tools cite it by.
	h := oneHit(t, search(t, al, "quartzline"))
	if h["kind"] != "event" || h["title"] != "Kestrel budget review" || h["path"] != "/"+cal.Name+"/Kestrel budget review" ||
		h["link"] != "/calendar/day/2026-12-03" || h["mime"] != "text/calendar" {
		t.Fatalf("event hit: %v", h)
	}
	if h = oneHit(t, search(t, al, "wolframite")); h["kind"] != "event" {
		t.Fatalf("event by its place: %v", h)
	}
	h = oneHit(t, search(t, al, "micaschist"))
	if h["kind"] != "task" || h["title"] != "Order feldsparite samples" || !strings.HasPrefix(h["link"].(string), "/tasks/t/") ||
		!strings.HasSuffix(h["link"].(string), "/"+task.URI) {
		t.Fatalf("task hit: %v", h)
	}
	h = oneHit(t, search(t, al, "tourmaline"))
	if h["kind"] != "contact" || h["title"] != "Ottoline Varga" || !strings.HasPrefix(h["link"].(string), "/contacts/c/") || h["mime"] != "text/vcard" {
		t.Fatalf("contact hit: %v", h)
	}
	// By name (the title finder), by telephone number, by kind.
	if h = oneHit(t, search(t, al, "Ottoline")); h["kind"] != "contact" {
		t.Fatalf("contact by name: %v", h)
	}
	oneHit(t, search(t, al, "900123"))
	noHit(t, "a contact asked for as an event", search(t, al, "tourmaline", "kind=event"))
	oneHit(t, search(t, al, "tourmaline", "kind=contact"))
	// A folder is Files' own: no event is in one.
	must(t, al.putBytes("/Docs/a.txt", []byte("nothing here")), 200)
	noHit(t, "an event inside a folder", search(t, al, "quartzline", "folder=%2FDocs"))
	// The person filter: a contact's address, lower case.
	var people []string
	if err := e.app.Pool.QueryRow(ctx, `SELECT people FROM index_docs WHERE kind = 'contact'`).Scan(&people); err != nil ||
		len(people) != 1 || people[0] != "ottoline@gneissworks.example" {
		t.Fatalf("people %v %v", people, err)
	}

	// Nobody else finds any of it.
	for _, q := range []string{"quartzline", "micaschist", "tourmaline", "zirconword", "Ottoline"} {
		noHit(t, "bob, "+q, search(t, bo, q))
	}

	// Shared: Bob finds the calendar's event and task, not the private
	// event (he sees only that the time is taken), and not the contacts.
	share, err := P.ShareWith(ctx, alice, cal.ID, "user", bob.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if h = oneHit(t, search(t, bo, "quartzline")); h["kind"] != "event" {
		t.Fatalf("shared event: %v", h)
	}
	oneHit(t, search(t, bo, "micaschist"))
	noHit(t, "bob, a private event in a shared calendar", search(t, bo, "zirconword"))
	oneHit(t, search(t, al, "zirconword")) // its owner does
	noHit(t, "bob, an unshared address book", search(t, bo, "tourmaline"))
	// The share withdrawn: gone at the next search, nothing indexed again.
	if err := P.Unshare(ctx, alice, cal.ID, share.ID); err != nil {
		t.Fatal(err)
	}
	noHit(t, "bob, after the share was withdrawn", search(t, bo, "quartzline"))
	noHit(t, "bob, after the share was withdrawn", search(t, bo, "micaschist"))

	// Changed: the new words are found, the old ones are not.
	if _, err := P.UpdateEvent(ctx, alice, cal, ev.URI, "", "", "", pim.Event{Title: "Kestrel budget review", Location: "Room Wolframite",
		Description: "Moved: agree the obsidianline figures.", Start: "2026-12-05T09:30:00", End: "2026-12-05T10:30:00", TimeZone: "Europe/London"}); err != nil {
		t.Fatal(err)
	}
	pimSettle(t, e)
	noHit(t, "an event's old words", search(t, al, "quartzline"))
	// A morning start is that morning's day (the stored first_start is
	// widened 14 hours earlier for range queries and was once taken for it).
	if h = oneHit(t, search(t, al, "obsidianline")); h["link"] != "/calendar/day/2026-12-05" {
		t.Fatalf("changed event: %v", h)
	}

	// Moved to another calendar: one document, in its new place.
	other, err := P.CreateCollection(ctx, alice, pim.NewCollection{Kind: pim.KindCalendar, Name: "Projects", Components: []string{pim.CompEvent, pim.CompTodo}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := P.MoveObject(ctx, alice, cal, ev.URI, other, ""); err != nil {
		t.Fatal(err)
	}
	pimSettle(t, e)
	if h = oneHit(t, search(t, al, "obsidianline")); h["path"] != "/Projects/Kestrel budget review" {
		t.Fatalf("moved event: %v", h)
	}
	var scope string
	_ = e.app.Pool.QueryRow(ctx, `SELECT scope FROM index_docs WHERE kind = 'event' AND title = 'Kestrel budget review'`).Scan(&scope)
	if scope != "pim:"+itoa(other.ID) {
		t.Fatalf("scope %q", scope)
	}

	// Another client kept a copy under the same UID. Overwriting that
	// destination must remove its previous index row as well.
	item, err := P.Object(ctx, alice, other, ev.URI)
	if err != nil {
		t.Fatal(err)
	}
	copyData := strings.Replace(item.Data, "obsidianline", "azuritecopy", 1)
	copyItem, _, err := P.PutObject(ctx, alice, cal, ev.URI, []byte(copyData), pim.Put{Origin: pim.OriginImport, IfNoneMatch: true})
	if err != nil {
		t.Fatal(err)
	}
	pimSettle(t, e)
	oneHit(t, search(t, al, "azuritecopy"))
	_, replaced, err := P.MoveObjectWith(ctx, alice, cal, copyItem.URI, other, ev.URI, pim.Move{Overwrite: true, IfMatch: copyItem.ETag})
	if err != nil || !replaced {
		t.Fatalf("moving the copy over its previous revision: %t %v", replaced, err)
	}
	pimSettle(t, e)
	noHit(t, "overwritten event", search(t, al, "obsidianline"))
	if h = oneHit(t, search(t, al, "azuritecopy")); h["path"] != "/Projects/Kestrel budget review" {
		t.Fatalf("wrong replacement hit: %v", h)
	}

	// Deleted: forgotten.
	if err := P.DeleteContact(ctx, alice, book, con.URI, ""); err != nil {
		t.Fatal(err)
	}
	if err := P.DeleteEvent(ctx, alice, cal, secret.URI, "", "", ""); err != nil {
		t.Fatal(err)
	}
	pimSettle(t, e)
	noHit(t, "a deleted contact", search(t, al, "tourmaline"))
	noHit(t, "a deleted event", search(t, al, "zirconword"))
	var n int
	_ = e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM index_docs WHERE kind IN ('event', 'task', 'contact')`).Scan(&n)
	if n != 2 {
		t.Fatalf("documents left: %d, want the event and the task", n)
	}

	// A calendar deleted takes its documents with it at the reconcile.
	if err := P.DeleteCollection(ctx, alice, other.ID); err != nil {
		t.Fatal(err)
	}
	noHit(t, "an event of a deleted calendar", search(t, al, "azuritecopy")) // the check, at once
	if err := e.app.ContentPIM.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	_ = e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM index_docs WHERE kind = 'event'`).Scan(&n)
	if n != 0 {
		t.Fatalf("events left after their calendar went: %d", n)
	}
}

// What the hook never said is found by the sweep (a server stopped
// between a change and its note), the first pass indexes what was there
// before the index was, and a subscription is never indexed.
func TestIndexCalendarSweepAndBackfill(t *testing.T) {
	e, _, _ := indexEnv(t)
	ctx := context.Background()
	e.user("alice", false, "user")
	al := e.client()
	must(t, al.signin("alice", pw), 200)
	alice, _ := e.app.PIM.UserByID(ctx, e.idOf("alice"))
	P := e.app.PIM
	cals, err := P.Collections(ctx, alice, pim.KindCalendar)
	if err != nil {
		t.Fatal(err)
	}
	cal := cals[0]
	books, _ := P.Collections(ctx, alice, pim.KindAddressBook)

	// A change whose note is lost: written behind the hook's back, as
	// the hook would have seen it had the server not stopped.
	lost := func(uid, summary string) {
		t.Helper()
		data := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//test//EN\r\nBEGIN:VEVENT\r\nUID:" + uid + "\r\nDTSTAMP:20261128T100000Z\r\n" +
			"DTSTART:20261212T100000Z\r\nDTEND:20261212T110000Z\r\nSUMMARY:" + summary + "\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
		if _, err := e.app.Pool.Exec(ctx, `WITH t AS (UPDATE pim_collections SET sync_token = sync_token + 1 WHERE id = $1 RETURNING id)
			INSERT INTO pim_objects (collection_id, uri, uid, etag, component, data, size, title)
			SELECT id, $2 || '.ics', $2, md5($3), 'VEVENT', $3, length($3), $4 FROM t`, cal.ID, uid, data, summary); err != nil {
			t.Fatal(err)
		}
	}
	lost("lost-1", "Basaltword planning")
	noHit(t, "before the sweep", search(t, al, "basaltword"))
	if err := e.app.ContentPIM.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	settle(t, e)
	if h := oneHit(t, search(t, al, "basaltword")); h["kind"] != "event" {
		t.Fatalf("swept event: %v", h)
	}
	// A deletion the hook never said: the sweep forgets it.
	if _, err := e.app.Pool.Exec(ctx, `WITH t AS (UPDATE pim_collections SET sync_token = sync_token + 1 WHERE id = $1 RETURNING id)
		DELETE FROM pim_objects WHERE collection_id = (SELECT id FROM t) AND uid = 'lost-1'`, cal.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.app.ContentPIM.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM index_docs WHERE kind = 'event'`).Scan(&n)
	if n != 0 {
		t.Fatalf("a swept deletion left %d documents", n)
	}
	// A sweep with nothing changed compares nothing.
	var lagging int
	_ = e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM pim_collections c LEFT JOIN index_feeds f ON f.storage_key = 'pim:' || c.id
		WHERE c.sync_token > coalesce(f.seq, -1)`).Scan(&lagging)
	if lagging != 0 {
		t.Fatalf("%d collections still lag after the sweep", lagging)
	}

	// The first pass: what was there before the index looked.
	lost("old-1", "Granitecode retrospective")
	if _, err := P.CreateContact(ctx, alice, books[0], pim.Contact{FN: "Peregrine Slatecode"}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`DELETE FROM index_docs WHERE kind IN ('event', 'contact')`, `DELETE FROM index_feeds WHERE storage_key LIKE 'pim:%'`} {
		if _, err := e.app.Pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.app.ContentPIM.Backfill(ctx, false); err != nil {
		t.Fatal(err)
	}
	pimSettle(t, e)
	oneHit(t, search(t, al, "granitecode"))
	oneHit(t, search(t, al, "slatecode"))

	// A subscription is nobody's content: no document, whatever it holds.
	sub, err := P.CreateCollection(ctx, alice, pim.NewCollection{Kind: pim.KindSubscription, Name: "Holidays", SourceURL: "https://calendars.example/holidays.ics", Refresh: 86400})
	if err != nil {
		t.Fatal(err)
	}
	data := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//test//EN\r\nBEGIN:VEVENT\r\nUID:sub-1\r\nDTSTAMP:20261128T100000Z\r\n" +
		"DTSTART;VALUE=DATE:20261225\r\nSUMMARY:Pumiceword holiday\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	if _, _, err := P.PutObject(ctx, alice, pim.Collection{ID: sub.ID, Kind: pim.KindSubscription, Access: pim.AccessOwner, Components: []string{pim.CompEvent}},
		"sub-1.ics", []byte(data), pim.Put{Origin: "subscription"}); err != nil {
		t.Fatal(err)
	}
	if err := e.app.ContentPIM.Backfill(ctx, true); err != nil {
		t.Fatal(err)
	}
	pimSettle(t, e)
	noHit(t, "a subscription's event", search(t, al, "pumiceword"))
	_ = e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM index_docs WHERE scope = 'pim:' || $1::bigint`, sub.ID).Scan(&n)
	if n != 0 {
		t.Fatalf("a subscription has %d documents", n)
	}
}
