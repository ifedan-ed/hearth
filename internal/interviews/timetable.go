package interviews

import (
	"cmp"
	"slices"
)

// The timetable: which applicant is in which room in which round. Nobody is
// twice in one round, an applicant and an interviewer kept apart never
// meet, and the day has as few rounds as that allows. Pure: plain numbers in
// and out (timetable_test.go).

// place is one interview: a room in a round, and who comes to it. fixed:
// set by hand. Nobody (0) in a fixed place keeps it free.
type place struct {
	room      int64
	round     int
	applicant int64
	fixed     bool
}

// problem is what the timetable is made from.
type problem struct {
	rooms, applicants []int64
	// each is how many interviews an applicant has; 0: one in every room.
	each int
	// apart says that this applicant never comes to this room.
	apart func(applicant, room int64) bool
	// kept are the places set by hand, which stay as they are.
	kept []place
}

// wanted is how many interviews an applicant is to have: as many as asked,
// never more than the rooms they may come to.
func (p problem) wanted(applicant int64) int {
	n := 0
	for _, r := range p.rooms {
		if !p.apart(applicant, r) {
			n++
		}
	}
	if p.each > 0 {
		n = min(n, p.each)
	}
	return n
}

// spot is a room or an applicant with what they have in each round.
type spot map[int]*place

// workOut fills the timetable around the places set by hand.
//
// It is the colouring of a graph: applicants and rooms are its points, an
// interview is a line between two, and rounds are the colours, no two alike
// at one point. Such a graph (König) needs as many colours as its busiest
// point has lines, and swapping two colours along a path always makes room
// for the next line. Only around places set by hand, which no swap may
// move, can a round more be needed.
func workOut(p problem) []place {
	atRoom, atPerson := map[int64]spot{}, map[int64]spot{}
	for _, r := range p.rooms {
		atRoom[r] = spot{}
	}
	for _, a := range p.applicants {
		atPerson[a] = spot{}
	}
	met := map[[2]int64]bool{}
	rounds := 0
	put := func(l *place) {
		atRoom[l.room][l.round] = l
		if l.applicant != 0 {
			atPerson[l.applicant][l.round] = l
			met[[2]int64{l.applicant, l.room}] = true
		}
		rounds = max(rounds, l.round+1)
	}
	for _, k := range p.kept {
		if atRoom[k.room] == nil || (k.applicant != 0 && atPerson[k.applicant] == nil) {
			continue
		}
		k.fixed = true
		put(&k)
	}
	lines := p.lines(met)
	// As many rounds as the busiest needs, from the start.
	busy := map[int64]int{}
	for _, l := range lines {
		busy[l[0]]++
		busy[-l[1]]++
	}
	for a, s := range atPerson {
		rounds = max(rounds, len(s)+busy[a])
	}
	for r, s := range atRoom {
		rounds = max(rounds, len(s)+busy[-r])
	}
	for _, l := range lines {
		round := freeRound(atPerson[l[0]], atRoom[l[1]], rounds)
		if round < 0 {
			round = makeFree(atPerson, atRoom, l[0], l[1], rounds)
		}
		if round < 0 {
			round = rounds
		}
		put(&place{room: l[1], round: round, applicant: l[0]})
	}
	out := []place{}
	for _, s := range atRoom {
		for _, l := range s {
			out = append(out, *l)
		}
	}
	slices.SortFunc(out, func(a, b place) int { return cmp.Or(a.round-b.round, cmp.Compare(a.room, b.room)) })
	return out
}

// lines are the interviews still to be placed, each applicant with a room
// they have not. The order gives a day that reads well: everybody's first,
// then everybody's second, each beginning one room further on.
func (p problem) lines(met map[[2]int64]bool) [][2]int64 {
	var out [][2]int64
	load := map[int64]int{}
	left := map[int64]int{}
	for _, a := range p.applicants {
		left[a] = p.wanted(a)
		for _, r := range p.rooms {
			if met[[2]int64{a, r}] {
				left[a]--
				load[r]++
			}
		}
	}
	for step := range p.rooms {
		for i, a := range p.applicants {
			if left[a] <= 0 {
				continue
			}
			// The least busy room they may still come to; between equals the
			// one further on.
			best := int64(0)
			for k := range p.rooms {
				r := p.rooms[(i+step+k)%len(p.rooms)]
				if !met[[2]int64{a, r}] && !p.apart(a, r) && (best == 0 || load[r] < load[best]) {
					best = r
				}
			}
			if best == 0 {
				continue
			}
			met[[2]int64{a, best}] = true
			load[best]++
			left[a]--
			out = append(out, [2]int64{a, best})
		}
	}
	return out
}

// freeRound is the first round free for both; -1 for none.
func freeRound(a, b spot, rounds int) int {
	for n := range rounds {
		if a[n] == nil && b[n] == nil {
			return n
		}
	}
	return -1
}

// makeFree frees a round of the applicant's in the room: along the chain
// that leaves the room by turns through this round and one free in the room,
// the two change places. -1 when every such chain has a place set by hand.
func makeFree(atPerson, atRoom map[int64]spot, applicant, room int64, rounds int) int {
	for mine := range rounds {
		if atPerson[applicant][mine] != nil {
			continue
		}
		for its := range rounds {
			if atRoom[room][its] != nil {
				continue
			}
			if chain, ok := chainFrom(atPerson, atRoom, room, mine, its); ok {
				for _, l := range chain {
					delete(atRoom[l.room], l.round)
					delete(atPerson[l.applicant], l.round)
				}
				for _, l := range chain {
					l.round = mine + its - l.round
					atRoom[l.room][l.round], atPerson[l.applicant][l.round] = l, l
				}
				return mine
			}
		}
	}
	return -1
}

// chainFrom are the places from a room on by turns in the rounds first and
// second; not ok when one of them was set by hand.
func chainFrom(atPerson, atRoom map[int64]spot, room int64, first, second int) ([]*place, bool) {
	var chain []*place
	round, l := first, atRoom[room][first]
	for l != nil {
		if l.fixed {
			return nil, false
		}
		chain = append(chain, l)
		round = first + second - round
		if len(chain)%2 == 1 {
			l = atPerson[l.applicant][round]
		} else {
			l = atRoom[l.room][round]
		}
	}
	return chain, true
}

// span is a stretch of the day in minutes after midnight.
type span struct{ from, to int }

// roundStarts are the times the rounds begin: one after another with the
// time between, and after whatever everybody does at that time.
func roundStarts(starts, length, gap, rounds int, busy []span) []int {
	out := make([]int, 0, rounds)
	at := starts
	for len(out) < rounds {
		moved := false
		for _, b := range busy {
			if at < b.to && b.from < at+length {
				at, moved = b.to, true
			}
		}
		if moved {
			continue
		}
		out = append(out, at)
		at += length + gap
	}
	return out
}
