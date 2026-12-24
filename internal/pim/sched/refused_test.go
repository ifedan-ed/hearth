package sched_test

import (
	"errors"
	"strings"
	"testing"

	"hearth/internal/mail"
	"hearth/internal/pim"
)

// A guest's address the mail server refuses for good is told to the
// organiser once for the event, from Hearth's mailer and from their own
// mailbox alike, with a link that opens the event.
func TestRefusedGuestIsToldOnce(t *testing.T) {
	no := mail.Refused{Err: errors.New("550 no such user")}
	for _, own := range []bool{false, true} {
		e := newEnv(t)
		ada := e.user("ada")
		if own {
			e.s.UseOwnMail(&fakeOwn{err: no})
			ada = e.mailbox(ada, "ada@mail.test")
		}
		e.mail.err = no
		cal := e.personal(ada)
		ev, err := e.p.CreateEvent(e.ctx, ada, cal, pim.Event{Title: "Planning", Start: "2026-12-14T09:00:00", End: "2026-12-14T10:00:00",
			TimeZone: "UTC", Attendees: []pim.Attendee{{Email: "carol@example.net"}}})
		if err != nil {
			t.Fatal(err)
		}
		deliver := func() []note {
			t.Helper()
			before := len(e.notes.list())
			if n := e.jobs.fail(t, "pim.imip"); n != 1 {
				t.Fatalf("%d mails", n)
			}
			// The bell keeps them: that is where "once" is read.
			got := e.notes.list()[before:]
			for _, n := range got {
				if _, err := e.pool.Exec(e.ctx, `INSERT INTO notifications (user_id, kind, subject, link) VALUES ($1, $2, $3, $4)`, n.user, n.kind, n.subject, n.link); err != nil {
					t.Fatal(err)
				}
			}
			return got
		}
		got := deliver()
		if len(got) != 1 || got[0].user != ada.ID || got[0].subject != "The email to carol@example.net could not be delivered" ||
			!strings.HasPrefix(got[0].link, "/calendar/day/2026-12-14?event=") {
			t.Fatalf("own mailbox %v: told %+v", own, got)
		}
		// Moved to another day: mailed again, refused again, not told again.
		obj, err := e.p.Object(e.ctx, ada, cal, ev.URI)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.put(ada, cal, ev.URI, strings.ReplaceAll(obj.Data, "20261214T", "20261215T")); err != nil {
			t.Fatal(err)
		}
		if got := deliver(); len(got) != 0 {
			t.Fatalf("own mailbox %v: told again %+v", own, got)
		}
	}
}
