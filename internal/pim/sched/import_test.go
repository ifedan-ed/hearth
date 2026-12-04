package sched_test

import (
	"strings"
	"testing"
	"time"
)

// An .ics file a person imports into their calendar (the web calendar's
// Import, pim.OriginImport) sends no scheduling message: a meeting they
// organize invites nobody, here or elsewhere, one they were invited to
// answers nobody, and importing the file again (which replaces each
// event) is as quiet. Reminders still ahead are planned as for any event.
func TestImportedEventsAreSilent(t *testing.T) {
	e := newEnv(t)
	ada, bob := e.user("ada"), e.user("bob")
	cal := e.personal(ada)
	future := time.Now().Add(72 * time.Hour).UTC().Format("20060102T150405Z")
	body := func(s string) string {
		s = strings.TrimSuffix(strings.TrimPrefix(s, "BEGIN:VCALENDAR\nVERSION:2.0\nPRODID:-//t//EN\n"), "END:VCALENDAR\n")
		return s
	}
	organized := strings.Replace(event(future, "Planning", "bob@example.org", "carol@example.net"),
		"END:VEVENT", "BEGIN:VALARM\nACTION:DISPLAY\nDESCRIPTION:x\nTRIGGER:-PT15M\nEND:VALARM\nEND:VEVENT", 1)
	invited := "BEGIN:VEVENT\nUID:theirs-1\nDTSTAMP:20261101T000000Z\nDTSTART:" + future +
		"\nDURATION:PT1H\nSUMMARY:Their meeting\nORGANIZER:mailto:dave@example.net\n" +
		"ATTENDEE;PARTSTAT=ACCEPTED:mailto:ada@example.org\nATTENDEE;PARTSTAT=NEEDS-ACTION:mailto:dave@example.net\nEND:VEVENT\n"
	file := "BEGIN:VCALENDAR\nVERSION:2.0\nPRODID:-//t//EN\n" + body(organized) + invited + "END:VCALENDAR\n"
	file = strings.ReplaceAll(file, "\n", "\r\n")

	for round, want := range []int{2, 0} {
		res, err := e.p.ImportICS(e.ctx, ada, cal, []byte(file))
		if err != nil || len(res.Errors) != 0 || res.Created != want || res.Created+res.Updated != 2 {
			t.Fatalf("import %d: %+v %v", round+1, res, err)
		}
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
	if c, _ := e.p.CopiesOf(e.ctx, bob.ID, "meet-1"); len(c) != 0 {
		t.Errorf("bob got a copy of the imported meeting")
	}
	if n := e.notes.list(); len(n) != 0 {
		t.Errorf("notifications %+v", n)
	}
	var alarms int
	e.jobs.mu.Lock()
	for _, q := range e.jobs.queue {
		if q.kind == "pim.alarm" {
			alarms++
		}
	}
	e.jobs.mu.Unlock()
	if alarms == 0 {
		t.Error("the imported meeting's reminder was not planned")
	}
}
