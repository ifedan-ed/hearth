package appointments

import (
	"errors"
	"strconv"
	"testing"

	"hearth/internal/jobs"
	"hearth/internal/mail"
)

// A visitor's address the mail server refuses for good is told to the
// booking's owner once, in the bell and beside the booking, however many
// mails the booking gets. A server that is away tells them nothing.
func TestRefusedBookerIsToldOnce(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	p := e.page(ada, func(in *PageInput) { in.Rules.OwnerMailOff = true })
	b, token, err := e.book(p, "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	// deliver runs the waiting mails as the scheduler does when they fail
	// for good.
	deliver := func(answer error) {
		t.Helper()
		e.mail.err = answer
		waiting := e.jobs.take(kindMail)
		if len(waiting) == 0 {
			t.Fatal("no mail waits")
		}
		kind := e.jobs.kinds[kindMail]
		for _, q := range waiting {
			err := kind.Handler(e.ctx, q.payload)
			if err == nil {
				t.Fatal("sent")
			}
			kind.OnFail(e.ctx, q.payload, err)
		}
	}
	refused := func() bool {
		t.Helper()
		list, err := e.s.Bookings(e.ctx, ada)
		if err != nil || len(list) != 1 || list[0].ID != b.ID {
			t.Fatalf("bookings: %+v %v", list, err)
		}
		return list[0].MailRefused
	}
	notes := len(e.notes.got)
	deliver(errors.New("connection refused"))
	if len(e.notes.got) != notes || refused() {
		t.Fatalf("a server that is away was told as a refusal: %v", e.notes.got[notes:])
	}
	if _, err := e.s.Reschedule(e.ctx, token, lagos(t, "2026-11-30 10:00")); err != nil {
		t.Fatal(err)
	}
	notes = len(e.notes.got)
	no := mail.Refused{Err: errors.New("mail: rcpt: 550 no such user")}
	if !jobs.IsPermanent(no) {
		t.Fatal("a refusal is tried again")
	}
	deliver(no)
	if got := e.notes.got[notes:]; len(got) != 1 || got[0] != "The email to sam@hearth.test could not be delivered" {
		t.Fatalf("told %v", got)
	}
	if link := e.notes.links[notes]; link != "/appointments/bookings?booking="+strconv.FormatInt(b.ID, 10) || !refused() {
		t.Fatalf("link %s, kept %v", link, refused())
	}
	if _, err := e.s.Reschedule(e.ctx, token, lagos(t, "2026-11-30 11:00")); err != nil {
		t.Fatal(err)
	}
	notes = len(e.notes.got)
	deliver(no)
	if len(e.notes.got) != notes {
		t.Fatalf("told again: %v", e.notes.got[notes:])
	}
}
