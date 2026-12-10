package caldav_test

// How many mails Hearth sends when a client copies answered invitations
// into a calendar, counted end to end: real app passwords of both kinds
// over HTTP, mail switched on, and every mail the scheduler queues
// counted (internal/pim/sched queues each one as a "pim.imip" job; the
// job only delivers it).

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"hearth/internal/auth"
	"hearth/internal/config"
)

// answeredCopy is an attendee's copy of an outside organizer's meeting as
// a client files it: already answered, no METHOD, no SCHEDULE-AGENT.
func answeredCopy(uid, start, partstat, extra string) string {
	return strings.ReplaceAll("BEGIN:VCALENDAR\nVERSION:2.0\nPRODID:-//t//EN\nBEGIN:VEVENT\nUID:"+uid+"\nDTSTAMP:20261101T000000Z\n"+
		"DTSTART:"+start+"\nDURATION:PT1H\nSUMMARY:Their meeting\n"+extra+"ORGANIZER:mailto:zoe@elsewhere.net\n"+
		"ATTENDEE;PARTSTAT="+partstat+":mailto:ada@example.org\nEND:VEVENT\nEND:VCALENDAR\n", "\n", "\r\n")
}

// queuedMails counts the calendar mails Hearth has queued so far.
func queuedMails(t *testing.T, e *env) int {
	t.Helper()
	var n int
	if err := e.app.Pool.QueryRow(context.Background(), `SELECT count(*) FROM jobs WHERE kind = 'pim.imip'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Past meetings copied in through CalDAV mail nobody, whichever kind of
// app password the client signed in with; so do a cancelled meeting and
// an assigned to-do. A meeting still to come, filed answered, mails its
// organizer once from a Mail-scope sign-in (the phone answered it from
// the invitation mail) and not at all from an ordinary one (main's
// behaviour: a calendar copied in says nothing).
func TestCopiedAnswersMailCount(t *testing.T) {
	e := newEnv(t, func(c *config.Config) {
		// Mail on, pointing nowhere: the count is of what is queued.
		c.Mail = config.Mail{Host: "127.0.0.1", Port: 9, TLS: "none", From: "hearth@example.org"}
	})
	ordinary := e.user("ada", "Ada")
	_, secret, err := e.app.Auth.CreateAppPassword(context.Background(), ordinary.id, "phone", auth.ScopeMail)
	if err != nil {
		t.Fatal(err)
	}
	mailScope := who{name: ordinary.name, secret: secret, id: ordinary.id}
	put := func(w who, name, text string) {
		t.Helper()
		must(t, e.do(w, "PUT", "/remote.php/dav/calendars/ada/personal/"+name, text, "Content-Type", "text/calendar; charset=utf-8", "If-None-Match", "*"), 201)
	}
	for _, c := range []struct {
		kind string
		w    who
	}{{"ordinary", ordinary}, {"mail", mailScope}} {
		before := queuedMails(t, e)
		n := 0
		for _, ps := range []string{"ACCEPTED", "TENTATIVE", "DECLINED"} {
			for _, start := range []string{"20200110T090000Z", "20251201T090000Z", "20230615T140000Z"} {
				n++
				put(c.w, fmt.Sprintf("%s-past-%d.ics", c.kind, n), answeredCopy(fmt.Sprintf("%s-past-%d", c.kind, n), start, ps, ""))
			}
		}
		put(c.w, c.kind+"-cancelled.ics", answeredCopy(c.kind+"-cancelled", "20991210T090000Z", "ACCEPTED", "STATUS:CANCELLED\n"))
		todo := strings.NewReplacer("BEGIN:VEVENT", "BEGIN:VTODO", "END:VEVENT", "END:VTODO", "DTSTART:20991210T090000Z\r\nDURATION:PT1H\r\n", "DUE:20991210T090000Z\r\n").
			Replace(answeredCopy(c.kind+"-todo", "20991210T090000Z", "ACCEPTED", ""))
		put(c.w, c.kind+"-todo.ics", todo)
		got := queuedMails(t, e) - before
		t.Logf("%s app password: %d past answered meetings, a cancelled meeting and a to-do copied in: %d mails", c.kind, n, got)
		if got != 0 {
			t.Errorf("%s app password: %d mails for copies of the past, want 0", c.kind, got)
		}
	}

	before := queuedMails(t, e)
	put(ordinary, "ordinary-future.ics", answeredCopy("ordinary-future", "20991210T090000Z", "ACCEPTED", ""))
	got := queuedMails(t, e) - before
	t.Logf("ordinary app password: one answered meeting still to come: %d mails", got)
	if got != 0 {
		t.Errorf("ordinary app password, a meeting to come: %d mails, want 0 (as on main)", got)
	}
	before = queuedMails(t, e)
	put(mailScope, "mail-future.ics", answeredCopy("mail-future", "20991210T090000Z", "ACCEPTED", ""))
	got = queuedMails(t, e) - before
	t.Logf("Mail-scope app password: one answered meeting still to come: %d mails", got)
	if got != 1 {
		t.Errorf("Mail-scope app password, a meeting to come: %d mails, want exactly 1", got)
	}
}
