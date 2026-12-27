package interviews

import (
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"hearth/internal/mail"
	"hearth/internal/testenv"
)

// TestDateMails: an invitation, the choice, a change, a place from the
// waitlist and a cancellation are each mailed to that applicant alone, with
// one calendar entry that later mails move; and a mail about a date that was
// changed again before it went does not go.
func TestDateMails(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := t.Context()
	j, m, limit := &fakeJobs{}, &fakeMail{bad: "bad@example.org"}, fakeLimit{}
	now := time.Date(2032, 1, 2, 12, 0, 0, 0, time.UTC)
	s := New(Deps{Pool: pool, Mailer: m, Jobs: j, AddressLimit: limit, Log: slog.Default(), Origin: "https://hearth.test/", MasterKey: []byte("0123456789abcdef0123456789abcdef"),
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
	days := map[string]int64{}
	for _, on := range []string{"2032-01-14", "2032-01-21"} {
		var d Day
		d, err = s.Create(ctx, me, NewDay{Title: "Internal name", Day: on, Zone: "America/New_York"}, season.ID)
		check()
		days[on] = d.ID
	}
	season, err = s.AddListed(ctx, me, season.ID, []Named{{Name: "Amara Osei", Email: "amara@example.org"}, {Name: "Lucas Meyer", Email: "lucas@example.org"}, {Name: "Hana Sato"}, {Name: "Noah Brandt", Email: "bad@example.org"}})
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
	token := func(name string) string {
		return strings.TrimPrefix(one(name).Link, "https://hearth.test/interview/dates/")
	}
	// mailed sends what is queued: "to: subject" of each.
	mailed := func() ([]mail.Message, string) {
		m.sent = nil
		j.run(ctx)
		var out []string
		for _, x := range m.sent {
			out = append(out, x.To+": "+x.Subject)
		}
		return m.sent, strings.Join(out, "\n")
	}
	is := func(got, want string) {
		t.Helper()
		if got != want {
			t.Fatalf("mailed:\n%s\nwant:\n%s", got, want)
		}
	}

	if _, err := s.Invite(ctx, me, season.ID, 0); code(err) != "interview_no_open_days" {
		t.Fatalf("nothing to choose from: %v", err)
	}
	for _, day := range days {
		season, err = s.SetPlaces(ctx, me, season.ID, day, 1)
		check()
	}
	sent, err := s.Invite(ctx, me, season.ID, 0)
	if err != nil || sent.Sent != 3 || fmt.Sprint(sent.NoAddress) != "[Hana Sato]" {
		t.Fatalf("invited: %+v, %v", sent, err)
	}
	msgs, got := mailed()
	is(got, "amara@example.org: Choose your interview date: Pediatrics 2031-32\nlucas@example.org: Choose your interview date: Pediatrics 2031-32")
	if x := msgs[0]; !strings.Contains(x.Text, one("Amara").Link) || x.Calendar != nil || x.ReplyTo != "alex@hearth.test" || strings.Contains(x.Text, "Lucas") {
		t.Fatalf("the invitation: %+v", x)
	}
	if !one("Noah").Undelivered || one("Amara").Undelivered || one("Amara").State != "invited" {
		t.Fatalf("who has it: %+v", season.Applicants)
	}
	// All again: only the one it did not reach.
	if sent, err = s.Invite(ctx, me, season.ID, 0); err != nil || sent.Sent != 1 {
		t.Fatalf("again: %+v, %v", sent, err)
	}
	mailed()

	entry := func(x mail.Message, method, day, seq string) {
		t.Helper()
		text := strings.ReplaceAll(string(x.Calendar), "\r\n ", "")
		for _, want := range []string{"METHOD:" + method, "DTSTART;VALUE=DATE:" + day, "SEQUENCE:" + seq, fmt.Sprintf("UID:interview-date-%d@hearth.test", one("Amara").ID)} {
			if x.Method != method || !strings.Contains(text, want) {
				t.Fatalf("the entry has no %s: %s", want, text)
			}
		}
	}
	_, err = s.Choose(ctx, token("Amara"), days["2032-01-14"], false)
	check()
	msgs, got = mailed()
	is(got, "amara@example.org: Your interview date: Wednesday 14 January 2032")
	entry(msgs[0], "REQUEST", "20320114", "0")
	if strings.Contains(msgs[0].Text, "Internal name") {
		t.Fatalf("the day's own name: %s", msgs[0].Text)
	}
	// Changed and back again before a mail went: only the last goes.
	for _, on := range []string{"2032-01-21", "2032-01-14", "2032-01-21"} {
		_, err = s.Choose(ctx, token("Amara"), days[on], false)
		check()
	}
	msgs, got = mailed()
	is(got, "amara@example.org: Your new interview date: Wednesday 21 January 2032")
	entry(msgs[0], "REQUEST", "20320121", "3")

	// Lucas waits for the day Amara has, which the organiser then takes from
	// Amara; the organiser moves the day too.
	_, err = s.Choose(ctx, token("Lucas"), days["2032-01-21"], true)
	check()
	is(second(mailed()), "")
	_, err = s.Decline(ctx, token("Amara"))
	check()
	msgs, got = mailed()
	is(got, "amara@example.org: Interview date cancelled: Wednesday 21 January 2032\nlucas@example.org: You have a place: Wednesday 21 January 2032")
	entry(msgs[0], "CANCEL", "20320121", "4")
	d, err := s.Get(ctx, me, days["2032-01-21"])
	check()
	_, err = s.Save(ctx, me, d.ID, Settings{NewDay: NewDay{Title: d.Title, Day: "2032-01-22", Zone: d.Zone}, Starts: d.Starts, Length: d.Length, Gap: d.Gap, Each: d.Each})
	check()
	msgs, got = mailed()
	is(got, "lucas@example.org: Your new interview date: Thursday 22 January 2032")
	if !strings.Contains(msgs[0].Text, "Wednesday 21 January 2032") {
		t.Fatalf("not from when: %s", msgs[0].Text)
	}
	// Taken out of the season, the day is Lucas's still. Deleted, it is not.
	_, err = s.PutInSeason(ctx, me, d.ID, 0)
	check()
	is(second(mailed()), "")
	_, err = s.PutInSeason(ctx, me, d.ID, season.ID)
	check()
	mailed()
	check()
	if err = s.Delete(ctx, me, "alex", d.ID); err != nil {
		t.Fatal(err)
	}
	is(second(mailed()), "lucas@example.org: Interview date cancelled: Thursday 22 January 2032")
	if a := one("Lucas"); a.State != "invited" || a.Day != nil {
		t.Fatalf("after the day was deleted: %+v", a)
	}
}

func second[A, B any](_ A, b B) B { return b }
