package interviews

import (
	"math/rand/v2"
	"slices"
	"testing"
)

func ids(from, n int64) []int64 {
	out := make([]int64, n)
	for i := range out {
		out[i] = from + int64(i)
	}
	return out
}

func never(int64, int64) bool { return false }

// check fails unless the timetable is one: nobody twice in a round, no room
// twice, nobody with somebody they are kept apart from, everybody with as
// many interviews as they are to have, and places set by hand where they were.
func check(t *testing.T, p problem, got []place) (rounds int) {
	t.Helper()
	at, has, met := map[[2]int64]bool{}, map[int64]int{}, map[[2]int64]bool{}
	for _, l := range got {
		rounds = max(rounds, l.round+1)
		if room := [2]int64{-l.room, int64(l.round)}; at[room] {
			t.Fatalf("room %d twice in round %d", l.room, l.round)
		} else {
			at[room] = true
		}
		if l.applicant == 0 {
			continue
		}
		if who := [2]int64{l.applicant, int64(l.round)}; at[who] {
			t.Fatalf("applicant %d twice in round %d", l.applicant, l.round)
		} else {
			at[who] = true
		}
		if pair := [2]int64{l.applicant, l.room}; met[pair] {
			t.Fatalf("applicant %d twice in room %d", l.applicant, l.room)
		} else {
			met[pair] = true
		}
		if p.apart(l.applicant, l.room) {
			t.Fatalf("applicant %d in room %d, kept apart", l.applicant, l.room)
		}
		has[l.applicant]++
	}
	for _, a := range p.applicants {
		if has[a] != p.wanted(a) {
			t.Fatalf("applicant %d has %d interviews, wants %d", a, has[a], p.wanted(a))
		}
	}
	for _, k := range p.kept {
		if !slices.Contains(got, k) {
			t.Fatalf("%+v, set by hand, was moved", k)
		}
	}
	return rounds
}

// Eight applicants, four rooms: eight rounds, every room always busy, and
// each applicant with a pause after each interview.
func TestWorkOutAnOrdinaryDay(t *testing.T) {
	p := problem{rooms: ids(1, 4), applicants: ids(101, 8), apart: never}
	got := workOut(p)
	if n := check(t, p, got); n != 8 || len(got) != 32 {
		t.Fatalf("%d rounds, %d interviews", n, len(got))
	}
	// More rooms than applicants: as many rounds as rooms.
	p = problem{rooms: ids(1, 5), applicants: ids(101, 1), apart: never}
	if n := check(t, p, workOut(p)); n != 5 {
		t.Fatalf("one applicant, five rooms: %d rounds", n)
	}
	// Three interviews each among six rooms, shared out evenly.
	p = problem{rooms: ids(1, 6), applicants: ids(101, 12), each: 3, apart: never}
	got = workOut(p)
	load := map[int64]int{}
	for _, l := range got {
		load[l.room]++
	}
	if n := check(t, p, got); n != 6 {
		t.Fatalf("three each: %d rounds", n)
	}
	for r, n := range load {
		if n != 6 {
			t.Fatalf("room %d has %d interviews, want 6", r, n)
		}
	}
	if got := workOut(problem{apart: never}); len(got) != 0 {
		t.Fatalf("nobody: %v", got)
	}
}

// Without places set by hand the day is as short as its busiest room or
// applicant allows, whatever conflicts there are; with them it is still a
// timetable.
func TestWorkOutAnyDay(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for range 400 {
		apart := map[[2]int64]bool{}
		p := problem{rooms: ids(1, 1+r.Int64N(12)), applicants: ids(101, 1+r.Int64N(20)), each: r.IntN(5),
			apart: func(a, room int64) bool { return apart[[2]int64{a, room}] }}
		for range r.IntN(12) {
			apart[[2]int64{p.applicants[r.IntN(len(p.applicants))], p.rooms[r.IntN(len(p.rooms))]}] = true
		}
		got := workOut(p)
		n := check(t, p, got)
		busiest, load := 0, map[int64]int{}
		for _, l := range got {
			load[l.room]++
			load[l.applicant]++
			busiest = max(busiest, load[l.room], load[l.applicant])
		}
		if n != busiest {
			t.Fatalf("%d rounds, %d would do", n, busiest)
		}
		// Some of them kept as if set by hand, and one place kept free.
		for _, l := range got {
			if r.IntN(4) == 0 {
				l.fixed = true
				p.kept = append(p.kept, l)
			}
		}
		if free := (place{room: p.rooms[0], round: n, fixed: true}); true {
			p.kept = append(p.kept, free)
		}
		for i := range p.kept {
			p.kept[i].fixed = true
		}
		check(t, p, workOut(p))
	}
}

// Rounds follow one another and go round what everybody does.
func TestRoundStarts(t *testing.T) {
	busy := []span{{670, 690}, {540, 570}}
	got := roundStarts(550, 20, 5, 6, busy)
	if want := []int{570, 595, 620, 645, 690, 715}; !slices.Equal(got, want) {
		t.Fatalf("%v, want %v", got, want)
	}
}
