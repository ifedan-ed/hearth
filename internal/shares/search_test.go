package shares_test

import (
	"testing"

	"hearth/internal/db/store"
)

// What a person types in the search for people, groups and teams is text,
// never a pattern: "_" and "%" found everybody.
func TestSearchIsNoPattern(t *testing.T) {
	e := newEnv(t, false)
	ada := e.user("ada", "user")
	e.user("a_b", "user")
	var team int64
	for _, sql := range []string{"INSERT INTO groups (name) VALUES ('Staff'), ('50% group')", "UPDATE users SET email = username || '@example.com'"} {
		if _, err := e.pool.Exec(e.ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.pool.QueryRow(e.ctx, "INSERT INTO teams (name) VALUES ('Ward') RETURNING id").Scan(&team); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(e.ctx, "INSERT INTO team_members (team_id, user_id, role) VALUES ($1, $2, 'owner')", team, ada.ID); err != nil {
		t.Fatal(err)
	}
	for q, want := range map[string]int{"%": 0, "_": 0, "ad": 1, "a_": 1, "AD": 1} {
		p, err := e.us.SearchPeople(e.ctx, q, 10)
		if err != nil || len(p) != want {
			t.Errorf("people %q: %v %v, want %d", q, p, err, want)
		}
	}
	for q, want := range map[string]int{"%": 0, "ad": 1, "a_": 1, "ADA@": 1} {
		p, err := e.q.SearchAttendees(e.ctx, store.SearchAttendeesParams{Q: q, Lim: 10})
		if err != nil || len(p) != want {
			t.Errorf("attendees %q: %v %v, want %d", q, p, err, want)
		}
	}
	for q, want := range map[string]int{"%": 1, "_": 0, "taf": 1} {
		g, err := e.q.SearchGroups(e.ctx, store.SearchGroupsParams{Q: q, Lim: 5})
		if err != nil || len(g) != want {
			t.Errorf("groups %q: %v %v, want %d", q, g, err, want)
		}
	}
	for q, want := range map[string]int{"%": 0, "_": 0, "war": 1} {
		g, err := e.q.SearchTeamsOfUser(e.ctx, store.SearchTeamsOfUserParams{UserID: ada.ID, Q: q, Lim: 5})
		if err != nil || len(g) != want {
			t.Errorf("teams %q: %v %v, want %d", q, g, err, want)
		}
	}
}
