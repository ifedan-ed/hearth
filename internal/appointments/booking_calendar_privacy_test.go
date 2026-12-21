package appointments

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/pim"
	"hearth/internal/talk"
)

// Calendar edits reach the booking holder, but the organiser's notes,
// form answers and number belong only on the organiser's copy. Hold the
// first letter across the edit to exercise both mail queues.
func TestBookingCalendarPrivateAnswers(t *testing.T) {
	for _, action := range []string{"move", "delete", "move then cancel"} {
		t.Run(action, func(t *testing.T) {
			e := newEnv(t)
			owner := e.user("mina", "Africa/Lagos")
			p := e.page(owner, func(in *PageInput) {
				in.Rules.Location, in.Rules.Link, in.Rules.Callback = "", "", true
			})
			const private = "PrivateAnswer19"
			const phone = "+1 202 555 0142"
			const who = "visitor@hearth.test"
			b, token, err := e.s.Book(e.ctx, p.Slug, BookInput{
				Start: lagos(t, "2026-11-30 09:00"), Minutes: 30, Name: "Sam", Email: who,
				Zone: "Africa/Lagos", Answers: []string{private}, Phone: phone,
			})
			if err != nil {
				t.Fatal(err)
			}
			cal := e.calendar(owner)
			obj, err := e.p.Object(e.ctx, owner, cal, b.EventURI)
			if err != nil || !strings.Contains(obj.Data, phone) || !strings.Contains(obj.Data, private) {
				t.Fatal("the organiser needs the phone and answer", err)
			}
			write := pim.Put{IfMatch: obj.ETag, Origin: "web"}
			want := "CANCEL"
			if action == "delete" {
				if err := e.p.DeleteObject(e.ctx, owner, cal, obj.URI, write); err != nil {
					t.Fatal(err)
				}
			} else {
				moved := strings.NewReplacer("20261130T090000", "20261201T100000", "20261130T093000", "20261201T103000").Replace(obj.Data)
				if _, _, err := e.p.PutObject(e.ctx, owner, cal, obj.URI, []byte(moved), write); err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(e.eventData(owner, b), private) {
					t.Fatal("move erased the organiser's private copy")
				}
				if action == "move" {
					want = "REQUEST"
				} else if _, err := e.s.CancelByToken(e.ctx, token); err != nil {
					t.Fatal(err)
				}
			}
			e.jobs.run(t, kindMail)
			other := e.jobs.run(t, "pim.imip")
			out := e.mail.take()
			for _, m := range out {
				raw := m.Text + m.HTML + string(m.Calendar)
				if strings.Contains(raw, private) || strings.Contains(raw, phone) {
					t.Error("visitor letter includes organiser-only details")
				}
			}
			if other != 0 || len(out) != 1 || out[0].Method != want || out[0].To != who {
				t.Fatalf("want one Appointments %s, got %d messages and %d Calendar jobs", want, len(out), other)
			}
			if want == "REQUEST" && (!strings.Contains(out[0].Text, "/p/booking/"+token) || !strings.Contains(string(out[0].Calendar), "20261201T100000")) {
				t.Fatal("move omitted the manage link or the new start")
			}
		})
	}
}

// The organiser can still change notes or cancel, but a Calendar edit
// must not send a new appointment time with an unusable invitation.
func TestBookingCalendarMoveAfterEnd(t *testing.T) {
	for _, origin := range []string{"web", "dav"} {
		t.Run(origin, func(t *testing.T) {
			e := newEnv(t)
			day := bookingMonday(e)
			owner := e.user("mina", "Africa/Lagos")
			d := talk.Deps{Pool: e.s.pool, Origin: "https://hearth.test", LiveKit: &talk.LiveKit{}}
			if origin == "dav" {
				d.BigBlueButton = bookingBBB(t, e, "https://class.invalid")
			}
			m := talk.New(d)
			e.s.SetMeetings(m)
			p := e.page(owner, func(in *PageInput) {
				in.Rules.Link = ""
				if origin == "web" {
					in.Rules.TalkMeeting = true
				} else {
					in.Rules.ConferenceProvider = bigBlueButton
				}
			})
			b, _, err := e.book(p, day+" 09:00", "Sam")
			if err != nil {
				t.Fatal(err)
			}
			cal := e.calendar(owner)
			obj, err := e.p.Object(e.ctx, owner, cal, b.EventURI)
			if err != nil {
				t.Fatal(err)
			}
			token, _ := pim.MeetingOf(obj.Data)
			if token == "" {
				t.Fatal("missing invitation")
			}
			if origin == "web" {
				err = m.EndMeetingOf(e.ctx, owner.ID, token)
			} else {
				_, err = e.s.pool.Exec(e.ctx, "UPDATE talk_meetings SET expires_at = now() - interval '1 minute' WHERE token = $1", token)
			}
			if err != nil {
				t.Fatal(err)
			}
			notes := strings.Replace(obj.Data, "END:VEVENT", "COLOR:green\r\nEND:VEVENT", 1)
			obj, _, err = e.p.PutObject(e.ctx, owner, cal, obj.URI, []byte(notes), pim.Put{IfMatch: obj.ETag, Origin: origin})
			if err != nil {
				t.Fatal("an edit at the original time should still work", err)
			}
			e.jobs.take(kindMail)
			e.jobs.take(kindReminder)
			date := strings.ReplaceAll(day, "-", "")
			moved := strings.NewReplacer(date+"T090000", date+"T100000", date+"T093000", date+"T103000").Replace(obj.Data)
			if moved == obj.Data {
				t.Fatal("fixture did not move the event")
			}
			write := pim.Put{IfMatch: obj.ETag, Origin: origin}
			_, _, err = e.p.PutObject(e.ctx, owner, cal, obj.URI, []byte(moved), write)
			if f, ok := fault.As(err); !ok || f.Code != "booking_meeting_closed" {
				t.Fatal("expected a refusal for the closed invitation", err)
			}
			if e.eventData(owner, b) != obj.Data || len(e.jobs.take(kindMail)) != 0 || len(e.jobs.take(kindReminder)) != 0 {
				t.Fatal("a rejected calendar move changed the event or scheduled a message")
			}
			if err := e.p.DeleteObject(e.ctx, owner, cal, obj.URI, write); err != nil {
				t.Fatal("the organiser must still be able to cancel", err)
			}
			if bookings, err := e.s.Bookings(e.ctx, owner); err != nil || len(bookings) != 0 {
				t.Fatal("the booking is still open", err)
			}
		})
	}
}

// The invitation is still open when Calendar validates the edit. The
// organiser presses End in a second session before UpdateObject runs.
func TestBookingCalendarMoveEndDuringWrite(t *testing.T) {
	e := newEnv(t)
	day := bookingMonday(e)
	owner := e.user("mina", "Africa/Lagos")
	m := talk.New(talk.Deps{Pool: e.s.pool, Origin: "https://hearth.test", LiveKit: &talk.LiveKit{}})
	e.s.SetMeetings(m)
	p := e.page(owner, func(in *PageInput) { in.Rules.Link, in.Rules.TalkMeeting = "", true })
	b, _, err := e.book(p, day+" 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	cal := e.calendar(owner)
	obj, err := e.p.Object(e.ctx, owner, cal, b.EventURI)
	if err != nil {
		t.Fatal(err)
	}
	token, _ := pim.MeetingOf(obj.Data)
	date := strings.ReplaceAll(day, "-", "")
	moved := strings.NewReplacer(date+"T090000", date+"T100000", date+"T093000", date+"T103000").Replace(obj.Data)
	if token == "" || moved == obj.Data {
		t.Fatal("expected a booking with a meeting and a different time")
	}
	e.jobs.take(kindMail)
	e.jobs.take(kindReminder)
	ended := false
	_, _, err = e.p.PutObjectWith(e.ctx, owner, cal, obj.URI, []byte(moved), pim.Put{IfMatch: obj.ETag, Origin: "web"},
		func(_ *store.Queries, _ string) error {
			ctx, stop := context.WithTimeout(e.ctx, 5*time.Second)
			defer stop()
			if err := m.EndMeetingOf(ctx, owner.ID, token); err != nil {
				return err
			}
			ended = true
			return nil
		})
	if f, ok := fault.As(err); !ended || !ok || f.Code != "booking_meeting_closed" {
		t.Fatal("Calendar accepted an invitation that closed during the edit", err)
	}
	after, err := e.p.Collection(e.ctx, owner, cal.ID)
	if err != nil || after.SyncToken != cal.SyncToken || e.eventData(owner, b) != obj.Data {
		t.Fatal("a rejected edit changed Calendar or its sync token", err)
	}
	saved, err := e.s.q.ApptBookingByID(e.ctx, b.ID)
	if err != nil || !saved.StartsAt.Equal(b.Start) || !saved.EndsAt.Equal(b.End) ||
		len(e.jobs.take(kindMail)) != 0 || len(e.jobs.take(kindReminder)) != 0 {
		t.Fatal("a rejected edit changed the reservation or scheduled a message", err)
	}
}

// A second reader can check the same invitation while Calendar holds
// it. An organiser cannot close it until the Calendar transaction ends.
func TestBookingCalendarMoveInvitationLock(t *testing.T) {
	e := newEnv(t)
	owner := e.user("mina", "Africa/Lagos")
	m := talk.New(talk.Deps{Pool: e.s.pool, Origin: "https://hearth.test", LiveKit: &talk.LiveKit{}})
	start := time.Now().UTC().Add(time.Hour)
	end := start.Add(time.Hour)
	invite, err := m.CreateMeeting(e.ctx, owner.ID, "Clinic", start, &end)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(e.ctx, 5*time.Second)
	defer stop()
	err = e.s.tx(ctx, func(q *store.Queries) error {
		open, err := q.TalkBookingInvitationOpen(ctx, invite.Token)
		if err != nil {
			return err
		}
		if !open {
			return errors.New("expected an open invitation")
		}
		if _, err := e.s.pool.Exec(ctx, "SELECT id FROM talk_meetings WHERE token = $1 FOR SHARE NOWAIT", invite.Token); err != nil {
			return err
		}
		_, err = e.s.pool.Exec(ctx, "SELECT id FROM talk_meetings WHERE token = $1 FOR UPDATE NOWAIT", invite.Token)
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != "55P03" {
			return errors.New("another session could take the organiser's lock during a calendar move")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.EndMeetingOf(ctx, owner.ID, invite.Token); err != nil {
		t.Fatal("End should work as soon as the calendar transaction finishes", err)
	}
}

// A booking's invitation cannot silently be replaced by a calendar
// client while the visitor still holds the original join link.
func TestBookingCalendarMeetingBinding(t *testing.T) {
	for _, adding := range []bool{false, true} {
		e := newEnv(t)
		owner := e.user("mina", "Africa/Lagos")
		e.s.SetMeetings(&fakeMeetings{})
		p := e.page(owner, func(in *PageInput) { in.Rules.Link, in.Rules.TalkMeeting = "", !adding })
		b, _, err := e.book(p, "2026-11-30 09:00", "Sam")
		if err != nil {
			t.Fatal(err)
		}
		cal := e.calendar(owner)
		o, err := e.p.Object(e.ctx, owner, cal, b.EventURI)
		if err != nil {
			t.Fatal(err)
		}
		token, _ := pim.MeetingOf(o.Data)
		change := strings.Replace(o.Data, pim.PropTalkMeeting+":"+token+"\r\n", "", 1)
		if adding {
			change = strings.Replace(o.Data, "END:VEVENT", pim.PropTalkMeeting+":"+strings.Repeat("x", 22)+"\r\nEND:VEVENT", 1)
		}
		if change == o.Data {
			t.Fatal("missing invitation change")
		}
		if _, _, err := e.p.PutObject(e.ctx, owner, cal, b.EventURI, []byte(change), pim.Put{IfMatch: o.ETag, Origin: "web"}); err == nil {
			t.Errorf("allowed a calendar client to change a booked invitation, adding=%t", adding)
		}
		if e.eventData(owner, b) != o.Data {
			t.Error("booking event changed despite the refusal")
		}
	}
}
