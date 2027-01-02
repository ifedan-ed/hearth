package interviews

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"hearth/internal/testenv"
)

// TestDayDeleted: a day of a season is deleted. Everybody who had it is told
// so, also when the page is closed meanwhile; and somebody who waits for
// another day, where a place came free too late for them to change, has that
// one now.
func TestDayDeleted(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := t.Context()
	j, m := &fakeJobs{}, &fakeMail{}
	now := time.Date(2032, 1, 2, 12, 0, 0, 0, time.UTC)
	s := New(Deps{Pool: pool, Mailer: m, Jobs: j, AddressLimit: fakeLimit{}, Log: slog.Default(), Origin: "https://hearth.test/", MasterKey: []byte("0123456789abcdef0123456789abcdef"),
		Now: func() time.Time { return now }})
	s.Register()
	me := owner(t, pool)
	season, err := s.NewSeason(ctx, me, "Pediatrics 2031-32")
	check := func() {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check()
	var days []Day
	for _, on := range []string{"2032-01-14", "2032-01-21"} {
		var d Day
		d, err = s.Create(ctx, me, NewDay{Title: "Interviews", Day: on, Zone: "America/New_York"}, season.ID)
		check()
		d, err = s.SaveRoom(ctx, me, d.ID, 0, RoomChange{Name: "Room 1", People: []Named{{Name: "Dr. Priya Nair", Email: "priya@example.org"}}})
		check()
		days = append(days, d)
	}
	season, err = s.AddListed(ctx, me, season.ID, []Named{{Name: "Amara Osei", Email: "amara@example.org"}, {Name: "Lucas Meyer", Email: "lucas@example.org"}, {Name: "Hana Sato", Email: "hana@example.org"}})
	check()
	one := func(name string) Listed {
		t.Helper()
		season, err = s.Season(ctx, me, season.ID)
		check()
		for _, a := range season.Applicants {
			if strings.HasPrefix(a.Name, name) {
				return a
			}
		}
		t.Fatalf("no %s", name)
		return Listed{}
	}
	choose := func(name string, day Day, wait bool) {
		t.Helper()
		_, err = s.Choose(ctx, strings.TrimPrefix(one(name).Link, "https://hearth.test/interview/dates/"), day.ID, wait)
		check()
	}
	places := func(day Day, n int) {
		t.Helper()
		season, err = s.SetPlaces(ctx, me, season.ID, day.ID, n)
		check()
	}
	places(days[0], 3)
	places(days[1], 1)
	_, err = s.Invite(ctx, me, season.ID, 0)
	check()
	choose("Hana", days[1], false)
	choose("Amara", days[0], false)
	choose("Lucas", days[0], false)
	now = now.Add(time.Minute)
	choose("Amara", days[1], true)
	_, err = s.WorkOut(ctx, me, days[0].ID)
	check()

	// Past the last day to change the first date.
	now = time.Date(2032, 1, 9, 12, 0, 0, 0, time.UTC)
	places(days[1], 2)
	if a := one("Amara"); a.Day == nil || *a.Day != days[0].ID {
		t.Fatalf("Amara keeps the first day: %+v", a)
	}
	j.queue = nil
	page, closed := context.WithCancel(ctx)
	j.before = func(ctx context.Context) error {
		closed()
		return ctx.Err()
	}
	if err := s.Delete(page, me, "alex", days[0].ID); err != nil {
		t.Fatal(err)
	}
	if len(j.queue) != 2 {
		t.Errorf("%d told, want Amara and Lucas", len(j.queue))
	}
	if a := one("Amara"); a.Day == nil || *a.Day != days[1].ID {
		t.Errorf("Amara has the second day: %+v", a)
	}

	// Who does not come is not invited.
	j.before, j.queue = nil, nil
	lucas := one("Lucas")
	if _, err = s.Decline(ctx, strings.TrimPrefix(lucas.Link, "https://hearth.test/interview/dates/")); err != nil {
		t.Fatal(err)
	}
	if out, err := s.Invite(ctx, me, season.ID, lucas.ID); code(err) != "interview_all_sent" || out.Sent != 0 {
		t.Errorf("invited though they do not come: %+v, %v", out, err)
	}
}

// TestCriterionIDs: a criterion made after one was deleted has an id of its
// own, for a sheet opened before may still hold a mark for that one.
func TestCriterionIDs(t *testing.T) {
	now := time.Date(2032, 1, 2, 12, 0, 0, 0, time.UTC)
	was := []Criterion{{ID: 1, Name: "Listening"}, {ID: 2, Name: "Fit"}}
	less, gone, err := criteriaNext(was, was[:1], now)
	if err != nil || len(less) != 1 || len(gone) != 1 {
		t.Fatalf("one deleted: %v %v %v", less, gone, err)
	}
	for range 2 { // twice: the last made is deleted and another made
		more, _, err := criteriaNext(less, append(less[:1:1], Criterion{Name: "Curiosity"}, Criterion{Name: "Care"}), now)
		if err != nil || len(more) != 3 || more[1].ID <= was[1].ID || more[1].ID == more[2].ID {
			t.Fatalf("two more: %v %v", more, err)
		}
		was, now = more, now.Add(time.Second)
	}
}
