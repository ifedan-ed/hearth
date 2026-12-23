package appointments

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/pim"
	"hearth/internal/talk"
)

// fakeMeetings stands in for Talk's meetings: it records each meeting
// made with its times, and those ended.
type fakeMeetings struct {
	made  []fakeMeeting
	ended []string
	// dial is Talk's dial-in line for every meeting ("" without dial-in).
	dial string
}

type fakeMeeting struct {
	owner      int64
	title      string
	start, end time.Time
}

func (f *fakeMeetings) CallsOn() bool                 { return true }
func (f *fakeMeetings) PlugNmeetConnectionID() string { return "" }
func (f *fakeMeetings) PlugNmeetRecorder() bool       { return false }
func (f *fakeMeetings) CreatePlugNmeetIn(context.Context, *store.Queries, int64, string, time.Time, *time.Time, bool) (talk.Meeting, error) {
	return talk.Meeting{}, talk.ErrPlugNmeetOff
}

func (*fakeMeetings) OpenDoorIn(context.Context, *store.Queries, int64, string) error { return nil }

func (f *fakeMeetings) CreateMeetingIn(_ context.Context, _ *store.Queries, owner int64, title string, start time.Time, end *time.Time) (talk.Meeting, error) {
	f.made = append(f.made, fakeMeeting{owner, title, start, *end})
	tok := strings.Repeat("m", 21) + string(rune('a'+len(f.made)))
	return talk.Meeting{Token: tok, Link: f.MeetingLink(tok)}, nil
}

func (f *fakeMeetings) EndMeetingOf(_ context.Context, _ int64, token string) error {
	f.ended = append(f.ended, token)
	return nil
}

func (f *fakeMeetings) MeetingLink(token string) string { return "https://hearth.test/meet/" + token }

func (f *fakeMeetings) MeetingDialIn(context.Context, string) string { return f.dial }

// The owner's event has the phone number; the attendee gets the plan
// without a join link or a copy of the contact details.
func TestBookingCallback(t *testing.T) {
	e := newEnv(t)
	m := &fakeMeetings{}
	e.s.SetMeetings(m)
	ada := e.user("ada", "Africa/Lagos")
	p := e.page(ada, func(in *PageInput) {
		in.Rules.Location, in.Rules.Link, in.Rules.Callback = "", "", true
	})
	in := BookInput{Start: lagos(t, "2026-11-30 09:00"), Minutes: 30, Name: "Sam", Email: "sam@hearth.test", Answers: []string{"The plan"}}
	for _, bad := range []string{"", "some text", "12345\n6789", "++12345678"} {
		in.Phone = bad
		if _, _, err := e.s.Book(e.ctx, p.Slug, in); err == nil {
			t.Fatalf("accepted phone %q", bad)
		}
	}
	in.Phone = "+1 202 555 0142"
	b, token, err := e.s.Book(e.ctx, p.Slug, in)
	if err != nil {
		t.Fatal(err)
	}
	data := e.eventData(ada, b)
	if len(m.made) != 0 || !strings.Contains(data, in.Phone) || strings.Contains(data, "X-HEARTH-TALK-MEETING") {
		t.Fatalf("unexpected callback event: %s", data)
	}
	e.jobs.run(t, kindMail)
	msg := e.mail.take()[0]
	if !strings.Contains(msg.Text, "will call you") || strings.Contains(msg.Text, "Join:") || strings.Contains(string(msg.Calendar), in.Phone) {
		t.Fatalf("callback invitation: %s %s", msg.Text, msg.Calendar)
	}
	// Changing the page for future guests must not add a link to this booking.
	p.Rules.Callback, p.Rules.Link = false, "https://meet.hearth.test/new"
	if _, err := e.s.UpdatePage(e.ctx, ada, p.ID, PageInput{
		Title: p.Title, Slug: p.Slug, Active: true, CalendarID: p.CalendarID, Rules: p.Rules,
	}); err != nil {
		t.Fatal(err)
	}
	moved, err := e.s.Reschedule(e.ctx, token, lagos(t, "2026-11-30 11:00"))
	if err != nil {
		t.Fatal(err)
	}
	if data := e.eventData(ada, moved); strings.Contains(data, p.Rules.Link) || !strings.Contains(data, in.Phone) {
		t.Fatalf("callback changed on move: %s", data)
	}
	e.jobs.run(t, kindMail)
	if msg := e.mail.take()[0]; strings.Contains(msg.Text, p.Rules.Link) || !strings.Contains(msg.Text, "will call you") {
		t.Fatalf("wrong moved invitation: %s", msg.Text)
	}
}

// A page with Talk meetings on: each booking gets its own, made for its
// times; the link is in the owner's event (with the token the calendar's
// hook follows), in the booker's mail and its invitation, and on the
// booking's page; the event and the mail still carry the page's own place.
// A page without meetings makes none.
func TestBookingTalkMeeting(t *testing.T) {
	e := newEnv(t)
	m := &fakeMeetings{}
	e.s.SetMeetings(m)
	ada := e.user("ada", "Africa/Lagos")
	p := e.page(ada, func(in *PageInput) { in.Rules.Link, in.Rules.TalkMeeting = "", true })
	b, token, err := e.book(p, "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.made) != 1 || m.made[0].owner != ada.ID || m.made[0].title != "Office hours: Sam" ||
		!m.made[0].start.Equal(b.Start) || !m.made[0].end.Equal(b.End) {
		t.Fatalf("meetings made: %+v", m.made)
	}
	tok := strings.Repeat("m", 21) + "b"
	link := m.MeetingLink(tok)
	data := e.eventData(ada, b)
	for _, want := range []string{"X-HEARTH-TALK-MEETING:" + tok, "URL:" + link, "Join the Talk meeting: " + link, "LOCATION:Room 4"} {
		if !strings.Contains(strings.ReplaceAll(data, "\r\n ", ""), want) {
			t.Fatalf("event lacks %q:\n%s", want, data)
		}
	}
	e.jobs.run(t, kindMail)
	mail := e.mail.take()[0]
	cal := strings.ReplaceAll(string(mail.Calendar), "\r\n ", "")
	if !strings.Contains(mail.Text, "Join: "+link) || !strings.Contains(mail.HTML, `href="`+link+`"`) ||
		!strings.Contains(cal, "Join the Talk meeting: "+link) || strings.Contains(cal, "X-HEARTH-TALK-MEETING") ||
		strings.Contains(mail.Text, "phone") || strings.Contains(cal, "phone") || strings.Contains(data, "phone") {
		t.Fatalf("mail:\n%s\n%s", mail.Text, cal)
	}
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/p/booking/"+token, nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `href="`+link+`"`) {
		t.Fatalf("booking page %d:\n%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), ">Join meeting</a>") || !strings.Contains(w.Body.String(), ">hearth.test</span>") {
		t.Fatal("the booking page needs a join action and its destination")
	}
	w = httptest.NewRecorder()
	e.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/p/booking/"+token+"?done=cancelled", nil))
	if strings.Contains(w.Body.String(), ">Cancelled<") || !strings.Contains(w.Body.String(), ">Join meeting<") {
		t.Fatal("the query string changed the status of an active booking")
	}
	w = httptest.NewRecorder()
	e.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/p/booking/"+token+"/event.ics", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "URL:"+link) || strings.Contains(w.Body.String(), "X-HEARTH-TALK-MEETING") {
		t.Fatalf("visitor calendar: %d %s", w.Code, w.Body.String())
	}
	// The owner's list of bookings carries the same link and the place.
	list, err := e.s.Bookings(e.ctx, ada)
	if err != nil || len(list) != 1 || list[0].JoinURL != link || list[0].Location != "Room 4" {
		t.Fatalf("owner's bookings: %+v %v", list, err)
	}
	// The cancellation mail offers no link to a meeting that ended.
	if _, err := e.s.CancelByToken(e.ctx, token); err != nil {
		t.Fatal(err)
	}
	e.jobs.run(t, kindMail)
	if c := e.mail.take()[0]; strings.Contains(c.Text, link) || strings.Contains(string(c.Calendar), link) {
		t.Fatalf("cancel mail names the meeting:\n%s", c.Text)
	}

	w = httptest.NewRecorder()
	e.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/p/booking/"+token, nil))
	if w.Code != 200 || strings.Contains(w.Body.String(), link) {
		t.Fatal("cancelled booking still offers a meeting link")
	}
	for _, stale := range []string{"booked", "moved", "cancelled"} {
		w = httptest.NewRecorder()
		e.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/p/booking/"+token+"?done="+stale, nil))
		html := w.Body.String()
		if strings.Count(html, ">Cancelled<") != 1 || strings.Contains(html, ">Booked<") || strings.Contains(html, ">Moved<") || strings.Contains(html, link) {
			t.Fatalf("a %s link contradicted the cancellation", stale)
		}
	}

	// Without the switch: no meeting.
	q := e.page(ada, func(in *PageInput) { in.Title, in.Rules.TalkMeeting = "Walk-ins", false })
	if _, _, err := e.book(q, "2026-11-30 10:00", "Bo"); err != nil {
		t.Fatal(err)
	}
	if len(m.made) != 1 {
		t.Fatalf("a page without meetings made one: %+v", m.made)
	}
}

// With Talk's dial-in on, a booking's meeting carries how to join by
// phone: in the owner's event under the link, in the booker's mail as a
// fact and in its invitation's description.
func TestBookingTalkMeetingDialIn(t *testing.T) {
	e := newEnv(t)
	line := "Join by phone: +15550100000 (United States), PIN 123 456 789 then #"
	m := &fakeMeetings{dial: line}
	e.s.SetMeetings(m)
	ada := e.user("ada", "Africa/Lagos")
	p := e.page(ada, func(in *PageInput) { in.Rules.Link, in.Rules.TalkMeeting = "", true })
	b, _, err := e.book(p, "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	link := m.MeetingLink(strings.Repeat("m", 21) + "b")
	unfold := func(s string) string {
		return strings.NewReplacer("\r\n ", "", "\\n", "\n", "\\,", ",").Replace(s)
	}
	if data := unfold(e.eventData(ada, b)); !strings.Contains(data, "Join the Talk meeting: "+link+"\n"+line) {
		t.Fatalf("event lacks the dial-in line:\n%s", data)
	}
	e.jobs.run(t, kindMail)
	mail := e.mail.take()[0]
	if !strings.Contains(mail.Text, "By phone: +15550100000 (United States), PIN 123 456 789 then #") ||
		!strings.Contains(unfold(string(mail.Calendar)), "Join the Talk meeting: "+link+"\n"+line) {
		t.Fatalf("mail:\n%s\n%s", mail.Text, mail.Calendar)
	}
}

// failingMeetings does the actual SQL before refusing. The booking must
// roll back both Talk rows as well as leave the slot free.
type failingMeetings struct {
	*talk.Service
	token string
	room  int64
}

func (f *failingMeetings) CreateMeetingIn(ctx context.Context, q *store.Queries, owner int64, title string, start time.Time, end *time.Time) (talk.Meeting, error) {
	m, err := f.Service.CreateMeetingIn(ctx, q, owner, title, start, end)
	if err != nil {
		return talk.Meeting{}, err
	}
	row, err := q.TalkMeetingByToken(ctx, m.Token)
	if err != nil {
		return talk.Meeting{}, err
	}
	f.token, f.room = m.Token, *row.RoomID
	return talk.Meeting{}, errors.New("injected meeting failure")
}

func TestBookingTalkMeetingRollback(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	live := talk.New(talk.Deps{Pool: e.s.pool, Origin: "https://hearth.test", LiveKit: &talk.LiveKit{}})
	fail := &failingMeetings{Service: live}
	e.s.SetMeetings(fail)
	p := e.page(ada, func(in *PageInput) { in.Rules.Link, in.Rules.TalkMeeting = "", true })
	const at = "2026-11-30 09:00"
	var logged bytes.Buffer
	e.s.log = slog.New(slog.NewTextHandler(&logged, nil))
	for _, provider := range []Meetings{nil, talk.New(talk.Deps{Pool: e.s.pool}), fail} {
		e.s.SetMeetings(provider)
		if b, tok, err := e.book(p, at, "Sam"); !errors.Is(err, ErrMeetingUnavailable) || b.ID != 0 || tok != "" {
			t.Fatalf("reservation with unavailable meeting: %v, id %d", err, b.ID)
		}
		if rows, err := e.s.Bookings(e.ctx, ada); err != nil || len(rows) != 0 {
			t.Fatalf("booking left behind: %v %v", rows, err)
		}
		if len(e.jobs.take(kindMail)) != 0 || len(e.jobs.take(kindReminder)) != 0 || len(e.notes.got) != 0 {
			t.Fatal("sent a confirmation for a failed booking")
		}
	}
	if fail.token == "" || fail.room == 0 {
		t.Fatal("failure did not reach both Talk inserts")
	}
	// The log says why, so the organiser's admin can act on it.
	if !strings.Contains(logged.String(), "injected meeting failure") {
		t.Fatalf("meeting failure logged without its cause: %s", logged.String())
	}
	if _, err := e.s.q.TalkMeetingByToken(e.ctx, fail.token); !errors.Is(err, errNoRows) {
		t.Fatalf("meeting rollback: %v", err)
	}
	var roomLeft bool
	if err := e.s.pool.QueryRow(e.ctx, "SELECT EXISTS(SELECT 1 FROM talk_rooms WHERE id = $1)", fail.room).Scan(&roomLeft); err != nil || roomLeft {
		t.Fatalf("room rollback: present %v, error %v", roomLeft, err)
	}
	e.s.SetMeetings(live)
	b, tok, err := e.book(p, at, "Sam")
	if err != nil {
		t.Fatal(err)
	}
	r, err := e.s.q.ApptBookingByToken(e.ctx, tokenHash(tok))
	if err != nil || r.Meeting == nil || *r.Meeting == "" || !strings.Contains(e.eventData(ada, b), *r.Meeting) {
		t.Fatalf("retry missing its link: %v", err)
	}
	if m, err := e.s.q.TalkMeetingByToken(e.ctx, *r.Meeting); err != nil || m.OwnerID != ada.ID || m.RoomID == nil {
		t.Fatalf("missing Talk room or wrong owner: %v", err)
	}
	if len(e.jobs.take(kindMail)) != 1 || len(e.jobs.take(kindReminder)) != 1 {
		t.Fatal("expected one confirmation and one reminder after retry")
	}
}

// cancellingMeetings follows the token on event deletion, like the app's
// calendar hook. The hook cannot report failures to DeleteObject.
type cancellingMeetings struct {
	*talk.Service
	hookToken          string
	attempts, failures int
}

func (m *cancellingMeetings) Changed(ctx context.Context, c pim.Change) {
	if c.Old != nil && c.New == nil {
		if token, _ := pim.MeetingOf(c.Old.Data); token != "" {
			m.hookToken = token
			_ = m.EndMeetingOf(ctx, c.Actor.ID, token)
		}
	}
}

func (m *cancellingMeetings) EndMeetingOf(ctx context.Context, owner int64, token string) error {
	m.attempts++
	if m.attempts <= m.failures {
		return errors.New("injected meeting close failure")
	}
	return m.Service.EndMeetingOf(ctx, owner, token)
}

func TestBookingTalkMeetingCancelFallback(t *testing.T) {
	for _, tc := range []struct {
		name               string
		failures, attempts int
	}{
		{"calendar hook succeeded", 0, 1},
		{"missing event", 0, 1},
		{"missing token", 0, 1},
		{"wrong token", 0, 2},
		{"read-only calendar", 0, 1},
		{"failed hook", 1, 2},
		{"failed hook and fallback", 2, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			m := &cancellingMeetings{Service: talk.New(talk.Deps{
				Pool: e.s.pool, Origin: "https://hearth.test", LiveKit: &talk.LiveKit{},
			}), failures: tc.failures}
			e.s.SetMeetings(m)
			e.p.AddHook(m)
			ada := e.user("ada", "Africa/Lagos")
			cal := e.calendar(ada)
			var other pim.User
			if tc.name == "read-only calendar" {
				other = e.user("bo", "Africa/Lagos")
				cal = e.calendar(other)
				if _, err := e.p.ShareWith(e.ctx, other, cal.ID, "user", ada.ID, true); err != nil {
					t.Fatal(err)
				}
			}
			p := e.page(ada, func(in *PageInput) {
				in.CalendarID = cal.ID
				in.Rules.Link, in.Rules.TalkMeeting = "", true
			})
			b, tok, err := e.book(p, "2026-11-30 09:00", "Sam")
			if err != nil {
				t.Fatal(err)
			}
			e.jobs.take(kindMail)
			row, err := e.s.q.ApptBookingByToken(e.ctx, tokenHash(tok))
			if err != nil || row.Meeting == nil {
				t.Fatalf("booking missing its meeting: %v", err)
			}
			coll, obj, _, err := e.s.eventOf(e.ctx, ada, row)
			if err != nil {
				t.Fatal(err)
			}
			wantHook := *row.Meeting
			switch tc.name {
			case "missing event":
				// Remove it without firing any hooks.
				wantHook = ""
				if n, err := e.s.q.DeleteObject(e.ctx, store.DeleteObjectParams{ID: obj.ID, CollectionID: coll.ID, Uri: obj.URI, PreviousTag: obj.ETag}); err != nil || n != 1 {
					t.Fatal(err)
				}
			case "missing token", "wrong token":
				wantHook = ""
				replace := "X-OLD-MEETING:" + *row.Meeting
				if tc.name == "wrong token" {
					wantHook = strings.Repeat("x", 22)
					replace = pim.PropTalkMeeting + ":" + wantHook
				}
				data := strings.Replace(obj.Data, pim.PropTalkMeeting+":"+*row.Meeting, replace, 1)
				// Reproduce a legacy inconsistency. Current calendar writes
				// reject replacing or dropping the booked invitation.
				tag, err := e.s.pool.Exec(e.ctx, "UPDATE pim_objects SET data = $1, size = $2 WHERE id = $3 AND etag = $4", data, len(data), obj.ID, obj.ETag)
				if token, _ := pim.MeetingOf(data); err != nil || tag.RowsAffected() != 1 || token != wantHook {
					t.Fatalf("seeding a legacy calendar entry: %v", err)
				}
			case "read-only calendar":
				wantHook = ""
				if _, err := e.p.ShareWith(e.ctx, other, cal.ID, "user", ada.ID, false); err != nil {
					t.Fatal(err)
				}
			}
			if got, err := e.s.CancelByToken(e.ctx, tok); err != nil || got.Status != "cancelled" {
				t.Fatalf("cancel: %s, %v", got.Status, err)
			}
			if m.hookToken != wantHook {
				t.Fatal("calendar hook did not follow the expected token")
			}
			if tc.name == "read-only calendar" {
				if _, err := e.p.Object(e.ctx, other, cal, obj.URI); err != nil {
					t.Fatalf("expected deletion to fail: %v", err)
				}
			}
			if tc.failures == 2 {
				if m.attempts != 2 {
					t.Fatalf("expected hook and fallback, got %d attempts", m.attempts)
				}
				if _, err := e.s.CancelOwn(e.ctx, ada, b.ID); err != nil {
					t.Fatal(err)
				}
			}
			ended, err := e.s.q.TalkMeetingByToken(e.ctx, *row.Meeting)
			if err != nil || ended.EndedAt == nil || ended.RoomID != nil {
				t.Fatalf("cancelled booking kept its meeting: %v", err)
			}
			if m.attempts != tc.attempts {
				t.Fatalf("close attempts: got %d, want %d", m.attempts, tc.attempts)
			}
			if n := len(e.jobs.take(kindMail)); n != 1 {
				t.Fatalf("cancellation mails: got %d, want 1", n)
			}
		})
	}
}

// A different appointment type on the page applies to new bookings only.
func TestBookedPlaceSurvivesPageChanges(t *testing.T) {
	for _, tc := range []struct{ name, link string }{{"in person", ""}, {"custom link", "https://meet.hearth.test/first"}} {
		t.Run(tc.name, func(t *testing.T) {
			link := tc.link
			e := newEnv(t)
			ada := e.user("ada", "Africa/Lagos")
			p := e.page(ada, func(in *PageInput) { in.Rules.Link = link })
			_, tok, err := e.book(p, "2026-11-30 09:00", "Sam")
			if err != nil {
				t.Fatal(err)
			}
			e.jobs.take(kindMail)
			p.Rules.Location, p.Rules.Link = "Room 5", "https://meet.hearth.test/future"
			if _, err := e.s.UpdatePage(e.ctx, ada, p.ID, PageInput{
				Title: p.Title, Slug: p.Slug, Active: true, CalendarID: p.CalendarID, Rules: p.Rules,
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := e.s.Reschedule(e.ctx, tok, lagos(t, "2026-11-30 11:00")); err != nil {
				t.Fatal(err)
			}
			e.jobs.run(t, kindMail)
			msg := e.mail.take()[0]
			check := func(body string) {
				t.Helper()
				if !strings.Contains(body, "Room 4") || strings.Contains(body, "Room 5") || strings.Contains(body, p.Rules.Link) ||
					(link != "" && !strings.Contains(body, link)) || (link == "" && strings.Contains(body, "https://meet.hearth.test/")) {
					t.Fatalf("booking picked up the wrong place: %s", body)
				}
			}
			check(msg.Text)
			check(string(msg.Calendar))
			if err := e.s.DeletePage(e.ctx, ada, p.ID); err != nil {
				t.Fatal(err)
			}
			for _, suffix := range []string{"", "/event.ics"} {
				w := httptest.NewRecorder()
				e.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/p/booking/"+tok+suffix, nil))
				if w.Code != 200 {
					t.Fatalf("booking response %d", w.Code)
				}
				check(w.Body.String())
			}
		})
	}
}
