package appointments

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/auth/password"
	"hearth/internal/db/store"
	"hearth/internal/jobs"
	"hearth/internal/mail"
	"hearth/internal/notifications"
	"hearth/internal/pim"
	"hearth/internal/pim/sched"
	"hearth/internal/testenv"
	"hearth/internal/theming"
	"hearth/internal/users"
)

// fakeJobs keeps what was queued; run hands one kind to its handler.
type fakeJobs struct {
	mu    sync.Mutex
	kinds map[string]jobs.Kind
	queue []queued
	// refuse, when set, says why a job cannot be queued.
	refuse func(kind string) error
}

type queued struct {
	kind, key string
	payload   []byte
	at        time.Time
}

func (f *fakeJobs) Register(k jobs.Kind) { f.kinds[k.Name] = k }

// TakeWaiting takes a queued job back and answers its payload.
func (f *fakeJobs) TakeWaiting(_ context.Context, kind, key string) (json.RawMessage, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, q := range f.queue {
		if q.kind == kind && q.key == key {
			f.queue = append(f.queue[:i], f.queue[i+1:]...)
			return q.payload, true, nil
		}
	}
	return nil, false, nil
}

func (f *fakeJobs) Enqueue(_ context.Context, kind, key string, payload any, at time.Time) (int64, error) {
	raw, _ := json.Marshal(payload)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.refuse != nil {
		if err := f.refuse(kind); err != nil {
			return 0, err
		}
	}
	if key != "" {
		for i, q := range f.queue {
			if q.kind == kind && q.key == key {
				f.queue[i] = queued{kind, key, raw, at}
				return 1, nil
			}
		}
	}
	f.queue = append(f.queue, queued{kind, key, raw, at})
	return 1, nil
}

func (f *fakeJobs) take(kind string) []queued {
	f.mu.Lock()
	defer f.mu.Unlock()
	var mine, rest []queued
	for _, q := range f.queue {
		if q.kind == kind {
			mine = append(mine, q)
		} else {
			rest = append(rest, q)
		}
	}
	f.queue = rest
	return mine
}

func (f *fakeJobs) run(t *testing.T, kind string) int {
	t.Helper()
	mine := f.take(kind)
	for _, q := range mine {
		if err := f.kinds[kind].Handler(context.Background(), q.payload); err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
	}
	return len(mine)
}

type fakeMail struct {
	mu   sync.Mutex
	sent []mail.Message
	// err is what the mail server says instead of taking a mail.
	err error
}

func (m *fakeMail) Enabled() bool { return true }
func (m *fakeMail) Send(_ context.Context, msg mail.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	m.sent = append(m.sent, msg)
	return nil
}

func (m *fakeMail) take() []mail.Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := m.sent
	m.sent = nil
	return out
}

type fakeNotes struct {
	mu  sync.Mutex
	got []string
	// links are where each opens.
	links []string
}

func (n *fakeNotes) Notify(_ context.Context, _ *store.Queries, _ int64, _, subject, link string) (func(), error) {
	n.mu.Lock()
	n.got = append(n.got, subject)
	n.links = append(n.links, link)
	n.mu.Unlock()
	return func() {}, nil
}

type noSessions struct{}

func (noSessions) EndSessions(context.Context, int64, string) error { return nil }
func (noSessions) EndSyncDevices(context.Context, int64) error      { return nil }

// countLimiter lets n submissions through, then refuses.
type countLimiter struct{ left atomic.Int64 }

func (c *countLimiter) Allow(context.Context, string) (bool, error) { return c.left.Add(-1) >= 0, nil }

type env struct {
	t     *testing.T
	ctx   context.Context
	p     *pim.Service
	s     *Service
	jobs  *fakeJobs
	mail  *fakeMail
	notes *fakeNotes
	us    *users.Service
	mux   *http.ServeMux
	now   time.Time
	limit *countLimiter
}

// The clock of every test: Sunday 29 November 2026, 18:00 in Lagos.
var testNow = time.Date(2026, 11, 29, 17, 0, 0, 0, time.UTC)

func newEnv(t *testing.T) *env {
	pool := testenv.Postgres(t)
	fast := password.Params{MemoryKiB: 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	var e *env
	clock := func() time.Time { return e.now }
	e = &env{t: t, ctx: context.Background(), p: pim.New(pim.Deps{Pool: pool, Log: slog.Default(), Now: clock}),
		jobs: &fakeJobs{kinds: map[string]jobs.Kind{}}, mail: &fakeMail{}, notes: &fakeNotes{}, mux: http.NewServeMux(), now: testNow,
		us: users.New(pool, password.NewHasher(fast, 2, ""), noSessions{}, notifications.New(pool, nil, nil)), limit: &countLimiter{}}
	e.limit.left.Store(1 << 30)
	// Calendar's scheduling, as the server runs it: the poll's event
	// invites through it, and a booking's event must not.
	sched.New(sched.Deps{Pool: pool, PIM: e.p, Mailer: e.mail, Notes: e.notes, Jobs: e.jobs, Log: slog.Default(),
		Origin: "https://hearth.test", MasterKey: []byte("0123456789abcdef0123456789abcdef"), Now: clock}).Register()
	e.s = New(Deps{Pool: pool, PIM: e.p, Mailer: e.mail, Notes: e.notes, Jobs: e.jobs, Limit: e.limit, Log: slog.Default(),
		Origin: "https://hearth.test", MasterKey: []byte("0123456789abcdef0123456789abcdef"), Now: clock})
	e.s.Register()
	e.s.Mount(e.mux)
	return e
}

func (e *env) user(name, zone string) pim.User {
	u, err := e.us.Create(e.ctx, audit.Actor{}, users.NewUser{Username: name, Password: "long enough password", Email: name + "@hearth.test",
		DisplayName: strings.ToUpper(name[:1]) + name[1:]})
	if err != nil {
		e.t.Fatal(err)
	}
	pu, _ := e.p.UserByID(e.ctx, u.ID)
	if zone != "" {
		if err := e.p.SetTimeZone(e.ctx, pu, zone); err != nil {
			e.t.Fatal(err)
		}
		pu, _ = e.p.UserByID(e.ctx, u.ID)
	}
	return pu
}

func (e *env) calendar(u pim.User) pim.Collection {
	c, err := e.p.DefaultCalendar(e.ctx, u)
	if err != nil {
		e.t.Fatal(err)
	}
	return c
}

// page makes a booking page: weekdays 09:00 to 12:00 in Lagos, 30
// minutes, busy time from the owner's calendar.
func (e *env) page(u pim.User, mod func(*PageInput)) Page {
	cal := e.calendar(u)
	var w [7][]Span
	for d := time.Monday; d <= time.Friday; d++ {
		w[d] = []Span{{"09:00", "12:00"}}
	}
	in := PageInput{Title: "Office hours", Active: true, CalendarID: cal.ID, Rules: Rules{Durations: []int{30, 60}, Zone: "Africa/Lagos",
		Weekly: w, Horizon: 30, Step: 30, BusyCalendars: []int64{cal.ID}, Location: "Room 4", Link: "https://meet.example.net/abc",
		Questions: []Question{{Label: "What about?", Required: true}}, Reminder: 60,
		// Tests count the booker's mails; owner_mail_test.go turns these on.
		OwnerMailOff: true}}
	if mod != nil {
		mod(&in)
	}
	p, err := e.s.CreatePage(e.ctx, u, in)
	if err != nil {
		e.t.Fatal(err)
	}
	return p
}

func lagos(t *testing.T, s string) time.Time {
	t.Helper()
	loc, _ := time.LoadLocation("Africa/Lagos")
	v, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func (e *env) book(p Page, at string, name string) (Booking, string, error) {
	return e.s.Book(e.ctx, p.Slug, BookInput{Start: lagos(e.t, at), Minutes: 30, Name: name, Email: strings.ToLower(name) + "@hearth.test",
		Zone: "Asia/Kolkata", Answers: []string{"The plan"}})
}

func (e *env) eventData(u pim.User, b Booking) string {
	c, err := e.p.Collection(e.ctx, u, b.CalendarID)
	if err != nil {
		e.t.Fatal(err)
	}
	o, err := e.p.Object(e.ctx, u, c, b.EventURI)
	if err != nil {
		e.t.Fatalf("event: %v", err)
	}
	return o.Data
}

func (e *env) offered(p Page, minutes int) []time.Time {
	o, err := e.s.offerBySlug(e.ctx, p.Slug)
	if err != nil {
		e.t.Fatal(err)
	}
	got, err := e.s.slots(e.ctx, o, minutes, e.now, e.now.AddDate(1, 0, 1), nil)
	if err != nil {
		e.t.Fatal(err)
	}
	return got
}

func has(ts []time.Time, at time.Time) bool {
	for _, t := range ts {
		if t.Equal(at) {
			return true
		}
	}
	return false
}

func TestBookingWritesEventAndMail(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	p := e.page(ada, nil)
	if !has(e.offered(p, 30), lagos(t, "2026-11-30 09:00")) {
		t.Fatal("Monday 09:00 not offered")
	}
	b, token, err := e.book(p, "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	// The event in Ada's calendar: Sam attending, accepted, in Lagos time.
	data := e.eventData(ada, b)
	for _, want := range []string{"SUMMARY:Office hours: Sam", "DTSTART;TZID=Africa/Lagos:20261130T090000", "mailto:sam@hearth.test",
		"PARTSTAT=ACCEPTED", "ORGANIZER;CN=Ada:mailto:ada@hearth.test", "What about?", "TRIGGER:-PT60M"} {
		if !strings.Contains(data, want) {
			t.Fatalf("event lacks %q:\n%s", want, data)
		}
	}
	// Calendar sent no invitation of its own; ours went: the time in
	// Sam's zone, the links, the event attached as an invitation.
	if n := e.jobs.run(t, "pim.imip"); n != 0 {
		t.Fatalf("calendar sent %d invitations of its own", n)
	}
	if n := e.jobs.run(t, kindMail); n != 1 {
		t.Fatalf("%d booking mails", n)
	}
	m := e.mail.take()[0]
	if m.To != "sam@hearth.test" || m.ReplyTo != "ada@hearth.test" || m.Method != "REQUEST" || !strings.Contains(m.Subject, "Office hours with Ada") ||
		!strings.Contains(m.Text, "13:30 to 14:00 (Asia/Kolkata)") || !strings.Contains(m.Text, "https://hearth.test/p/booking/"+token) ||
		!strings.Contains(string(m.Calendar), "METHOD:REQUEST") {
		t.Fatalf("mail: %+v\n%s", m, m.Text)
	}
	// The time is gone for everyone; Ada heard of it.
	if has(e.offered(p, 30), lagos(t, "2026-11-30 09:00")) || has(e.offered(p, 60), lagos(t, "2026-11-30 08:30")) {
		t.Fatal("a booked time is still offered")
	}
	if len(e.notes.got) != 1 || !strings.Contains(e.notes.got[0], "Sam booked Office hours") {
		t.Fatalf("notes: %v", e.notes.got)
	}
	// Booking it again is refused.
	if _, _, err := e.book(p, "2026-11-30 09:00", "Bo"); !errors.Is(err, ErrSlotTaken) {
		t.Fatalf("second booking: %v", err)
	}
	// The link opens it.
	got, movable, err := e.s.BookingByToken(e.ctx, token)
	if err != nil || got.ID != b.ID || !movable {
		t.Fatalf("by token: %v %v", got, err)
	}
	if _, _, err := e.s.BookingByToken(e.ctx, token+"x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a wrong token: %v", err)
	}
}

func TestBookingRefusals(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	p := e.page(ada, nil)
	at := lagos(t, "2026-11-30 10:00")
	for name, in := range map[string]BookInput{
		"placeholder": {Start: at, Minutes: 30, Name: "Sam", Email: "sam@example.org", Answers: []string{"x"}},
		"no answer":   {Start: at, Minutes: 30, Name: "Sam", Email: "sam@hearth.test"},
		"no name":     {Start: at, Minutes: 30, Email: "sam@hearth.test", Answers: []string{"x"}},
		"length":      {Start: at, Minutes: 45, Name: "Sam", Email: "sam@hearth.test", Answers: []string{"x"}},
		"off step":    {Start: at.Add(10 * time.Minute), Minutes: 30, Name: "Sam", Email: "sam@hearth.test", Answers: []string{"x"}},
		"weekend":     {Start: lagos(t, "2026-12-05 10:00"), Minutes: 30, Name: "Sam", Email: "sam@hearth.test", Answers: []string{"x"}},
		"past":        {Start: lagos(t, "2026-11-27 10:00"), Minutes: 30, Name: "Sam", Email: "sam@hearth.test", Answers: []string{"x"}},
		"horizon":     {Start: lagos(t, "2027-01-04 10:00"), Minutes: 30, Name: "Sam", Email: "sam@hearth.test", Answers: []string{"x"}},
	} {
		if _, _, err := e.s.Book(e.ctx, p.Slug, in); err == nil {
			t.Errorf("%s: booked", name)
		}
	}
	// An inactive page takes none.
	in := PageInput{Slug: p.Slug, Title: p.Title, Active: false, CalendarID: p.CalendarID, Rules: p.Rules}
	if _, err := e.s.UpdatePage(e.ctx, ada, p.ID, in); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.book(p, "2026-11-30 10:00", "Sam"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("inactive: %v", err)
	}
	// Someone else cannot change Ada's page, nor take its address.
	bo := e.user("bo", "")
	if _, err := e.s.UpdatePage(e.ctx, bo, p.ID, in); err == nil {
		t.Fatal("Bo changed Ada's page")
	}
	in.CalendarID = e.calendar(bo).ID
	in.Rules.BusyCalendars = nil
	if _, err := e.s.CreatePage(e.ctx, bo, in); !errors.Is(err, ErrSlugTaken) {
		t.Fatalf("taken address: %v", err)
	}
	// Nor write bookings into Ada's calendar.
	in.Slug, in.CalendarID = "", p.CalendarID
	if _, err := e.s.CreatePage(e.ctx, bo, in); err == nil {
		t.Fatal("Bo's page writes into Ada's calendar")
	}
}

// Two people booking the last free time at once: exactly one wins.
//
// The protection is ApptLockOwner in Book: with that line taken out,
// this test fails in its first round (shown 2026-11-26: "round 0: 2 won,
// 6 refused"), because each check sees no booking before either writes.
func TestLastSlotRace(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	// One free time in all: Monday 09:00 to 09:30.
	p := e.page(ada, func(in *PageInput) {
		var w [7][]Span
		w[time.Monday] = []Span{{"09:00", "09:30"}}
		in.Rules.Weekly, in.Rules.Horizon = w, 2
	})
	rounds := 10
	if testing.Short() {
		rounds = 3
	}
	for round := 0; round < rounds; round++ {
		const racers = 8
		var wins, taken atomic.Int32
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := 0; i < racers; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				_, _, err := e.s.Book(e.ctx, p.Slug, BookInput{Start: lagos(t, "2026-11-30 09:00"), Minutes: 30,
					Name: "Racer", Email: "racer" + strconv.Itoa(i) + "@hearth.test", Answers: []string{"x"}})
				switch {
				case err == nil:
					wins.Add(1)
				case errors.Is(err, ErrSlotTaken):
					taken.Add(1)
				default:
					t.Errorf("racer %d: %v", i, err)
				}
			}(i)
		}
		close(start)
		wg.Wait()
		if wins.Load() != 1 || taken.Load() != racers-1 {
			t.Fatalf("round %d: %d won, %d refused", round, wins.Load(), taken.Load())
		}
		// One event in the calendar, then free the time for the next round.
		bs, _ := e.s.Bookings(e.ctx, ada)
		if len(bs) != 1 {
			t.Fatalf("round %d: %d bookings", round, len(bs))
		}
		if _, err := e.s.CancelOwn(e.ctx, ada, bs[0].ID); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBusyCalendarsAndBuffers(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	cal := e.calendar(ada)
	other, err := e.p.CreateCollection(e.ctx, ada, pim.NewCollection{Kind: pim.KindCalendar, Name: "Side", Components: []string{pim.CompEvent}})
	if err != nil {
		t.Fatal(err)
	}
	p := e.page(ada, func(in *PageInput) { in.Rules.BufferAfter = 30 })
	put := func(c pim.Collection, uid, start, end, extra string) {
		data := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//t//EN\r\nBEGIN:VEVENT\r\nUID:" + uid + "\r\nDTSTAMP:20261101T000000Z\r\nDTSTART:" + start +
			"\r\nDTEND:" + end + "\r\nSUMMARY:x\r\n" + extra + "END:VEVENT\r\nEND:VCALENDAR\r\n"
		if _, _, err := e.p.PutObject(e.ctx, ada, c, uid+".ics", []byte(data), pim.Put{Origin: "dav"}); err != nil {
			t.Fatal(err)
		}
	}
	// 10:00 to 10:30 Lagos busy in her calendar; 11:00 marked free; a
	// side calendar not checked holds 11:30.
	put(cal, "busy", "20261130T090000Z", "20261130T093000Z", "")
	put(cal, "free", "20261130T100000Z", "20261130T103000Z", "TRANSP:TRANSPARENT\r\n")
	put(other, "side", "20261130T103000Z", "20261130T110000Z", "")
	got := e.offered(p, 30)
	for at, want := range map[string]bool{
		"2026-11-30 09:00": true,  // ends 09:30, its buffer to 10:00 touches the busy time
		"2026-11-30 09:30": false, // its buffer runs into 10:00
		"2026-11-30 10:00": false, // busy
		"2026-11-30 10:30": true,
		"2026-11-30 11:00": true, // transparent
		"2026-11-30 11:30": true, // the side calendar is not checked
	} {
		if has(got, lagos(t, at)) != want {
			t.Errorf("%s offered: %v, want %v", at, !want, want)
		}
	}
	// Checked, the side calendar holds 11:30.
	in := PageInput{Slug: p.Slug, Title: p.Title, Active: true, CalendarID: p.CalendarID, Rules: p.Rules}
	in.Rules.BusyCalendars = []int64{cal.ID, other.ID}
	if _, err := e.s.UpdatePage(e.ctx, ada, p.ID, in); err != nil {
		t.Fatal(err)
	}
	if has(e.offered(p, 30), lagos(t, "2026-11-30 11:30")) {
		t.Fatal("11:30 offered though the side calendar holds it")
	}
	// A deleted calendar no longer holds time and breaks nothing.
	if err := e.p.DeleteCollection(e.ctx, ada, other.ID); err != nil {
		t.Fatal(err)
	}
	if !has(e.offered(p, 30), lagos(t, "2026-11-30 11:30")) {
		t.Fatal("a deleted calendar still holds time")
	}
	// And the page can still be changed, or switched off.
	in.Active = false
	if p, err = e.s.UpdatePage(e.ctx, ada, p.ID, in); err != nil || p.Active || len(p.Rules.BusyCalendars) != 1 || p.Rules.BusyCalendars[0] != cal.ID {
		t.Fatalf("a page whose calendar is gone: %+v, %v", p, err)
	}
}

func TestMaxPerDay(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	p := e.page(ada, func(in *PageInput) { in.Rules.MaxPerDay = 2 })
	for _, at := range []string{"2026-11-30 09:00", "2026-11-30 11:00"} {
		if _, _, err := e.book(p, at, "Sam"); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := e.book(p, "2026-11-30 10:00", "Bo"); !errors.Is(err, ErrSlotTaken) {
		t.Fatalf("third on a day of two: %v", err)
	}
	for _, s := range e.offered(p, 30) {
		if s.Before(lagos(t, "2026-12-01 00:00")) {
			t.Fatalf("Monday still offers %s", s)
		}
	}
	if _, _, err := e.book(p, "2026-12-01 10:00", "Bo"); err != nil {
		t.Fatalf("Tuesday: %v", err)
	}
}

func TestRescheduleAndCancel(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	p := e.page(ada, nil)
	b, token, err := e.book(p, "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	e.jobs.run(t, kindMail)
	e.mail.take()
	// Moving onto another booking's time is refused; onto a free one, done.
	if _, _, err := e.book(p, "2026-11-30 10:00", "Bo"); err != nil {
		t.Fatal(err)
	}
	e.jobs.run(t, kindMail)
	e.mail.take()
	if _, err := e.s.Reschedule(e.ctx, token, lagos(t, "2026-11-30 10:00")); !errors.Is(err, ErrSlotTaken) {
		t.Fatalf("onto Bo's time: %v", err)
	}
	// Onto a free time: the event moves with it.
	moved, err := e.s.Reschedule(e.ctx, token, lagos(t, "2026-11-30 11:00"))
	if err != nil {
		t.Fatal(err)
	}
	if !moved.Start.Equal(lagos(t, "2026-11-30 11:00")) {
		t.Fatalf("moved to %s", moved.Start)
	}
	data := e.eventData(ada, moved)
	if !strings.Contains(data, "DTSTART;TZID=Africa/Lagos:20261130T110000") || !strings.Contains(data, "SEQUENCE:1") {
		t.Fatalf("event not moved:\n%s", data)
	}
	e.jobs.run(t, kindMail)
	ms := e.mail.take()
	if len(ms) != 1 || !strings.HasPrefix(ms[0].Subject, "Moved:") || !strings.Contains(string(ms[0].Calendar), "SEQUENCE:1") {
		t.Fatalf("move mail: %+v", ms)
	}
	if has(e.offered(p, 30), lagos(t, "2026-11-30 11:00")) || !has(e.offered(p, 30), lagos(t, "2026-11-30 09:00")) {
		t.Fatal("the times did not follow the move")
	}
	// The reminder planned for 09:00 finds the booking moved and stays
	// silent; the one for 11:00 (the same key, moved) is the one left.
	if js := e.jobs.take(kindReminder); len(js) != 2 {
		t.Fatalf("%d reminders waiting", len(js))
	}
	// Cancelling takes the event out and tells Sam; twice changes nothing.
	if _, err := e.s.CancelByToken(e.ctx, token); err != nil {
		t.Fatal(err)
	}
	c, _ := e.p.Collection(e.ctx, ada, b.CalendarID)
	if _, err := e.p.Object(e.ctx, ada, c, b.EventURI); !errors.Is(err, pim.ErrNotFound) {
		t.Fatalf("event still there: %v", err)
	}
	if _, err := e.s.CancelByToken(e.ctx, token); err != nil {
		t.Fatal(err)
	}
	e.jobs.run(t, kindMail)
	ms = e.mail.take()
	if len(ms) != 1 || ms[0].Method != "CANCEL" || !strings.Contains(ms[0].Text, "You cancelled") {
		t.Fatalf("cancel mail: %+v", ms)
	}
	if !has(e.offered(p, 30), lagos(t, "2026-11-30 11:00")) {
		t.Fatal("a cancelled time is not offered again")
	}
	if _, err := e.s.Reschedule(e.ctx, token, lagos(t, "2026-11-30 11:30")); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("moving a cancelled booking: %v", err)
	}
}

func TestReminder(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	p := e.page(ada, nil)
	if _, _, err := e.book(p, "2026-11-30 09:00", "Sam"); err != nil {
		t.Fatal(err)
	}
	e.jobs.run(t, kindMail)
	e.mail.take()
	js := e.jobs.take(kindReminder)
	if len(js) != 1 || !js[0].at.Equal(lagos(t, "2026-11-30 08:00")) {
		t.Fatalf("reminder: %+v", js)
	}
	e.now = lagos(t, "2026-11-30 08:00")
	if err := e.jobs.kinds[kindReminder].Handler(e.ctx, js[0].payload); err != nil {
		t.Fatal(err)
	}
	e.jobs.run(t, kindMail)
	ms := e.mail.take()
	if len(ms) != 1 || !strings.HasPrefix(ms[0].Subject, "Reminder:") || ms[0].Calendar != nil || !strings.Contains(ms[0].Text, "/p/booking/") {
		t.Fatalf("reminder mail: %+v", ms)
	}
}

// What the owner does in Calendar follows through: moving the event moves
// the booking, deleting it cancels the booking.
func TestOwnerChangesInCalendar(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	p := e.page(ada, nil)
	b, _, err := e.book(p, "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	c, _ := e.p.Collection(e.ctx, ada, b.CalendarID)
	o, _ := e.p.Object(e.ctx, ada, c, b.EventURI)
	moved := strings.Replace(strings.Replace(o.Data, "20261130T090000", "20261201T100000", 1), "20261130T093000", "20261201T103000", 1)
	if _, _, err := e.p.PutObject(e.ctx, ada, c, b.EventURI, []byte(moved), pim.Put{IfMatch: o.ETag, Origin: "web"}); err != nil {
		t.Fatal(err)
	}
	bs, _ := e.s.Bookings(e.ctx, ada)
	if len(bs) != 1 || !bs[0].Start.Equal(lagos(t, "2026-12-01 10:00")) {
		t.Fatalf("booking did not follow: %+v", bs)
	}
	if err := e.p.DeleteObject(e.ctx, ada, c, b.EventURI, pim.Put{Origin: "web"}); err != nil {
		t.Fatal(err)
	}
	if bs, _ := e.s.Bookings(e.ctx, ada); len(bs) != 0 {
		t.Fatalf("booking not cancelled: %+v", bs)
	}
}

func TestPolls(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	cal := e.calendar(ada)
	opts := []Interval{{lagos(t, "2026-12-02 10:00"), lagos(t, "2026-12-02 11:00")}, {lagos(t, "2026-12-03 15:00"), lagos(t, "2026-12-03 16:00")}}
	p, err := e.s.CreatePoll(e.ctx, ada, PollInput{Title: "Planning", Location: "Room 4", Zone: "Africa/Lagos", CalendarID: cal.ID, Options: opts})
	if err != nil {
		t.Fatal(err)
	}
	first, second := p.Options[0].ID, p.Options[1].ID
	vote := func(tok, name, email string, a, b string) string {
		t.Helper()
		v, err := e.s.Vote(e.ctx, p.Token, tok, VoteInput{Name: name, Email: email, Answers: map[int64]string{first: a, second: b}})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	samTok := vote("", "Sam", "sam@hearth.test", "yes", "no")
	vote("", "Bo", "bo@hearth.test", "maybe", "yes")
	vote("", "Cy", "", "yes", "yes")                       // no address: answers, is not invited
	vote("", "Di", "di@hearth.test", "no", "yes")          // said no to the first: not invited to it
	vote(samTok, "Sam", "sam@hearth.test", "yes", "maybe") // Sam changes their answers
	if _, err := e.s.Vote(e.ctx, p.Token, "", VoteInput{Name: "Ex", Email: "ex@example.org"}); !errors.Is(err, ErrBadEmail) {
		t.Fatalf("placeholder address: %v", err)
	}
	got, err := e.s.PollFor(e.ctx, ada, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.People) != 4 || got.Options[0].Yes != 2 || got.Options[0].Maybe != 1 || got.Options[1].Yes != 3 || got.Options[1].Maybe != 1 {
		t.Fatalf("tally: %+v", got)
	}
	// Bo cannot see or close Ada's poll.
	bo := e.user("bo", "")
	if _, err := e.s.PollFor(e.ctx, bo, p.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Bo reads Ada's poll: %v", err)
	}
	if _, err := e.s.Schedule(e.ctx, bo, p.ID, first); err == nil {
		t.Fatal("Bo closed Ada's poll")
	}
	closed, err := e.s.Schedule(e.ctx, ada, p.ID, first)
	if err != nil {
		t.Fatal(err)
	}
	if !closed.Closed || closed.Chosen != first {
		t.Fatalf("not closed: %+v", closed)
	}
	// The event invites Sam and Bo; Calendar's scheduling mailed them
	// (Bo has an account here: the invitation reaches his calendar).
	views, err := e.p.Views(e.ctx, ada, []pim.Collection{cal}, lagos(t, "2026-12-02 00:00"), lagos(t, "2026-12-03 00:00"))
	if err != nil || len(views) != 1 {
		t.Fatalf("event: %v %v", views, err)
	}
	if n := e.jobs.run(t, "pim.imip"); n != 1 {
		t.Fatalf("%d invitations by mail", n)
	}
	ms := e.mail.take()
	if len(ms) != 1 || ms[0].To != "sam@hearth.test" || ms[0].Method != "REQUEST" {
		t.Fatalf("invitations: %+v", ms)
	}
	boCal := e.calendar(bo)
	if vs, _ := e.p.Views(e.ctx, bo, []pim.Collection{boCal}, lagos(t, "2026-12-02 00:00"), lagos(t, "2026-12-03 00:00")); len(vs) != 1 {
		t.Fatalf("Bo's copy: %v", vs)
	}
	if _, err := e.s.Vote(e.ctx, p.Token, "", VoteInput{Name: "Late"}); !errors.Is(err, ErrClosed) {
		t.Fatalf("vote on a closed poll: %v", err)
	}
	if _, err := e.s.Schedule(e.ctx, ada, p.ID, second); !errors.Is(err, ErrClosed) {
		t.Fatalf("closing twice: %v", err)
	}
}

// The public pages, through HTTP as a browser sees them.
func TestPublicPages(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	p := e.page(ada, nil)
	get := func(path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		e.mux.ServeHTTP(w, r)
		return w
	}
	post := func(path string, form url.Values, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		e.mux.ServeHTTP(w, r)
		return w
	}
	// The first month with a free day, in India's time when asked; then
	// that day's times.
	w := get("/p/book/" + p.Slug + "?tz=Asia%2FKolkata")
	body := w.Body.String()
	if w.Code != 200 || !strings.Contains(body, `aria-label="Monday 30 November, 6 free times"`) || strings.Contains(body, `class="slot"`) || !strings.Contains(body, `data-zone="Asia/Kolkata" data-fixed`) {
		t.Fatalf("book page %d:\n%s", w.Code, body)
	}
	w = get("/p/book/" + p.Slug + "?tz=Asia%2FKolkata&d=2026-11-30")
	body = w.Body.String()
	if w.Code != 200 || !strings.Contains(body, ">Monday 30 November</h2>") || !strings.Contains(body, ">13:30</a>") {
		t.Fatalf("book page %d:\n%s", w.Code, body)
	}
	// The inlined style and script are exactly what the policy hashes.
	csp := w.Header().Get("Content-Security-Policy")
	if !strings.Contains(body, "<style>"+theming.LookOf(theming.Effective{}).CSS+publicCSS+"</style>") || !strings.Contains(body, "<script>"+publicJS+"</script>") || !strings.Contains(csp, "script-src 'sha256-") {
		t.Fatal("the inlined style or script differs from what the policy allows")
	}
	slot := lagos(t, "2026-11-30 09:00").Unix()
	form := "/p/book/" + p.Slug + "/" + strconv.FormatInt(slot, 10) + "?tz=Asia%2FKolkata&len=30"
	if w := get(form); w.Code != 200 || !strings.Contains(w.Body.String(), "Monday 30 November 2026, 13:30 – 14:00 (Asia/Kolkata)") {
		t.Fatalf("form %d:\n%s", w.Code, w.Body.String())
	}
	revision := renderedRevision(t, e, form, "pageRevision").Get("pageRevision")
	// A required question left out: the form again, with what was typed.
	w = post(form, url.Values{"pageRevision": {revision}, "name": {"Sam"}, "email": {"sam@hearth.test"}, "tz": {"Asia/Kolkata"}}, nil)
	if w.Code != 422 || !strings.Contains(w.Body.String(), `value="sam@hearth.test"`) {
		t.Fatalf("missing answer %d:\n%s", w.Code, w.Body.String())
	}
	w = post(form, url.Values{"pageRevision": {revision}, "name": {"Sam"}, "email": {"sam@hearth.test"}, "q0": {"Plans"}, "tz": {"Asia/Kolkata"}}, nil)
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), "/p/booking/") {
		t.Fatalf("booking %d %s", w.Code, w.Header().Get("Location"))
	}
	manage := w.Header().Get("Location")
	if w := get(manage); w.Code != 200 || !strings.Contains(w.Body.String(), "Booked") || !strings.Contains(w.Body.String(), ">Reschedule</a>") {
		t.Fatalf("booking page %d:\n%s", w.Code, w.Body.String())
	}
	// The same time again: taken.
	if w := post(form, url.Values{"pageRevision": {revision}, "name": {"Bo"}, "email": {"bo@hearth.test"}, "q0": {"x"}}, nil); w.Code != 409 || !strings.Contains(w.Body.String(), "Choose another time") {
		t.Fatalf("taken %d", w.Code)
	}
	tok := strings.TrimPrefix(strings.SplitN(manage, "?", 2)[0], "/p/booking/")
	if w := get("/p/booking/" + tok + "/event.ics"); w.Code != 200 || !strings.Contains(w.Body.String(), "BEGIN:VEVENT") {
		t.Fatalf("ics %d", w.Code)
	}
	// A GET never cancels (mail scanners open links); the button does.
	confirm := renderedRevision(t, e, "/p/booking/"+tok+"?cancel=1", "moveRevision")
	if bs, _ := e.s.Bookings(e.ctx, ada); len(bs) != 1 {
		t.Fatal("a GET cancelled")
	}
	if w := post("/p/booking/"+tok+"/cancel", confirm, nil); w.Code != http.StatusSeeOther {
		t.Fatalf("cancel %d", w.Code)
	}
	if bs, _ := e.s.Bookings(e.ctx, ada); len(bs) != 0 {
		t.Fatal("not cancelled")
	}
	// The limit: past it, a booking is refused with 429.
	e.limit.left.Store(0)
	if w := post(form, url.Values{"pageRevision": {revision}, "name": {"Bo"}, "email": {"bo@hearth.test"}, "q0": {"x"}}, nil); w.Code != http.StatusTooManyRequests {
		t.Fatalf("over the limit %d", w.Code)
	}
	e.limit.left.Store(1 << 30)
	// The zone chooser goes back only to a public page here.
	for _, to := range []string{"https://evil.test/p/x", "//evil.test/p/x", "/api/v1/me"} {
		if w := get("/p/zones?to=" + url.QueryEscape(to)); w.Code != 404 {
			t.Fatalf("zones to %s: %d", to, w.Code)
		}
	}
	if w := get("/p/zones?to=" + url.QueryEscape("/p/book/"+p.Slug+"?len=30")); w.Code != 200 || !strings.Contains(w.Body.String(), "tz=Africa%2FLagos") {
		t.Fatalf("zones %d", w.Code)
	}
	// A poll: answer, come back with the cookie, change the answer.
	cal := e.calendar(ada)
	poll, err := e.s.CreatePoll(e.ctx, ada, PollInput{Title: "Planning", Zone: "Africa/Lagos", CalendarID: cal.ID,
		Options: []Interval{{lagos(t, "2026-12-02 10:00"), lagos(t, "2026-12-02 11:00")}}})
	if err != nil {
		t.Fatal(err)
	}
	opt := "o" + strconv.FormatInt(poll.Options[0].ID, 10)
	w = post("/p/poll/"+poll.Token, url.Values{"name": {"Sam"}, opt: {"yes"}}, nil)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("vote %d:\n%s", w.Code, w.Body.String())
	}
	cookie := w.Result().Cookies()[0]
	r := httptest.NewRequest(http.MethodGet, "/p/poll/"+poll.Token+"?tz=Africa%2FLagos", nil)
	r.AddCookie(cookie)
	rw := httptest.NewRecorder()
	e.mux.ServeHTTP(rw, r)
	if !strings.Contains(rw.Body.String(), `value="Sam"`) || !strings.Contains(rw.Body.String(), "1 yes · 0 maybe") || !strings.Contains(rw.Body.String(), `value="yes" checked`) {
		t.Fatalf("poll page:\n%s", rw.Body.String())
	}
	post("/p/poll/"+poll.Token, url.Values{"name": {"Sam"}, opt: {"maybe"}}, cookie)
	got, _ := e.s.PollFor(e.ctx, ada, poll.ID)
	if len(got.People) != 1 || got.Options[0].Maybe != 1 {
		t.Fatalf("changed answer: %+v", got)
	}
}

func TestBookingDAVReplacement(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	page := e.page(ada, nil)
	b, tok, err := e.book(page, "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	c := e.calendar(ada)
	other, err := e.p.CreateCollection(e.ctx, ada, pim.NewCollection{Kind: pim.KindCalendar, Name: "Other", Components: []string{pim.CompEvent}})
	if err != nil {
		t.Fatal(err)
	}
	source, err := e.p.Object(e.ctx, ada, c, b.EventURI)
	if err != nil {
		t.Fatal(err)
	}
	copyObj, _, err := e.p.PutObject(e.ctx, ada, other, "duplicate.ics", []byte(source.Data), pim.Put{Origin: pim.OriginImport, IfNoneMatch: true})
	if err != nil {
		t.Fatal(err)
	}
	check := func(status string) {
		t.Helper()
		got, _, err := e.s.BookingByToken(e.ctx, tok)
		if err != nil || got.Status != status || got.CalendarID != c.ID || got.EventURI != b.EventURI {
			t.Fatalf("want %s at original address, got %s: %v", status, got.Status, err)
		}
	}
	if _, replaced, err := e.p.MoveObjectWith(e.ctx, ada, other, copyObj.URI, c, b.EventURI, pim.Move{Overwrite: true}); err != nil || !replaced {
		t.Fatalf("same UID replacement: %v %v", replaced, err)
	}
	check("booked")
	unrelated, err := e.p.CreateEvent(e.ctx, ada, other, pim.Event{Title: "Other", Start: "2026-11-30T14:00:00", End: "2026-11-30T15:00:00", TimeZone: "Africa/Lagos"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.p.MoveObjectWith(e.ctx, ada, other, unrelated.URI, c, b.EventURI, pim.Move{Overwrite: true, IfMatch: "stale"}); !errors.Is(err, pim.ErrPrecondition) {
		t.Fatalf("stale replacement: %v", err)
	}
	check("booked")
	if _, replaced, err := e.p.MoveObjectWith(e.ctx, ada, other, unrelated.URI, c, b.EventURI, pim.Move{Overwrite: true, IfMatch: unrelated.ETag}); err != nil || !replaced {
		t.Fatalf("unrelated replacement: %v %v", replaced, err)
	}
	check("cancelled")
}

// A downloaded event shares its UID with the booking. Neither importing,
// editing nor deleting that copy is an instruction to the organiser.
func TestBookingFollowsOnlyOriginalEvent(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	bo := e.user("bo", "Africa/Lagos")
	page := e.page(ada, nil)
	b, tok, err := e.book(page, "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/p/booking/"+tok+"/event.ics", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("download: %d", w.Code)
	}
	copyCal := e.calendar(bo)
	copyObj, _, err := e.p.PutObject(e.ctx, bo, copyCal, b.EventURI, w.Body.Bytes(), pim.Put{Origin: pim.OriginImport, IfNoneMatch: true})
	if err != nil {
		t.Fatal(err)
	}
	check := func(calendar int64, uri, status string) {
		t.Helper()
		got, _, err := e.s.BookingByToken(e.ctx, tok)
		if err != nil || got.Status != status || got.CalendarID != calendar || got.EventURI != uri || !got.Start.Equal(b.Start) {
			t.Fatalf("expected %d / %s %s at %s, got %+v: %v", calendar, uri, status, b.Start, got, err)
		}
	}
	// Check the URI too. An event with the same UID and a different
	// address in the original calendar must not cancel this booking.
	wrong := copyObj
	wrong.URI = "another.ics"
	e.s.Changed(e.ctx, pim.Change{Actor: ada, Collection: e.calendar(ada), Old: &wrong, Origin: "web"})
	check(b.CalendarID, b.EventURI, "booked")
	edited := strings.ReplaceAll(copyObj.Data, "20261130", "20261201")
	if edited == copyObj.Data {
		t.Fatal("no date in downloaded calendar")
	}
	if _, _, err := e.p.PutObject(e.ctx, bo, copyCal, copyObj.URI, []byte(edited), pim.Put{Origin: pim.OriginImport, IfMatch: copyObj.ETag}); err != nil {
		t.Fatal(err)
	}
	check(b.CalendarID, b.EventURI, "booked")
	if err := e.p.DeleteObject(e.ctx, bo, copyCal, copyObj.URI, pim.Put{Origin: "web"}); err != nil {
		t.Fatal(err)
	}
	check(b.CalendarID, b.EventURI, "booked")
	side, err := e.p.CreateCollection(e.ctx, ada, pim.NewCollection{Kind: pim.KindCalendar, Name: "Side", Components: []string{pim.CompEvent}})
	if err != nil {
		t.Fatal(err)
	}
	const dst = "moved.ics"
	if _, err := e.p.MoveObject(e.ctx, ada, e.calendar(ada), b.EventURI, side, dst); err != nil {
		t.Fatal(err)
	}
	check(side.ID, dst, "booked")
	if err := e.p.DeleteObject(e.ctx, ada, side, dst, pim.Put{Origin: "web"}); err != nil {
		t.Fatal(err)
	}
	check(side.ID, dst, "cancelled")
	if _, err := e.s.Reschedule(e.ctx, tok, lagos(t, "2026-12-01 10:00")); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("rescheduling cancelled booking: %v", err)
	}
}

// A stale caller may still hold the booked row after another caller
// cancelled it. Returning the stale status or mailing twice is wrong.
func TestCancelAfterCancellation(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	p := e.page(ada, nil)
	_, tok, err := e.book(p, "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	old, err := e.s.q.ApptBookingByToken(e.ctx, tokenHash(tok))
	if err != nil {
		t.Fatal(err)
	}
	e.jobs.take(kindMail)
	if _, err = e.s.CancelByToken(e.ctx, tok); err != nil {
		t.Fatal(err)
	}
	if len(e.jobs.take(kindMail)) != 1 {
		t.Fatal("missing cancellation")
	}
	if b, err := e.s.cancel(e.ctx, old, true); err != nil || b.Status != "cancelled" {
		t.Fatalf("stale cancellation: %+v %v", b, err)
	}
	if len(e.jobs.take(kindMail)) != 0 {
		t.Fatal("cancelled twice")
	}
	err = e.s.tx(e.ctx, func(q *store.Queries) error {
		if err := q.ApptLockOwner(e.ctx, old.OwnerID); err != nil {
			return err
		}
		_, err := q.ApptMoveBooking(e.ctx, store.ApptMoveBookingParams{ID: old.ID, StartsAt: old.StartsAt.Add(time.Hour), EndsAt: old.EndsAt.Add(time.Hour)})
		return err
	})
	if !errors.Is(err, errNoRows) {
		t.Fatalf("move should not update after cancellation: %v", err)
	}
}

type rejectAppointment struct {
	cancel context.CancelFunc
}

func (g rejectAppointment) BeforeStore(_ context.Context, _ pim.User, _ pim.Collection, _ *pim.Object, data []byte, _ string) ([]byte, error) {
	if g.cancel != nil {
		g.cancel()
		return nil, context.Canceled
	}
	return data, nil
}

func TestBookingCalendarFailureReleasesMeeting(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	m := &fakeMeetings{}
	e.s.SetMeetings(m)
	p := e.page(ada, func(in *PageInput) { in.Rules.Link, in.Rules.TalkMeeting = "", true })
	ctx, cancel := context.WithCancel(e.ctx)
	defer cancel()
	e.p.AddGuard(rejectAppointment{cancel})
	_, _, err := e.s.Book(ctx, p.Slug, BookInput{Start: lagos(t, "2026-11-30 09:00"), Minutes: 30, Name: "Sam", Email: "sam@hearth.test", Answers: []string{"Agenda"}})
	if !errors.Is(err, context.Canceled) || ctx.Err() == nil {
		t.Fatalf("booking error %v, request %v", err, ctx.Err())
	}
	if len(m.made) != 1 || len(m.ended) != 1 {
		t.Fatalf("created %d and closed %d", len(m.made), len(m.ended))
	}
	if bs, err := e.s.Bookings(e.ctx, ada); err != nil || len(bs) != 0 {
		t.Fatalf("booking survived: %+v %v", bs, err)
	}
	if len(e.jobs.take(kindMail)) != 0 || len(e.jobs.take(kindReminder)) != 0 || len(e.notes.got) != 0 {
		t.Fatal("confirmed a failed booking")
	}
}

func TestBookingCleanupPreservesCommittedEvent(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	m := &fakeMeetings{}
	e.s.SetMeetings(m)
	p := e.page(ada, func(in *PageInput) { in.Rules.Link, in.Rules.TalkMeeting = "", true })
	b, tok, err := e.book(p, "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	row, err := e.s.q.ApptBookingByToken(e.ctx, tokenHash(tok))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(e.ctx)
	cancel()
	e.s.undoUnwrittenBooking(ctx, row)
	got, _, err := e.s.BookingByToken(e.ctx, tok)
	if err != nil || got.ID != b.ID || len(m.ended) != 0 {
		t.Fatalf("committed booking or meeting lost: %+v %v", got, err)
	}
	e.s.SetMeetings(nil)
	if _, movable, err := e.s.BookingByToken(e.ctx, tok); err != nil || movable {
		t.Fatalf("move with calls off: %v %v", movable, err)
	}
	if _, err := e.s.Reschedule(e.ctx, tok, b.Start.Add(time.Hour)); !errors.Is(err, ErrMeetingUnavailable) {
		t.Fatalf("rescheduled with calls off: %v", err)
	}
	for _, suffix := range []string{"", "?r=" + tok} {
		w := httptest.NewRecorder()
		e.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/p/book/"+p.Slug+"/"+strconv.FormatInt(b.Start.Add(time.Hour).Unix(), 10)+suffix, nil))
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Not taking bookings") || strings.Contains(w.Body.String(), "<form") {
			t.Fatalf("direct booking form available with calls off: %d %s", w.Code, w.Body.String())
		}
	}
}

// An edit of the booking's event between the cancellation's read and its
// delete (the owner, or a phone's sync) must not leave the cancelled
// booking's event on the calendar.
func TestCancelRemovesEventEditedMeanwhile(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	p := e.page(ada, nil)
	b, tok, err := e.book(p, "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	edits := 0
	e.s.beforeEventDelete = func() {
		if edits > 0 {
			return
		}
		edits++
		c, err := e.p.Collection(e.ctx, ada, b.CalendarID)
		if err != nil {
			t.Fatal(err)
		}
		o, err := e.p.Object(e.ctx, ada, c, b.EventURI)
		if err != nil {
			t.Fatal(err)
		}
		edited := strings.Replace(o.Data, "\nSUMMARY:", "\nSUMMARY:Edited ", 1)
		if edited == o.Data {
			t.Fatal("event has no summary to edit")
		}
		if _, _, err := e.p.PutObject(e.ctx, ada, c, o.URI, []byte(edited), pim.Put{IfMatch: o.ETag}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.s.CancelByToken(e.ctx, tok); err != nil {
		t.Fatal(err)
	}
	if edits != 1 {
		t.Fatal("the edit did not land between read and delete")
	}
	c, err := e.p.Collection(e.ctx, ada, b.CalendarID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.p.Object(e.ctx, ada, c, b.EventURI); err == nil {
		t.Fatal("cancelled booking's event left on the calendar")
	}
}
