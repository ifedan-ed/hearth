package httpapi_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/pim"
	"hearth/internal/testenv"
)

// TestPhoneExchangeAccountEndToEnd is the proof of the phone's one
// Exchange account (docs/mail-integration.md, section 7.5) against a real
// Hearth Mail: the account the profile gives the native mailbox signs in
// to ActiveSync with a Hearth app password of the Mail scope, and the
// mail server's DAV bridge, pointed at this Hearth with passthrough
// sign-in, carries calendars and contacts both ways. An event and a
// contact made in Hearth reach the phone through Sync, and an event and a
// contact the phone adds are stored in Hearth.
//
// The client is eas_client_test.go's, sending what Hearth Mail's device
// replays send (iPhone, 16.1). The mail server is started by
// scripts/test.sh with the bridge on (HEARTH_MAIL_DAV_URL at
// MAIL_TEST_HEARTH_DAV_URL, passthrough, server scheduling, missing
// folders left); this test lends that address this Hearth's handler, and
// the channel its channel (the bridge's sign-in is asked there).
//
// Like TestMailAppPasswordEndToEnd it needs a Hearth Mail build
// (MAIL_TEST_HEARTH_MAIL: the default image, scripts/mail-image, takes
// Hearth app passwords) and is skipped against another JMAP server or
// none; with a Hearth Mail build that cannot ask Hearth or has no bridge,
// it fails at the first FolderSync.
func TestPhoneExchangeAccountEndToEnd(t *testing.T) {
	if os.Getenv("MAIL_TEST_HEARTH_MAIL") == "" {
		t.Skip("MAIL_TEST_HEARTH_MAIL not set: the phone's one Exchange account needs a Hearth Mail build (scripts/test.sh with the default image, scripts/mail-image)")
	}
	base, mailboxes := mailTestEnv(t)
	set := testenv.Mail(t, "MAIL_TEST_HEARTH_URL", "MAIL_TEST_HEARTH_KEY", "MAIL_TEST_HEARTH_DAV_URL")
	rawKey, err := os.ReadFile(set[1])
	if err != nil {
		t.Fatal(err)
	}
	at, err := url.Parse(set[0])
	if err != nil || at.Host == "" {
		t.Fatalf("MAIL_TEST_HEARTH_URL %q: %v", set[0], err)
	}
	e := newEnv(t, func(c *config.Config) {
		c.MailChannel = config.MailChannel{Listen: at.Host, Key: strings.TrimSpace(string(rawKey))}
	})
	lendChannel(t, e.app.MailChannelHandler())
	// The bridge's requests reach this Hearth's own handler, as on a
	// deployment's private network; counted, so the log says what a
	// round cost.
	var davRequests atomic.Int64
	hearth := e.srv.Config.Handler
	lendDAV(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		davRequests.Add(1)
		hearth.ServeHTTP(w, r)
	}))

	// The third test mailbox (the first two are TestMailAppPasswordEndToEnd's)
	// is Ada's native mailbox; the phone's password is a Hearth Mail
	// password, which the mail server does not hold.
	box := mailboxes[2]
	ada := e.user("ada", false, "user")
	e.setNative(ada.ID, box.login)
	c := e.client()
	must(t, c.signin("ada", pw), 200)
	secret, _, _ := newAppPassword(t, c, "iPhone", "mail")
	// A new device each run: the mail server keeps a device's folder state.
	id := make([]byte, 8)
	_, _ = rand.Read(id)
	phone := &easClient{t: t, base: base, login: box.login, secret: secret, device: "HEARTHTEST" + strings.ToUpper(hex.EncodeToString(id))}
	ctx := context.Background()
	pu, err := e.app.PIM.UserByID(ctx, ada.ID)
	if err != nil {
		t.Fatal(err)
	}

	// The folders: Hearth's default calendar and address book are the
	// phone's default Calendar (type 8) and Contacts (type 9) folders.
	started := time.Now()
	fs := phone.cmd("FolderSync", el(pageFolderHierarchy, "FolderSync", tx(pageFolderHierarchy, "SyncKey", "0")))
	folderSync := time.Since(started)
	if fs.value("Status") != "1" {
		t.Fatalf("FolderSync:\n%s", fs)
	}
	var calID, cardsID string
	for _, add := range fs.path("Changes").all("Add") {
		switch add.value("Type") {
		case "8":
			calID = add.value("ServerId")
		case "9":
			cardsID = add.value("ServerId")
		}
	}
	if calID == "" || cardsID == "" {
		t.Fatalf("FolderSync lists no calendar (%q) or contacts (%q) folder: the bridge did not reach Hearth (%d DAV requests)\n%s",
			calID, cardsID, davRequests.Load(), fs)
	}

	// sync sends one Sync for the two folders, with these commands per
	// folder, and answers each folder's collection by id. Keys move on.
	keys := map[string]string{calID: "0", cardsID: "0"}
	sync := func(commands map[string][]*easNode) map[string]*easNode {
		t.Helper()
		var colls []*easNode
		for _, folder := range []string{calID, cardsID} {
			coll := el(pageAirSync, "Collection", tx(pageAirSync, "SyncKey", keys[folder]), tx(pageAirSync, "CollectionId", folder))
			if keys[folder] != "0" {
				coll.kids = append(coll.kids, tx(pageAirSync, "GetChanges", "1"))
			}
			if cmds := commands[folder]; len(cmds) > 0 {
				coll.kids = append(coll.kids, el(pageAirSync, "Commands", cmds...))
			}
			colls = append(colls, coll)
		}
		answer := phone.cmd("Sync", el(pageAirSync, "Sync", el(pageAirSync, "Collections", colls...)))
		out := map[string]*easNode{}
		for _, coll := range answer.path("Collections").all("Collection") {
			folder := coll.value("CollectionId")
			if coll.value("Status") != "1" {
				t.Fatalf("Sync of folder %s:\n%s", folder, answer)
			}
			keys[folder] = coll.value("SyncKey")
			out[folder] = coll
		}
		return out
	}
	started = time.Now()
	sync(nil)
	firstSync := time.Since(started)

	// Made in Hearth: an event in the default calendar, a contact in the
	// address book. The phone's next Sync brings both.
	cal, err := e.app.PIM.DefaultCalendar(ctx, pu)
	if err != nil {
		t.Fatal(err)
	}
	books, err := e.app.PIM.Collections(ctx, pu, pim.KindAddressBook)
	if err != nil || len(books) == 0 {
		t.Fatalf("address books: %v %v", books, err)
	}
	event := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Hearth test//EN\r\nBEGIN:VEVENT\r\nUID:hearth-made-event\r\n" +
		"DTSTAMP:20261205T090000Z\r\nDTSTART:20270115T100000Z\r\nDTEND:20270115T110000Z\r\nSUMMARY:Planning review\r\n" +
		"END:VEVENT\r\nEND:VCALENDAR\r\n"
	if _, _, err := e.app.PIM.PutObject(ctx, pu, cal, "hearth-made-event.ics", []byte(event), pim.Put{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.app.PIM.PutObject(ctx, pu, books[0], "hearth-made-card.vcf",
		card("hearth-made-card", "Ira Novak", "N:Novak;Ira;;;", "EMAIL:ira@example.net"), pim.Put{}); err != nil {
		t.Fatal(err)
	}
	started = time.Now()
	got := sync(nil)
	downSync := time.Since(started)
	added := func(folder, tag, want string) bool {
		for _, add := range got[folder].path("Commands").all("Add") {
			if add.value("ApplicationData", tag) == want {
				return true
			}
		}
		return false
	}
	if !added(calID, "Subject", "Planning review") {
		t.Errorf("the event made in Hearth did not reach the phone's calendar:\n%s", got[calID])
	}
	if !added(cardsID, "FirstName", "Ira") || !added(cardsID, "LastName", "Novak") {
		t.Errorf("the contact made in Hearth did not reach the phone's contacts:\n%s", got[cardsID])
	}

	// Made on the phone: an event and a contact, added as iPhone adds
	// them. Each is acknowledged and stored in Hearth.
	started = time.Now()
	got = sync(map[string][]*easNode{
		calID: {el(pageAirSync, "Add", tx(pageAirSync, "ClientId", "ev1"), el(pageAirSync, "ApplicationData",
			tx(pageCalendar, "Subject", "Budget call"),
			tx(pageCalendar, "StartTime", "20270116T090000Z"),
			tx(pageCalendar, "EndTime", "20270116T093000Z"),
			tx(pageCalendar, "AllDayEvent", "0"),
			tx(pageCalendar, "BusyStatus", "2"),
			tx(pageCalendar, "Sensitivity", "0"),
			tx(pageCalendar, "MeetingStatus", "0")))},
		cardsID: {el(pageAirSync, "Add", tx(pageAirSync, "ClientId", "c1"), el(pageAirSync, "ApplicationData",
			tx(pageContacts, "FirstName", "Noor"),
			tx(pageContacts, "LastName", "Haddad"),
			tx(pageContacts, "Email1Address", "noor@example.net")))},
	})
	upSync := time.Since(started)
	for folder, client := range map[string]string{calID: "ev1", cardsID: "c1"} {
		r := got[folder].path("Responses", "Add")
		if r == nil || r.value("ClientId") != client || r.value("Status") != "1" || r.value("ServerId") == "" {
			t.Fatalf("the phone's add %s in folder %s was not taken:\n%s", client, folder, got[folder])
		}
	}
	stored := func(coll pim.Collection, line string) bool {
		objs, err := e.app.PIM.Objects(ctx, pu, coll)
		if err != nil {
			t.Fatal(err)
		}
		for _, o := range objs {
			if strings.Contains(o.Data, line) {
				return true
			}
		}
		return false
	}
	if !stored(cal, "SUMMARY:Budget call") {
		t.Error("the event made on the phone is not in Hearth's calendar")
	}
	if !stored(books[0], "noor@example.net") {
		t.Error("the contact made on the phone is not in Hearth's address book")
	}
	t.Logf("one Exchange account through Hearth Mail's bridge: FolderSync %v, first Sync %v, Hearth to phone %v, phone to Hearth %v; %d DAV requests to Hearth in all",
		folderSync.Round(time.Millisecond), firstSync.Round(time.Millisecond), downSync.Round(time.Millisecond), upSync.Round(time.Millisecond), davRequests.Load())
}
