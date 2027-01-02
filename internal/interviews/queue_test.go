package interviews

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"hearth/internal/testenv"
)

// Somebody marked as sent has a mail on its way: the page closed while the
// mails are queued stops none of them, and one the scheduler does not take
// is noted as not delivered and goes with the next sending to all.
func TestSendQueuesWhatItMarks(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := t.Context()
	j, m := &fakeJobs{}, &fakeMail{}
	s := New(Deps{Pool: pool, Mailer: m, Jobs: j, Log: slog.Default(), Origin: "https://hearth.test/", MasterKey: []byte("0123456789abcdef0123456789abcdef")})
	s.Register()
	me := owner(t, pool)
	day := func() Day {
		t.Helper()
		d, err := s.Create(ctx, me, NewDay{Title: "Interviews", Day: "2027-01-14", Zone: "America/New_York"}, 0)
		if err == nil {
			d, err = s.SaveRoom(ctx, me, d.ID, 0, RoomChange{Name: "Room 1", People: []Named{{Name: "Dr. Priya Nair", Email: "priya@example.org"}}})
		}
		if err == nil {
			d, err = s.AddApplicants(ctx, me, d.ID, []Named{{Name: "Amara Osei", Email: "amara@example.org"}, {Name: "Lucas Meyer", Email: "lucas@example.org"}})
		}
		if err == nil {
			d, err = s.WorkOut(ctx, me, d.ID)
		}
		if err != nil {
			t.Fatal(err)
		}
		return d
	}

	d := day()
	page, closed := context.WithCancel(ctx)
	j.before = func(ctx context.Context) error {
		closed()
		return ctx.Err()
	}
	if out, err := s.Send(page, me, d.ID, 0); err != nil || out.Sent != 3 || len(j.queue) != 3 {
		t.Fatalf("the page closed: %+v, %v, %d queued", out, err, len(j.queue))
	}

	d = day()
	j.queue, j.before = nil, func(context.Context) error {
		if len(j.queue) == 1 {
			return errors.New("the database is away")
		}
		return nil
	}
	if _, err := s.Send(ctx, me, d.ID, 0); err == nil {
		t.Fatal("two mails were not queued, and nothing says so")
	}
	j.before = nil
	if out, err := s.Send(ctx, me, d.ID, 0); err != nil || out.Sent != 2 || len(j.queue) != 3 {
		t.Fatalf("to all again: %+v, %v, %d queued", out, err, len(j.queue))
	}
}
