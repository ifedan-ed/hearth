package interviews

import (
	"bytes"
	"context"
	"crypto/sha256"
	"slices"
	"strings"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/plaintext"
)

// The day while it is held, for its organiser: which room has whom, who is
// missing, and what can be done about it: a word to people, somebody moved
// into the round going on, an interview ended.

// gone is how long after a page last asked its person counts as away. Pages
// ask every few seconds on the day.
const gone = 90 * time.Second

// maxMessage bounds one message.
const maxMessage = 500

var (
	ErrBadMessage = fault.Invalid("interview_message", "Write at most 500 characters")
	ErrNobody     = fault.Conflict("interview_nobody", "Nobody is there to read it")
	ErrNoRound    = fault.Conflict("interview_no_round", "This room has no interview going on")
)

// Whereabouts is somebody on the day.
type Whereabouts struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	// State: call, in the call now; here, their page is open and they said
	// that they have come; away, they came and their page is closed; missing,
	// not come yet.
	State string `json:"state" enum:"call,here,away,missing"`
}

// RoomNow is a room and its interview going on, or its next.
type RoomNow struct {
	Room int64  `json:"room"`
	Name string `json:"name"`
	// Item is its interview's name in the addresses ("" when the room has
	// none any more).
	Item         string        `json:"item"`
	Round        int           `json:"round"`
	On           bool          `json:"on" doc:"Going on; otherwise the room's next"`
	Start        time.Time     `json:"start"`
	End          time.Time     `json:"end"`
	Applicant    *Whereabouts  `json:"applicant,omitempty"`
	Interviewers []Whereabouts `json:"interviewers"`
}

// Between is an applicant without an interview going on.
type Between struct {
	Whereabouts
	Next     *time.Time `json:"next,omitempty" doc:"Their next interview or common session; absent when there is none"`
	NextRoom string     `json:"nextRoom,omitempty"`
}

// Word is what somebody wrote to the organiser.
type Word struct {
	ID     int64     `json:"id"`
	Person int64     `json:"person"`
	Name   string    `json:"name"`
	Text   string    `json:"text"`
	At     time.Time `json:"at"`
}

// Overview is the day now.
type Overview struct {
	Now time.Time `json:"now" doc:"The server's clock"`
	// Round is the round going on, from 0; -1 between rounds.
	Round  int `json:"round"`
	Rounds int `json:"rounds"`
	// NextRound is when the round after now begins.
	NextRound *time.Time `json:"nextRound,omitempty" doc:"When the next round begins; absent after the last"`
	Rooms     []RoomNow  `json:"rooms"`
	Between   []Between  `json:"between"`
	Words     []Word     `json:"words"`
	// Together is what everybody does now, "" for nothing.
	Together string `json:"together,omitempty"`
}

// Overview is one of owner's days as it stands now.
func (s *Service) Overview(ctx context.Context, owner, id int64) (Overview, error) {
	d, err := s.q.InterviewDay(ctx, store.InterviewDayParams{ID: id, OwnerID: owner})
	if db.NotFound(err) {
		return Overview{}, ErrNotFound
	}
	if err != nil {
		return Overview{}, err
	}
	w, err := readWhole(ctx, s.q, d)
	if err != nil {
		return Overview{}, err
	}
	in, err := s.inCalls(ctx, w)
	if err != nil {
		return Overview{}, err
	}
	words, err := s.q.InterviewMessagesFrom(ctx, id)
	if err != nil {
		return Overview{}, err
	}
	out := w.overview(s.d.Now(), in)
	for _, m := range words {
		out.Words = append(out.Words, Word{ID: m.ID, Person: m.PersonID, Name: m.Name, Text: m.Text, At: m.At})
	}
	return out, nil
}

// inCalls are the people who are in one of the day's calls now.
func (s *Service) inCalls(ctx context.Context, w whole) (map[int64]bool, error) {
	items := w.items()
	var ids []int64
	for _, it := range items {
		if it.meeting != nil && !it.finished {
			ids = append(ids, *it.meeting)
		}
	}
	in := map[int64]bool{}
	if len(ids) == 0 {
		return in, nil
	}
	calls, err := s.q.InterviewCallsLive(ctx, ids)
	if err != nil {
		return nil, err
	}
	guests, err := s.q.InterviewCallGuests(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, it := range items {
		if it.meeting == nil {
			continue
		}
		c, ok := find(calls, func(c store.InterviewCallsLiveRow) bool { return c.ID == *it.meeting })
		if !ok || len(c.People) == 0 {
			continue
		}
		for _, p := range w.people {
			if !it.has(p) {
				continue
			}
			// The call knows them as Talk does: by the hash of the secret
			// they came in with (talk.NamedGuest).
			hash := sha256.Sum256([]byte(s.guest(p, it.id, c.Token)))
			g, ok := find(guests, func(g store.InterviewCallGuestsRow) bool {
				return g.MeetingID == c.ID && bytes.Equal(g.TokenHash, hash[:])
			})
			if ok && slices.Contains(c.People, -g.ID) {
				in[p.ID] = true
			}
		}
	}
	return in, nil
}

// on says whether the item is going on.
func (it item) on(now time.Time) bool { return !now.Before(it.start) && now.Before(it.closes) }

func (w whole) overview(now time.Time, in map[int64]bool) Overview {
	out := Overview{Now: now, Round: -1, Rounds: len(w.rounds()), Rooms: []RoomNow{}, Between: []Between{}, Words: []Word{}}
	for _, at := range w.rounds() {
		if from := w.at(at); from.After(now) {
			out.NextRound = &from
			break
		}
	}
	items := w.items()
	where := func(p store.InterviewPerson) Whereabouts {
		state := "missing"
		switch {
		case in[p.ID]:
			state = "call"
		case p.HereAt != nil && !p.HereAt.Before(w.at(0)):
			if state = "away"; p.SeenAt != nil && now.Sub(*p.SeenAt) < gone {
				state = "here"
			}
		}
		return Whereabouts{ID: p.ID, Name: p.Name, State: state}
	}
	busy := map[int64]bool{}
	for _, r := range w.rooms {
		at := RoomNow{Room: r.ID, Name: r.Name, Round: -1, Interviewers: []Whereabouts{}}
		for _, p := range w.people {
			if p.RoomID != nil && *p.RoomID == r.ID {
				at.Interviewers = append(at.Interviewers, where(p))
			}
		}
		it, ok := find(items, func(i item) bool { return i.event == 0 && i.room == r.ID && !i.finished && now.Before(i.closes) })
		if ok {
			at.Item, at.Round, at.On, at.Start, at.End = it.id, it.round, it.on(now), it.start, it.end
			if p, ok := find(w.people, func(p store.InterviewPerson) bool { return p.ID == it.applicant }); ok {
				a := where(p)
				at.Applicant = &a
				busy[p.ID] = busy[p.ID] || at.On
			}
			if at.On {
				out.Round = it.round
			}
		}
		out.Rooms = append(out.Rooms, at)
	}
	for _, it := range items {
		if it.event != 0 && !now.Before(it.start) && now.Before(it.end) {
			out.Together = it.title
		}
	}
	for _, p := range w.people {
		if p.RoomID != nil || p.Out || busy[p.ID] {
			continue
		}
		b := Between{Whereabouts: where(p)}
		if it, ok := find(items, func(i item) bool { return i.has(p) && !i.finished && i.start.After(now) }); ok {
			b.Next = &it.start
			b.NextRoom = it.title
		}
		out.Between = append(out.Between, b)
	}
	return out
}

// Tell writes to people: one person, the room with its interview going on,
// or (neither) everybody who has come.
func (s *Service) Tell(ctx context.Context, owner, id, person, room int64, text string) error {
	text, err := cleanMessage(text)
	if err != nil {
		return err
	}
	now := s.d.Now()
	_, err = s.change(ctx, owner, id, func(q *store.Queries, w whole) error {
		var to []int64
		var on *item
		if room != 0 {
			if it, ok := find(w.items(), func(i item) bool { return i.event == 0 && i.room == room && i.on(now) }); ok {
				on = &it
			}
		}
		for _, p := range w.people {
			switch {
			case p.Out:
			case person != 0:
				if p.ID == person {
					to = append(to, p.ID)
				}
			case room != 0:
				if (p.RoomID != nil && *p.RoomID == room) || (on != nil && on.applicant == p.ID) {
					to = append(to, p.ID)
				}
			default:
				to = append(to, p.ID)
			}
		}
		if len(to) == 0 {
			return ErrNobody
		}
		for _, p := range to {
			if err := q.InterviewMessageAdd(ctx, store.InterviewMessageAddParams{PersonID: p, Text: text, At: now}); err != nil {
				return err
			}
		}
		return nil
	})
	return err
}

// Ask is the holder of a link writing to the organiser.
func (s *Service) Ask(ctx context.Context, token, text string) error {
	r, err := s.byLink(ctx, token)
	if err != nil {
		return err
	}
	if text, err = cleanMessage(text); err != nil {
		return err
	}
	if s.d.AskLimit != nil {
		if ok, err := s.d.AskLimit.Allow(ctx, s.token(r.InterviewPerson)); err == nil && !ok {
			return fault.New(429, "too_many", "Too many at once; try again in a few minutes")
		}
	}
	return s.q.InterviewMessageAdd(ctx, store.InterviewMessageAddParams{PersonID: r.InterviewPerson.ID, FromPerson: true, Text: text, At: s.d.Now()})
}

func cleanMessage(text string) (string, error) {
	text = strings.TrimSpace(plaintext.Typed(text))
	if text == "" || len([]rune(text)) > maxMessage {
		return "", ErrBadMessage
	}
	return text, nil
}

// EndRound ends a room's interview going on, as its interviewer's Finish.
func (s *Service) EndRound(ctx context.Context, owner, id, room int64) (Day, error) {
	return s.change(ctx, owner, id, func(q *store.Queries, w whole) error {
		now := s.d.Now()
		it, ok := find(w.items(), func(i item) bool { return i.event == 0 && i.room == room && !i.finished && i.on(now) })
		if !ok {
			return ErrNoRound
		}
		return q.InterviewPlaceFinish(ctx, store.InterviewPlaceFinishParams{RoomID: it.room, Round: int32(it.round), FinishedAt: &now})
	})
}

// Move brings an applicant into a room's interview going on. If they are in
// another room in this round the two rooms change applicants; if they were
// to come to this room later, whoever is moved out has that place instead,
// where they are free. Both are told by their own pages.
func (s *Service) Move(ctx context.Context, owner, id, applicant, room int64) (Day, error) {
	return s.change(ctx, owner, id, func(q *store.Queries, w whole) error {
		now := s.d.Now()
		if p, ok := find(w.people, func(p store.InterviewPerson) bool { return p.ID == applicant }); !ok || p.RoomID != nil || p.Out {
			return ErrBadPlace
		}
		round := w.roundAt(now)
		if _, ok := find(w.rooms, func(r store.InterviewRoom) bool { return r.ID == room }); !ok || round < 0 {
			return ErrNoRound
		}
		set := func(room, who int64, round int) error {
			if who == 0 {
				return q.InterviewPlaceDelete(ctx, store.InterviewPlaceDeleteParams{RoomID: room, Round: int32(round)})
			}
			return q.InterviewPlaceSet(ctx, place{room: room, round: round, applicant: who, fixed: true}.row())
		}
		var out int64
		var from, later *place
		all := make([]place, len(w.places))
		for n, x := range w.places {
			all[n] = placeOf(x)
		}
		for _, l := range all {
			switch {
			case l.room == room && l.round == round:
				out = l.applicant
			case l.applicant != applicant:
			case l.round == round:
				from = &l
			case l.room == room && l.round > round:
				later = &l
			}
		}
		if out == applicant {
			return nil
		}
		if from != nil {
			if err := set(from.room, out, round); err != nil {
				return err
			}
			// Whoever is moved the other way was to come there later: once
			// is enough.
			for _, l := range all {
				if out != 0 && l.applicant == out && l.room == from.room && l.round > round {
					if err := set(l.room, 0, l.round); err != nil {
						return err
					}
				}
			}
		}
		if later != nil {
			who := int64(0)
			if from == nil && out != 0 && w.free(&out, int32(later.round)) {
				who = out
			}
			if err := set(room, who, later.round); err != nil {
				return err
			}
		}
		return set(room, applicant, round)
	})
}

// roundAt is the round going on, the time after it included; -1 for none.
func (w whole) roundAt(now time.Time) int {
	for n, at := range w.rounds() {
		if from := w.at(at); !now.Before(from) && now.Before(w.at(at+int(w.day.Length+w.day.Gap))) {
			return n
		}
	}
	return -1
}
