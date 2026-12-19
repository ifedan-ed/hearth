package appointments

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"hearth/internal/jobs"
	"hearth/internal/pim"
)

// The reminder has already become a letter and the first confirmation
// is still waiting for delivery. Only the last move should reach Sam.
func TestQueuedBookingMailAfterMoves(t *testing.T) {
	e := newEnv(t)
	p := e.page(e.user("ada", "Africa/Lagos"), nil)
	_, token, err := e.book(p, "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	e.now = lagos(t, "2026-11-30 08:00")
	if n := e.jobs.run(t, kindReminder); n != 1 {
		t.Fatalf("got %d reminder jobs", n)
	}
	for _, next := range []string{"2026-11-30 10:00", "2026-11-30 11:00"} {
		if _, err := e.s.Reschedule(e.ctx, token, lagos(t, next)); err != nil {
			t.Fatal(err)
		}
	}
	if n := e.jobs.run(t, kindMail); n != 4 {
		t.Fatalf("got %d mail jobs", n)
	}
	sent := e.mail.take()
	if len(sent) != 1 || !strings.HasPrefix(sent[0].Subject, "Moved:") || sent[0].Method != "REQUEST" ||
		!strings.Contains(string(sent[0].Calendar), "SEQUENCE:2") || !strings.Contains(sent[0].Text, "15:30 to 16:00") {
		t.Fatal("expected only the invitation for the latest time")
	}
}

func TestQueuedBookingMailAfterCancellation(t *testing.T) {
	for _, who := range []string{"owner", "booker"} {
		t.Run(who, func(t *testing.T) {
			e := newEnv(t)
			ada := e.user("ada", "Africa/Lagos")
			p := e.page(ada, nil)
			b, token, err := e.book(p, "2026-11-30 09:00", "Sam")
			if err != nil {
				t.Fatal(err)
			}
			e.jobs.run(t, kindReminder)
			if who == "owner" {
				_, err = e.s.CancelOwn(e.ctx, ada, b.ID)
			} else {
				_, err = e.s.CancelByToken(e.ctx, token)
			}
			if err != nil {
				t.Fatal(err)
			}
			if n := e.jobs.run(t, kindMail); n != 3 {
				t.Fatalf("got %d mail jobs", n)
			}
			sent := e.mail.take()
			if len(sent) != 1 || sent[0].Method != "CANCEL" || strings.Contains(sent[0].Text, token) {
				t.Fatal("expected only the cancellation without the booking link")
			}
		})
	}
}

func TestQueuedBookingMailAfterCalendarEdit(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	p := e.page(ada, nil)
	b, _, err := e.book(p, "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	e.jobs.run(t, kindReminder)
	c := e.calendar(ada)
	o, err := e.p.Object(e.ctx, ada, c, b.EventURI)
	if err != nil {
		t.Fatal(err)
	}
	// Calendar handles its own update. The original start still matches.
	longer := strings.Replace(o.Data, "20261130T093000", "20261130T100000", 1)
	if _, _, err := e.p.PutObject(e.ctx, ada, c, b.EventURI, []byte(longer), pim.Put{IfMatch: o.ETag, Origin: "web"}); err != nil {
		t.Fatal(err)
	}
	if n := e.jobs.run(t, kindMail); n != 2 || len(e.mail.take()) != 0 {
		t.Fatal("delivered a letter with the old end time")
	}
}

func TestQueuedBookingMailRetry(t *testing.T) {
	e := newEnv(t)
	p := e.page(e.user("ada", "Africa/Lagos"), nil)
	_, token, err := e.book(p, "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	waiting := e.jobs.take(kindMail)
	if len(waiting) != 1 {
		t.Fatal("expected a confirmation")
	}
	raw := waiting[0].payload
	ctx, cancel := context.WithCancel(e.ctx)
	cancel()
	if err := e.s.sendQueued(ctx, raw); err == nil || jobs.IsPermanent(err) {
		t.Fatalf("interrupted booking lookup must be retryable, got %v", err)
	}
	if _, err := e.s.CancelByToken(e.ctx, token); err != nil {
		t.Fatal(err)
	}
	if err := e.s.sendQueued(e.ctx, raw); err != nil || len(e.mail.take()) != 0 {
		t.Fatal("the retry should finish silently after a cancellation", err)
	}
}

func TestQueuedBookingMailExpiry(t *testing.T) {
	e := newEnv(t)
	p := e.page(e.user("ada", "Africa/Lagos"), nil)
	// The first booking has ended. The second just started and only its
	// invitation is still useful.
	for _, at := range []string{"2026-11-30 09:00", "2026-11-30 09:30"} {
		if _, _, err := e.book(p, at, "Sam"); err != nil {
			t.Fatal(err)
		}
	}
	e.jobs.run(t, kindReminder)
	e.now = lagos(t, "2026-11-30 09:30")
	if n := e.jobs.run(t, kindMail); n != 4 {
		t.Fatalf("got %d mail jobs", n)
	}
	sent := e.mail.take()
	if len(sent) != 1 || sent[0].Method != "REQUEST" || !strings.Contains(sent[0].Text, "14:00 to 14:30") {
		t.Fatal("expected only the invitation for the appointment in progress")
	}
}

func TestQueuedBookingMailIdentity(t *testing.T) {
	e := newEnv(t)
	p := e.page(e.user("ada", "Africa/Lagos"), nil)
	b, _, err := e.book(p, "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	waiting := e.jobs.take(kindMail)
	if len(waiting) != 1 {
		t.Fatal("expected a confirmation")
	}
	var q queuedMail
	if err := json.Unmarshal(waiting[0].payload, &q); err != nil || q.Booking == nil {
		t.Fatal("missing booking in queued mail", err)
	}
	check := func(id int64, recipient string) {
		t.Helper()
		q.Booking.ID, q.Message.To = id, recipient
		raw, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.s.sendQueued(e.ctx, raw); err != nil || len(e.mail.take()) != 0 {
			t.Fatal("delivered or retried a message with no matching booking", err)
		}
	}
	check(-1, b.Email)
	check(b.ID, "someone-else@hearth.test")
}

func TestQueuedMailLegacy(t *testing.T) {
	m := &fakeMail{}
	s := Service{mailer: m}
	old := json.RawMessage(`{"message":{"To":"sam@hearth.test","Subject":"Invitation","Method":"REQUEST"}}`)
	if err := s.sendQueued(context.Background(), old); err != nil {
		t.Fatal(err)
	}
	if sent := m.take(); len(sent) != 1 || sent[0].To != "sam@hearth.test" || sent[0].Subject != "Invitation" {
		t.Fatal("lost mail queued before the upgrade")
	}
}
