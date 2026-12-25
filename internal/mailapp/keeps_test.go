package mailapp

import (
	"strings"
	"testing"

	"hearth/internal/jmap"
	"hearth/internal/pim"
)

// ics is an event's object: its organizer, a guest list and a method.
func ics(method, organizer string, guests ...string) string {
	l := []string{"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//t//EN"}
	if method != "" {
		l = append(l, "METHOD:"+method)
	}
	l = append(l, "BEGIN:VEVENT", "UID:u1@example.org", "DTSTAMP:20261225T080000Z", "DTSTART:20270104T090000Z", "SEQUENCE:0", "SUMMARY:Board", "ORGANIZER:mailto:"+organizer)
	for _, g := range guests {
		l = append(l, "ATTENDEE:mailto:"+g)
	}
	return strings.Join(append(l, "END:VEVENT", "END:VCALENDAR", ""), "\r\n")
}

// TestOnlyTheOrganizersMailChangesAnEvent: a cancellation or a new version
// that arrives by mail is taken from the event's organizer (or a calendar
// service writing for them), never from another guest, who knows the UID.
func TestOnlyTheOrganizersMailChangesAnEvent(t *testing.T) {
	const boss, ann, eve = "boss@example.org", "ann@example.org", "eve@example.net"
	held, err := pim.ParseICS([]byte(ics("", boss, ann, eve)))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, organizer, sender string
		want                    bool
	}{
		{"the organizer", boss, boss, true},
		{"a calendar service for the organizer", boss, "calendar-notification@google.com", true},
		{"a guest naming the organizer", boss, eve, false},
		{"a guest naming herself", eve, eve, false},
		{"a stranger naming himself", "mallory@example.com", "mallory@example.com", false},
	} {
		msg, err := pim.ParseICS([]byte(ics("CANCEL", c.organizer, ann)))
		if err != nil {
			t.Fatal(err)
		}
		if got := fromOrganizer(msg, held, c.sender); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

// TestStaleConn: a connection is opened again when the sign-in it was
// opened with is no longer the account's; an OAuth grant renews itself.
func TestStaleConn(t *testing.T) {
	was := MailAccount{Username: "ann@example.org", Auth: AuthPassword, sealed: []byte("one")}
	now := was
	if staleConn(was, now) {
		t.Error("the same sign-in connects again")
	}
	now.sealed = []byte("two")
	if !staleConn(was, now) {
		t.Error("the old password is used on")
	}
	was.Auth, now.Auth = AuthOAuth, AuthOAuth
	if staleConn(was, now) {
		t.Error("each renewed token connects again")
	}
	now.Username = "anna@example.org"
	if !staleConn(was, now) {
		t.Error("the old address is used on")
	}
}

// TestLastingRefusal: a scheduled message no try can send is told at once;
// a limit that passes is waited out.
func TestLastingRefusal(t *testing.T) {
	for typ, want := range map[string]bool{"noRecipients": true, "invalidRecipients": true, "tooLarge": true, "forbiddenFrom": true,
		"overQuota": false, "rateLimit": false, "forbiddenToSend": false, "serverFail": false, "": false} {
		if got := lastingRefusal(jmap.SetError{Type: typ}); got != want {
			t.Errorf("%q: %v", typ, got)
		}
	}
}
