package sched_test

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-ical"

	"hearth/internal/appointments"
	"hearth/internal/audit"
	"hearth/internal/mail"
	"hearth/internal/pim"
	"hearth/internal/pim/sched"
	"hearth/internal/users"
)

const (
	extraGuest = "guest@outside.test"
	guestLink  = "https://meet.outside.test/public-room"
)

type reservation struct {
	*env
	service  *appointments.Service
	owner    pim.User
	calendar pim.Collection
	booking  appointments.Booking
	token    string
}

// Use the production hook order and real booking writes. Only dispatch
// Calendar mail in these tests. Appointments has its own visitor queue.
func reserve(t *testing.T, callback bool) *reservation {
	t.Helper()
	e := newEnv(t)
	// Appointments omits the organiser and booker on placeholder addresses.
	member, err := e.us.Create(e.ctx, audit.Actor{}, users.NewUser{Username: "ada", Password: "long enough password", Email: "ada@hearth.test"})
	if err != nil {
		t.Fatal(err)
	}
	owner, err := e.p.UserByID(e.ctx, member.ID)
	if err != nil {
		t.Fatal(err)
	}
	calendar := e.personal(owner)
	s := appointments.New(appointments.Deps{Pool: e.pool, PIM: e.p, Mailer: e.mail, Notes: e.notes, Jobs: e.jobs,
		Log: slog.Default(), Origin: "https://hearth.test", MasterKey: []byte("0123456789abcdef0123456789abcdef")})
	s.Register()
	start := time.Now().UTC().Truncate(24 * time.Hour).Add(57 * time.Hour)
	r := appointments.Rules{Zone: "UTC", Step: 30, Horizon: 7, Durations: []int{30}, BusyCalendars: []int64{calendar.ID},
		Questions: []appointments.Question{{Label: "Private question", Required: true}}, Reminder: 30, Callback: callback}
	r.Weekly[start.Weekday()] = []appointments.Span{{From: "08:00", To: "17:00"}}
	if !callback {
		r.Link = guestLink
	}
	page, err := s.CreatePage(e.ctx, owner, appointments.PageInput{Title: "Office hours", Active: true, CalendarID: calendar.ID, Rules: r})
	if err != nil {
		t.Fatal(err)
	}
	b, token, err := s.Book(e.ctx, page.Slug, appointments.BookInput{Start: start, Minutes: 30, Name: "PrivateVisitor", Email: "Visitor@outside.test",
		Phone: "+44123456789", Zone: "UTC", Answers: []string{"ConfidentialAnswer"}})
	if err != nil {
		t.Fatal(err)
	}
	return &reservation{e, s, owner, calendar, b, token}
}

func (r *reservation) edit(t *testing.T, change func(*ical.Component)) pim.Change {
	t.Helper()
	obj, err := r.p.Object(r.ctx, r.owner, r.calendar, r.booking.EventURI)
	if err != nil {
		t.Fatal(err)
	}
	cal, err := pim.ParseICS([]byte(obj.Data))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cal.Children {
		if c.Name == ical.CompEvent {
			change(c)
		}
	}
	data, err := pim.EncodeICS(cal)
	if err != nil {
		t.Fatal(err)
	}
	saved, _, err := r.p.PutObject(r.ctx, r.owner, r.calendar, obj.URI, data, pim.Put{Origin: "dav", IfMatch: obj.ETag})
	if err != nil {
		t.Fatal(err)
	}
	return pim.Change{Actor: r.owner, Collection: r.calendar, Old: &obj, New: &saved, Origin: "dav"}
}

func (r *reservation) invite(t *testing.T, guests ...string) pim.Change {
	t.Helper()
	return r.edit(t, func(c *ical.Component) {
		c.Props.SetText(ical.PropSummary, "PrivateVisitor and OwnerNotes")
		c.Props.SetText(ical.PropLocation, "PrivateLocation")
		c.Props.SetText(ical.PropComment, "HiddenComment")
		c.Props.SetText("X-PRIVATE", "HiddenProperty")
		p := ical.NewProp(ical.PropURL)
		p.Value = "https://hearth.test/p/book/manage/" + r.token
		c.Props.Set(p)
		for _, who := range guests {
			a := ical.NewProp(ical.PropAttendee)
			a.Value = "mailto:" + who
			a.Params.Set(ical.ParamCommonName, "PrivateAlias")
			c.Props.Add(a)
		}
	})
}

func (r *reservation) checkGuest(t *testing.T, data string) {
	t.Helper()
	data = strings.ToLower(strings.ReplaceAll(data, "\r\n ", ""))
	for _, secret := range []string{"privatevisitor", "visitor@outside.test", "confidentialanswer", "private question",
		"44123456789", "44 123 456 789", "ownernotes", "privatelocation", "hiddencomment", "hiddenproperty", "privatealias", "/p/book/manage/", strings.ToLower(r.token)} {
		if strings.Contains(data, secret) {
			t.Fatal("private booking field escaped the owner's calendar")
		}
	}
}

func (r *reservation) sent(t *testing.T, method string) mail.Message {
	t.Helper()
	r.jobs.run(t, "pim.imip")
	msgs := r.mail.take()
	if len(msgs) != 1 || msgs[0].Method != method || msgs[0].To != extraGuest {
		t.Fatalf("wanted one %s for the additional guest, received %d calendar mails", method, len(msgs))
	}
	m := msgs[0]
	r.checkGuest(t, m.Subject+m.Text+m.HTML+string(m.Calendar))
	if !strings.Contains(m.Subject, "Office hours") || !strings.Contains(string(m.Calendar), "SUMMARY:Office hours") {
		t.Fatal("guest did not receive the public booking title")
	}
	return m
}

func TestBookingGuestPrivacy(t *testing.T) {
	r := reserve(t, true)
	bob := r.user("bob")
	change := r.invite(t, bob.Email, extraGuest)
	if !strings.Contains(change.New.Data, "ConfidentialAnswer") || !strings.Contains(change.New.Data, "+44 123 456 789") {
		t.Fatal("owner lost private answers")
	}
	var alarms int
	if err := r.pool.QueryRow(r.ctx, "SELECT count(*) FROM pim_alarms WHERE object_id=$1 AND user_id=$2", change.New.ID, r.owner.ID).Scan(&alarms); err != nil || alarms != 1 {
		t.Fatal("owner alarm lost", err)
	}
	for _, job := range r.jobs.queue {
		if job.kind == "pim.imip" {
			r.checkGuest(t, string(job.payload))
		}
	}
	in, err := r.p.Inbox(r.ctx, bob)
	if err != nil || len(in) != 1 || in[0].Method != sched.MethodRequest {
		t.Fatal("missing local request", err)
	}
	copies, err := r.p.CopiesOf(r.ctx, bob.ID, change.New.UID)
	if err != nil || len(copies) != 1 {
		t.Fatal("missing local copy", err)
	}
	r.checkGuest(t, in[0].Data+copies[0].Data)
	if strings.Contains(copies[0].Data, extraGuest) || strings.Contains(copies[0].Data, "VALARM") {
		t.Fatal("local copy included another guest or the owner's alarm")
	}
	m := r.sent(t, sched.MethodRequest)
	if strings.Contains(string(m.Calendar), bob.Email) {
		t.Fatal("outside guest saw local guest")
	}
	_, after, _ := strings.Cut(m.Text, "Accept:\n")
	link, _, _ := strings.Cut(after, "\n")
	u, err := url.Parse(link)
	if err != nil || !strings.HasPrefix(u.Path, "/p/answer/") {
		t.Fatal("answer link missing")
	}
	for _, method := range []string{"GET", "POST"} {
		req := httptest.NewRequest(method, u.RequestURI(), strings.NewReader("answer=accept"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		res := httptest.NewRecorder()
		r.mux.ServeHTTP(res, req)
		if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), "Office hours") {
			t.Fatal("guest could not answer", res.Code)
		}
		r.checkGuest(t, res.Body.String())
	}
	cal := r.get(r.owner, r.calendar, r.booking.EventURI)
	if a := attendee(cal, extraGuest); a == nil || a.Params.Get("PARTSTAT") != sched.PartAccepted {
		t.Fatal("answer did not reach the original event")
	}
	current, err := r.p.Object(r.ctx, r.owner, r.calendar, r.booking.EventURI)
	if err != nil || !strings.Contains(current.Data, "ConfidentialAnswer") || !strings.Contains(current.Data, "BEGIN:VALARM") {
		t.Fatal("answer rewrote private owner fields", err)
	}
}

func TestBookingGuestLifecycle(t *testing.T) {
	r := reserve(t, false)
	bob := r.user("bob")
	initial := r.invite(t, bob.Email, extraGuest)
	// First move the appointment through the visitor's public form while
	// the original request is waiting. A slow hook also arrives late.
	moved, err := r.service.Reschedule(r.ctx, r.token, r.booking.Start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	r.s.Changed(r.ctx, initial)
	m := r.sent(t, sched.MethodRequest)
	var alarm time.Time
	err = r.pool.QueryRow(r.ctx, "SELECT fire_at FROM pim_alarms WHERE object_id=$1 AND user_id=$2", initial.New.ID, r.owner.ID).Scan(&alarm)
	if err != nil || !alarm.Equal(moved.Start.Add(-30*time.Minute)) {
		t.Fatal("late calendar change rewound the owner's reminder", err)
	}
	occ, ok := pim.FirstOccurrence(m.Calendar, time.UTC)
	if !ok || !occ.Start.Equal(moved.Start) || !strings.Contains(m.Text, guestLink) || !strings.Contains(string(m.Calendar), guestLink) {
		t.Fatal("guest received a stale time or lost the public meeting address")
	}
	copies, err := r.p.CopiesOf(r.ctx, bob.ID, initial.New.UID)
	if err != nil || len(copies) != 1 {
		t.Fatal("missing local guest", err)
	}
	occ, ok = pim.FirstOccurrence([]byte(copies[0].Data), time.UTC)
	if !ok || !occ.Start.Equal(moved.Start) {
		t.Fatal("late hook restored the old invitation")
	}
	// A second update by the owner must reach the extra guest only.
	start := moved.Start.Add(time.Hour)
	r.edit(t, func(c *ical.Component) {
		c.Props.SetDateTime(ical.PropDateTimeStart, start)
		c.Props.SetDateTime(ical.PropDateTimeEnd, start.Add(30*time.Minute))
	})
	m = r.sent(t, sched.MethodRequest)
	occ, ok = pim.FirstOccurrence(m.Calendar, time.UTC)
	if !ok || !occ.Start.Equal(start) {
		t.Fatal("guest missed the owner's move")
	}
	if _, err := r.service.CancelByToken(r.ctx, r.token); err != nil {
		t.Fatal(err)
	}
	r.s.Changed(r.ctx, initial)
	r.sent(t, sched.MethodCancel)
	copies, err = r.p.CopiesOf(r.ctx, bob.ID, initial.New.UID)
	if err != nil || len(copies) != 1 || !strings.Contains(copies[0].Data, "STATUS:CANCELLED") {
		t.Fatal("local guest kept an active copy after cancellation", err)
	}
}

func TestBookingGuestWaitingRequests(t *testing.T) {
	for _, action := range []string{"owner delete", "visitor cancel", "remove guest", "cancel event"} {
		t.Run(action, func(t *testing.T) {
			r := reserve(t, false)
			initial := r.invite(t, extraGuest)
			// A job created by the previous release has only the mail
			// and might still hold the private organiser's copy.
			legacy := mail.Message{To: r.booking.Email, ReplyTo: r.owner.Email, Method: sched.MethodRequest,
				Calendar: []byte(initial.New.Data), Text: "ConfidentialAnswer"}
			payload, err := json.Marshal(map[string]any{"message": legacy})
			if err != nil {
				t.Fatal(err)
			}
			switch action {
			case "owner delete":
				err = r.p.DeleteObject(r.ctx, r.owner, r.calendar, r.booking.EventURI, pim.Put{Origin: "web"})
			case "visitor cancel":
				_, err = r.service.CancelByToken(r.ctx, r.token)
			case "remove guest":
				r.edit(t, func(c *ical.Component) {
					c.Props[ical.PropAttendee] = c.Props[ical.PropAttendee][:1]
				})
			case "cancel event":
				r.edit(t, func(c *ical.Component) { c.Props.SetText(ical.PropStatus, "CANCELLED") })
			}
			if err != nil {
				t.Fatal(err)
			}
			r.s.Changed(r.ctx, initial)
			if err := r.jobs.kinds["pim.imip"].Handler(r.ctx, payload); err != nil {
				t.Fatal(err)
			}
			r.sent(t, sched.MethodCancel)
		})
	}
}

func TestBookingGuestAddressAndUID(t *testing.T) {
	r := reserve(t, false)
	initial := r.invite(t, extraGuest)
	other, err := r.p.CreateCollection(r.ctx, r.owner, pim.NewCollection{Kind: pim.KindCalendar, Name: "Other"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.p.MoveObject(r.ctx, r.owner, r.calendar, r.booking.EventURI, other, "moved.ics"); err != nil {
		t.Fatal(err)
	}
	// Address-only moves keep the pending request. A delayed hook at
	// the old address must never fall back to ordinary scheduling.
	r.s.Changed(r.ctx, initial)
	r.sent(t, sched.MethodRequest)
	// An unrelated imported copy with the same UID stays silent. The
	// owner can edit this separate event and schedule it normally.
	data := strings.Replace(event("20310201T100000Z", "Training", "other@outside.test"), "meet-1", initial.New.UID, 1)
	data = strings.Replace(data, "ada@example.org", r.owner.Email, 1)
	if _, _, err = r.p.PutObject(r.ctx, r.owner, r.calendar, "import.ics", []byte(strings.ReplaceAll(data, "\n", "\r\n")), pim.Put{Origin: pim.OriginImport}); err != nil {
		t.Fatal(err)
	}
	if r.jobs.run(t, "pim.imip") != 0 {
		t.Fatal("import sent a message")
	}
	if err = r.put(r.owner, r.calendar, "import.ics", strings.Replace(data, "Training", "Adjusted training", 1)); err != nil {
		t.Fatal(err)
	}
	r.jobs.run(t, "pim.imip")
	sent := r.mail.take()
	if len(sent) != 1 || sent[0].To != "other@outside.test" || !strings.Contains(sent[0].Subject, "Adjusted training") {
		t.Fatal("booking changed scheduling for a separate event")
	}
}

// A visitor with a Hearth account still hears only from Appointments.
// A second address belonging to that same person is not an extra guest.
func TestBookingGuestLocalVisitor(t *testing.T) {
	r := reserve(t, false)
	member, err := r.us.Create(r.ctx, audit.Actor{}, users.NewUser{Username: "visitor", Password: "long enough password", Email: "visitor@outside.test"})
	if err != nil {
		t.Fatal(err)
	}
	visitor, err := r.p.UserByID(r.ctx, member.ID)
	if err != nil {
		t.Fatal(err)
	}
	visitor = r.mailbox(visitor, "alias@local.test")
	r.invite(t, visitor.Mailbox, extraGuest)
	r.sent(t, sched.MethodRequest)
	if entries, err := r.p.Inbox(r.ctx, visitor); err != nil || len(entries) != 0 {
		t.Fatal("visitor received an additional calendar invitation", err)
	}
}
