package sched_test

import (
	"strings"
	"testing"
	"time"

	"hearth/internal/audit"
)

// A guest account has no calendar: a guest is invited by mail, like
// anybody elsewhere.
func TestGuestIsInvitedByMail(t *testing.T) {
	e := newEnv(t)
	ada, guest := e.user("ada"), e.user("gast")
	if _, err := e.pool.Exec(e.ctx, `UPDATE users SET kind = 'guest' WHERE id = $1`, guest.ID); err != nil {
		t.Fatal(err)
	}
	cal := e.personal(ada)
	if err := e.put(ada, cal, "m.ics", event("20991201T090000Z", "Planning", "gast@example.org")); err != nil {
		t.Fatal(err)
	}
	if s := attendee(e.get(ada, cal, "m.ics"), "gast@example.org").Params.Get("SCHEDULE-STATUS"); s != "1.1" {
		t.Errorf("the guest's status is %q", s)
	}
	e.jobs.run(t, "pim.imip")
	if sent := e.mail.take(); len(sent) != 1 || sent[0].To != "gast@example.org" || !strings.Contains(sent[0].Text, "/p/answer/") {
		t.Errorf("mail %+v", sent)
	}
	if copies, err := e.p.CopiesOf(e.ctx, guest.ID, "meet-1"); err != nil || len(copies) != 0 {
		t.Errorf("a copy in the guest's calendar: %+v %v", copies, err)
	}
}

// A disabled account is mailed no reminders.
func TestNoReminderMailToADisabledAccount(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada")
	cal := e.personal(ada)
	mails := func(uid string) int {
		t.Helper()
		start := time.Now().UTC().Truncate(time.Second).Add(time.Second)
		if err := e.put(ada, cal, uid+".ics", "BEGIN:VCALENDAR\nVERSION:2.0\nPRODID:-//t//EN\nBEGIN:VEVENT\nUID:"+uid+"\nDTSTAMP:20260101T000000Z\nDTSTART:"+
			start.Format("20060102T150405Z")+"\nDURATION:PT1H\nSUMMARY:Call\nBEGIN:VALARM\nACTION:EMAIL\nTRIGGER:PT0S\nEND:VALARM\nEND:VEVENT\nEND:VCALENDAR\n"); err != nil {
			t.Fatal(err)
		}
		if n := e.jobs.run(t, "pim.alarm"); n != 1 {
			t.Fatalf("%d reminders planned", n)
		}
		return len(e.jobs.take("pim.imip"))
	}
	if n := mails("before"); n != 1 {
		t.Fatalf("%d mails to an account in use", n)
	}
	if err := e.us.SetDisabled(e.ctx, audit.Actor{}, ada.ID, true); err != nil {
		t.Fatal(err)
	}
	if n := mails("after"); n != 0 {
		t.Fatalf("%d mails to a disabled account", n)
	}
}
