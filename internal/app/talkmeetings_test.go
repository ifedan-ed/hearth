package app

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/appointments"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/pim"
	"hearth/internal/plugnmeet"
	"hearth/internal/talk"
	"hearth/internal/testenv"
)

// Keep the real post-commit change until a later write has finished.
type heldMeetingChange struct{ last pim.Change }

func (h *heldMeetingChange) Changed(_ context.Context, c pim.Change) { h.last = c }

func calendarHookUser(t *testing.T, q *store.Queries, name string) pim.User {
	t.Helper()
	email := name + "@hearth.test"
	handle := sha256.Sum256([]byte(name))
	u, err := q.CreateUser(t.Context(), store.CreateUserParams{Username: name, Email: &email, Kind: "user", PasswordHash: "x", WebauthnHandle: handle[:]})
	if err != nil {
		t.Fatal(err)
	}
	return pim.User{ID: u.ID, Username: name, Email: email}
}

func TestTalkMeetingDelayedCalendarHook(t *testing.T) {
	ctx := t.Context()
	pool := testenv.Postgres(t)
	q := store.New(pool)
	owner, early, late := calendarHookUser(t, q, "organiser"), calendarHookUser(t, q, "early"), calendarHookUser(t, q, "late")
	p := pim.New(pim.Deps{Pool: pool, Log: slog.Default()})
	held := &heldMeetingChange{}
	p.AddHook(held)
	calendar := func(name, zone string) pim.Collection {
		c, err := p.CreateCollection(ctx, owner, pim.NewCollection{Name: name, Kind: pim.KindCalendar, TimeZone: zone})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	first, second := calendar("First", "UTC"), calendar("Second", "Europe/Berlin")
	// No network requests are needed to schedule a provider room.
	client, err := plugnmeet.New("https://provider.invalid", "test", "test-secret")
	if err != nil {
		t.Fatal(err)
	}
	s := talk.New(talk.Deps{Pool: pool, PlugNmeet: plugnmeet.Connect(client, pool)})
	hook := talkMeetings{t: s, pim: p, log: slog.Default()}
	const uri = "meeting.ics"
	m, err := s.CreatePlugNmeet(ctx, owner.ID, "Pending")
	if err != nil {
		t.Fatal(err)
	}
	link := pim.PropTalkMeeting + ":" + m.Token + "\r\n"
	save := func(title string, hour int, attendee pim.User, extra string, create bool) pim.Change {
		t.Helper()
		// Floating times let a move change the instant without changing the text.
		data := fmt.Sprintf("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//test//EN\r\nBEGIN:VEVENT\r\nUID:meeting\r\n"+
			"DTSTAMP:20310101T000000Z\r\nDTSTART:20310112T%02d0000\r\nDTEND:20310112T%02d0000\r\n"+
			"SUMMARY:%s\r\nORGANIZER:mailto:%s\r\nATTENDEE:mailto:%s\r\n%sEND:VEVENT\r\nEND:VCALENDAR\r\n",
			hour, hour+1, title, owner.Email, attendee.Email, extra)
		opt := pim.Put{Origin: "web", IfNoneMatch: create}
		if create {
			opt.IssuedMeeting = &m.Token
		}
		if _, created, err := p.PutObject(ctx, owner, first, uri, []byte(data), opt); err != nil || created != create {
			t.Fatal("writing calendar revision", err)
		}
		return held.last
	}
	read := func() store.TalkMeetingByTokenRow {
		t.Helper()
		row, err := q.TalkMeetingByToken(ctx, m.Token)
		if err != nil || row.PlugnmeetRoomID == nil {
			t.Fatal("missing provider reservation", err)
		}
		return row
	}
	check := func(title string, hour int, guest int64, room string) string {
		t.Helper()
		r := read()
		start := time.Date(2031, 1, 12, hour, 0, 0, 0, time.UTC)
		if r.EndedAt != nil || r.RoomID == nil || r.Title != title || !r.StartsAt.Equal(start) ||
			r.EndsAt == nil || !r.EndsAt.Equal(start.Add(time.Hour)) || !slices.Equal(r.Invitees, []int64{guest}) ||
			(room != "" && *r.PlugnmeetRoomID != room) {
			t.Fatal("the latest event time, invitees or provider room changed")
		}
		return *r.PlugnmeetRoomID
	}

	old := save("Earlier", 9, early, link, true)
	current := save("Current", 11, late, link, false)
	hook.Changed(ctx, current)
	room := check("Current", 11, late.ID, "")
	hook.Changed(ctx, old)
	check("Current", 11, late.ID, room)

	// Neither a stale cancellation, a rejected series nor a temporary
	// removal may close an invitation restored on the same event.
	cancel := save("Cancelled", 11, late, link+"STATUS:CANCELLED\r\n", false)
	series := save("Series", 11, late, link+"RRULE:FREQ=DAILY;COUNT=2\r\n", false)
	removed := save("Removed", 11, late, "", false)
	active := save("Active", 12, early, link, false)
	hook.Changed(ctx, active)
	room = check("Active", 12, early.ID, "")
	for _, stale := range []pim.Change{cancel, series, removed} {
		hook.Changed(ctx, stale)
		check("Active", 12, early.ID, room)
	}

	if _, err := p.MoveObject(ctx, owner, first, uri, second, uri); err != nil {
		t.Fatal(err)
	}
	arrival := held.last
	if arrival.New == nil || arrival.New.ID != active.New.ID || arrival.New.ETag != active.New.ETag {
		t.Fatal("expected a calendar move preserving id and ETag")
	}
	hook.Changed(ctx, arrival)
	room = check("Active", 11, early.ID, "")
	hook.Changed(ctx, active)
	check("Active", 11, early.ID, room)

	// Pause a delete after CalendarOwner resolved the old object. An
	// authoritative restoration binds the invitation to a different id.
	if err := p.DeleteObject(ctx, owner, second, uri, pim.Put{Origin: "web"}); err != nil {
		t.Fatal(err)
	}
	deleted := held.last
	host, err := s.CalendarOwner(ctx, m.Token, deleted.Old.ID, owner.ID, owner.ID)
	if err != nil || host != owner.ID {
		t.Fatal("missing original calendar binding", err)
	}
	hook.Changed(ctx, save("Restored", 13, late, link, true))
	room = check("Restored", 13, late.ID, "")
	if err := s.EndCalendarMeeting(ctx, host, talk.MeetingEvent{Token: m.Token, ObjectID: deleted.Old.ID, CollectionID: second.ID}); err != nil {
		t.Fatal(err)
	}
	check("Restored", 13, late.ID, room)

	// The edit following a real removal has no link in either version.
	// The delayed removal is the only hook able to retire that link.
	removed = save("Removed", 13, late, "", false)
	hook.Changed(ctx, save("Renamed", 14, late, "", false))
	hook.Changed(ctx, removed)
	if r := read(); r.EndedAt == nil || r.RoomID != nil {
		t.Fatal("a later title edit kept a removed link open")
	}
}

// A reservation mirrors its time into the calendar. The attendee list
// follows the organiser's edits. A booking's meeting only shows the public
// booking title, even when the organiser changes the private summary.
func TestTalkMeetingBookingCalendarHook(t *testing.T) {
	for _, path := range []string{"talk", "talk-calendar-only", "plugnmeet"} {
		t.Run(path, func(t *testing.T) {
			// A move written by a previous version may still have its
			// calendar hook pending during a rolling upgrade.
			kind, legacy := strings.CutSuffix(path, "-calendar-only")
			ctx := t.Context()
			pool := testenv.Postgres(t)
			q := store.New(pool)
			owner, early, late := calendarHookUser(t, q, "organiser"), calendarHookUser(t, q, "early"), calendarHookUser(t, q, "late")
			p := pim.New(pim.Deps{Pool: pool, Log: slog.Default()})
			// Match app.go: Appointments follows owner edits before Talk.
			bookings := appointments.New(appointments.Deps{Pool: pool, PIM: p, Log: slog.Default()})
			held := &heldMeetingChange{}
			p.AddHook(held)
			cal, err := p.CreateCollection(ctx, owner, pim.NewCollection{Name: "Bookings", Kind: pim.KindCalendar})
			if err != nil {
				t.Fatal(err)
			}
			client, err := plugnmeet.New("https://provider.invalid", "test", "test-secret")
			if err != nil {
				t.Fatal(err)
			}
			d := talk.Deps{Pool: pool, PlugNmeet: plugnmeet.Connect(client, pool)}
			if kind == "talk" && !legacy {
				d.LiveKit = &talk.LiveKit{}
			}
			s := talk.New(d)
			bookings.SetMeetings(s)
			hook := talkMeetings{t: s, pim: p, log: slog.Default()}
			at := func(hour int) time.Time { return time.Date(2031, 1, 12, hour, 0, 0, 0, time.UTC) }
			end := at(10)
			var m talk.Meeting
			var b store.ApptBooking
			err = db.InTx(ctx, pool, func(tx *store.Queries) error {
				if err := tx.ApptLockOwner(ctx, owner.ID); err != nil {
					return err
				}
				hash := sha256.Sum256([]byte("booking"))
				in := store.ApptCreateBookingParams{OwnerID: owner.ID, Title: "Initial", StartsAt: at(9), EndsAt: end,
					Name: "Sam", Email: "sam@booker.test", Zone: "UTC", Answers: []byte("[]"), TokenHash: hash[:],
					EventUid: "appt-one", CalendarID: &cal.ID, EventUri: "appt-one.ics"}
				var err error
				if kind == "talk" {
					m, err = s.CreateMeetingIn(ctx, tx, owner.ID, "Initial", at(9), &end)
				} else {
					m, err = s.CreatePlugNmeetIn(ctx, tx, owner.ID, "Initial", at(9), &end, false)
					pin := s.PlugNmeetConnectionID()
					in.PlugnmeetConnectionID = &pin
				}
				if err != nil {
					return err
				}
				in.Meeting = &m.Token
				b, err = tx.ApptCreateBooking(ctx, in)
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			save := func(title string, hour int, attendee pim.User, booking bool) pim.Change {
				t.Helper()
				data := fmt.Sprintf("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//test//EN\r\nBEGIN:VEVENT\r\nUID:appt-one\r\n"+
					"DTSTAMP:20310101T000000Z\r\nDTSTART:20310112T%02d0000Z\r\nDTEND:20310112T%02d0000Z\r\n"+
					"SUMMARY:%s\r\nORGANIZER:mailto:%s\r\nATTENDEE:mailto:%s\r\n%s:%s\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n",
					hour, hour+1, title, owner.Email, attendee.Email, pim.PropTalkMeeting, m.Token)
				opt := pim.Put{Origin: "web", BookingMove: booking}
				if held.last.New == nil {
					opt.IssuedMeeting, opt.IfNoneMatch = &m.Token, true
				} else {
					opt.IfMatch = held.last.New.ETag
				}
				if _, _, err := p.PutObject(ctx, owner, cal, "appt-one.ics", []byte(data), opt); err != nil {
					t.Fatal(err)
				}
				return held.last
			}
			// The meeting keeps the booking's title, whatever the owner's
			// calendar says.
			check := func(hour int, guest int64) string {
				t.Helper()
				r, err := q.TalkMeetingByToken(ctx, m.Token)
				if err != nil || r.EndedAt != nil || r.Title != b.Title || !r.StartsAt.Equal(at(hour)) || r.EndsAt == nil ||
					!r.EndsAt.Equal(at(hour+1)) || !slices.Equal(r.Invitees, []int64{guest}) || (r.PlugnmeetRoomID != nil) != (kind == "plugnmeet") {
					t.Fatal("wrong meeting time, title, provider or admission list", err)
				}
				if r.PlugnmeetRoomID != nil {
					return *r.PlugnmeetRoomID
				}
				return ""
			}
			reserve := func(hour int) {
				t.Helper()
				if err := db.InTx(ctx, pool, func(tx *store.Queries) error {
					if err := tx.ApptLockOwner(ctx, owner.ID); err != nil {
						return err
					}
					previous := b
					var err error
					b, err = tx.ApptMoveBooking(ctx, store.ApptMoveBookingParams{ID: previous.ID, StartsAt: at(hour), EndsAt: at(hour + 1)})
					if err != nil || legacy {
						return err
					}
					return s.RescheduleConferenceIn(ctx, tx, previous, b.StartsAt, b.EndsAt)
				}); err != nil {
					t.Fatal("moving provider reservation", err)
				}
			}
			initial := save("Initial", 9, early, true)
			hook.Changed(ctx, initial)
			check(9, early.ID)
			edited := save("Edited", 9, late, false)
			reserve(10)
			// The organiser's edit still has the current ETag. It cannot
			// roll back the committed reservation before PIM catches up.
			hook.Changed(ctx, edited)
			var before string
			if !legacy {
				before = check(10, early.ID)
			} else {
				check(9, early.ID)
			}
			moved := save("Edited", 10, late, true)
			hook.Changed(ctx, moved)
			room := check(10, late.ID)
			if kind == "plugnmeet" && room == before {
				t.Fatal("changed admission list reused the previous room")
			}
			// A repeated booking hook should not write a second copy of
			// the same meeting. A new row version catches even an UPDATE
			// that keeps the room and every displayed value unchanged.
			version := func() string {
				t.Helper()
				var id string
				if err := pool.QueryRow(ctx, "SELECT xmin::text FROM talk_meetings WHERE token = $1", m.Token).Scan(&id); err != nil {
					t.Fatal(err)
				}
				return id
			}
			saved := version()
			hook.Changed(ctx, edited)
			hook.Changed(ctx, moved)
			if check(10, late.ID) != room {
				t.Fatal("a stale or repeated calendar hook rotated the provider room")
			}
			if version() != saved {
				t.Fatal("a repeated booking hook rewrote an unchanged meeting")
			}
			if view, err := s.MeetingFor(ctx, m.Token, talk.Visitor{User: early.ID}); err != nil || view.Admits || view.Lobby != talk.LobbyAsk {
				t.Fatal("removed attendee retained admission or could still admit others", err)
			}
			if view, err := s.MeetingFor(ctx, m.Token, talk.Visitor{User: late.ID}); err != nil || !view.Admits || view.Lobby != talk.LobbyNone {
				t.Fatal("current attendee lost meeting admission", err)
			}
			if !legacy {
				// A later reservation has committed, but its PIM write has
				// not. The earlier ETag still matches and the slot does not.
				save("Next", 10, early, false)
				reserve(11)
				slow := save("Next", 11, early, true)
				reserve(12)
				room = check(12, late.ID)
				hook.Changed(ctx, slow)
				if check(12, late.ID) != room {
					t.Fatal("an earlier slot rotated the newer reservation")
				}
				hook.Changed(ctx, save("Next", 12, early, true))
				check(12, early.ID)
				reserve(13)
				room = check(13, early.ID)
				saved = version()
				hook.Changed(ctx, save("Next", 13, early, true))
				if version() != saved {
					t.Fatal("Calendar rewrote the time already set by the reservation")
				}
				if check(13, early.ID) != room {
					t.Fatal("a time-only move rotated the provider room twice")
				}
			}
			// The owner's own new time on the original event still wins.
			ownerEdit := save("Owner", 14, late, false)
			if current, err := q.ApptBookingByID(ctx, b.ID); err != nil || !current.StartsAt.Equal(at(14)) || !current.EndsAt.Equal(at(15)) {
				t.Fatal("owner's calendar edit did not move the booking", err)
			}
			hook.Changed(ctx, ownerEdit)
			check(14, late.ID)
			if kind == "talk" {
				// Changing a booking to a native Talk series keeps its
				// first slot, while the link spans the whole series.
				data := strings.Replace(ownerEdit.New.Data, "END:VEVENT", "RRULE:FREQ=DAILY;COUNT=2\r\nEND:VEVENT", 1)
				if _, _, err := p.PutObject(ctx, owner, cal, b.EventUri, []byte(data), pim.Put{Origin: "web", IfMatch: ownerEdit.New.ETag}); err != nil {
					t.Fatal(err)
				}
				hook.Changed(ctx, held.last)
				r, err := q.TalkMeetingByToken(ctx, m.Token)
				if err != nil || r.EndsAt == nil || held.last.New.End == nil || !r.EndsAt.Equal(*held.last.New.End) ||
					r.EndsAt.Before(at(15).Add(24*time.Hour)) || !r.StartsAt.Equal(at(14)) {
					t.Fatal("the native invitation did not follow the series", err)
				}
				if current, err := q.ApptBookingByID(ctx, b.ID); err != nil || !current.EndsAt.Equal(at(15)) {
					t.Fatal("the appointment lost its original duration", err)
				}
			}
		})
	}
}

// Deleting a calendar ends the Talk meetings to come of its owner's events,
// with guests or without; one that is over, and one the person is only
// invited to, are left alone.
func TestTalkMeetingCalendarDeleted(t *testing.T) {
	ctx := t.Context()
	pool := testenv.Postgres(t)
	q := store.New(pool)
	owner, guest := calendarHookUser(t, q, "organiser"), calendarHookUser(t, q, "guest")
	p := pim.New(pim.Deps{Pool: pool, Log: slog.Default()})
	s := talk.New(talk.Deps{Pool: pool, LiveKit: &talk.LiveKit{}})
	p.AddHook(talkMeetings{t: s, pim: p, log: slog.Default()})
	calendar := func(u pim.User) pim.Collection {
		t.Helper()
		if _, err := p.DefaultCalendar(ctx, u); err != nil {
			t.Fatal(err)
		}
		c, err := p.CreateCollection(ctx, u, pim.NewCollection{Name: "Work", Kind: pim.KindCalendar})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	mine, theirs := calendar(owner), calendar(guest)
	event := func(token string, start time.Time, lines string) []byte {
		return []byte(fmt.Sprintf("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//test//EN\r\nBEGIN:VEVENT\r\nUID:%s\r\n"+
			"DTSTAMP:20310101T000000Z\r\nDTSTART:%s\r\nDURATION:PT1H\r\nSUMMARY:Meeting\r\n%s%s:%s\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n",
			token, start.UTC().Format("20060102T150405Z"), lines, pim.PropTalkMeeting, token))
	}
	invite := "ORGANIZER:mailto:" + owner.Email + "\r\nATTENDEE:mailto:" + guest.Email + "\r\n"
	save := func(days int, lines string) (string, []byte) {
		t.Helper()
		start := time.Now().AddDate(0, 0, days)
		end := start.Add(time.Hour)
		m, err := s.CreateMeeting(ctx, owner.ID, "Meeting", start, &end)
		if err != nil {
			t.Fatal(err)
		}
		data := event(m.Token, start, lines)
		if _, _, err := p.PutObject(ctx, owner, mine, m.Token+".ics", data, pim.Put{Origin: "web", IfNoneMatch: true, IssuedMeeting: &m.Token}); err != nil {
			t.Fatal(err)
		}
		return m.Token, data
	}
	invited, data := save(5, invite)
	series, _ := save(-10, invite+"RRULE:FREQ=WEEKLY\r\n")
	alone, _ := save(5, "")
	past, _ := save(-5, invite)
	if _, _, err := p.PutObject(ctx, guest, theirs, "copy.ics", data, pim.Put{Origin: "web"}); err != nil {
		t.Fatal(err)
	}
	check := func(when string, want map[string]bool) {
		t.Helper()
		for token, ended := range want {
			r, err := q.TalkMeetingByToken(ctx, token)
			if err != nil || (r.EndedAt != nil) != ended || ended && r.RoomID != nil {
				t.Errorf("%s: meeting %+v, %v, want ended %v", when, r, err, ended)
			}
		}
	}
	if err := p.DeleteCollection(ctx, guest, theirs.ID); err != nil {
		t.Fatal(err)
	}
	check("the guest's calendar", map[string]bool{invited: false, series: false, alone: false, past: false})
	if err := p.DeleteCollection(ctx, owner, mine.ID); err != nil {
		t.Fatal(err)
	}
	check("the organiser's calendar", map[string]bool{invited: true, series: true, alone: true, past: false})
}
