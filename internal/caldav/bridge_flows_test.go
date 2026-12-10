package caldav_test

// The bridge's steps against Hearth (the client is bridge_test.go):
// finding the account, its folders and their defaults, the first sync,
// changes and deletions both ways with their conditions, tokens Hearth
// no longer knows, and phone notes as pages of Hearth Notes.

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"hearth/internal/auth"
	"hearth/internal/files"
	"hearth/internal/pim"
)

// The texts the bridge writes for a new item of each kind (the shapes of
// activesync-proto's items: one component, UID, stamps, CRLF).
func bridgeEvent(uid, summary string) string {
	return "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Stalwart Labs LLC//calcard//EN\r\nBEGIN:VEVENT\r\nUID:" + uid +
		"\r\nDTSTAMP:20261123T180300Z\r\nDTSTART:20261201T120000Z\r\nDTEND:20261201T130000Z\r\nSUMMARY:" + summary +
		"\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
}

func bridgeTask(uid, summary string) string {
	return "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Stalwart Labs LLC//calcard//EN\r\nBEGIN:VTODO\r\nUID:" + uid +
		"\r\nDTSTAMP:20261123T180300Z\r\nSUMMARY:" + summary + "\r\nSTATUS:NEEDS-ACTION\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"
}

// bridgeNote is items/note.rs to_ical for an Add: the subject, the body
// (with the HTML copy a phone may send), its own UID and the stamps.
func bridgeNote(uid, subject, text string) string {
	return "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Stalwart Labs LLC//calcard//EN\r\nBEGIN:VJOURNAL\r\nUID:" + uid +
		"\r\nSUMMARY:" + subject + "\r\nDESCRIPTION:" + text + "\r\nX-ALT-DESC;FMTTYPE=text/html:<p>" + text + "</p>" +
		"\r\nDTSTART:20261123T180300Z\r\nDTSTAMP:20261123T180300Z\r\nLAST-MODIFIED:20261123T180300Z\r\nEND:VJOURNAL\r\nEND:VCALENDAR\r\n"
}

func bridgeCard(uid, name string) string {
	return "BEGIN:VCARD\r\nVERSION:4.0\r\nUID:" + uid + "\r\nFN:" + name + "\r\nN:" + name + ";;;;\r\nEMAIL:anat@fourthcoffee.com\r\nEND:VCARD\r\n"
}

// phone makes a person whose app password is a mail program's (the
// Mail scope): what Hearth Mail's ActiveSync passes on from a phone.
// Only such a sign-in is shown the home in the bridge's order and the
// Notes view.
func (e *env) phone(name, display string) who {
	e.t.Helper()
	w := e.user(name, display)
	_, secret, err := e.app.Auth.CreateAppPassword(context.Background(), w.id, "phone", auth.ScopeMail)
	if err != nil {
		e.t.Fatal(err)
	}
	w.secret = secret
	return w
}

func (e *env) pimUser(w who) pim.User {
	e.t.Helper()
	u, err := e.app.PIM.UserByID(context.Background(), w.id)
	if err != nil {
		e.t.Fatal(err)
	}
	return u
}

func fileUser(w who) files.User { return files.User{ID: w.id, Username: w.name} }

// collAt is the stored collection an href of w's names.
func (e *env) collAt(w who, href string) (pim.Collection, string) {
	e.t.Helper()
	parts := strings.Split(strings.Trim(strings.TrimPrefix(href, davRoot), "/"), "/")
	kind, seg, obj := pim.KindCalendar, "", ""
	switch parts[0] {
	case "calendars":
		seg = parts[2]
		if len(parts) > 3 {
			obj = parts[3]
		}
	case "addressbooks":
		kind, seg = pim.KindAddressBook, parts[3]
		if len(parts) > 4 {
			obj = parts[4]
		}
	}
	u := e.pimUser(w)
	c, err := e.app.PIM.CollectionAt(context.Background(), u, u.ID, kind, seg)
	if err != nil {
		e.t.Fatalf("%s: %v", href, err)
	}
	return c, obj
}

// The person's side of things ("in the cloud"): Hearth's own services,
// as the web app uses them.
type cloud struct {
	put    func(name, word string) string // adds an item saying word; its href
	change func(href, word string)
	del    func(href string)
}

func (e *env) pimCloud(w who, coll string, body func(uid, word string) string) cloud {
	ctx := context.Background()
	u := e.pimUser(w)
	ext := ".ics"
	if strings.Contains(coll, "/addressbooks/") {
		ext = ".vcf"
	}
	write := func(href, word string) {
		c, obj := e.collAt(w, href)
		uid := strings.TrimSuffix(obj, ext)
		if _, _, err := e.app.PIM.PutObject(ctx, u, c, obj, []byte(body(uid, word)), pim.Put{Origin: "web"}); err != nil {
			e.t.Fatal(err)
		}
	}
	return cloud{
		put: func(name, word string) string {
			href := canon(coll) + name + ext
			write(href, word)
			return href
		},
		change: write,
		del: func(href string) {
			c, obj := e.collAt(w, href)
			if err := e.app.PIM.DeleteObject(ctx, u, c, obj, pim.Put{Origin: "web"}); err != nil {
				e.t.Fatal(err)
			}
		},
	}
}

// Finding the account: the DAV root as the bridge is given it (no slash
// at its end), with the device's own sign-in; the well-known addresses.
func TestBridgeDiscovery(t *testing.T) {
	e := newEnv(t)
	ada := e.phone("ada", "Ada Lovelace")
	b := newBridge(t, e, ada)
	h := b.discover()
	if h.principal != "/remote.php/dav/principals/users/ada/" || h.calendar != "/remote.php/dav/calendars/ada/" ||
		h.book != "/remote.php/dav/addressbooks/users/ada/" {
		t.Fatalf("homes %+v", h)
	}
	// The home sets are on the principal, as on Nextcloud: two requests.
	if b.sent["PROPFIND"] != 2 {
		t.Fatalf("discovery took %d PROPFINDs", b.sent["PROPFIND"])
	}
	// A phone signs in to mail with its address; the same pair opens DAV
	// (HEARTH_MAIL_DAV_AUTH=passthrough), and the homes are the account's.
	mail := newBridge(t, e, who{name: "ada@example.org", secret: ada.secret, id: ada.id})
	if got := mail.discover(); got != h {
		t.Fatalf("signed in by address: %+v", got)
	}
	// The account's password is not an app password: refused.
	must(t, e.do(who{name: "ada", secret: pw}, "PROPFIND", davRoot, propfindPrincipal, "Depth", "0"), 401)
	// RFC 6764: both well-known addresses lead to the root.
	for _, p := range []string{"/.well-known/caldav", "/.well-known/carddav"} {
		if r := must(t, e.do(ada, "PROPFIND", p, propfindPrincipal, "Depth", "0"), 301); r.header.Get("Location") != "/remote.php/dav/" {
			t.Fatal(r.header)
		}
	}
}

// A new account's folders: Hearth already has a list for tasks, so the
// bridge makes only its Notes calendar (a stored journal calendar, as on
// any CalDAV server without one); the defaults are Hearth's.
func TestBridgeFolders(t *testing.T) {
	e := newEnv(t)
	ada := e.phone("ada", "Ada")
	b := newBridge(t, e, ada)
	fs := b.list()
	if b.sent["MKCALENDAR"] != 1 {
		t.Fatalf("the bridge made %d calendars on a new account, want only Notes: %+v", b.sent["MKCALENDAR"], fs)
	}
	for class, want := range map[string]folder{
		"Calendar": {name: "Personal", href: "/remote.php/dav/calendars/ada/personal/"},
		// New tasks go to the Inbox in Hearth, so it is the phone's Tasks.
		"Tasks":    {name: "Inbox", href: "/remote.php/dav/calendars/ada/tasks-inbox/"},
		"Notes":    {name: "Notes", href: "/remote.php/dav/calendars/ada/notes-activesync/"},
		"Contacts": {name: "Contacts", href: "/remote.php/dav/addressbooks/users/ada/contacts/"},
	} {
		if got := defaultOf(t, fs, class); got.name != want.name || got.href != want.href {
			t.Errorf("default %s folder is %+v, want %+v", class, got, want)
		}
	}
	// Personal holds to-dos too: a second task folder, not the default.
	var names []string
	for _, f := range fs {
		names = append(names, f.class+":"+f.name)
	}
	if got := strings.Join(names, " "); got != "Tasks:Inbox Calendar:Personal Tasks:Personal Notes:Notes Contacts:Contacts" {
		t.Fatalf("folders %s", got)
	}
	// Listing again makes and changes nothing.
	if again := b.list(); len(again) != len(fs) || b.sent["MKCALENDAR"] != 1 {
		t.Fatalf("second listing %+v", again)
	}
}

// An account with no list for tasks: the bridge makes its "Tasks"
// calendar with MKCALENDAR and a component set, and Hearth lists it with
// that set. A journal calendar a person already has stays as it is.
func TestBridgeMakesMissingCalendars(t *testing.T) {
	e := newEnv(t)
	ada := e.phone("ada", "Ada")
	ctx, u := context.Background(), e.pimUser(ada)
	b := newBridge(t, e, ada)
	b.list() // the account's defaults exist now
	// Ada keeps events only: Personal holds no to-dos and the Inbox is gone.
	personal, _ := e.collAt(ada, "/remote.php/dav/calendars/ada/personal/")
	if _, err := e.app.PIM.UpdateCollection(ctx, u, personal.ID, pim.NewCollection{Name: personal.Name, Components: []string{pim.CompEvent}}, false); err != nil {
		t.Fatal(err)
	}
	inbox, _ := e.collAt(ada, "/remote.php/dav/calendars/ada/tasks-inbox/")
	if err := e.app.PIM.DeleteCollection(ctx, u, inbox.ID); err != nil {
		t.Fatal(err)
	}
	// And a journal calendar from before (another client made it).
	must(t, e.do(ada, "MKCALENDAR", "/remote.php/dav/calendars/ada/journal/", mkcalendarBody("Diary", "VJOURNAL")), 201)
	must(t, e.do(ada, "PUT", "/remote.php/dav/calendars/ada/journal/d1.ics", bridgeNote("d1", "Monday", "Rain."), "Content-Type", "text/calendar"), 201)

	b = newBridge(t, e, ada)
	fs := b.list()
	if b.sent["MKCALENDAR"] != 1 {
		t.Fatalf("made %d calendars, want only Tasks: %+v", b.sent["MKCALENDAR"], fs)
	}
	if got := defaultOf(t, fs, "Tasks"); got.name != "Tasks" || got.href != "/remote.php/dav/calendars/ada/tasks-activesync/" {
		t.Fatalf("tasks folder %+v", got)
	}
	var names []string
	for _, f := range fs {
		names = append(names, f.class+":"+f.name)
	}
	// The made calendar holds to-dos only (no Calendar:Tasks folder); the
	// Notes the first listing made stays the phone's Notes, the Diary a
	// second notes folder.
	if got := strings.Join(names, " "); got != "Calendar:Personal Notes:Notes Notes:Diary Tasks:Tasks Contacts:Contacts" {
		t.Fatalf("folders %s", got)
	}
	// A listing never brings the deleted Inbox back.
	must(t, e.do(ada, "PROPFIND", "/remote.php/dav/calendars/ada/tasks-inbox/", "", "Depth", "0"), 404)
	// The Diary syncs as any calendar does, and its entry is stored there.
	f := newFolder()
	b.changes("/remote.php/dav/calendars/ada/journal/", f)
	got := b.pull("/remote.php/dav/calendars/ada/journal/", false, f, nil, 10)
	if len(got) != 1 || !strings.Contains(got["1"], "SUMMARY:Monday") {
		t.Fatalf("diary %v", got)
	}
	// The bridge's task goes into the calendar it made.
	id, status := b.add("/remote.php/dav/calendars/ada/tasks-activesync/", false, newFolder(), bridgeTask("t1", "Buy milk"))
	if status != 201 || id == "" {
		t.Fatalf("task add %d", status)
	}
	// An event does not belong there (the component set holds).
	if _, status := b.put("/remote.php/dav/calendars/ada/tasks-activesync/e.ics", false, bridgeEvent("e", "Lunch"), ""); status != 403 {
		t.Fatalf("event into the task calendar: %d", status)
	}
}

// One folder of each kind through everything the bridge does with it.
func TestBridgeSyncRound(t *testing.T) {
	e := newEnv(t)
	ada := e.phone("ada", "Ada")
	fs := newBridge(t, e, ada).list()
	cases := []struct {
		class string
		book  bool
		body  func(uid, word string) string
		cloud func(coll string) cloud
	}{
		{"Calendar", false, bridgeEvent, func(c string) cloud { return e.pimCloud(ada, c, bridgeEvent) }},
		{"Tasks", false, bridgeTask, func(c string) cloud { return e.pimCloud(ada, c, bridgeTask) }},
		{"Contacts", true, bridgeCard, func(c string) cloud { return e.pimCloud(ada, c, bridgeCard) }},
		{"Notes", false, func(uid, word string) string { return bridgeNote(uid, "From the phone", word) },
			func(c string) cloud {
				return e.pimCloud(ada, c, func(uid, word string) string { return bridgeNote(uid, "From the web", word) })
			}},
	}
	for _, c := range cases {
		t.Run(c.class, func(t *testing.T) {
			b := newBridge(t, e, ada)
			coll := defaultOf(t, fs, c.class).href
			cl := c.cloud(coll)
			f := newFolder()
			none := func(what string, deleted, changed []string) {
				t.Helper()
				if len(deleted) != 0 || len(changed) != 0 || len(f.pending) != 0 {
					t.Fatalf("%s: deleted %v changed %v pending %v", what, deleted, changed, f.pending)
				}
				if b.hasChanges(coll, f) {
					t.Fatalf("%s: the collection's token is not the one its sync returned (a Ping would never rest)", what)
				}
			}

			// The first sync of an empty folder.
			d, ch := b.changes(coll, f)
			none("first sync", d, ch)
			if f.token == "" {
				t.Fatal("no token after the first sync")
			}

			// The phone adds an item.
			a, status := b.add(coll, c.book, f, c.body("phone-a", "Alpha"))
			if status != 201 {
				t.Fatalf("add: %d", status)
			}
			if !b.hasChanges(coll, f) {
				t.Fatal("the token did not move for an added item")
			}
			// The sync after it lists the item with the ETag the phone
			// holds: nothing comes back down.
			d, ch = b.changes(coll, f)
			none("after the phone's add", d, ch)
			hrefA := f.have[a][0]
			// The same name again is refused (If-None-Match: *).
			if _, status := b.put(hrefA, c.book, c.body("phone-a", "Alpha"), ""); status != 412 {
				t.Fatalf("creating over an item: %d", status)
			}

			// Something is added in Hearth: the token moves, the sync
			// lists it, one multiget reads it.
			hrefB := cl.put("cloud-item", "Bravo")
			if !b.hasChanges(coll, f) {
				t.Fatal("the token did not move for an item added in Hearth")
			}
			d, ch = b.changes(coll, f)
			if len(d) != 0 || len(ch) != 0 || len(f.pending) != 1 || f.pending[0] != hrefB {
				t.Fatalf("after Hearth's add: deleted %v changed %v pending %v (want %s)", d, ch, f.pending, hrefB)
			}
			got := b.pull(coll, c.book, f, ch, 100)
			bID := f.idOf(hrefB)
			if len(got) != 1 || bID == "" || !strings.Contains(got[bID], "Bravo") {
				t.Fatalf("pulled %v", got)
			}
			// GET and the multiget agree on the ETag (a Change compares them).
			if r, status := b.get(hrefB); status != 200 || r.etag != f.have[bID][1] || r.etag == "" {
				t.Fatalf("GET's ETag %q, the multiget's %q", r.etag, f.have[bID][1])
			}
			none("after pulling", nil, nil)

			// The phone changes its item; Hearth has the change, and the
			// next sync brings nothing back.
			if res := b.change(c.book, f, a, func(s string) string { return strings.ReplaceAll(s, "Alpha", "Alpha two") }); res != "ok" {
				t.Fatalf("phone's change: %s", res)
			}
			if r, _ := b.get(hrefA); !strings.Contains(r.data, "Alpha two") {
				t.Fatalf("after the phone's change:\n%s", r.data)
			}
			d, ch = b.changes(coll, f)
			none("after the phone's change", d, ch)

			// Hearth changes the other one: reported changed, read again.
			cl.change(hrefB, "Bravo two")
			d, ch = b.changes(coll, f)
			if len(d) != 0 || len(ch) != 1 || ch[0] != bID {
				t.Fatalf("after Hearth's change: deleted %v changed %v", d, ch)
			}
			if got := b.pull(coll, c.book, f, ch, 100); !strings.Contains(got[bID], "Bravo two") {
				t.Fatalf("pulled %v", got)
			}

			// Hearth changes it again and the phone, not having synced,
			// changes it too: the phone's ETag no longer matches, both for
			// the bridge's own check and for If-Match.
			stale := f.have[bID][1]
			cl.change(hrefB, "Bravo three")
			if res := b.change(c.book, f, bID, func(s string) string { return strings.ReplaceAll(s, "Bravo", "Mine") }); res != "conflict" {
				t.Fatalf("a change over Hearth's newer one: %s", res)
			}
			if _, status := b.put(hrefB, c.book, c.body("x", "Mine"), stale); status != 412 {
				t.Fatalf("PUT with a stale If-Match: %d", status)
			}
			// A stale delete is refused too, and the item comes back down.
			if status := b.remove(f, bID); status != 412 {
				t.Fatalf("DELETE with a stale If-Match: %d", status)
			}
			if len(f.pending) != 1 {
				t.Fatalf("pending %v", f.pending)
			}
			d, ch = b.changes(coll, f)
			got = b.pull(coll, c.book, f, ch, 100)
			bID = f.idOf(hrefB)
			if bID == "" || !strings.Contains(got[bID], "Bravo three") {
				t.Fatalf("after the refused delete: %v", got)
			}

			// Hearth deletes it: reported removed.
			cl.del(hrefB)
			d, ch = b.changes(coll, f)
			if len(d) != 1 || d[0] != bID || len(ch) != 0 {
				t.Fatalf("after Hearth's delete: deleted %v changed %v", d, ch)
			}
			if _, status := b.get(hrefB); status != 404 {
				t.Fatalf("GET of a deleted item: %d", status)
			}
			if _, missing := b.multiget(coll, c.book, []string{hrefB}); len(missing) != 1 {
				t.Fatalf("multiget of a deleted item: missing %v", missing)
			}

			// The phone deletes its own.
			if status := b.remove(f, a); status != 204 {
				t.Fatalf("phone's delete: %d", status)
			}
			d, ch = b.changes(coll, f)
			none("after the phone's delete", d, ch)
			if ms, _, _, _ := b.syncCollection(coll, ""); len(ms) != 0 {
				t.Fatalf("left in the folder: %v", ms)
			}

			// Tokens Hearth does not know are answered as RFC 6578 3.2
			// says, and the bridge lists again without losing anything.
			keep, _ := b.add(coll, c.book, f, c.body("phone-k", "Kept"))
			b.changes(coll, f)
			for _, bad := range []string{"nonsense", "http://sabre.io/ns/sync/999999999"} {
				if _, _, _, err := b.syncCollection(coll, bad); err != errInvalidToken {
					t.Fatalf("token %q: %v", bad, err)
				}
				f.token = bad
				d, ch = b.changes(coll, f)
				if len(d) != 0 || len(ch) != 0 || len(f.pending) != 0 || f.have[keep][0] == "" {
					t.Fatalf("after a token Hearth does not know (%q): deleted %v changed %v pending %v", bad, d, ch, f.pending)
				}
			}
		})
	}
}

// A token older than the changes Hearth keeps (a phone back after a long
// time): valid-sync-token, then a full listing that finds what was
// deleted meanwhile.
func TestBridgeExpiredToken(t *testing.T) {
	e := newEnv(t)
	ada := e.phone("ada", "Ada")
	b := newBridge(t, e, ada)
	b.list() // the account's own calendars exist from its first listing
	coll := "/remote.php/dav/calendars/ada/personal/"
	cl := e.pimCloud(ada, coll, bridgeEvent)
	f := newFolder()
	one := cl.put("one", "One")
	two := cl.put("two", "Two")
	b.changes(coll, f)
	b.pull(coll, false, f, nil, 100)
	old := f.token
	cl.del(one)
	// Hearth always keeps a collection's last 1,000 changes; the phone
	// has been away for more than that.
	for i := 0; i < 1002; i++ {
		cl.change(two, fmt.Sprintf("Two again %d", i))
	}
	// Everything older than those is trimmed away.
	if _, err := e.app.PIM.TrimChanges(context.Background(), -time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := b.syncCollection(coll, old); err != errInvalidToken {
		t.Fatalf("an expired token: %v", err)
	}
	d, ch := b.changes(coll, f)
	if len(d) != 1 || len(ch) != 1 || f.idOf(one) != "" || f.idOf(two) == "" {
		t.Fatalf("after the expired token: deleted %v changed %v", d, ch)
	}
}
