package mailapp

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-ical"

	"hearth/internal/jmap"
	"hearth/internal/pim"
)

const request = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//T//EN\r\nMETHOD:REQUEST\r\n" +
	"BEGIN:VTIMEZONE\r\nTZID:W. Europe Standard Time\r\nBEGIN:STANDARD\r\nDTSTART:16010101T030000\r\nTZOFFSETFROM:+0200\r\nTZOFFSETTO:+0100\r\nEND:STANDARD\r\nEND:VTIMEZONE\r\n" +
	"BEGIN:VEVENT\r\nUID:u1\r\nDTSTAMP:20261120T090000Z\r\nSEQUENCE:1\r\n" +
	"DTSTART;TZID=W. Europe Standard Time:20270115T100000\r\nDTEND;TZID=W. Europe Standard Time:20270115T110000\r\n" +
	"RRULE:FREQ=WEEKLY;COUNT=4\r\nSUMMARY:Weekly\r\nDESCRIPTION:Join https://teams.microsoft.com/l/meetup-join/abc.\r\n" +
	"ORGANIZER;CN=Olga:mailto:olga@example.org\r\n" +
	"ATTENDEE;CN=Me;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:Me@Example.net\r\n" +
	"ATTENDEE;CN=Bo;PARTSTAT=ACCEPTED:mailto:bo@example.org\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"

func parse(t *testing.T, s string) *ical.Calendar {
	t.Helper()
	c, err := pim.ParseICS([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSummarize(t *testing.T) {
	s := summarize(parse(t, request), map[string]bool{"me@example.net": true})
	if s.Method != "REQUEST" || s.UID != "u1" || s.Sequence != 1 || s.Title != "Weekly" {
		t.Fatalf("%+v", s)
	}
	// Outlook's Windows zone name read as Europe/Berlin (UTC+1 in January).
	if s.Start != "2027-01-15T09:00:00Z" || s.End != "2027-01-15T10:00:00Z" || s.TimeZone != "Europe/Berlin" || s.AllDay {
		t.Fatalf("times %q %q %q", s.Start, s.End, s.TimeZone)
	}
	if s.URL != "https://teams.microsoft.com/l/meetup-join/abc" {
		t.Fatalf("meeting link %q", s.URL)
	}
	if s.MyStatus != "NEEDS-ACTION" || s.IAmOrganizer || s.Organizer.Email != "olga@example.org" || len(s.Attendees) != 2 || !s.Attendees[0].IsMe {
		t.Fatalf("people %+v", s)
	}
	if s.RRule != "FREQ=WEEKLY;COUNT=4" || s.Status != "CONFIRMED" {
		t.Fatalf("%q %q", s.RRule, s.Status)
	}
}

func TestAnswerAndReply(t *testing.T) {
	in := parse(t, request)
	cp, ok := mergeRequest(in, nil)
	if !ok || cp.Props.Get(ical.PropMethod) != nil {
		t.Fatal("the stored copy keeps no METHOD")
	}
	as := setMyStatus(cp, in, map[string]bool{"me@example.net": true}, "ACCEPTED", "me@example.net", "Me")
	if as != "me@example.net" {
		t.Fatalf("answered as %q", as)
	}
	if s := summarize(cp, map[string]bool{"me@example.net": true}); s.MyStatus != "ACCEPTED" {
		t.Fatalf("copy %q", s.MyStatus)
	}
	r := buildReply(in, as, "Me", "ACCEPTED", time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC))
	raw, _ := pim.EncodeICS(r)
	text := string(raw)
	for _, want := range []string{"METHOD:REPLY", "UID:u1", "SEQUENCE:1", "PARTSTAT=ACCEPTED", "mailto:me@example.net", "ORGANIZER", "VTIMEZONE"} {
		if !strings.Contains(text, want) {
			t.Fatalf("reply lacks %s:\n%s", want, text)
		}
	}
	if strings.Contains(text, "bo@example.org") {
		t.Fatal("a reply names only the one who answers")
	}
	// Reached through a list: the person is added as an attendee.
	cp2, _ := mergeRequest(in, nil)
	as = setMyStatus(cp2, in, map[string]bool{"list@example.net": true}, "DECLINED", "list@example.net", "")
	if as != "list@example.net" || len(cp2.Children[1].Props[ical.PropAttendee]) != 3 {
		t.Fatalf("%q %d", as, len(cp2.Children[1].Props[ical.PropAttendee]))
	}
}

func TestOutdatedAndOccurrences(t *testing.T) {
	in := parse(t, request)
	newer := parse(t, strings.Replace(request, "SEQUENCE:1", "SEQUENCE:3", 1))
	if !outdated(in, newer) || outdated(newer, in) {
		t.Fatal("a copy with a higher SEQUENCE is newer")
	}
	if _, ok := mergeRequest(in, newer); ok {
		t.Fatal("an older invitation must not replace a newer copy")
	}
	// An update to one occurrence replaces only it, and takes it off the
	// series' exceptions.
	base := parse(t, strings.Replace(request, "RRULE:FREQ=WEEKLY;COUNT=4\r\n", "RRULE:FREQ=WEEKLY;COUNT=4\r\nEXDATE:20270122T090000Z\r\n", 1))
	occ := parse(t, "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//T//EN\r\nMETHOD:REQUEST\r\nBEGIN:VEVENT\r\nUID:u1\r\nDTSTAMP:20261120T090000Z\r\nSEQUENCE:2\r\n"+
		"RECURRENCE-ID:20270122T090000Z\r\nDTSTART:20270122T130000Z\r\nDTEND:20270122T140000Z\r\nSUMMARY:Weekly (moved)\r\n"+
		"ORGANIZER:mailto:olga@example.org\r\nATTENDEE;PARTSTAT=NEEDS-ACTION:mailto:me@example.net\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n")
	merged, ok := mergeRequest(occ, base)
	if !ok || len(vevents(merged)) != 2 {
		t.Fatalf("merged %d events", len(vevents(merged)))
	}
	if master(merged).Props.Get(ical.PropExceptionDates) != nil {
		t.Fatal("the occurrence sent again must not stay excluded")
	}
	// Cancelling that occurrence excludes it; cancelling the series ends it.
	cocc := parse(t, "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//T//EN\r\nMETHOD:CANCEL\r\nBEGIN:VEVENT\r\nUID:u1\r\nDTSTAMP:20261120T090000Z\r\nSEQUENCE:2\r\n"+
		"RECURRENCE-ID:20270129T090000Z\r\nSTATUS:CANCELLED\r\nORGANIZER:mailto:olga@example.org\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n")
	after := applyCancel(cocc, merged)
	if after == nil || !strings.Contains(master(after).Props.Get(ical.PropExceptionDates).Value, "20270129T090000Z") {
		t.Fatalf("occurrence cancel: %v", after)
	}
	whole := parse(t, strings.Replace(request, "METHOD:REQUEST", "METHOD:CANCEL", 1))
	if applyCancel(whole, merged) != nil {
		t.Fatal("cancelling the series deletes it")
	}
}

func TestApplyReply(t *testing.T) {
	org := parse(t, strings.Replace(request, "METHOD:REQUEST\r\n", "", 1))
	reply := parse(t, "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//T//EN\r\nMETHOD:REPLY\r\nBEGIN:VEVENT\r\nUID:u1\r\nDTSTAMP:20261120T090000Z\r\n"+
		"ORGANIZER:mailto:olga@example.org\r\nATTENDEE;PARTSTAT=TENTATIVE:mailto:BO@example.org\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n")
	after, changed := applyReply(reply, org)
	if !changed {
		t.Fatal("unchanged")
	}
	for _, a := range summarize(after, nil).Attendees {
		if a.Email == "bo@example.org" && a.Status != "TENTATIVE" {
			t.Fatalf("bo is %s", a.Status)
		}
	}
	// An answer from someone not invited changes nothing.
	stranger := parse(t, strings.Replace(strings.Replace(request, "METHOD:REQUEST", "METHOD:REPLY", 1), "mailto:bo@example.org", "mailto:zed@example.org", 1))
	for i := range stranger.Children[1].Props[ical.PropAttendee] {
		p := &stranger.Children[1].Props[ical.PropAttendee][i]
		if address(p) != "zed@example.org" {
			p.Value = "mailto:nobody@example.org"
		}
	}
	if _, changed := applyReply(stranger, org); changed {
		t.Fatal("an answer from someone not invited changes nothing")
	}
}

func TestNotifiable(t *testing.T) {
	roles := map[string]string{"in": "inbox", "j": "junk", "s": "sent"}
	own := map[string]bool{"me@example.net": true}
	mk := func(id string, box string, from string, kw ...string) jmap.Email {
		k := map[string]bool{}
		for _, x := range kw {
			k[x] = true
		}
		return jmap.Email{ID: id, MailboxIDs: map[string]bool{box: true}, Keywords: k, From: []jmap.Address{{Email: from}}}
	}
	got := notifiable([]jmap.Email{
		mk("1", "in", "ann@example.org"),
		mk("2", "in", "ann@example.org", "$seen"),
		mk("3", "j", "spam@example.org"),
		mk("4", "s", "me@example.net"),
		mk("5", "in", "ME@example.net"),
		mk("6", "folder", "bob@example.org"),
		mk("7", "in", "x@example.org", "$draft"),
	}, roles, own)
	var ids []string
	for _, n := range got {
		ids = append(ids, n.ID)
	}
	if strings.Join(ids, ",") != "1,6" {
		t.Fatalf("notified %v", ids)
	}
}

func TestSmallHelpers(t *testing.T) {
	r := roleIDs([]jmap.Mailbox{{ID: "a", Role: "inbox"}, {ID: "b", Name: "Snoozed"}, {ID: "c", Name: "snoozed", ParentID: "a"}, {ID: "d", Role: "scheduled"}, {ID: "e", Name: "Scheduled"}})
	if r["inbox"] != "a" || r["snoozed"] != "b" || r["scheduled"] != "d" {
		t.Fatalf("%v", r)
	}
	r = roleIDs([]jmap.Mailbox{{ID: "a", Role: "inbox"}, {ID: "b", Name: "Snoozed", ParentID: "a"}, {ID: "c", Name: "Scheduled", ParentID: "x"}})
	if _, ok := r["scheduled"]; ok || r["snoozed"] != "b" {
		t.Fatalf("under the Inbox: %v", r)
	}
	if u := safeURI("a b/é@x.ics"); u != "a_b__@x.ics" {
		t.Fatalf("%q", u)
	}
	if u := safeURI(strings.Repeat("x", 300)); len(u) != 28 {
		t.Fatalf("long uid: %q", u)
	}
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"email":"ann@gmail.com"}`))
	if e := emailFromIDToken("h." + claims + ".s"); e != "ann@gmail.com" {
		t.Fatalf("%q", e)
	}
	if e := emailFromIDToken("garbage"); e != "" {
		t.Fatalf("%q", e)
	}
	if n := cleanName("../../etc/passwd"); strings.Contains(n, "/") {
		t.Fatalf("%q", n)
	}
	if jobKey(7, jobSnooze, "e1") != "acct:7:snooze:e1" || !strings.HasPrefix(jobKey(7, jobSend, "x"), jobPrefix(7)) {
		t.Fatal("job keys")
	}
}

func TestBrowserSession(t *testing.T) {
	sess, err := jmap.ParseSession([]byte(`{"capabilities":{"urn:ietf:params:jmap:core":{}},"accounts":{"A":{"name":"x"}},` +
		`"primaryAccounts":{"urn:ietf:params:jmap:mail":"A"},"username":"x","apiUrl":"https://m/jmap","uploadUrl":"https://m/up",` +
		`"downloadUrl":"https://m/down","eventSourceUrl":"https://m/es","state":"1","extra":{"kept":true}}`))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := browserSession(sess, 42)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	_ = json.Unmarshal(raw, &doc)
	if doc["apiUrl"] != "/api/v1/mail/accounts/42/jmap" || doc["eventSourceUrl"] != "" || doc["extra"] == nil ||
		doc["downloadUrl"] != "/api/v1/mail/accounts/42/download/{accountId}/{blobId}?name={name}&type={type}" {
		t.Fatalf("%v", doc)
	}
}

func TestAutoconfig(t *testing.T) {
	doc := `<clientConfig version="1.1"><emailProvider id="x"><incomingServer type="pop3"><hostname>pop.x.org</hostname><port>995</port><socketType>SSL</socketType></incomingServer>` +
		`<incomingServer type="imap"><hostname>imap.x.org</hostname><port>993</port><socketType>SSL</socketType><username>%EMAILLOCALPART%</username></incomingServer>` +
		`<outgoingServer type="smtp"><hostname>smtp.x.org</hostname><port>587</port><socketType>STARTTLS</socketType><username>%EMAILADDRESS%</username></outgoingServer></emailProvider></clientConfig>`
	im, ok := parseAutoconfig(strings.NewReader(doc), "ann@x.org")
	if !ok || im.Host != "imap.x.org" || im.Port != 993 || im.Security != "tls" || im.Username != "ann" ||
		im.SMTPHost != "smtp.x.org" || im.SMTPSecurity != "starttls" || im.SMTPUsername != "ann@x.org" || im.Email != "ann@x.org" {
		t.Fatalf("%+v", im)
	}
	if _, ok := parseAutoconfig(strings.NewReader("<x/>"), "a@b.c"); ok {
		t.Fatal("no servers is no config")
	}
}
