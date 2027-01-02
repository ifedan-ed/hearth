package interviews

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/fault"
	"hearth/internal/jobs"
	"hearth/internal/mail"
	"hearth/internal/publink"
	"hearth/internal/testenv"
)

type fakeJobs struct {
	kinds map[string]jobs.Kind
	queue []fakeJob
	// before is asked before a job is queued; an error is the scheduler's.
	before func(ctx context.Context) error
}

type fakeJob struct {
	kind string
	raw  []byte
}

func (f *fakeJobs) Register(k jobs.Kind) {
	if f.kinds == nil {
		f.kinds = map[string]jobs.Kind{}
	}
	f.kinds[k.Name] = k
}
func (f *fakeJobs) Enqueue(ctx context.Context, kind, _ string, payload any, _ time.Time) (int64, error) {
	if f.before != nil {
		if err := f.before(ctx); err != nil {
			return 0, err
		}
	}
	raw, err := json.Marshal(payload)
	f.queue = append(f.queue, fakeJob{kind, raw})
	return 1, err
}

// run sends what is queued, and gives up at once on what cannot be.
func (f *fakeJobs) run(ctx context.Context) {
	for _, q := range f.queue {
		k := f.kinds[q.kind]
		if err := k.Handler(ctx, q.raw); err != nil {
			k.OnFail(ctx, q.raw, err)
		}
	}
	f.queue = nil
}

type fakeMail struct {
	sent []mail.Message
	bad  string
}

func (f *fakeMail) Enabled() bool { return true }
func (f *fakeMail) Send(_ context.Context, m mail.Message) error {
	if m.To == f.bad {
		return errors.New("550 no such mailbox")
	}
	f.sent = append(f.sent, m)
	return nil
}

type fakeLimit map[string]int

func (f fakeLimit) Allow(_ context.Context, key string) (bool, error) {
	f[key]++
	return f[key] <= publink.AddressMails, nil
}

func owner(t *testing.T, pool *pgxpool.Pool) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(t.Context(), `INSERT INTO users (username, email, display_name, password_hash, webauthn_handle)
		VALUES ('alex', 'alex@hearth.test', 'Alex Morgan', '', decode(repeat('01', 32), 'hex')) RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func code(err error) string {
	if f, ok := fault.As(err); ok {
		return f.Code
	}
	return ""
}

// The mail with a link: once to everybody, never while somebody is in two
// places, at most so many a day to one address with booking pages' own, and
// said when it did not go out. A link given anew closes the one before.
func TestSendLinks(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := t.Context()
	j, m, limit := &fakeJobs{}, &fakeMail{bad: "bad@example.org"}, fakeLimit{}
	s := New(Deps{Pool: pool, Mailer: m, Jobs: j, AddressLimit: limit, Log: slog.Default(), Origin: "https://hearth.test/", MasterKey: []byte("0123456789abcdef0123456789abcdef")})
	s.Register()
	me := owner(t, pool)
	d, err := s.Create(ctx, me, NewDay{Title: "Residency interviews", Day: "2027-01-14", Zone: "America/New_York"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Send(ctx, me, d.ID, 0); code(err) != "interview_no_places" {
		t.Fatalf("no timetable yet: %v", err)
	}
	for _, r := range []RoomChange{{Name: "Room 1", People: []Named{{Name: "Dr. Priya Nair", Email: "priya@example.org"}}}, {Name: "Room 2", People: []Named{{Name: "Dr. Sam Okafor"}}}} {
		if d, err = s.SaveRoom(ctx, me, d.ID, 0, r); err != nil {
			t.Fatal(err)
		}
	}
	people := []Named{{Name: "Amara Osei", Email: "amara@example.org"}, {Name: " Lucas  Meyer ", Email: "bad@example.org"}}
	for range 2 {
		// The same list twice adds nobody twice.
		if d, err = s.AddApplicants(ctx, me, d.ID, people); err != nil || len(d.Applicants) != 2 {
			t.Fatalf("%d applicants, %v", len(d.Applicants), err)
		}
	}
	if _, err := s.AddApplicants(ctx, me, d.ID, []Named{{Name: "Eve", Email: "no address"}}); code(err) != "interview_email" {
		t.Fatalf("a bad address: %v", err)
	}
	if d, err = s.WorkOut(ctx, me, d.ID); err != nil || len(d.Places) != 4 {
		t.Fatalf("%d places, %v", len(d.Places), err)
	}
	amara, lucas := d.Applicants[0], d.Applicants[1]
	if lucas.Name != "Lucas Meyer" {
		t.Fatalf("name %q", lucas.Name)
	}

	// By hand into two rooms at once: said on both, and nothing is sent.
	clash := Place{Room: d.Places[1].Room, Round: 0, Applicant: d.Places[0].Applicant, Fixed: true}
	if d, err = s.SetPlace(ctx, me, d.ID, clash); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, p := range d.Places {
		if p.Clash != "" {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("%d places say the clash: %+v", n, d.Places)
	}
	if _, err := s.Send(ctx, me, d.ID, 0); code(err) != "interview_clashes" {
		t.Fatalf("sent with a clash: %v", err)
	}
	for _, p := range d.Places {
		if d, err = s.SetPlace(ctx, me, d.ID, Place{Room: p.Room, Round: p.Round}); err != nil {
			t.Fatal(err)
		}
	}
	if d, err = s.WorkOut(ctx, me, d.ID); err != nil || d.Applicants[0].Has != 2 || d.Applicants[1].Has != 2 {
		t.Fatalf("worked out again: %+v, %v", d.Places, err)
	}

	out, err := s.Send(ctx, me, d.ID, 0)
	if err != nil || out.Sent != 3 || len(out.NoAddress) != 1 || out.NoAddress[0] != "Dr. Sam Okafor" {
		t.Fatalf("%+v, %v", out, err)
	}
	j.run(ctx)
	if len(m.sent) != 2 {
		t.Fatalf("%d mails", len(m.sent))
	}
	for _, x := range m.sent {
		link := amara.Link
		if x.To == "priya@example.org" {
			link = d.Rooms[0].People[0].Link
		}
		if !strings.Contains(x.Text, link) || !strings.Contains(x.Text, "Thursday 14 January 2027") || x.ReplyTo != "alex@hearth.test" {
			t.Fatalf("the mail to %s: %s (reply to %s)", x.To, x.Text, x.ReplyTo)
		}
		if strings.Contains(x.Text, "Lucas") || (x.To == "amara@example.org" && strings.Contains(x.Text, "Priya")) {
			t.Fatalf("the mail to %s names others: %s", x.To, x.Text)
		}
	}
	if d, _ = s.Get(ctx, me, d.ID); !d.Applicants[1].Undelivered || d.Applicants[0].Undelivered || d.Applicants[0].SentAt == nil {
		t.Fatalf("who has it: %+v", d.Applicants)
	}
	// Everybody again: only the one it did not reach, and Sam without an address.
	if out, err = s.Send(ctx, me, d.ID, 0); err != nil || out.Sent != 1 {
		t.Fatalf("again: %+v, %v", out, err)
	}

	// One person again, until their address has had its share.
	for range publink.AddressMails - 1 {
		if out, err = s.Send(ctx, me, d.ID, amara.ID); err != nil || out.Sent != 1 {
			t.Fatalf("Amara again: %+v, %v", out, err)
		}
	}
	if out, err = s.Send(ctx, me, d.ID, amara.ID); err != nil || out.Sent != 0 || len(out.Limited) != 1 {
		t.Fatalf("past the limit: %+v, %v", out, err)
	}

	// A new link; the mails still waiting have the old one and stay.
	token := strings.TrimPrefix(amara.Link, "https://hearth.test"+PagePrefix)
	if _, err := s.Page(ctx, token); err != nil {
		t.Fatal(err)
	}
	if d, err = s.NewLink(ctx, me, d.ID, amara.ID); err != nil || d.Applicants[0].Link == amara.Link || d.Applicants[0].SentAt != nil {
		t.Fatalf("new link: %+v, %v", d.Applicants[0], err)
	}
	if _, err := s.Page(ctx, token); code(err) != "interview_link" {
		t.Fatalf("the old link: %v", err)
	}
	m.sent = nil
	j.run(ctx)
	if len(m.sent) != 0 {
		t.Fatalf("%d mails with a link that opens nothing", len(m.sent))
	}
}
