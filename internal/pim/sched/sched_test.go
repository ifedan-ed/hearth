package sched_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-ical"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/audit"
	"hearth/internal/auth/password"
	"hearth/internal/db/store"
	"hearth/internal/jobs"
	"hearth/internal/mail"
	"hearth/internal/notifications"
	"hearth/internal/pim"
	"hearth/internal/pim/sched"
	"hearth/internal/testenv"
	"hearth/internal/users"
)

// fakeJobs keeps what was queued; run hands it to the registered handler,
// as the scheduler would.
type fakeJobs struct {
	mu    sync.Mutex
	kinds map[string]jobs.Kind
	queue []queued
	// refuse, when set, says which jobs cannot be queued.
	refuse func(payload []byte) error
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
		if err := f.refuse(raw); err != nil {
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

// take gives the queued jobs of one kind.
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

// run hands every queued job of a kind to its handler.
func (f *fakeJobs) run(t *testing.T, kind string) int {
	mine := f.take(kind)
	for _, q := range mine {
		if err := f.kinds[kind].Handler(context.Background(), q.payload); err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
	}
	return len(mine)
}

// fail is run for jobs that must fail for good: OnFail hears of each.
func (f *fakeJobs) fail(t *testing.T, kind string) int {
	t.Helper()
	mine := f.take(kind)
	for _, q := range mine {
		err := f.kinds[kind].Handler(context.Background(), q.payload)
		if !jobs.IsPermanent(err) {
			t.Fatalf("%s: %v, want a permanent failure", kind, err)
		}
		f.kinds[kind].OnFail(context.Background(), q.payload, err)
	}
	return len(mine)
}

// fakeMail keeps what was sent.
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

// fakeNotes keeps notifications with when they came.
type fakeNotes struct {
	mu  sync.Mutex
	got []note
}

type note struct {
	user    int64
	subject string
	at      time.Time
	kind    string
	link    string
}

func (n *fakeNotes) Notify(_ context.Context, _ *store.Queries, userID int64, kind, subject, link string) (func(), error) {
	n.mu.Lock()
	n.got = append(n.got, note{userID, subject, time.Now(), kind, link})
	n.mu.Unlock()
	return func() {}, nil
}

func (n *fakeNotes) list() []note {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]note(nil), n.got...)
}

type noSessions struct{}

func (noSessions) EndSessions(context.Context, int64, string) error { return nil }
func (noSessions) EndSyncDevices(context.Context, int64) error      { return nil }

type env struct {
	t     *testing.T
	ctx   context.Context
	p     *pim.Service
	s     *sched.Service
	jobs  *fakeJobs
	mail  *fakeMail
	notes *fakeNotes
	us    *users.Service
	mux   *http.ServeMux
	pool  *pgxpool.Pool
}

func newEnv(t *testing.T) *env { return newEnvWith(t, nil) }

// newEnvWith uses a real mailer when one is given (the mail-catcher test).
func newEnvWith(t *testing.T, real sched.Mailer) *env {
	pool := testenv.Postgres(t)
	fast := password.Params{MemoryKiB: 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	e := &env{t: t, ctx: context.Background(), p: pim.New(pim.Deps{Pool: pool, Log: slog.Default()}),
		jobs: &fakeJobs{kinds: map[string]jobs.Kind{}}, mail: &fakeMail{}, notes: &fakeNotes{}, mux: http.NewServeMux(),
		us: users.New(pool, password.NewHasher(fast, 2, ""), noSessions{}, notifications.New(pool, nil, nil)), pool: pool}
	var mailer sched.Mailer = e.mail
	if real != nil {
		mailer = real
	}
	e.s = sched.New(sched.Deps{Pool: pool, PIM: e.p, Mailer: mailer, Notes: e.notes, Jobs: e.jobs, Log: slog.Default(),
		Origin: "https://hearth.test", MasterKey: []byte("0123456789abcdef0123456789abcdef"), AllowPrivateFeeds: true})
	e.s.Register()
	e.s.Mount(e.mux)
	return e
}

func (e *env) user(name string) pim.User {
	u, err := e.us.Create(e.ctx, audit.Actor{}, users.NewUser{Username: name, Password: "long enough password", Email: name + "@example.org", DisplayName: strings.ToUpper(name[:1]) + name[1:]})
	if err != nil {
		e.t.Fatal(err)
	}
	pu, _ := e.p.UserByID(e.ctx, u.ID)
	return pu
}

func (e *env) personal(u pim.User) pim.Collection {
	c, err := e.p.DefaultCalendar(e.ctx, u)
	if err != nil {
		e.t.Fatal(err)
	}
	return c
}

func (e *env) put(u pim.User, c pim.Collection, uri, data string) error {
	_, _, err := e.p.PutObject(e.ctx, u, c, uri, []byte(strings.ReplaceAll(strings.ReplaceAll(data, "\r\n", "\n"), "\n", "\r\n")), pim.Put{Origin: "dav"})
	return err
}

func (e *env) get(u pim.User, c pim.Collection, uri string) *ical.Calendar {
	o, err := e.p.Object(e.ctx, u, c, uri)
	if err != nil {
		e.t.Fatalf("%s: %v", uri, err)
	}
	cal, err := pim.ParseICS([]byte(o.Data))
	if err != nil {
		e.t.Fatal(err)
	}
	return cal
}

// attendee finds one attendee's property in a calendar's first event.
func attendee(cal *ical.Calendar, who string) *ical.Prop {
	for _, c := range cal.Children {
		if c.Name != ical.CompEvent {
			continue
		}
		for i, a := range c.Props[ical.PropAttendee] {
			if strings.EqualFold(strings.TrimPrefix(strings.ToLower(a.Value), "mailto:"), who) {
				return &c.Props[ical.PropAttendee][i]
			}
		}
	}
	return nil
}

func event(start, summary string, attendees ...string) string {
	s := "BEGIN:VCALENDAR\nVERSION:2.0\nPRODID:-//t//EN\nBEGIN:VEVENT\nUID:meet-1\nDTSTAMP:20261101T000000Z\nDTSTART:" + start +
		"\nDURATION:PT1H\nSUMMARY:" + summary + "\nORGANIZER;CN=Ada:mailto:ada@example.org\n"
	for _, a := range attendees {
		s += "ATTENDEE;CN=" + a + ";PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:" + a + "\n"
	}
	return s + "END:VEVENT\nEND:VCALENDAR\n"
}

// The whole round: invite a colleague here and someone elsewhere, the
// colleague accepts, the organizer moves it, drops the outsider, deletes it.
func TestInvitationRound(t *testing.T) {
	e := newEnv(t)
	ada, bob := e.user("ada"), e.user("bob")
	adaCal, bobCal := e.personal(ada), e.personal(bob)

	if err := e.put(ada, adaCal, "m.ics", event("20261201T090000Z", "Planning", "bob@example.org", "carol@example.net")); err != nil {
		t.Fatal(err)
	}
	org := e.get(ada, adaCal, "m.ics")
	if s := attendee(org, "bob@example.org").Params.Get("SCHEDULE-STATUS"); s != "1.2" {
		t.Errorf("bob's status %q", s)
	}
	if s := attendee(org, "carol@example.net").Params.Get("SCHEDULE-STATUS"); s != "1.1" {
		t.Errorf("carol's status %q", s)
	}
	// Bob: in his inbox and his calendar, not yet answered, no alarms of Ada's.
	inbox, _ := e.p.Inbox(e.ctx, bob)
	if len(inbox) != 1 || inbox[0].Method != "REQUEST" {
		t.Fatalf("bob's inbox %+v", inbox)
	}
	copies, _ := e.p.CopiesOf(e.ctx, bob.ID, "meet-1")
	if len(copies) != 1 || copies[0].CollectionID != bobCal.ID {
		t.Fatalf("bob's copies %+v", copies)
	}
	bobURI := copies[0].URI
	if p := attendee(e.get(bob, bobCal, bobURI), "bob@example.org"); p.Params.Get("PARTSTAT") != "NEEDS-ACTION" {
		t.Errorf("bob's copy %v", p.Params)
	}
	// Carol: one mail with the calendar, REQUEST, answer links.
	if n := e.jobs.run(t, "pim.imip"); n != 1 {
		t.Fatalf("%d mails queued", n)
	}
	sent := e.mail.take()
	if len(sent) != 1 || sent[0].To != "carol@example.net" || sent[0].Method != "REQUEST" || sent[0].ReplyTo != "ada@example.org" ||
		!strings.Contains(sent[0].Text, "/p/answer/") {
		t.Fatalf("mail %+v", sent)
	}
	if cal, err := pim.ParseICS(sent[0].Calendar); err != nil || cal.Props.Get("METHOD").Value != "REQUEST" || strings.Contains(string(sent[0].Calendar), "SCHEDULE-STATUS") {
		t.Fatalf("iMIP calendar: %v\n%s", err, sent[0].Calendar)
	}

	// Bob may not change the event itself...
	bobData := e.get(bob, bobCal, bobURI)
	enc, _ := pim.EncodeICS(bobData)
	if err := e.put(bob, bobCal, bobURI, strings.Replace(string(enc), "SUMMARY:Planning", "SUMMARY:Mine now", 1)); !errors.Is(err, sched.ErrAttendeeChange) {
		t.Fatalf("an attendee changed the summary: %v", err)
	}
	// ...but he may answer, and add his own reminder.
	accepted := strings.Replace(string(enc), "PARTSTAT=NEEDS-ACTION", "PARTSTAT=ACCEPTED", 1)
	accepted = strings.Replace(accepted, "END:VEVENT", "BEGIN:VALARM\r\nACTION:DISPLAY\r\nTRIGGER:-PT10M\r\nEND:VALARM\r\nEND:VEVENT", 1)
	if err := e.put(bob, bobCal, bobURI, accepted); err != nil {
		t.Fatalf("bob's answer: %v", err)
	}
	if p := attendee(e.get(ada, adaCal, "m.ics"), "bob@example.org"); p.Params.Get("PARTSTAT") != "ACCEPTED" {
		t.Fatalf("ada does not see bob's answer: %v", p.Params)
	}
	if inbox, _ := e.p.Inbox(e.ctx, ada); len(inbox) != 1 || inbox[0].Method != "REPLY" {
		t.Fatalf("ada's inbox %+v", inbox)
	}

	// Ada moves it: a new SEQUENCE, Bob's copy follows (his answer and his
	// reminder stay), Carol gets "Changed".
	moved := strings.Replace(event("20261202T090000Z", "Planning", "bob@example.org", "carol@example.net"),
		"ATTENDEE;CN=bob@example.org;PARTSTAT=NEEDS-ACTION;RSVP=TRUE", "ATTENDEE;CN=bob@example.org;PARTSTAT=ACCEPTED", 1)
	if err := e.put(ada, adaCal, "m.ics", moved); err != nil {
		t.Fatal(err)
	}
	if seq := e.get(ada, adaCal, "m.ics").Children[0].Props.Get("SEQUENCE"); seq == nil || seq.Value != "1" {
		t.Fatalf("sequence %v", seq)
	}
	bc := e.get(bob, bobCal, bobURI)
	if bc.Children[0].Props.Get("DTSTART").Value != "20261202T090000Z" || attendee(bc, "bob@example.org").Params.Get("PARTSTAT") != "ACCEPTED" ||
		len(bc.Children[0].Children) != 1 {
		enc, _ := pim.EncodeICS(bc)
		t.Fatalf("bob's copy after the move:\n%s", enc)
	}
	e.jobs.run(t, "pim.imip")
	if sent := e.mail.take(); len(sent) != 1 || !strings.HasPrefix(sent[0].Subject, "Changed:") {
		t.Fatalf("update mail %+v", sent)
	}

	// Only Bob's answer changing again on Ada's side sends nobody anything.
	e.put(ada, adaCal, "m.ics", strings.Replace(moved, "SUMMARY:Planning", "SUMMARY:Planning", 1))
	e.jobs.run(t, "pim.imip")
	if sent := e.mail.take(); len(sent) != 0 {
		t.Fatalf("mail without a change: %+v", sent)
	}

	// Carol is dropped: she gets a cancellation.
	if err := e.put(ada, adaCal, "m.ics", strings.Replace(moved, "ATTENDEE;CN=carol@example.net;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:carol@example.net\n", "", 1)); err != nil {
		t.Fatal(err)
	}
	e.jobs.run(t, "pim.imip")
	if sent := e.mail.take(); len(sent) != 1 || sent[0].Method != "CANCEL" || sent[0].To != "carol@example.net" {
		t.Fatalf("cancel mail %+v", sent)
	}

	// Ada deletes it: Bob's copy is marked cancelled.
	if err := e.p.DeleteObject(e.ctx, ada, adaCal, "m.ics", pim.Put{Origin: "dav"}); err != nil {
		t.Fatal(err)
	}
	if st := e.get(bob, bobCal, bobURI).Children[0].Props.Get("STATUS"); st == nil || st.Value != "CANCELLED" {
		t.Fatalf("bob's copy status %v", st)
	}
}

// Guests who answer at the same moment are all heard.
func TestAnswersTogether(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada")
	adaCal := e.personal(ada)
	names := []string{"bob", "cleo", "dora", "emil", "finn"}
	var guests []pim.User
	var mails []string
	for _, n := range names {
		guests = append(guests, e.user(n))
		mails = append(mails, n+"@example.org")
	}
	if err := e.put(ada, adaCal, "m.ics", event("20271201T090000Z", "Planning", mails...)); err != nil {
		t.Fatal(err)
	}
	type answer struct {
		u    pim.User
		c    pim.Collection
		uri  string
		data []byte
	}
	var answers []answer
	for i, u := range guests {
		c := e.personal(u)
		copies, err := e.p.CopiesOf(e.ctx, u.ID, "meet-1")
		if err != nil || len(copies) != 1 {
			t.Fatalf("%s: %v %v", names[i], copies, err)
		}
		cal := e.get(u, c, copies[0].URI)
		attendee(cal, mails[i]).Params.Set("PARTSTAT", "ACCEPTED")
		data, err := pim.EncodeICS(cal)
		if err != nil {
			t.Fatal(err)
		}
		answers = append(answers, answer{u, c, copies[0].URI, data})
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for _, a := range answers {
		wg.Go(func() {
			<-start
			if _, _, err := e.p.PutObject(e.ctx, a.u, a.c, a.uri, a.data, pim.Put{Origin: "dav"}); err != nil {
				t.Error(err)
			}
		})
	}
	close(start)
	wg.Wait()
	cal := e.get(ada, adaCal, "m.ics")
	for _, m := range mails {
		if s := attendee(cal, m).Params.Get("PARTSTAT"); s != "ACCEPTED" {
			t.Errorf("%s is shown as %s", m, s)
		}
	}
	if n := len(e.notes.list()); n < 2*len(mails) { // an invitation and an answer each
		t.Errorf("%d notifications", n)
	}
}

// A guest taken out of one day of a series no longer has that day, also
// after the organizer's next change; the others keep it.
func TestTakenOutOfOneOccurrence(t *testing.T) {
	e := newEnv(t)
	ada, bob, cleo := e.user("ada"), e.user("bob"), e.user("cleo")
	adaCal := e.personal(ada)
	series := func(title string) string {
		return strings.Replace(event("20271201T090000Z", title, "bob@example.org", "cleo@example.org"), "DURATION", "RRULE:FREQ=DAILY;COUNT=3\nDURATION", 1)
	}
	if err := e.put(ada, adaCal, "m.ics", series("Planning")); err != nil {
		t.Fatal(err)
	}
	one := strings.Replace(event("20271202T090000Z", "Planning", "cleo@example.org"), "DURATION", "RECURRENCE-ID:20271202T090000Z\nDURATION", 1)
	one = one[strings.Index(one, "BEGIN:VEVENT"):]
	for _, title := range []string{"Planning", "Planning again"} {
		if err := e.put(ada, adaCal, "m.ics", strings.Replace(series(title), "END:VCALENDAR\n", one, 1)); err != nil {
			t.Fatal(err)
		}
		for _, g := range []struct {
			u    pim.User
			days int
		}{{bob, 2}, {cleo, 3}} {
			copies, err := e.p.CopiesOf(e.ctx, g.u.ID, "meet-1")
			if err != nil || len(copies) != 1 {
				t.Fatalf("%v %v", copies, err)
			}
			cal := e.get(g.u, e.personal(g.u), copies[0].URI)
			from := time.Date(2027, 11, 30, 0, 0, 0, 0, time.UTC)
			occs, err := pim.OccurrencesIn(cal, time.UTC, from, from.AddDate(0, 0, 10), 10)
			if err != nil || len(occs) != g.days {
				t.Errorf("%s: %s has %d days, want %d (%v)", title, g.u.Username, len(occs), g.days, err)
			}
		}
	}
}

// Someone elsewhere answers through the link in their mail: a page first
// (mail scanners open links), the answer only on the button.
func TestAnswerLink(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada")
	cal := e.personal(ada)
	if err := e.put(ada, cal, "m.ics", event("20261201T090000Z", "Planning", "carol@example.net")); err != nil {
		t.Fatal(err)
	}
	e.jobs.run(t, "pim.imip")
	sent := e.mail.take()
	link := ""
	// The button's words, then its address on the next line.
	lines := strings.Split(sent[0].Text, "\n")
	for i, line := range lines[:len(lines)-1] {
		if line == "Accept:" {
			link = lines[i+1]
		}
	}
	u, _ := url.Parse(link)
	srv := httptest.NewServer(e.mux)
	defer srv.Close()
	res, err := http.Get(srv.URL + u.RequestURI())
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || !strings.Contains(string(body), "Planning") || !strings.Contains(string(body), "/p/sched.css") {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	if p := attendee(e.get(ada, cal, "m.ics"), "carol@example.net"); p.Params.Get("PARTSTAT") != "NEEDS-ACTION" {
		t.Fatal("opening the link answered")
	}
	res, err = http.PostForm(srv.URL+u.Path, url.Values{"answer": {"accept"}})
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("%v %v", err, res)
	}
	res.Body.Close()
	if p := attendee(e.get(ada, cal, "m.ics"), "carol@example.net"); p.Params.Get("PARTSTAT") != "ACCEPTED" {
		t.Fatalf("answer not recorded: %v", p.Params)
	}
	if n := e.notes.list(); len(n) == 0 || !strings.Contains(n[len(n)-1].subject, "accepted Planning") {
		t.Fatalf("ada not told: %+v", n)
	}
	// A forged token: refused.
	res, _ = http.Get(srv.URL + strings.Replace(u.Path, "/p/answer/", "/p/answer/x", 1))
	if res.StatusCode != 404 {
		t.Fatalf("forged link %d", res.StatusCode)
	}
}

// An invitation from elsewhere, filed by the attendee: answering mails
// the REPLY to the outside organizer; deleting it later declines.
func TestReplyToOutsideOrganizer(t *testing.T) {
	e := newEnv(t)
	bob := e.user("bob")
	cal := e.personal(bob)
	inv := strings.ReplaceAll(event("20261201T090000Z", "Their meeting", "bob@example.org"), "mailto:ada@example.org", "mailto:zoe@elsewhere.net")
	if err := e.put(bob, cal, "x.ics", inv); err != nil {
		t.Fatal(err)
	}
	e.jobs.run(t, "pim.imip")
	if sent := e.mail.take(); len(sent) != 0 {
		t.Fatalf("filing an invitation sent %+v", sent)
	}
	if err := e.put(bob, cal, "x.ics", strings.Replace(inv, "PARTSTAT=NEEDS-ACTION", "PARTSTAT=TENTATIVE", 1)); err != nil {
		t.Fatal(err)
	}
	e.jobs.run(t, "pim.imip")
	sent := e.mail.take()
	if len(sent) != 1 || sent[0].To != "zoe@elsewhere.net" || sent[0].Method != "REPLY" {
		t.Fatalf("reply %+v", sent)
	}
	r, err := pim.ParseICS(sent[0].Calendar)
	if err != nil || attendee(r, "bob@example.org").Params.Get("PARTSTAT") != "TENTATIVE" || len(r.Children[0].Props[ical.PropAttendee]) != 1 {
		t.Fatalf("reply calendar %v\n%s", err, sent[0].Calendar)
	}
	// Schedule-Reply: F: no mail.
	if _, _, err := e.p.PutObject(e.ctx, bob, cal, "x.ics", []byte(strings.ReplaceAll(strings.Replace(inv, "PARTSTAT=NEEDS-ACTION", "PARTSTAT=ACCEPTED", 1), "\n", "\r\n")),
		pim.Put{Origin: "dav", NoScheduleReply: true}); err != nil {
		t.Fatal(err)
	}
	e.jobs.run(t, "pim.imip")
	if sent := e.mail.take(); len(sent) != 0 {
		t.Fatalf("Schedule-Reply F still sent %+v", sent)
	}
	if err := e.p.DeleteObject(e.ctx, bob, cal, "x.ics", pim.Put{Origin: "dav"}); err != nil {
		t.Fatal(err)
	}
	e.jobs.run(t, "pim.imip")
	if sent := e.mail.take(); len(sent) != 1 || !strings.Contains(string(sent[0].Calendar), "PARTSTAT=DECLINED") {
		t.Fatalf("deleting did not decline: %+v", sent)
	}
}

// SCHEDULE-AGENT=CLIENT: the client schedules itself; the server sends
// nothing.
func TestClientSchedules(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada")
	e.user("bob")
	cal := e.personal(ada)
	data := strings.Replace(event("20261201T090000Z", "Planning", "bob@example.org", "carol@example.net"), "ORGANIZER;", "ORGANIZER;SCHEDULE-AGENT=CLIENT;", 1)
	if err := e.put(ada, cal, "m.ics", data); err != nil {
		t.Fatal(err)
	}
	if e.jobs.run(t, "pim.imip") != 0 {
		t.Fatal("mail sent for a client-scheduled event")
	}
	if inbox, _ := e.p.Inbox(e.ctx, pim.User{ID: ada.ID + 1}); len(inbox) != 0 {
		t.Fatal("delivered for a client-scheduled event")
	}
}

// A reminder fires at its time, to the second, through the real job
// scheduler (Postgres, LISTEN/NOTIFY wake-ups).
func TestReminderOnTime(t *testing.T) {
	pool := testenv.Postgres(t)
	fast := password.Params{MemoryKiB: 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	us := users.New(pool, password.NewHasher(fast, 2, ""), noSessions{}, notifications.New(pool, nil, nil))
	p := pim.New(pim.Deps{Pool: pool, Log: slog.Default()})
	runner := jobs.New(pool, slog.Default(), 2)
	notes := &fakeNotes{}
	s := sched.New(sched.Deps{Pool: pool, PIM: p, Notes: notes, Jobs: runner, Log: slog.Default(), Origin: "https://hearth.test",
		MasterKey: []byte("0123456789abcdef0123456789abcdef")})
	s.Register()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go func() { _ = runner.Run(ctx) }()

	u, err := us.Create(ctx, audit.Actor{}, users.NewUser{Username: "ada", Password: "long enough password", Email: "ada@example.org"})
	if err != nil {
		t.Fatal(err)
	}
	ada, _ := p.UserByID(ctx, u.ID)
	cal, _ := p.DefaultCalendar(ctx, ada)
	lagos, _ := time.LoadLocation("Africa/Lagos")
	var lates []time.Duration
	for i := 0; i < 3; i++ {
		start := time.Now().UTC().Truncate(time.Second).Add(time.Duration(4+i) * time.Second)
		fire := start.Add(-2 * time.Second)
		data := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//t//EN\r\nBEGIN:VEVENT\r\nUID:r" + string(rune('0'+i)) + "\r\nDTSTAMP:20260101T000000Z\r\nDTSTART;TZID=Africa/Lagos:" +
			start.In(lagos).Format("20060102T150405") + "\r\nDURATION:PT30M\r\nSUMMARY:Call " + string(rune('A'+i)) +
			"\r\nBEGIN:VALARM\r\nACTION:DISPLAY\r\nTRIGGER:-PT2S\r\nEND:VALARM\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
		if _, _, err := p.PutObject(ctx, ada, cal, "r"+string(rune('0'+i))+".ics", []byte(data), pim.Put{Origin: "web"}); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(10 * time.Second)
		for len(notes.list()) <= i && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		got := notes.list()
		if len(got) <= i {
			t.Fatalf("reminder %d never came", i)
		}
		late := got[i].at.Sub(fire)
		if late < -50*time.Millisecond || late > time.Second {
			t.Fatalf("reminder %d came %v from its time", i, late)
		}
		// With no zone picked, the time is the event's own.
		if !strings.Contains(got[i].subject, "Reminder: Call") || !strings.Contains(got[i].subject, start.In(lagos).Format("15:04")) {
			t.Fatalf("subject %q", got[i].subject)
		}
		lates = append(lates, late)
	}
	t.Logf("reminders came %v after their trigger", lates)
	// Fired once: nothing more comes.
	time.Sleep(1500 * time.Millisecond)
	if n := len(notes.list()); n != 3 {
		t.Fatalf("%d reminders for 3 alarms", n)
	}
}

// Every occurrence of a series is reminded of, not the first alone: the
// reminder plans the next one while its own job still runs.
func TestSeriesReminders(t *testing.T) {
	pool := testenv.Postgres(t)
	fast := password.Params{MemoryKiB: 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	us := users.New(pool, password.NewHasher(fast, 2, ""), noSessions{}, notifications.New(pool, nil, nil))
	p := pim.New(pim.Deps{Pool: pool, Log: slog.Default()})
	runner := jobs.New(pool, slog.Default(), 2)
	notes := &fakeNotes{}
	s := sched.New(sched.Deps{Pool: pool, PIM: p, Notes: notes, Jobs: runner, Log: slog.Default(), Origin: "https://hearth.test",
		MasterKey: []byte("0123456789abcdef0123456789abcdef")})
	s.Register()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go func() { _ = runner.Run(ctx) }()
	u, err := us.Create(ctx, audit.Actor{}, users.NewUser{Username: "ada", Password: "long enough password", Email: "ada@example.org"})
	if err != nil {
		t.Fatal(err)
	}
	ada, _ := p.UserByID(ctx, u.ID)
	cal, _ := p.DefaultCalendar(ctx, ada)
	start := time.Now().UTC().Truncate(time.Second).Add(4 * time.Second)
	data := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//t//EN\r\nBEGIN:VEVENT\r\nUID:series\r\nDTSTAMP:20260101T000000Z\r\nDTSTART:" +
		start.Format("20060102T150405Z") + "\r\nDURATION:PT1S\r\nRRULE:FREQ=SECONDLY;INTERVAL=2;COUNT=3\r\nSUMMARY:Pills" +
		"\r\nBEGIN:VALARM\r\nACTION:DISPLAY\r\nTRIGGER:-PT2S\r\nEND:VALARM\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	if _, _, err := p.PutObject(ctx, ada, cal, "series.ics", []byte(data), pim.Put{Origin: "web"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Until(start.Add(4 * time.Second)))
	if n := len(notes.list()); n != 3 {
		t.Fatalf("%d reminders for a series of 3", n)
	}
}

// TestQuietReminderGoesOn: a series whose reminder had lost its job is
// given one with this moment as its time (migration 00311). That job sends
// nothing for the days that went by, and plans the next reminder.
func TestQuietReminderGoesOn(t *testing.T) {
	pool := testenv.Postgres(t)
	fast := password.Params{MemoryKiB: 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	us := users.New(pool, password.NewHasher(fast, 2, ""), noSessions{}, notifications.New(pool, nil, nil))
	p := pim.New(pim.Deps{Pool: pool, Log: slog.Default()})
	runner := jobs.New(pool, slog.Default(), 2)
	notes := &fakeNotes{}
	s := sched.New(sched.Deps{Pool: pool, PIM: p, Notes: notes, Jobs: runner, Log: slog.Default(), Origin: "https://hearth.test",
		MasterKey: []byte("0123456789abcdef0123456789abcdef")})
	s.Register()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	u, err := us.Create(ctx, audit.Actor{}, users.NewUser{Username: "ada", Password: "long enough password", Email: "ada@example.org"})
	if err != nil {
		t.Fatal(err)
	}
	ada, _ := p.UserByID(ctx, u.ID)
	cal, _ := p.DefaultCalendar(ctx, ada)
	// Every hour since ten days ago, each reminded of at its start: some
	// of those that went by are less than lateLimit old.
	start := time.Now().UTC().Truncate(time.Second).Add(-10*24*time.Hour + 30*time.Minute)
	data := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//t//EN\r\nBEGIN:VEVENT\r\nUID:quiet\r\nDTSTAMP:20260101T000000Z\r\nDTSTART:" +
		start.Format("20060102T150405Z") + "\r\nDURATION:PT1M\r\nRRULE:FREQ=HOURLY\r\nSUMMARY:Pills" +
		"\r\nBEGIN:VALARM\r\nACTION:DISPLAY\r\nTRIGGER:PT0S\r\nEND:VALARM\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	if _, _, err := p.PutObject(ctx, ada, cal, "quiet.ics", []byte(data), pim.Put{Origin: "web"}); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{`UPDATE pim_alarms SET fire_at = now()`, `UPDATE jobs SET run_at = now() WHERE kind = 'pim.alarm'`} {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	go func() { _ = runner.Run(ctx) }()
	var ahead time.Duration
	for deadline := time.Now().Add(10 * time.Second); ahead < time.Minute; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the next reminder was not planned (%v ahead)", ahead)
		}
		var at time.Time
		if err := pool.QueryRow(ctx, `SELECT coalesce(min(j.run_at), now()) FROM jobs j JOIN pim_alarms a ON j.key = 'obj:' || a.object_id AND j.run_at = a.fire_at
			WHERE j.kind = 'pim.alarm' AND j.state = 'pending'`).Scan(&at); err != nil {
			t.Fatal(err)
		}
		ahead = time.Until(at)
	}
	if ahead > 31*time.Minute {
		t.Fatalf("the next reminder is %v ahead, not the coming half hour", ahead)
	}
	if n := len(notes.list()); n != 0 {
		t.Fatalf("%d reminders for hours that went by", n)
	}
}

// A task's reminder comes as a Tasks notification that opens the task;
// a task completed before its reminder stays silent.
func TestTaskReminder(t *testing.T) {
	pool := testenv.Postgres(t)
	fast := password.Params{MemoryKiB: 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	us := users.New(pool, password.NewHasher(fast, 2, ""), noSessions{}, notifications.New(pool, nil, nil))
	p := pim.New(pim.Deps{Pool: pool, Log: slog.Default()})
	runner := jobs.New(pool, slog.Default(), 2)
	notes := &fakeNotes{}
	s := sched.New(sched.Deps{Pool: pool, PIM: p, Notes: notes, Jobs: runner, Log: slog.Default(), Origin: "https://hearth.test",
		MasterKey: []byte("0123456789abcdef0123456789abcdef")})
	s.Register()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go func() { _ = runner.Run(ctx) }()

	u, err := us.Create(ctx, audit.Actor{}, users.NewUser{Username: "ada", Password: "long enough password", Email: "ada@example.org"})
	if err != nil {
		t.Fatal(err)
	}
	ada, _ := p.UserByID(ctx, u.ID)
	cal, _ := p.DefaultCalendar(ctx, ada)
	soon := func(d time.Duration) string {
		return time.Now().UTC().Truncate(time.Second).Add(d).Format(time.RFC3339)
	}
	title := "Call the bank"
	due := soon(3 * time.Second)
	task, err := p.CreateTask(ctx, ada, cal, pim.TaskEdit{Summary: &title, Due: &due, Alarms: &[]pim.Alarm{{Action: "DISPLAY", Trigger: "-PT1S", RelatedEnd: true}}})
	if err != nil {
		t.Fatal(err)
	}
	other := "Pay the rent"
	due2 := soon(4 * time.Second)
	done, err := p.CreateTask(ctx, ada, cal, pim.TaskEdit{Summary: &other, Due: &due2, Alarms: &[]pim.Alarm{{Action: "DISPLAY", Trigger: "-PT1S", RelatedEnd: true}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.CompleteTask(ctx, ada, cal, done.URI, "", true, false); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(8 * time.Second)
	for len(notes.list()) == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(2 * time.Second) // the completed one's time passes too
	got := notes.list()
	if len(got) != 1 {
		t.Fatalf("%d reminders: %+v", len(got), got)
	}
	n := got[0]
	if n.kind != notifications.KindTasks || n.link != "/tasks/t/"+strconv.FormatInt(cal.ID, 10)+"/"+task.URI ||
		!strings.HasPrefix(n.subject, "Reminder: Call the bank, due ") {
		t.Fatalf("%+v", n)
	}
}

// A meeting room answers for itself: the first booking is accepted, a
// clash is declined; the scheduling assistant sees only the held time.
func TestRoomsAndFreeBusy(t *testing.T) {
	e := newEnv(t)
	ada, bob := e.user("ada"), e.user("bob")
	e.user("room4")
	book := func(u pim.User, uid, start string) {
		data := strings.Replace(event(start, "Meeting", "room4@example.org"), "UID:meet-1", "UID:"+uid, 1)
		data = strings.Replace(data, "ATTENDEE;CN=room4@example.org;", "ATTENDEE;CN=Room 4;CUTYPE=ROOM;", 1)
		data = strings.ReplaceAll(data, "mailto:ada@example.org", "mailto:"+u.Email)
		if err := e.put(u, e.personal(u), uid+".ics", data); err != nil {
			t.Fatal(err)
		}
	}
	book(ada, "a1", "20991201T090000Z")
	book(bob, "b1", "20991201T093000Z")
	if p := attendee(e.get(ada, e.personal(ada), "a1.ics"), "room4@example.org"); p.Params.Get("PARTSTAT") != "ACCEPTED" {
		t.Fatalf("first booking %v", p.Params)
	}
	if p := attendee(e.get(bob, e.personal(bob), "b1.ics"), "room4@example.org"); p.Params.Get("PARTSTAT") != "DECLINED" {
		t.Fatalf("clashing booking %v", p.Params)
	}
	av, err := e.s.FreeBusy(e.ctx, []string{"mailto:room4@example.org", "someone@elsewhere.net"},
		time.Date(2099, 12, 1, 0, 0, 0, 0, time.UTC), time.Date(2099, 12, 2, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if !av[0].Known || len(av[0].Busy) != 1 || av[0].Busy[0].Start.Hour() != 9 || av[0].Busy[0].End.Hour() != 10 || av[1].Known {
		t.Fatalf("%+v", av)
	}
}
