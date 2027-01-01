package talk

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Breakout rooms (docs/decisions.md, "Talk's breakout rooms"): a call's
// host splits the call into rooms, by hand or at random, and brings
// everyone back later. Each breakout room is a LiveKit room of its own
// ("hearth-call-<id>-r<n>", livekit.go breakoutRoom); the main room stays
// the call's own. Moving is the device's: it hears that the plan changed,
// reads it, and connects to its room with a token Hearth gives for that
// room alone (BreakoutJoin), so nobody can walk into another room; only a
// host may visit any room.
//
// The server keeps the plan, never anything said in the rooms: how many
// rooms, open or not, the timer's end and who is placed where. A
// broadcast to every room carries words, and a chat's call is end-to-end
// encrypted, so the host's device sends it itself: Hearth gives it a
// hidden, data-only token for each room (RelayTickets), and the words go
// over each room's data channel under the call's key.
//
// While a call has breakout rooms, someone leaving one LiveKit room is
// not someone leaving the call: a device moving between rooms leaves one
// and joins the next. Who is in the call is then what LiveKit has in all
// of its rooms together (peopleNow), and the call ends only when the
// sweep finds every room empty, never on one room's webhook.
//
// Hosts: in a chat, whoever started the call and the chat's owners; in a
// meeting, its organiser and the Hearth people its event invites (who
// let people in from the lobby too). Guests never host. Direct chats have
// no breakout rooms: a call of two has nothing to split.

// BreakoutTopic is the data channel topic Hearth says "the plan changed"
// on in every room of the call (a version, never the plan itself: each
// device reads that from BreakoutState). Broadcasts and the call's
// whiteboard have topics of their own, sent by devices
// (web/src/screens/talk/call/breakouts.ts, board.ts).
const BreakoutTopic = "hearth.breakouts"

// MaxBreakoutRooms bounds the rooms a call is split into (as the table's
// check): more rooms than people helps nobody, and each is a LiveKit room.
const MaxBreakoutRooms = 50

// MaxBreakoutMinutes bounds the host's timer.
const MaxBreakoutMinutes = 24 * 60

var (
	ErrNotHost         = fault.New(403, "talk_not_host", "Only the call's host can do that")
	ErrBreakoutsDirect = fault.Invalid("talk_breakouts_direct", "A call of two has no breakout rooms")
	ErrBadBreakout     = fault.Invalid("talk_bad_breakout", "That is not one of the call's rooms")
	ErrBreakoutsClosed = fault.New(409, "talk_breakouts_closed", "The breakout rooms are closed")
)

// CallSide is one person's place in a call, as the routes a host has see
// them: the call, who they are in it (a person's id, a meeting guest's
// negated), the name they show, and whether they host it. Made by
// ChatCallSide or MeetingCallSide.
type CallSide struct {
	call   store.TalkCall
	me     int64
	name   string
	host   bool
	direct bool
	// meeting: a meeting's call, whose guests came in by its lobby.
	meeting bool
	// hosts: who may host the call (the starter and the chat's owners, or
	// the meeting's organiser and invitees), for the devices to honour a
	// host's word (a broadcast, clearing the whiteboard) from them alone.
	hosts []int64
	// rec is what a recording of the call is made with (recording.go).
	rec recordingOf
}

// BreakoutSeat is someone placed in a room: who, as the call knows them, and
// the room (0: the main room).
type BreakoutSeat struct {
	Who  int64 `json:"who"`
	Room int   `json:"room" minimum:"0" maximum:"50"`
}

// BreakoutPerson is someone in the call now, with the room they belong in.
type BreakoutPerson struct {
	Who  int64  `json:"who"`
	Name string `json:"name"`
	Room int    `json:"room"`
}

// Breakouts is a call's breakout rooms as a device in it sees them.
type Breakouts struct {
	// Open: the call is split now. Rooms: how many breakout rooms (0: it
	// never was split).
	Open  bool `json:"open"`
	Rooms int  `json:"rooms"`
	// EndsAt: the host's timer; everyone comes back then.
	EndsAt *time.Time `json:"endsAt,omitempty"`
	// Version moves on with every change.
	Version int64 `json:"version"`
	// People: everyone in the call now, with the room each belongs in;
	// Seats: everyone placed, in the call now or not.
	People []BreakoutPerson `json:"people"`
	Seats  []BreakoutSeat   `json:"seats"`
	// Me: the asker as the call knows them; Room: the room they belong in
	// (0 while closed); Host: they may change the plan and visit rooms.
	Me   int64 `json:"me"`
	Room int   `json:"room"`
	Host bool  `json:"host"`
	// Hosts: who may host, as the call knows them.
	Hosts []int64 `json:"hosts"`
	// Locked: a host lets nobody new in. Board: those who do not host may
	// draw on the whiteboard (moderation.go).
	Locked bool `json:"locked"`
	Board  bool `json:"board"`
}

// BreakoutPlan is how a host opens the rooms: how many, people dealt at
// random (Random) or placed by hand (Seats; anyone not placed stays in
// the main room), and a timer in minutes (0: none).
type BreakoutPlan struct {
	Rooms   int            `json:"rooms" minimum:"1" maximum:"50"`
	Random  bool           `json:"random,omitempty"`
	Seats   []BreakoutSeat `json:"seats,omitempty" maxItems:"5000"`
	Minutes int            `json:"minutes,omitempty" minimum:"0" maximum:"1440"`
}

// BreakoutTicket is a host's way into one room to say a broadcast there.
type BreakoutTicket struct {
	Room  int    `json:"room"`
	Token string `json:"token"`
}

// BreakoutRelay is a host's tickets into every room of the call, with LiveKit's
// address.
type BreakoutRelay struct {
	URL     string           `json:"url"`
	Tickets []BreakoutTicket `json:"tickets"`
}

// ChatCallSide is a member's place in a chat's call going on: the host
// when they started it or own the chat (role, the route's access check).
func (s *Service) ChatCallSide(ctx context.Context, p Person, role string, room, call int64) (CallSide, error) {
	if s.d.LiveKit == nil {
		return CallSide{}, ErrCallsOff
	}
	q := store.New(s.d.Pool)
	row, err := q.TalkCallByID(ctx, store.TalkCallByIDParams{ID: call, RoomID: room})
	if err != nil {
		return CallSide{}, orNoCall(err)
	}
	if row.EndedAt != nil {
		return CallSide{}, ErrNoCall
	}
	r, err := q.TalkRoom(ctx, room)
	if err != nil {
		return CallSide{}, err
	}
	var hosts []int64
	if row.StartedBy != nil {
		hosts = append(hosts, *row.StartedBy)
	}
	if owners, err := q.TalkRoomOwners(ctx, room); err == nil {
		for _, o := range owners {
			if !slices.Contains(hosts, o) {
				hosts = append(hosts, o)
			}
		}
	} else {
		return CallSide{}, err
	}
	name := p.Username
	if people, err := q.TalkPeople(ctx, []int64{p.ID}); err == nil && len(people) == 1 && people[0].DisplayName != "" {
		name = people[0].DisplayName
	}
	host := role == "owner" || (row.StartedBy != nil && *row.StartedBy == p.ID)
	direct := r.Kind == "direct"
	return CallSide{call: row, me: p.ID, name: name, host: host, direct: direct, hosts: hosts,
		rec: recordingOf{may: role == "owner" || direct, sealed: !r.Standard, owner: p.ID, chat: &room, title: r.Name}}, nil
}

// MeetingCallSide is a visitor's place in a meeting's call going on: the
// host when invited (the organiser or a Hearth person of the event).
func (s *Service) MeetingCallSide(ctx context.Context, token string, v Visitor, call int64) (CallSide, error) {
	if s.d.LiveKit == nil {
		return CallSide{}, ErrCallsOff
	}
	if v.identity() == 0 {
		return CallSide{}, ErrNoVisitor
	}
	q := store.New(s.d.Pool)
	m, err := s.openMeeting(ctx, q, token)
	if err != nil {
		return CallSide{}, err
	}
	// Someone still waiting in the lobby is not in the call.
	if l, err := lobbyOf(ctx, q, m, v); err != nil {
		return CallSide{}, err
	} else if l != LobbyNone && l != LobbyAdmitted {
		return CallSide{}, ErrNoCall
	}
	row, err := q.TalkCallByID(ctx, store.TalkCallByIDParams{ID: call, RoomID: *m.RoomID})
	if err != nil {
		return CallSide{}, orNoCall(err)
	}
	if row.EndedAt != nil {
		return CallSide{}, ErrNoCall
	}
	hosts := append([]int64{m.OwnerID}, m.Invitees...)
	// Interviews are not recorded (docs/interviews-plan.md).
	return CallSide{call: row, me: v.identity(), name: v.Name, host: invited(m, v), meeting: true, hosts: hosts,
		rec: recordingOf{may: invited(m, v) && !m.Interview, owner: m.OwnerID, meeting: &m.ID, title: m.Title}}, nil
}

// BreakoutState is the call's breakout rooms as the asker sees them. A
// timer that ran out closes the rooms here, before the answer, so the
// first device to ask after the end hears that everyone is back.
func (s *Service) BreakoutState(ctx context.Context, side CallSide) (Breakouts, error) {
	q := store.New(s.d.Pool)
	b, err := q.TalkBreakout(ctx, side.call.ID)
	if db.NotFound(err) {
		return s.breakoutsOf(ctx, q, side, nil, nil)
	}
	if err != nil {
		return Breakouts{}, err
	}
	if b.Open && b.EndsAt != nil && !b.EndsAt.After(time.Now()) {
		if closed, err := q.TalkBreakoutClose(ctx, side.call.ID); err == nil {
			b = closed
			s.tellBreakouts(ctx, b)
		} else if !db.NotFound(err) {
			return Breakouts{}, err
		}
	}
	seats, err := q.TalkBreakoutSeats(ctx, side.call.ID)
	if err != nil {
		return Breakouts{}, err
	}
	return s.breakoutsOf(ctx, q, side, &b, seats)
}

// breakoutsOf makes the answer: the plan (nil: never split), everyone in
// the call now with their names and rooms.
func (s *Service) breakoutsOf(ctx context.Context, q *store.Queries, side CallSide, b *store.TalkBreakout, rows []store.TalkBreakoutSeatsRow) (Breakouts, error) {
	out := Breakouts{Me: side.me, Host: side.host, Hosts: side.hosts, Seats: make([]BreakoutSeat, len(rows)), People: []BreakoutPerson{}, Board: true}
	if r, err := q.TalkCallRules(ctx, side.call.ID); err == nil {
		out.Locked, out.Board = r.Locked, r.Board
	} else if !db.NotFound(err) {
		return Breakouts{}, err
	}
	for i, r := range rows {
		out.Seats[i] = BreakoutSeat{Who: r.Who, Room: int(r.Room)}
	}
	if out.Hosts == nil {
		out.Hosts = []int64{}
	}
	if b != nil {
		out.Open, out.Rooms, out.EndsAt, out.Version = b.Open, int(b.Rooms), b.EndsAt, b.Version
	}
	roomOf := func(who int64) int {
		if !out.Open {
			return 0
		}
		for _, st := range out.Seats {
			if st.Who == who {
				return st.Room
			}
		}
		return 0
	}
	out.Room = roomOf(side.me)
	names, err := s.callNames(ctx, q, side.call.People)
	if err != nil {
		return Breakouts{}, err
	}
	for _, who := range side.call.People {
		out.People = append(out.People, BreakoutPerson{Who: who, Name: names[who], Room: roomOf(who)})
	}
	return out, nil
}

// callNames names the people in a call: Hearth people by their shown
// names, a meeting's guests (negative) by the names they typed.
func (s *Service) callNames(ctx context.Context, q *store.Queries, who []int64) (map[int64]string, error) {
	var people, guests []int64
	for _, w := range who {
		if w > 0 {
			people = append(people, w)
		} else if w < 0 {
			guests = append(guests, -w)
		}
	}
	out := make(map[int64]string, len(who))
	if len(people) > 0 {
		// TalkNames: people of other servers are disabled accounts here.
		rows, err := q.TalkNames(ctx, people)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			out[r.ID] = displayName(r.DisplayName, strings.TrimPrefix(r.Username, "@"))
		}
	}
	if len(guests) > 0 {
		rows, err := q.TalkGuestNames(ctx, guests)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			out[-r.ID] = r.Name
		}
	}
	return out, nil
}

// hostOnly refuses anyone but a host of a call that can be split.
func hostOnly(side CallSide) error {
	if side.direct {
		return ErrBreakoutsDirect
	}
	if !side.host {
		return ErrNotHost
	}
	return nil
}

// OpenBreakouts splits the call (again, when it was before): the rooms,
// who goes where, the timer. Everyone hears it and moves.
func (s *Service) OpenBreakouts(ctx context.Context, side CallSide, plan BreakoutPlan) (Breakouts, error) {
	if err := hostOnly(side); err != nil {
		return Breakouts{}, err
	}
	if plan.Rooms < 1 || plan.Rooms > MaxBreakoutRooms || plan.Minutes < 0 || plan.Minutes > MaxBreakoutMinutes {
		return Breakouts{}, ErrBadBreakout
	}
	seats := plan.Seats
	if plan.Random {
		// Everyone in the call but the host who splits it, who stays in
		// the main room (and may visit any room).
		seats = deal(slices.DeleteFunc(slices.Clone(side.call.People), func(w int64) bool { return w == side.me }), plan.Rooms, rand.Shuffle)
	}
	for _, st := range seats {
		if st.Room < 0 || st.Room > plan.Rooms {
			return Breakouts{}, ErrBadBreakout
		}
	}
	var ends *time.Time
	if plan.Minutes > 0 {
		t := time.Now().Add(time.Duration(plan.Minutes) * time.Minute)
		ends = &t
	}
	// Rooms of an earlier, larger split: closed below, so nobody is left in
	// a room the new plan does not have.
	before, err := s.breakoutRooms(ctx, store.New(s.d.Pool), side.call.ID)
	if err != nil {
		return Breakouts{}, err
	}
	var b store.TalkBreakout
	err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		var err error
		if b, err = q.TalkBreakoutOpen(ctx, store.TalkBreakoutOpenParams{CallID: side.call.ID, Rooms: int32(plan.Rooms), EndsAt: ends}); err != nil {
			return err
		}
		if err := q.TalkBreakoutClearSeats(ctx, side.call.ID); err != nil {
			return err
		}
		for _, st := range seats {
			if err := q.TalkBreakoutSeat(ctx, store.TalkBreakoutSeatParams{CallID: side.call.ID, Who: st.Who, Room: int32(st.Room)}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return Breakouts{}, err
	}
	for n := plan.Rooms + 1; n <= before; n++ {
		if err := s.d.LiveKit.deleteNamed(ctx, breakoutRoom(side.call.ID, n)); err != nil {
			s.d.Log.Warn("talk: breakout room not closed", "call", side.call.ID, "room", n, "err", err)
		}
	}
	s.tellBreakouts(ctx, b)
	return s.BreakoutState(ctx, side)
}

// deal places people in rooms 1..rooms at random, as evenly as they go
// (the first rooms one more when they do not divide).
func deal(people []int64, rooms int, shuffle func(n int, swap func(i, j int))) []BreakoutSeat {
	shuffle(len(people), func(i, j int) { people[i], people[j] = people[j], people[i] })
	out := make([]BreakoutSeat, len(people))
	for i, w := range people {
		out[i] = BreakoutSeat{Who: w, Room: i%rooms + 1}
	}
	return out
}

// SeatBreakouts places people while the rooms are open: someone who came
// late, or someone moved to another room (0: back to the main room).
func (s *Service) SeatBreakouts(ctx context.Context, side CallSide, seats []BreakoutSeat) (Breakouts, error) {
	if err := hostOnly(side); err != nil {
		return Breakouts{}, err
	}
	var b store.TalkBreakout
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		cur, err := q.TalkBreakout(ctx, side.call.ID)
		if db.NotFound(err) || (err == nil && !cur.Open) {
			return ErrBreakoutsClosed
		}
		if err != nil {
			return err
		}
		for _, st := range seats {
			if st.Room < 0 || st.Room > int(cur.Rooms) {
				return ErrBadBreakout
			}
			if err := q.TalkBreakoutSeat(ctx, store.TalkBreakoutSeatParams{CallID: side.call.ID, Who: st.Who, Room: int32(st.Room)}); err != nil {
				return err
			}
		}
		b, err = q.TalkBreakoutBump(ctx, side.call.ID)
		return err
	})
	if err != nil {
		return Breakouts{}, err
	}
	s.tellBreakouts(ctx, b)
	return s.BreakoutState(ctx, side)
}

// BreakoutTimer sets the host's timer to minutes from now (0: no timer).
func (s *Service) BreakoutTimer(ctx context.Context, side CallSide, minutes int) (Breakouts, error) {
	if err := hostOnly(side); err != nil {
		return Breakouts{}, err
	}
	if minutes < 0 || minutes > MaxBreakoutMinutes {
		return Breakouts{}, ErrBadBreakout
	}
	var ends *time.Time
	if minutes > 0 {
		t := time.Now().Add(time.Duration(minutes) * time.Minute)
		ends = &t
	}
	b, err := store.New(s.d.Pool).TalkBreakoutTimer(ctx, store.TalkBreakoutTimerParams{CallID: side.call.ID, EndsAt: ends})
	if db.NotFound(err) {
		return Breakouts{}, ErrBreakoutsClosed
	}
	if err != nil {
		return Breakouts{}, err
	}
	s.tellBreakouts(ctx, b)
	return s.BreakoutState(ctx, side)
}

// CloseBreakouts brings everyone back to the main room.
func (s *Service) CloseBreakouts(ctx context.Context, side CallSide) (Breakouts, error) {
	if err := hostOnly(side); err != nil {
		return Breakouts{}, err
	}
	b, err := store.New(s.d.Pool).TalkBreakoutClose(ctx, side.call.ID)
	if err != nil && !db.NotFound(err) {
		return Breakouts{}, err
	}
	if err == nil {
		s.tellBreakouts(ctx, b)
	}
	return s.BreakoutState(ctx, side)
}

// BreakoutJoin gives a token into one of the call's rooms: the room the
// person belongs in now (their seat while open, the main room otherwise),
// or, for a host, any room of the call (a visit).
func (s *Service) BreakoutJoin(ctx context.Context, side CallSide, to int) (Joining, error) {
	st, err := s.BreakoutState(ctx, side)
	if err != nil {
		return Joining{}, err
	}
	switch {
	case to == st.Room:
	case side.host && !side.direct && to >= 0 && (to == 0 || (st.Open && to <= st.Rooms)):
	default:
		return Joining{}, ErrBadBreakout
	}
	tok, err := s.callToken(ctx, store.New(s.d.Pool), side.call.ID, to, side.me, side.name, side.call.Joined)
	if err != nil {
		return Joining{}, err
	}
	return Joining{Call: callOf(side.call), URL: s.d.LiveKit.URL, Token: tok}, nil
}

// RelayTickets gives a host a hidden, data-only ticket into every room
// of the call (the main room too), for a broadcast their device sends
// itself under the call's key.
func (s *Service) RelayTickets(ctx context.Context, side CallSide) (BreakoutRelay, error) {
	if err := hostOnly(side); err != nil {
		return BreakoutRelay{}, err
	}
	b, err := store.New(s.d.Pool).TalkBreakout(ctx, side.call.ID)
	if db.NotFound(err) || (err == nil && !b.Open) {
		return BreakoutRelay{}, ErrBreakoutsClosed
	}
	if err != nil {
		return BreakoutRelay{}, err
	}
	out := BreakoutRelay{URL: s.d.LiveKit.URL, Tickets: make([]BreakoutTicket, 0, b.Rooms+1)}
	for n := 0; n <= int(b.Rooms); n++ {
		tok, err := s.d.LiveKit.RelayToken(side.call.ID, n, side.me, side.name)
		if err != nil {
			return BreakoutRelay{}, err
		}
		out.Tickets = append(out.Tickets, BreakoutTicket{Room: n, Token: tok})
	}
	return out, nil
}

// tellBreakouts says "the plan changed" in every room of the call: its
// version, on BreakoutTopic. A room that is not there has nobody to tell.
//
// The rooms are told at once and in the background: the answer to the
// host's change never waits for LiveKit, and a room nobody has entered yet
// is not there in LiveKit, which answers that only after its own few
// seconds (twirp "unavailable": no node holds the room), nothing to tell.
func (s *Service) tellBreakouts(_ context.Context, b store.TalkBreakout) {
	s.tellRooms(b.CallID, int(b.Rooms), BreakoutTopic, b.Version)
}

// tellRooms sends the version of something that changed, on its topic, to
// the call's main room and its breakout rooms.
func (s *Service) tellRooms(call int64, rooms int, topic string, version int64) {
	msg, _ := json.Marshal(map[string]int64{"v": version})
	for n := 0; n <= rooms; n++ {
		go func(room string) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			err := s.d.LiveKit.sendTo(ctx, room, topic, msg)
			if err != nil && !errors.Is(err, errLiveKitUnavailable) {
				s.d.Log.Warn("talk: a change not told", "topic", topic, "room", room, "err", err)
			}
		}(breakoutRoom(call, n))
	}
}

// breakoutRooms is how many breakout rooms a call has had (0: never
// split), whether open now or not: people may still be on their way back.
func (s *Service) breakoutRooms(ctx context.Context, q *store.Queries, call int64) (int, error) {
	b, err := q.TalkBreakout(ctx, call)
	if db.NotFound(err) {
		return 0, nil
	}
	return int(b.Rooms), err
}

// peopleNow is who LiveKit has in the call: in its main room, and in its
// breakout rooms when it has any.
func (s *Service) peopleNow(ctx context.Context, q *store.Queries, call int64) ([]int64, error) {
	rooms, err := s.breakoutRooms(ctx, q, call)
	if err != nil {
		return nil, err
	}
	return s.peopleInRooms(ctx, call, rooms)
}

func (s *Service) peopleInRooms(ctx context.Context, call int64, rooms int) ([]int64, error) {
	out := []int64{}
	for n := 0; n <= rooms; n++ {
		in, err := s.d.LiveKit.participantsIn(ctx, breakoutRoom(call, n))
		if err != nil {
			return nil, err
		}
		for _, id := range in {
			if !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
	}
	return out, nil
}

// breakoutHook is a LiveKit webhook about a call that has breakout rooms
// (handled true), where one room's comings and goings are not the call's:
// someone joining any room is in the call; someone leaving one is out of
// it only when LiveKit has them in none of its rooms; a room closing ends
// nothing (the sweep ends the call when every room is empty). A webhook
// from a breakout room of a call never split is ignored (handled true).
func (s *Service) breakoutHook(ctx context.Context, q *store.Queries, call int64, n int, h hook, snap store.TalkCallSnapshotRow) (bool, error) {
	rooms := int(snap.Rooms)
	var err error
	if rooms == 0 {
		return n > 0, nil
	}
	if h.Participant == nil || (h.Event != "participant_joined" && h.Event != "participant_left") {
		return true, nil
	}
	uid, ok := userOf(h.Participant.Identity)
	if !ok {
		return true, nil
	}
	var row store.TalkCall
	if h.Event == "participant_joined" {
		row, err = q.TalkCallJoined(ctx, store.TalkCallJoinedParams{ID: call, UserID: uid})
	} else {
		var in []int64
		if in, err = s.peopleInRooms(ctx, call, rooms); err != nil {
			return true, err
		}
		if slices.Contains(in, uid) || len(in) == 0 {
			// In another room still, or on the way between rooms with
			// nobody else left: the sweep decides.
			return true, nil
		}
		row, err = q.TalkCallPeople(ctx, store.TalkCallPeopleParams{ID: call, People: in, Known: snap.Revision})
	}
	if db.NotFound(err) {
		return true, nil
	}
	if err != nil {
		return true, err
	}
	s.tellCall(ctx, callOf(row), false, false)
	if h.Event == "participant_joined" {
		s.arrived(ctx, row.RoomID, uid)
	}
	// The plan's people changed (someone came late, someone left): every
	// room hears it, so a host's panel shows who is where now.
	if b, err := q.TalkBreakout(ctx, call); err == nil {
		s.tellBreakouts(ctx, b)
	}
	return true, nil
}

// closeBreakoutRooms closes a call's breakout rooms in LiveKit (the call
// is over), so a device still in one is disconnected too.
func (s *Service) closeBreakoutRooms(ctx context.Context, call int64) {
	rooms, err := s.breakoutRooms(ctx, store.New(s.d.Pool), call)
	if err != nil {
		s.d.Log.Warn("talk: breakout rooms not read", "call", call, "err", err)
		return
	}
	for n := 1; n <= rooms; n++ {
		if err := s.d.LiveKit.deleteNamed(ctx, breakoutRoom(call, n)); err != nil {
			s.d.Log.Warn("talk: breakout room not closed", "call", call, "room", n, "err", err)
		}
	}
}

// removeFromBreakouts takes someone out of every breakout room of a call
// (they were taken out of the chat).
func (s *Service) removeFromBreakouts(ctx context.Context, call, uid int64) {
	rooms, err := s.breakoutRooms(ctx, store.New(s.d.Pool), call)
	if err != nil {
		return
	}
	for n := 1; n <= rooms; n++ {
		if err := s.d.LiveKit.removeFrom(ctx, breakoutRoom(call, n), uid); err != nil {
			s.d.Log.Warn("talk: not taken out of a breakout room", "call", call, "room", n, "err", err)
		}
	}
}

// sweepBreakoutTimers closes the rooms whose timer ran out and nobody
// asked since (BreakoutState closes them for the first who asks), and
// tells their calls.
func (s *Service) sweepBreakoutTimers(ctx context.Context, q *store.Queries) error {
	due, err := q.TalkBreakoutsDue(ctx)
	if err != nil {
		return err
	}
	for _, b := range due {
		s.tellBreakouts(ctx, b)
	}
	return nil
}
