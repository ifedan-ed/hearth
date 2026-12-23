package appointments

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"hearth/internal/jobs"
	"hearth/internal/mail"
	"hearth/internal/pim"
	"hearth/internal/talk"
)

// A booking remains current when the organiser closes its invitation
// before SMTP delivery. Keep its original public scheduling details.
func TestQueuedBookingMailAfterMeetingEnd(t *testing.T) {
	for _, kind := range []string{"confirmation", "move", "legacy plain"} {
		t.Run(kind, func(t *testing.T) {
			e := newEnv(t)
			day := bookingMonday(e)
			owner := e.user("mina", "Africa/Lagos")
			m := talk.New(talk.Deps{Pool: e.s.pool, Origin: "https://hearth.test", LiveKit: &talk.LiveKit{}})
			e.s.SetMeetings(m)
			p := e.page(owner, func(in *PageInput) { in.Rules.Link, in.Rules.TalkMeeting = "", true })
			b, token, err := e.book(p, day+" 09:00", "Sam")
			if err != nil {
				t.Fatal(err)
			}
			if kind == "move" {
				e.jobs.take(kindMail)
				if _, err := e.s.Reschedule(e.ctx, token, lagos(t, day+" 10:00")); err != nil {
					t.Fatal(err)
				}
			}
			row, err := e.s.q.ApptBookingByID(e.ctx, b.ID)
			if err != nil || row.Meeting == nil {
				t.Fatal("expected a stored invitation", err)
			}
			if kind == "legacy plain" {
				e.jobs.take(kindMail)
				owner.Email = ""
				e.s.mailBooker(e.ctx, offer{owner: owner, rules: p.Rules}, row, token, mailBooked, 0)
			}
			jobs := e.jobs.take(kindMail)
			var q queuedMail
			if len(jobs) != 1 || json.Unmarshal(jobs[0].payload, &q) != nil || q.Booking == nil {
				t.Fatal("expected one queued booking letter")
			}
			attachment := func(msg *mail.Message) *[]byte {
				for i := range msg.Attachments {
					if msg.Attachments[i].Name == "booking.ics" {
						return &msg.Attachments[i].Data
					}
				}
				return &msg.Calendar
			}
			original := attachment(&q.Message)
			if !strings.Contains(strings.ReplaceAll(string(*original), "\r\n ", ""), "https://hearth.test"+pim.BookingMeetingPath(row)) {
				t.Fatal("fixture did not contain a live link")
			}
			sequence := "0"
			if kind == "move" {
				// The organiser's iCalendar sequence can exceed the
				// reservation revision. Never infer it from that revision.
				sequence = "19"
				*original = []byte(strings.Replace(string(*original), "SEQUENCE:1\r\n", "SEQUENCE:19\r\n", 1))
			}
			if kind == "legacy plain" {
				q.Booking.Revision = nil
			}
			q.Message.Text += "Join by phone: old pin"
			q.Message.HTML += "Join by phone: old pin"
			*original = []byte(strings.Replace(string(*original), "DESCRIPTION:", "DESCRIPTION:old pin ", 1))
			payload, err := json.Marshal(q)
			if err != nil {
				t.Fatal(err)
			}
			if err := m.EndMeetingOf(e.ctx, owner.ID, *row.Meeting); err != nil {
				t.Fatal(err)
			}
			if err := e.s.sendQueued(e.ctx, payload); err != nil {
				t.Fatal(err)
			}
			out := e.mail.take()
			if len(out) != 1 || len(e.jobs.take(kindMail)) != 0 {
				t.Fatal("expected exactly one delivery without requeue")
			}
			msg := out[0]
			body := strings.ReplaceAll(string(*attachment(&msg)), "\r\n ", "")
			if msg.Subject != q.Message.Subject || msg.ReplyTo != owner.Email || msg.Method != q.Message.Method ||
				!strings.Contains(body, "UID:"+row.EventUid) || !strings.Contains(body, "SEQUENCE:"+sequence+"\r\n") {
				t.Fatal("changed the original letter, reply address, UID or sequence")
			}
			if kind == "legacy plain" {
				if msg.Method != "" || len(msg.Calendar) != 0 || strings.Contains(body, "ORGANIZER") {
					t.Fatal("plain attachment became an invitation")
				}
			} else if msg.Method != "REQUEST" || !strings.Contains(body, "METHOD:REQUEST") ||
				!strings.Contains(body, "ORGANIZER;CN=Mina:mailto:"+owner.Email) || !strings.Contains(body, "mailto:"+b.Email) {
				t.Fatal("missing original organiser or visitor")
			}
			for _, text := range []string{msg.Text, msg.HTML, body} {
				if !strings.Contains(text, "The video invitation is closed") || !strings.Contains(text, "Room 4") ||
					!strings.Contains(text, "/p/booking/"+token) || strings.Contains(text, *row.Meeting) ||
					strings.Contains(text, "The plan") || strings.Contains(text, "old pin") {
					t.Error("closed delivery lost the place or exposed stale details")
				}
			}
		})
	}
}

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

func TestQueuedBookingMailBackToOriginalTime(t *testing.T) {
	e := newEnv(t)
	p := e.page(e.user("ada", "Africa/Lagos"), nil)
	b, token, err := e.book(p, "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	e.jobs.run(t, kindReminder)
	if _, err := e.s.Reschedule(e.ctx, token, lagos(t, "2026-11-30 10:00")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Reschedule(e.ctx, token, b.Start); err != nil {
		t.Fatal(err)
	}
	e.jobs.run(t, kindMail)
	sent := e.mail.take()
	if len(sent) != 1 || !strings.Contains(string(sent[0].Calendar), "SEQUENCE:2") {
		t.Fatal("only the latest revision should be sent when the original slot is chosen again")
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
	// The start still matches. Only the visitor-safe update may be sent.
	longer := strings.Replace(o.Data, "20261130T093000", "20261130T100000", 1)
	if _, _, err := e.p.PutObject(e.ctx, ada, c, b.EventURI, []byte(longer), pim.Put{IfMatch: o.ETag, Origin: "web"}); err != nil {
		t.Fatal(err)
	}
	if n := e.jobs.run(t, kindMail); n != 3 {
		t.Fatalf("got %d mail jobs", n)
	}
	sent := e.mail.take()
	if len(sent) != 1 || sent[0].Method != "REQUEST" || !strings.Contains(sent[0].Text, "13:30 to 14:30") {
		t.Fatal("expected only the visitor's invitation with the new end time")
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
