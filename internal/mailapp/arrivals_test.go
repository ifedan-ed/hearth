package mailapp

import (
	"strings"
	"testing"

	"github.com/emersion/go-ical"

	"hearth/internal/jmap"
	"hearth/internal/pim"
)

// The rules arrivals.go acts by, without a mail server: which header's
// DMARC verdict counts, which part is the invitation, when an arrived
// version is newer, whose answer survives an update, what a sent
// message's recipients are.

// rfc5546Request is RFC 5546 4.2.1's REQUEST (A invites B, C and the
// room), with CRLF lines.
var rfc5546Request = strings.ReplaceAll(`BEGIN:VCALENDAR
PRODID:-//Example/ExampleCalendarClient//EN
METHOD:REQUEST
VERSION:2.0
BEGIN:VEVENT
ORGANIZER:mailto:a@example.com
ATTENDEE;ROLE=CHAIR;PARTSTAT=ACCEPTED:mailto:a@example.com
ATTENDEE;RSVP=TRUE;TYPE=INDIVIDUAL:mailto:b@example.com
ATTENDEE;RSVP=TRUE;TYPE=INDIVIDUAL:mailto:c@example.com
ATTENDEE;RSVP=TRUE;TYPE=INDIVIDUAL:mailto:d@example.com
ATTENDEE;RSVP=FALSE;TYPE=ROOM:conf_big@example.com
ATTENDEE;ROLE=NON-PARTICIPANT;RSVP=FALSE:mailto:e@example.com
DTSTAMP:19970611T190000Z
DTSTART:19970701T200000Z
DTEND:19970701T203000Z
SUMMARY:Phone Conference
UID:calsrv.example.com-873970198738777@example.com
SEQUENCE:0
STATUS:CONFIRMED
END:VEVENT
END:VCALENDAR
`, "\n", "\r\n")

func TestDMARCVerdictIsTheTopHeader(t *testing.T) {
	ours := "mx.hearth.test; dkim=none; spf=softfail smtp.mailfrom=example.com; dmarc=fail (p=none dis=none) header.from=example.com"
	forged := "mx.hearth.test; dmarc=pass header.from=example.com"
	if !dmarcFailed([]string{ours, forged}) {
		t.Error("a pass written lower down overruled the server's fail")
	}
	if dmarcFailed([]string{forged, ours}) || dmarcFailed(nil) || dmarcFailed([]string{"mx; spf=pass"}) {
		t.Error("no fail on top read as a fail")
	}
	if !dmarcFailed([]string{"mx;DMARC=Fail header.from=x"}) {
		t.Error("case")
	}
}

func TestCalendarPart(t *testing.T) {
	parts := []jmap.BodyPart{{BlobID: "pdf", Type: "application/pdf"}, {BlobID: "ics", Type: "application/ics"}, {BlobID: "cal", Type: "text/calendar; method=REQUEST"}}
	if got := calendarPart(parts); got != "cal" {
		t.Errorf("picked %q, want the text/calendar part", got)
	}
	if got := calendarPart(parts[:2]); got != "ics" {
		t.Errorf("picked %q, want the .ics file", got)
	}
	if got := calendarPart([]jmap.BodyPart{{BlobID: "big", Type: "text/calendar", Size: maxCalendarPart + 1}}); got != "" {
		t.Error("an oversized part was taken")
	}
}

func TestNewerAndKeepAnswer(t *testing.T) {
	cal := parse(t, rfc5546Request)
	if method(cal) != "REQUEST" || summarize(cal, nil).UID != "calsrv.example.com-873970198738777@example.com" {
		t.Fatal("the RFC example does not read")
	}
	if newer(cal, parse(t, rfc5546Request)) {
		t.Error("the same message is not newer")
	}
	// B answered in their copy; the organizer then sends SEQUENCE 0 with a
	// later DTSTAMP (a description change): newer, answer kept.
	mine := stored(parse(t, rfc5546Request))
	setMyStatus(mine, cal, map[string]bool{"b@example.com": true}, "ACCEPTED", "b@example.com", "B")
	later := parse(t, strings.Replace(rfc5546Request, "DTSTAMP:19970611T190000Z", "DTSTAMP:19970612T190000Z", 1))
	if !newer(later, mine) {
		t.Fatal("a later DTSTAMP at the same SEQUENCE is newer")
	}
	next, _ := mergeRequest(later, mine)
	keepAnswer(next, mine, "b@example.com")
	if got := statusOf(next, "b@example.com"); got != "ACCEPTED" {
		t.Errorf("answer after a change of wording: %q", got)
	}
	// The time moves (SEQUENCE 1): asked again.
	moved := parse(t, strings.NewReplacer("SEQUENCE:0", "SEQUENCE:1", "DTSTART:19970701T200000Z", "DTSTART:19970702T200000Z",
		"DTEND:19970701T203000Z", "DTEND:19970702T203000Z").Replace(rfc5546Request))
	if !newer(moved, mine) {
		t.Fatal("a higher SEQUENCE is newer")
	}
	next, _ = mergeRequest(moved, mine)
	keepAnswer(next, mine, "b@example.com")
	if got := statusOf(next, "b@example.com"); got == "ACCEPTED" {
		t.Error("an answer survived a change of time")
	}
	// An older version arriving late is not newer.
	if newer(cal, next) {
		t.Error("SEQUENCE 0 after 1 is newer")
	}
}

func statusOf(cal *ical.Calendar, who string) string {
	for _, e := range vevents(cal) {
		for i := range e.Props[ical.PropAttendee] {
			if address(&e.Props[ical.PropAttendee][i]) == who {
				return e.Props[ical.PropAttendee][i].Params.Get(ical.ParamParticipationStatus)
			}
		}
	}
	return ""
}

func TestSentRecipients(t *testing.T) {
	e := jmap.Email{
		To:  []jmap.Address{{Name: "Bo Ng", Email: "Bo@Example.org"}, {Email: "not an address"}},
		Cc:  []jmap.Address{{Name: "bo@example.org", Email: "bo@example.org"}, {Name: "carol@example.net", Email: "carol@example.net"}},
		Bcc: []jmap.Address{{Name: " Dee ", Email: "dee@example.com"}},
	}
	got := sentRecipients(e)
	want := []Recipient{{"bo@example.org", "Bo Ng"}, {"carol@example.net", ""}, {"dee@example.com", "Dee"}}
	if len(got) != len(want) {
		t.Fatalf("%v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d: %v, want %v", i, got[i], want[i])
		}
	}
	var many jmap.Email
	for i := 0; i < 150; i++ {
		many.To = append(many.To, jmap.Address{Email: strings.Repeat("x", i%7+1) + string(rune('a'+i%26)) + "@example.org"})
	}
	if n := len(sentRecipients(many)); n > maxSentRecipients {
		t.Errorf("%d kept of one message", n)
	}
}

func TestMineIn(t *testing.T) {
	cal := parse(t, rfc5546Request)
	owner := pim.User{Email: "someone@else.org", Mailbox: "C@example.com"}
	if got := mineIn(cal, owner, MailAccount{Username: "other@example.org"}); got != "c@example.com" {
		t.Errorf("mine %q", got)
	}
	if got := mineIn(cal, pim.User{Email: "x@y.z"}, MailAccount{Username: "d@example.com"}); got != "d@example.com" {
		t.Errorf("by the mailbox it reached: %q", got)
	}
	if got := mineIn(cal, pim.User{Email: "x@y.z"}, MailAccount{Username: "list@example.com"}); got != "" {
		t.Errorf("through a list: %q", got)
	}
}
