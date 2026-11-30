package sched_test

import (
	"strings"
	"testing"
	"time"

	"hearth/internal/pim"
)

// A copy brought over from Nextcloud (pim.OriginMigration) is stored as it
// came and sends nothing: no invitation to anyone, here or elsewhere, no
// answer to an organizer, no notification, and no reminder for what is
// already past. A reminder still ahead is planned, as for any event.
func TestMigratedEventsAreSilent(t *testing.T) {
	e := newEnv(t)
	ada, bob := e.user("ada"), e.user("bob")
	cal := e.personal(ada)
	crlf := func(s string) []byte {
		return []byte(strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\n", "\r\n"))
	}
	future := time.Now().Add(72 * time.Hour).UTC().Format("20060102T150405Z")
	items := map[string][]byte{
		// Ada organizes, with a colleague here and someone elsewhere, long ago.
		"past.ics": crlf(strings.Replace(event("20240301T090000Z", "Old planning", "bob@example.org", "carol@example.net"),
			"END:VEVENT", "BEGIN:VALARM\nACTION:DISPLAY\nDESCRIPTION:x\nTRIGGER:-PT15M\nEND:VALARM\nEND:VEVENT", 1)),
		// Ada organizes, ahead: still no invitations, but her reminder is planned.
		"ahead.ics": crlf(strings.NewReplacer("UID:meet-1", "UID:meet-2", "END:VEVENT",
			"BEGIN:VALARM\nACTION:DISPLAY\nDESCRIPTION:x\nTRIGGER:-PT15M\nEND:VALARM\nEND:VEVENT").Replace(
			event(future, "Next planning", "bob@example.org", "carol@example.net"))),
		// Ada was invited by someone elsewhere and accepted: no answer goes back.
		"invited.ics": crlf("BEGIN:VCALENDAR\nVERSION:2.0\nPRODID:-//t//EN\nBEGIN:VEVENT\nUID:theirs-1\nDTSTAMP:20240101T000000Z\n" +
			"DTSTART:20240401T090000Z\nDURATION:PT1H\nSUMMARY:Their meeting\nORGANIZER:mailto:dave@example.net\n" +
			"ATTENDEE;PARTSTAT=ACCEPTED:mailto:ada@example.org\nATTENDEE;PARTSTAT=NEEDS-ACTION:mailto:dave@example.net\nEND:VEVENT\nEND:VCALENDAR\n"),
	}
	for uri, data := range items {
		o, created, err := e.p.PutObject(e.ctx, ada, cal, uri, data, pim.Put{IfNoneMatch: true, Origin: pim.OriginMigration})
		if err != nil || !created {
			t.Fatalf("%s: %v %v", uri, created, err)
		}
		if o.Data != string(data) {
			t.Errorf("%s was changed on the way in:\n%s", uri, o.Data)
		}
	}
	// Changing a copy (a second import run) is silent too.
	changed := []byte(strings.Replace(string(items["ahead.ics"]), "Next planning", "Next planning, moved", 1))
	if _, _, err := e.p.PutObject(e.ctx, ada, cal, "ahead.ics", changed, pim.Put{Origin: pim.OriginMigration}); err != nil {
		t.Fatal(err)
	}
	if n := e.jobs.run(t, "pim.imip"); n != 0 {
		t.Errorf("%d calendar mails queued", n)
	}
	if sent := e.mail.take(); len(sent) != 0 {
		t.Errorf("mail sent: %+v", sent)
	}
	if in, _ := e.p.Inbox(e.ctx, bob); len(in) != 0 {
		t.Errorf("bob's inbox %+v", in)
	}
	for _, uid := range []string{"meet-1", "meet-2"} {
		if c, _ := e.p.CopiesOf(e.ctx, bob.ID, uid); len(c) != 0 {
			t.Errorf("bob got a copy of %s", uid)
		}
	}
	if n := e.notes.list(); len(n) != 0 {
		t.Errorf("notifications %+v", n)
	}
	// One reminder, for the event ahead; none for the past ones.
	var alarms int
	e.jobs.mu.Lock()
	for _, q := range e.jobs.queue {
		if q.kind == "pim.alarm" {
			alarms++
			if q.at.Before(time.Now()) {
				t.Errorf("a reminder planned in the past: %v", q.at)
			}
		}
	}
	e.jobs.mu.Unlock()
	if alarms != 1 {
		t.Errorf("%d reminders planned, want 1", alarms)
	}
}
