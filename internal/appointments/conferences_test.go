package appointments

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/auth/session"
	"hearth/internal/bigbluebutton"
	api "hearth/internal/conferenceapi"
	"hearth/internal/conferenceauth"
	conferencejobs "hearth/internal/conferences"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/pim"
	"hearth/internal/plugnmeet"
	"hearth/internal/talk"
	"hearth/internal/testenv"
)

func TestRulesCheckConference(t *testing.T) {
	r := rules("Africa/Lagos", weekdays(Span{"09:00", "17:00"}))
	for _, provider := range []string{"google_meet", "zoom", "teams", bigBlueButton} {
		r.ConferenceProvider, r.ConferenceConnectionID = provider, strings.Repeat("A", 43)
		if provider == bigBlueButton {
			r.ConferenceConnectionID = ""
		}
		if err := r.Check(); err != nil {
			t.Errorf("%s refused: %v", provider, err)
		}
	}
	for name, edit := range map[string]func(*Rules){
		"unknown":              func(r *Rules) { r.ConferenceProvider = "other" },
		"forgotten service":    func(r *Rules) { r.ConferenceProvider, r.ConferenceConnectionID = "", strings.Repeat("a", 64) },
		"missing account":      func(r *Rules) { r.ConferenceProvider = "zoom" },
		"invalid account":      func(r *Rules) { r.ConferenceProvider, r.ConferenceConnectionID = "teams", strings.Repeat("/", 43) },
		"invalid server":       func(r *Rules) { r.ConferenceConnectionID = strings.Repeat("z", 64) },
		"mixed with Talk":      func(r *Rules) { r.TalkMeeting = true },
		"mixed with plugNmeet": func(r *Rules) { r.PlugNmeet = true },
		"mixed with link":      func(r *Rules) { r.Link = "https://meet.example.test" },
		"mixed with phone":     func(r *Rules) { r.Callback = true },
	} {
		bad := r
		edit(&bad)
		if bad.Check() == nil {
			t.Errorf("accepted %s", name)
		}
	}
}

// Simulate sign-in only. A call to an unimplemented method (for
// example provider Create) would fail the test.
type bookingSignIn struct{ conferenceauth.Client }

func (bookingSignIn) Exchange(context.Context, api.OAuthConfig, string, string) (api.Tokens, error) {
	return api.Tokens{AccessToken: "fixture-access", RefreshToken: "fixture-refresh", Expiry: time.Now().Add(time.Hour)}, nil
}

func (bookingSignIn) Identity(_ context.Context, p api.Provider, _ string) (api.Host, error) {
	return api.Host{Provider: p, UserID: "fixture-host", OrganizationID: "fixture-org", Email: "connected@private.invalid"}, nil
}

// Exercise the real session, account check, invitation and outbox.
// Reconnecting even the same account must yield a different ID.
func bookingZoom(t *testing.T, e *env, owner int64, d *talk.Deps) func() string {
	t.Helper()
	kv := testenv.Valkey(t)
	ss := session.NewStore(kv, time.Hour, 24*time.Hour, time.Hour)
	_, sess, err := ss.Create(e.ctx, owner, session.Full, session.SigninPassword, "127.0.0.1", "fixture", false)
	if err != nil {
		t.Fatal(err)
	}
	key := bytes.Repeat([]byte{7}, 32)
	d.Grants, err = conferenceauth.New(conferenceauth.Deps{
		Pool: e.s.pool, KV: kv, Sessions: ss, MasterKey: key, Client: bookingSignIn{},
		Registrations: []api.OAuthConfig{{Provider: api.Zoom, ClientID: "test-client", ClientSecret: "test-secret", RedirectURL: "https://hearth.example/provider/zoom"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	d.Conferences, err = conferencejobs.New(e.s.pool, d.Grants, key)
	if err != nil {
		t.Fatal(err)
	}
	return func() string {
		t.Helper()
		raw, err := d.Grants.Begin(e.ctx, sess, api.Zoom)
		if err != nil {
			t.Fatal(err)
		}
		link, err := url.Parse(raw)
		if err != nil {
			t.Fatal("invalid fixture sign-in URL")
		}
		conn, err := d.Grants.Finish(e.ctx, sess, api.Zoom, link.Query().Get("state"), "fixture-code")
		if err != nil {
			t.Fatal(err)
		}
		return conn.ID
	}
}

func bookingBBB(t *testing.T, e *env, host string) *bigbluebutton.Service {
	t.Helper()
	client, err := bigbluebutton.New(host, "test-secret")
	if err != nil {
		t.Fatal(err)
	}
	return bigbluebutton.Connect(client, e.s.pool)
}

// The guarded UPDATE compares expiry to the database clock.
func bookingMonday(e *env) string {
	e.now = time.Now().UTC()
	return e.now.AddDate(0, 0, 8-int(e.now.Weekday())).Format(time.DateOnly)
}

type bookingProvider struct{ *talk.Service }

func (bookingProvider) MeetingDialIn(context.Context, string) string {
	panic("requested a Talk dial-in for an external meeting")
}

func TestBookingConference(t *testing.T) {
	for _, provider := range []string{bigBlueButton, "zoom"} {
		t.Run(provider, func(t *testing.T) {
			e := newEnv(t)
			day := bookingMonday(e)
			ada := e.user("ada", "Africa/Lagos")
			d := talk.Deps{Pool: e.s.pool, Origin: "https://hearth.test"}
			var connect func() string
			var pin string
			if provider == bigBlueButton {
				d.BigBlueButton = bookingBBB(t, e, "https://original.private.invalid")
			} else {
				connect = bookingZoom(t, e, ada.ID, &d)
				pin = connect()
			}
			e.s.SetMeetings(bookingProvider{talk.New(d)})
			p := e.page(ada, func(in *PageInput) {
				in.Rules.Link, in.Rules.ConferenceProvider, in.Rules.ConferenceConnectionID = "", provider, pin
			})
			if provider == bigBlueButton {
				pin = d.BigBlueButton.ConnectionID()
			}
			if pin == "" || p.Rules.ConferenceConnectionID != pin {
				t.Fatal("page did not save its selected connection")
			}
			public := func(path string) string {
				t.Helper()
				w := httptest.NewRecorder()
				e.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
				if w.Code != http.StatusOK {
					t.Fatalf("public response %d", w.Code)
				}
				return w.Body.String()
			}
			noAccount := func(text string) {
				t.Helper()
				for _, hidden := range []string{pin, "private.invalid", "fixture-host", "fixture-access", "fixture-refresh", "Join the Talk meeting"} {
					if strings.Contains(text, hidden) {
						t.Fatal("external account or Talk instructions exposed")
					}
				}
			}
			page := "/p/book/" + p.Slug
			html := public(page)
			noAccount(html)
			service := map[string]string{"zoom": "Zoom", bigBlueButton: "BigBlueButton"}[provider]
			if !strings.Contains(html, "Video meeting with "+service) || strings.Contains(html, "Not taking bookings") {
				t.Fatal("available video appointment was not offered")
			}
			b, token, err := e.book(p, day+" 09:00", "Sam")
			if err != nil {
				t.Fatal(err)
			}
			row, err := e.s.q.ApptBookingByID(e.ctx, b.ID)
			if err != nil || row.Meeting == nil {
				t.Fatal("missing invitation", err)
			}
			m, err := e.s.q.TalkMeetingByToken(e.ctx, *row.Meeting)
			if err != nil || m.Title != p.Title {
				t.Fatal("stored meeting title must omit the visitor's name", err)
			}
			if got, bound := bookingConference(row); got != provider || bound != pin {
				t.Fatal("booking did not retain the selected account")
			}
			link := "https://hearth.test" + pim.BookingMeetingPath(row)
			line := pim.ConferenceLine(provider, link)
			owner := strings.ReplaceAll(e.eventData(ada, b), "\r\n ", "")
			noAccount(owner)
			if !strings.Contains(owner, line) || !strings.Contains(owner, "URL:"+link) {
				t.Fatal("missing provider in owner's invitation")
			}
			checkMail := func() {
				t.Helper()
				e.jobs.run(t, kindMail)
				messages := e.mail.take()
				if len(messages) != 1 {
					t.Fatalf("expected one confirmation, got %d", len(messages))
				}
				m := messages[0]
				ics := strings.ReplaceAll(string(m.Calendar), "\r\n ", "")
				noAccount(m.Text + m.HTML + ics)
				if !strings.Contains(m.Text, link) || !strings.Contains(ics, line) || strings.Contains(ics, pim.PropTalkMeeting) {
					t.Fatal("visitor invitation lost its provider or exposed internal metadata")
				}
			}
			checkMail()
			booking := "/p/booking/" + token
			for _, suffix := range []string{"", "/event.ics"} {
				body := public(booking + suffix)
				noAccount(body)
				if !strings.Contains(body, link) || strings.Contains(body, pim.PropTalkMeeting) {
					t.Fatal("unexpected visitor invitation")
				}
			}
			// Future appointments use a custom address. Moving the original
			// must retain its own connection and invitation.
			in := PageInput{Slug: p.Slug, Title: p.Title, CalendarID: p.CalendarID, Active: true, Rules: p.Rules}
			custom := in
			custom.Rules.ConferenceProvider, custom.Rules.ConferenceConnectionID, custom.Rules.Link = "", "", "https://new.private.invalid"
			if _, err := e.s.UpdatePage(e.ctx, ada, p.ID, custom); err != nil {
				t.Fatal(err)
			}
			if _, ok, err := e.s.BookingByToken(e.ctx, token); err != nil || !ok {
				t.Fatal("original invitation cannot move", err)
			}
			start := lagos(t, day+" 10:00")
			if _, err := e.s.Reschedule(e.ctx, token, start); err != nil {
				t.Fatal(err)
			}
			checkMail()
			meeting, err := e.s.q.TalkMeetingByToken(e.ctx, *row.Meeting)
			if err != nil || !meeting.StartsAt.Equal(start) || meeting.EndedAt != nil {
				t.Fatal("original meeting did not move", err)
			}
			if _, err := e.s.UpdatePage(e.ctx, ada, p.ID, in); err != nil {
				t.Fatal(err)
			}
			var replacement string
			if provider == bigBlueButton {
				d.BigBlueButton = bookingBBB(t, e, "https://replacement.private.invalid")
				e.s.SetMeetings(bookingProvider{talk.New(d)})
				// A client omitting the optional pin must not retarget an
				// existing BigBlueButton page on an unrelated edit.
				in.Rules.ConferenceConnectionID = ""
				replacement = d.BigBlueButton.ConnectionID()
			} else {
				if err := d.Grants.Disconnect(e.ctx, ada.ID, api.Zoom, pin); err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(public(page), "Not taking bookings") {
					t.Fatal("page offered times after disconnect")
				}
				replacement = connect()
			}
			if replacement == pin || !strings.Contains(public(page), "Not taking bookings") {
				t.Fatal("replacement inherited an old booking page")
			}
			if _, tok, err := e.book(p, day+" 11:00", "Bo"); !errors.Is(err, ErrMeetingUnavailable) || tok != "" {
				t.Fatal("old page created a meeting with the replacement", err)
			}
			if _, err := e.s.UpdatePage(e.ctx, ada, p.ID, in); err == nil {
				t.Fatal("ordinary edit accepted a stale pin")
			}
			in.Active = false
			if paused, err := e.s.UpdatePage(e.ctx, ada, p.ID, in); err != nil || paused.Rules.ConferenceConnectionID != pin {
				t.Fatal("could not pause a disconnected page with its old binding", err)
			}
			in.Active, in.Rules.ConferenceConnectionID = true, replacement
			if revised, err := e.s.UpdatePage(e.ctx, ada, p.ID, in); err != nil || revised.Rules.ConferenceConnectionID != replacement {
				t.Fatal("explicit replacement failed", err)
			}
			if _, ok, err := e.s.BookingByToken(e.ctx, token); err != nil || ok {
				t.Fatal("replacement inherited an old invitation", err)
			}
			if _, err := e.s.Reschedule(e.ctx, token, lagos(t, day+" 11:00")); !errors.Is(err, ErrMeetingUnavailable) {
				t.Fatal("moved to a different host", err)
			}
			if got, err := e.s.q.ApptBookingByID(e.ctx, b.ID); err != nil || !got.StartsAt.Equal(start) {
				t.Fatal("failed move changed the booked slot", err)
			}
			if _, err := e.s.CancelByToken(e.ctx, token); err != nil {
				t.Fatal(err)
			}
			if ended, err := e.s.q.TalkMeetingByToken(e.ctx, *row.Meeting); err != nil || ended.EndedAt == nil || ended.RoomID != nil {
				t.Fatal("disconnect prevented cancellation", err)
			}
			if strings.Contains(public(booking), link) {
				t.Fatal("cancelled invitation still offers to join")
			}
		})
	}
}

// The appointment remains on the calendar when its meeting closes.
// Exercise a newly generated download and both sides of the mail queue.
func TestBookingMeetingDeliveryAfterEnd(t *testing.T) {
	for _, state := range []string{"open", "ended after queue", "expired before queue"} {
		t.Run(state, func(t *testing.T) {
			e := newEnv(t)
			day := bookingMonday(e)
			owner := e.user("mina", "Africa/Lagos")
			m := talk.New(talk.Deps{Pool: e.s.pool, Origin: "https://hearth.test", LiveKit: &talk.LiveKit{}})
			e.s.SetMeetings(m)
			p := e.page(owner, func(in *PageInput) {
				in.Rules.Link, in.Rules.TalkMeeting = "", true
				if state == "ended after queue" {
					in.Rules.Location = "" // The download would use the meeting as its location.
				}
			})
			b, token, err := e.book(p, day+" 09:00", "Sam")
			if err != nil {
				t.Fatal(err)
			}
			row, err := e.s.q.ApptBookingByID(e.ctx, b.ID)
			if err != nil || row.Meeting == nil {
				t.Fatal("missing invitation", err)
			}
			link := "https://hearth.test" + pim.BookingMeetingPath(row)
			e.jobs.take(kindMail)
			if state == "expired before queue" {
				if _, err := e.s.pool.Exec(e.ctx, "UPDATE talk_meetings SET expires_at = now() - interval '1 minute' WHERE token = $1", *row.Meeting); err != nil {
					t.Fatal(err)
				}
			}
			if e.jobs.run(t, kindReminder) != 1 {
				t.Fatal("expected one reminder")
			}
			if state == "ended after queue" {
				if err := m.EndMeetingOf(e.ctx, owner.ID, *row.Meeting); err != nil {
					t.Fatal(err)
				}
			}
			w := httptest.NewRecorder()
			e.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/p/booking/"+token+"/event.ics", nil))
			ics := strings.ReplaceAll(w.Body.String(), "\r\n ", "")
			if w.Code != http.StatusOK || !strings.Contains(ics, "BEGIN:VEVENT") || strings.Contains(ics, "The plan") {
				t.Fatal("expected the visitor's calendar copy")
			}
			e.jobs.run(t, kindMail)
			out := e.mail.take()
			if len(out) != 1 || out[0].ReplyTo != owner.Email || !strings.HasPrefix(out[0].Subject, "Reminder:") ||
				!strings.Contains(out[0].Text, "/p/booking/"+token) || len(out[0].Calendar) != 0 {
				t.Fatal("expected one reminder with its cancellation link and reply address")
			}
			for _, text := range []string{ics, out[0].Text, out[0].HTML} {
				if state == "open" {
					if !strings.Contains(text, link) {
						t.Error("active invitation disappeared")
					}
				} else if strings.Contains(text, link) || !strings.Contains(text, "The video invitation is closed") {
					t.Error("closed meeting still offered or missing explanation")
				}
				if state == "expired before queue" && !strings.Contains(text, "Room 4") {
					t.Error("lost the original physical location")
				}
			}
		})
	}
}

// A visitor can be holding a change form when the organiser closes
// the link. The slot stays booked and the visitor can still cancel.
func TestBookingTalkMoveAfterEnd(t *testing.T) {
	for _, state := range []string{"ended", "expired"} {
		t.Run(state, func(t *testing.T) {
			e := newEnv(t)
			day := bookingMonday(e)
			ada := e.user("ada", "Africa/Lagos")
			m := talk.New(talk.Deps{Pool: e.s.pool, Origin: "https://hearth.test", LiveKit: &talk.LiveKit{}})
			e.s.SetMeetings(m)
			p := e.page(ada, func(in *PageInput) { in.Rules.Link, in.Rules.TalkMeeting = "", true })
			b, token, err := e.book(p, day+" 09:00", "Sam")
			if err != nil {
				t.Fatal(err)
			}
			row, err := e.s.q.ApptBookingByID(e.ctx, b.ID)
			if err != nil || row.Meeting == nil {
				t.Fatal("missing invitation", err)
			}
			public := func() string {
				t.Helper()
				w := httptest.NewRecorder()
				e.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/p/booking/"+token, nil))
				if w.Code != http.StatusOK {
					t.Fatalf("public booking response %d", w.Code)
				}
				return w.Body.String()
			}
			if !strings.Contains(public(), ">Reschedule</a>") {
				t.Fatal("a current Talk meeting should allow a move")
			}
			before := e.eventData(ada, b)
			e.jobs.take(kindMail)
			e.jobs.take(kindReminder)
			if state == "ended" {
				err = m.EndMeetingOf(e.ctx, ada.ID, *row.Meeting)
			} else {
				// The link expired just before the room cleanup job ran.
				_, err = e.s.pool.Exec(e.ctx, "UPDATE talk_meetings SET expires_at = now() - interval '1 minute' WHERE token = $1", *row.Meeting)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, movable, err := e.s.BookingByToken(e.ctx, token); err != nil || movable {
				t.Error("closed invitation offered a move", err)
			}
			html := public()
			if strings.Contains(html, ">Reschedule</a>") || !strings.Contains(html, ">Cancel</a>") {
				t.Error("the page should offer cancellation without changing time")
			}
			if strings.Contains(html, ">Join meeting<") || strings.Contains(html, *row.Meeting) ||
				!strings.Contains(html, "The video invitation is closed") {
				t.Error("the page should explain why the invitation is closed instead of offering Join")
			}
			// A move submitted from the form opened before the link closed.
			if _, err := e.s.rescheduleBooking(e.ctx, token, row, lagos(t, day+" 10:00")); !errors.Is(err, ErrMeetingUnavailable) {
				t.Error("move should reject a closed link", err)
			}
			saved, err := e.s.q.ApptBookingByID(e.ctx, b.ID)
			if err != nil || !saved.StartsAt.Equal(row.StartsAt) || saved.CalendarMoveRevision != row.CalendarMoveRevision ||
				e.eventData(ada, b) != before || len(e.jobs.take(kindMail)) != 0 || len(e.jobs.take(kindReminder)) != 0 {
				t.Error("rejected move changed the reservation, event or mail", err)
			}
			if got, err := e.s.CancelByToken(e.ctx, token); err != nil || got.Status != "cancelled" {
				t.Fatal("cannot cancel a booking after its link closed", err)
			}
		})
	}
}

// A failed calendar mirror must leave the Talk invitation on the
// visitor's confirmed slot until the pending calendar repair runs.
func TestBookingTalkMoveAfterCalendarFailure(t *testing.T) {
	e := newEnv(t)
	day := bookingMonday(e)
	ada := e.user("ada", "Africa/Lagos")
	m := talk.New(talk.Deps{Pool: e.s.pool, Origin: "https://hearth.test", LiveKit: &talk.LiveKit{}})
	e.s.SetMeetings(m)
	p := e.page(ada, func(in *PageInput) { in.Rules.Link, in.Rules.TalkMeeting = "", true })
	b, token, err := e.book(p, day+" 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	row, err := e.s.q.ApptBookingByID(e.ctx, b.ID)
	if err != nil || row.Meeting == nil {
		t.Fatal("missing Talk invitation", err)
	}
	before := e.eventData(ada, b)
	rejected := false
	e.p.AddGuard(rejectAppointment{func() { rejected = true }})
	start := lagos(t, day+" 10:00")
	if moved, err := e.s.Reschedule(e.ctx, token, start); err != nil || !moved.Start.Equal(start) {
		t.Fatal("reservation did not move", err)
	}
	if !rejected || e.eventData(ada, b) != before {
		t.Fatal("fixture did not reject the calendar write")
	}
	r, err := e.s.q.TalkMeetingByToken(e.ctx, *row.Meeting)
	if err != nil || r.RoomID == nil || !r.StartsAt.Equal(start) || r.EndsAt == nil || !r.EndsAt.Equal(start.Add(30*time.Minute)) {
		t.Fatal("Talk invitation did not follow the reservation", err)
	}
	if _, ok, err := e.s.BookingByToken(e.ctx, token); err != nil || !ok {
		t.Fatal("moved invitation no longer matches booking", err)
	}
}

func TestBookingConferenceMoveAfterCalendarFailure(t *testing.T) {
	for _, provider := range []string{bigBlueButton, "plugnmeet"} {
		t.Run(provider, func(t *testing.T) {
			e := newEnv(t)
			day := bookingMonday(e)
			ada := e.user("ada", "Africa/Lagos")
			d := talk.Deps{Pool: e.s.pool, Origin: "https://hearth.test"}
			if provider == bigBlueButton {
				d.BigBlueButton = bookingBBB(t, e, "https://original.private.invalid")
			} else {
				client, err := plugnmeet.New("https://original.private.invalid", "fixture", "fixture-secret")
				if err != nil {
					t.Fatal(err)
				}
				d.PlugNmeet = plugnmeet.Connect(client, e.s.pool)
			}
			e.s.SetMeetings(bookingProvider{talk.New(d)})
			p := e.page(ada, func(in *PageInput) {
				in.Rules.Link = ""
				if provider == bigBlueButton {
					in.Rules.ConferenceProvider = provider
				} else {
					in.Rules.PlugNmeet = true
				}
			})
			b, tok, err := e.book(p, day+" 09:00", "Sam")
			if err != nil {
				t.Fatal(err)
			}
			row, err := e.s.q.ApptBookingByID(e.ctx, b.ID)
			if err != nil || row.Meeting == nil {
				t.Fatal("missing invitation", err)
			}
			room := func(start time.Time) string {
				t.Helper()
				m, err := e.s.q.TalkMeetingByToken(e.ctx, *row.Meeting)
				if err != nil || !m.StartsAt.Equal(start) || m.EndsAt == nil || !m.EndsAt.Equal(start.Add(30*time.Minute)) {
					t.Fatal("invitation on wrong slot", err)
				}
				id := m.BigbluebuttonRoomID
				if provider == "plugnmeet" {
					id = m.PlugnmeetRoomID
				}
				if id == nil || *id == "" {
					t.Fatal("missing room ID")
				}
				return *id
			}
			before, original := room(b.Start), e.eventData(ada, b)
			rejected := false
			e.p.AddGuard(rejectAppointment{func() { rejected = true }})
			start := lagos(t, day+" 10:00")
			if moved, err := e.s.Reschedule(e.ctx, tok, start); err != nil || !moved.Start.Equal(start) {
				t.Fatal("reservation did not move", err)
			}
			if !rejected || e.eventData(ada, b) != original {
				t.Fatal("fixture did not reject the calendar write")
			}
			if room(start) == before {
				t.Fatal("rescheduled meeting still uses the old room")
			}
			if _, ok, err := e.s.BookingByToken(e.ctx, tok); err != nil || !ok {
				t.Fatal("moved invitation no longer matches booking", err)
			}
		})
	}
}

type rejectCreatedConference struct {
	*talk.Service
	token    string
	rollback bool
}

func (r *rejectCreatedConference) CreateConferenceIn(ctx context.Context, q *store.Queries, owner int64, title string, start time.Time, end *time.Time, provider, connection string) (talk.Meeting, error) {
	m, err := r.Service.CreateConferenceIn(ctx, q, owner, title, start, end, provider, connection)
	r.token = m.Token
	if err == nil && r.rollback {
		return talk.Meeting{}, errors.New("injected failure after conference insert")
	}
	return m, err
}

func TestBookingCalendarUnavailableProvider(t *testing.T) {
	for _, provider := range []string{"zoom", "plugnmeet", bigBlueButton} {
		t.Run(provider, func(t *testing.T) {
			e := newEnv(t)
			day := bookingMonday(e)
			owner := e.user("mina", "Africa/Lagos")
			d := talk.Deps{Pool: e.s.pool, Origin: "https://hearth.test"}
			plug := func(host string) *plugnmeet.Service {
				t.Helper()
				client, err := plugnmeet.New(host, "fixture", "fixture-secret")
				if err != nil {
					t.Fatal(err)
				}
				return plugnmeet.Connect(client, e.s.pool)
			}
			var pin string
			switch provider {
			case "zoom":
				pin = bookingZoom(t, e, owner.ID, &d)()
			case "plugnmeet":
				d.PlugNmeet = plug("https://original.private.invalid")
			case bigBlueButton:
				d.BigBlueButton = bookingBBB(t, e, "https://original.private.invalid")
			}
			e.s.SetMeetings(bookingProvider{talk.New(d)})
			p := e.page(owner, func(in *PageInput) {
				in.Rules.Link = ""
				if provider == "plugnmeet" {
					in.Rules.PlugNmeet = true
				} else {
					in.Rules.ConferenceProvider, in.Rules.ConferenceConnectionID = provider, pin
				}
			})
			b, token, err := e.book(p, day+" 09:00", "Sam")
			if err != nil {
				t.Fatal(err)
			}
			switch provider {
			case "zoom":
				if err := d.Grants.Disconnect(e.ctx, owner.ID, api.Zoom, pin); err != nil {
					t.Fatal(err)
				}
			case "plugnmeet":
				d.PlugNmeet = plug("https://replacement.private.invalid")
			case bigBlueButton:
				d.BigBlueButton = bookingBBB(t, e, "https://replacement.private.invalid")
			}
			e.s.SetMeetings(bookingProvider{talk.New(d)})
			cal := e.calendar(owner)
			obj, err := e.p.Object(e.ctx, owner, cal, b.EventURI)
			if err != nil {
				t.Fatal(err)
			}
			notes := strings.Replace(obj.Data, "END:VEVENT", "COLOR:green\r\nEND:VEVENT", 1)
			obj, _, err = e.p.PutObject(e.ctx, owner, cal, obj.URI, []byte(notes), pim.Put{IfMatch: obj.ETag, Origin: "web"})
			if err != nil {
				t.Fatal("a metadata edit should still work", err)
			}
			e.jobs.take(kindMail)
			e.jobs.take(kindReminder)
			date := strings.ReplaceAll(day, "-", "")
			moved := strings.Replace(obj.Data, date+"T093000", date+"T100000", 1)
			if moved == obj.Data {
				t.Fatal("fixture did not change the end time")
			}
			for _, origin := range []string{"web", "dav"} {
				_, _, err = e.p.PutObject(e.ctx, owner, cal, obj.URI, []byte(moved), pim.Put{IfMatch: obj.ETag, Origin: origin})
				if f, ok := fault.As(err); !ok || f.Code != "booking_meeting_unavailable" {
					t.Fatal("expected unavailable provider refusal", origin, err)
				}
			}
			saved, err := e.s.q.ApptBookingByID(e.ctx, b.ID)
			if err != nil || !saved.EndsAt.Equal(b.End) || e.eventData(owner, b) != obj.Data ||
				len(e.jobs.take(kindMail)) != 0 || len(e.jobs.take(kindReminder)) != 0 {
				t.Fatal("a refused edit changed the reservation, event or mail", err)
			}
			if _, err := e.s.CancelByToken(e.ctx, token); err != nil {
				t.Fatal("a disconnected provider prevented cancellation", err)
			}
		})
	}
}

// Before commit a failed insert rolls back the invitation. After commit
// a failed first calendar write closes it and releases the slot.
func TestBookingConferenceRollback(t *testing.T) {
	e := newEnv(t)
	day := bookingMonday(e)
	ada := e.user("ada", "Africa/Lagos")
	m := &rejectCreatedConference{Service: talk.New(talk.Deps{Pool: e.s.pool, Origin: "https://hearth.test", BigBlueButton: bookingBBB(t, e, "https://original.private.invalid")}), rollback: true}
	e.s.SetMeetings(m)
	p := e.page(ada, func(in *PageInput) { in.Rules.Link, in.Rules.ConferenceProvider = "", bigBlueButton })
	const at = " 09:00"
	if _, tok, err := e.book(p, day+at, "Sam"); !errors.Is(err, ErrMeetingUnavailable) || tok != "" || m.token == "" {
		t.Fatal("did not reject the failed insertion", err)
	}
	if _, err := e.s.q.TalkMeetingByToken(e.ctx, m.token); !errors.Is(err, errNoRows) {
		t.Fatal("invitation survived transaction rollback", err)
	}
	m.rollback = false
	e.p.AddGuard(rejectAppointment{func() {}})
	if _, tok, err := e.book(p, day+at, "Sam"); !errors.Is(err, context.Canceled) || tok != "" {
		t.Fatal("calendar write was not rejected", err)
	}
	if meeting, err := e.s.q.TalkMeetingByToken(e.ctx, m.token); err != nil || meeting.EndedAt == nil || meeting.RoomID != nil {
		t.Fatal("failed booking left a joinable meeting", err)
	}
	if rows, err := e.s.Bookings(e.ctx, ada); err != nil || len(rows) != 0 {
		t.Fatal("reservation survived", err)
	}
	if len(e.jobs.take(kindMail)) != 0 || len(e.jobs.take(kindReminder)) != 0 || len(e.notes.got) != 0 {
		t.Fatal("confirmed a failed booking")
	}
}

// A service that was switched off is named on its owner's list, and the
// page says whether anything is left to book.
func TestPagesNameServicesSwitchedOff(t *testing.T) {
	e := newEnv(t)
	owner := e.user("ola", "Africa/Lagos")
	client, err := plugnmeet.New("https://meeting.private.invalid", "fixture", "fixture-secret")
	if err != nil {
		t.Fatal(err)
	}
	d := talk.Deps{Pool: e.s.pool, Origin: "https://hearth.test", PlugNmeet: plugnmeet.Connect(client, e.s.pool)}
	e.s.SetMeetings(bookingProvider{talk.New(d)})
	only := e.page(owner, func(in *PageInput) { in.Rules.Location, in.Rules.Link, in.Rules.PlugNmeet = "", "", true })
	both := e.page(owner, func(in *PageInput) {
		in.Rules.Location, in.Rules.Link = "", ""
		in.Rules.Meet = []Way{{Kind: wayPlugNmeet}, {Kind: wayCall}}
	})
	check := func(off bool) {
		t.Helper()
		list, err := e.s.Pages(e.ctx, owner)
		if err != nil || len(list) != 2 {
			t.Fatal(len(list), err)
		}
		for _, p := range list {
			if named := slices.Equal(p.Unavailable, []string{"plugNmeet"}); named != off || !off && p.Unavailable != nil {
				t.Errorf("page %d: unavailable %v, service off %v", p.ID, p.Unavailable, off)
			}
			if p.Closed != (off && p.ID == only.ID) {
				t.Errorf("page %d (of %d and %d): closed %v, service off %v", p.ID, only.ID, both.ID, p.Closed, off)
			}
		}
	}
	check(false)
	d.PlugNmeet = nil
	e.s.SetMeetings(bookingProvider{talk.New(d)})
	check(true)
}

// A page's BigBlueButton meetings allow recording when its owner chose
// that and the server can record; the booker is told either way it is.
func TestBookingBigBlueButtonRecording(t *testing.T) {
	e := newEnv(t)
	day := bookingMonday(e)
	owner := e.user("ife", "Africa/Lagos")
	client, err := bigbluebutton.New("https://class.private.invalid", "test-secret")
	if err != nil {
		t.Fatal(err)
	}
	e.s.SetMeetings(bookingProvider{talk.New(talk.Deps{Pool: e.s.pool, Origin: "https://hearth.test", BigBlueButton: bigbluebutton.Connect(client, e.s.pool)})})
	client.SetRecorder(true)
	p := e.page(owner, func(in *PageInput) {
		in.Rules.Location, in.Rules.Link = "", ""
		in.Rules.ConferenceProvider, in.Rules.PlugNmeetRecording, in.Rules.VisitorsWait = bigBlueButton, true, true
	})
	for i, recorder := range []bool{true, false} {
		client.SetRecorder(recorder)
		made, _, err := e.book(p, day+[]string{" 09:00", " 10:00"}[i], "Sam")
		if err != nil {
			t.Fatal(err)
		}
		b, err := e.s.q.ApptBookingByID(e.ctx, made.ID)
		if err != nil {
			t.Fatal(err)
		}
		m, err := e.s.q.TalkMeetingByToken(e.ctx, *b.Meeting)
		// Hearth's lobby is this service's only wait, so its door keeps
		// the visitor out until the owner lets them in.
		if err == nil && m.OpenDoor {
			t.Fatal("the page keeps visitors waiting, and the meeting's door is open")
		}
		if err != nil || m.BigbluebuttonRecording != recorder || m.PlugnmeetRecording {
			t.Fatalf("server records %v: meeting allows %v (%v)", recorder, m.BigbluebuttonRecording, err)
		}
		o, err := e.s.offerBySlug(e.ctx, p.Slug)
		if err != nil {
			t.Fatal(err)
		}
		if told := e.s.asMeeting(e.ctx, o.forBooking(b), b).rules; told.PlugNmeetRecording != recorder || !told.VisitorsWait {
			t.Fatalf("server records %v: booker told of recording %v, of waiting %v", recorder, told.PlugNmeetRecording, told.VisitorsWait)
		}
	}
	in := PageInput{Rules: Rules{Durations: p.Rules.Durations, Zone: p.Rules.Zone, Weekly: p.Rules.Weekly, Horizon: 30, Step: 30,
		ConferenceProvider: "zoom", ConferenceConnectionID: strings.Repeat("A", 43), PlugNmeetRecording: true}}
	if in.Rules.Check() == nil {
		t.Fatal("recording accepted for a service that cannot record")
	}
}
