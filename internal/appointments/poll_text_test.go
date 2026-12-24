package appointments

import "testing"

// A voter's name and address with bytes the database cannot hold are
// kept without them.
func TestPollVoteOddText(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	cal := e.calendar(ada)
	p, err := e.s.CreatePoll(e.ctx, ada, PollInput{Title: "Planning", Zone: "Africa/Lagos", CalendarID: cal.ID,
		Options: []Interval{{lagos(t, "2026-12-02 10:00"), lagos(t, "2026-12-02 11:00")}, {lagos(t, "2026-12-03 15:00"), lagos(t, "2026-12-03 16:00")}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range []VoteInput{{Name: "Sa\x00m"}, {Name: "Sam\xff", Email: "sam\x00@hearth.test"}, {Name: "Sam\r\n"}} {
		in.Answers = map[int64]string{p.Options[0].ID: "yes"}
		if _, err := e.s.Vote(e.ctx, p.Token, "", in); err != nil {
			t.Fatalf("%q: %v", in.Name, err)
		}
	}
	var n int
	if err := e.s.pool.QueryRow(e.ctx, `SELECT count(*) FROM appt_poll_votes WHERE name = 'Sam'`).Scan(&n); err != nil || n != 3 {
		t.Fatalf("%d votes of Sam, %v", n, err)
	}
}
