package talk

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/push"
)

// Calls (docs/plans/talk.md, section 6; step T11): voice and video in any
// room, one call at a time per room, carried by Hearth's own LiveKit
// (livekit.go). The server keeps what LiveKit sees anyway (who is in a
// call, when it started and ended) and mints the tokens; the media key
// never comes here. The caller's device makes it and seals it into a
// notice in the room ({"notice":"call"}, docs/talk-format.md "Calls"),
// whose sequence number starts the call here; a member's device opens it
// like any message and gives it to LiveKit's frame encryption, so LiveKit
// relays media it cannot decode. When someone is taken out of the room
// during a call they are taken out of the call too, and a member still in
// it seals a new key in the room's next generation ({"notice":"callkey"}),
// which the removed person cannot open.

// Refusals of calls.
var (
	// ErrElsewhere: a call was asked for in a meeting held by another
	// service (an app that does not know them yet). The code stays the
	// one apps know.
	ErrElsewhere = fault.New(404, "talk_calls_off", "This meeting is not in Hearth Talk. Open its link in your web browser to join.")
	ErrCallsOff  = fault.New(404, "talk_calls_off", "Calls are not on for this server")
	ErrBadCall   = fault.Invalid("talk_bad_call", "That is not a call in this chat")
	ErrNoCall    = fault.New(404, "talk_no_call", "That call has ended")
	ErrBadHook   = fault.Unauthorized
)

// CallSweepKind is the job that ends calls LiveKit has nobody in.
const CallSweepKind = "talk.calls_sweep"

// RingTimeout ends a direct call nobody answered, on the server (the
// sweep), whatever became of the caller's device: devices stop ringing
// after 45 s by themselves (call/index.ts RING_FOR), and this is the
// bound when the caller's page sleeps or dies while it rings.
const RingTimeout = time.Minute

// noticeKind is a notice's kind in a message's header (docs/talk-format.md).
const noticeKind = 5

// ringMembers bounds whose bell a new call rings: everyone in a direct
// chat or a group of up to this many; in a larger one the call shows in
// the chat and in each open tab, without a notification each.
const ringMembers = 100

// Call is one call as members' devices see it.
type Call struct {
	ID   int64 `json:"id"`
	Room int64 `json:"room"`
	// StartSeq is the notice that started it (its history line, and its
	// first key); KeySeq the notice with the key in use now.
	StartSeq   int64      `json:"startSeq"`
	KeySeq     int64      `json:"keySeq"`
	Video      bool       `json:"video"`
	StartedBy  int64      `json:"startedBy"`
	StartedAt  time.Time  `json:"startedAt"`
	AnsweredAt *time.Time `json:"answeredAt,omitempty"`
	EndedAt    *time.Time `json:"endedAt,omitempty"`
	// People are in it now; Joined is everyone who was.
	People []int64 `json:"people"`
	Joined []int64 `json:"joined"`
	// host is the call's number on the server that carries it, when that is
	// another (farcalls.go).
	host int64
}

func callOf(r store.TalkCall) Call {
	c := Call{ID: r.ID, Room: r.RoomID, StartSeq: r.StartSeq, KeySeq: r.KeySeq, Video: r.Video, StartedAt: r.StartedAt,
		AnsweredAt: r.AnsweredAt, EndedAt: r.EndedAt, People: r.People, Joined: r.Joined}
	if r.StartedBy != nil {
		c.StartedBy = *r.StartedBy
	}
	if r.HostCall != nil {
		c.host = *r.HostCall
	}
	return c
}

// Joining is what a device needs to enter a call: the call, LiveKit's
// address and a token for this person in it.
type Joining struct {
	Call  Call   `json:"call"`
	URL   string `json:"url"`
	Token string `json:"token"`
}

// CallsOn says whether this server has a LiveKit for calls.
func (s *Service) CallsOn() bool { return s.d.LiveKit != nil }

// PingCalls is Administration, Meetings' connection test of the calls'
// LiveKit (LiveKit.Ping); ErrCallsOff without calls.
func (s *Service) PingCalls(ctx context.Context) error {
	if s.d.LiveKit == nil {
		return ErrCallsOff
	}
	return s.d.LiveKit.Ping(ctx)
}

// StartCall starts a call in the room from the notice the person's device
// just sent with the call's key (seq), or, when a call is already going
// on there, hands that one back to join (both people pressed Call at
// once). The others hear it ring: an event to every member, and a
// notification in a direct chat or a smaller group.
func (s *Service) StartCall(ctx context.Context, p Person, room, seq int64, video bool) (Joining, error) {
	if s.d.LiveKit == nil {
		return Joining{}, ErrCallsOff
	}
	q := store.New(s.d.Pool)
	if err := s.checkNotice(ctx, q, p, room, seq, 0); err != nil {
		return Joining{}, err
	}
	if r, err := q.TalkRoom(ctx, room); err != nil {
		return Joining{}, orNoRoomIfMissing(err)
	} else if r.Host != "" {
		return s.enter(ctx, p, room, farAct{Do: "start", Seq: seq, Video: video})
	}
	if err := q.TalkEndStaleCall(ctx, room); err != nil {
		return Joining{}, err
	}
	row, err := q.TalkStartCall(ctx, store.TalkStartCallParams{RoomID: room, StartSeq: seq, StartedBy: &p.ID, Video: video})
	fresh := err == nil
	if db.NotFound(err) {
		row, err = q.TalkLiveCall(ctx, room)
	}
	if err != nil {
		return Joining{}, orNoCall(err)
	}
	c := callOf(row)
	if fresh {
		// A call rings in the list: a chat someone hid comes back for it.
		if err := q.TalkUnhideAll(ctx, room); err != nil {
			return Joining{}, err
		}
		// An event to every member's tabs (the caller's other tabs too).
		s.ringHere(ctx, c, s.tellCall(ctx, c, true, false))
	} else {
		s.answered(ctx, p, c)
	}
	return s.joining(ctx, p, c)
}

// JoinCall gives the person a token for a call going on in the room.
func (s *Service) JoinCall(ctx context.Context, p Person, room, call int64) (Joining, error) {
	if s.d.LiveKit == nil {
		return Joining{}, ErrCallsOff
	}
	row, err := store.New(s.d.Pool).TalkCallByID(ctx, store.TalkCallByIDParams{ID: call, RoomID: room})
	if err != nil {
		return Joining{}, orNoCall(err)
	}
	if row.EndedAt != nil {
		return Joining{}, ErrNoCall
	}
	c := callOf(row)
	if c.host != 0 {
		return s.enter(ctx, p, room, farAct{Do: "join", Call: c.host})
	}
	s.answered(ctx, p, c)
	return s.joining(ctx, p, c)
}

// answered stops the person's other phones ringing: they took the call on
// the device this request came from, which is left out (push.Call.But).
// Told as they take it and not on LiveKit's word that they arrived, which
// names the person and not the device: that push reached the phone just
// answered, and iOS showed a second incoming call over the first one.
// The starter's phones never rang, and someone in the call before (a page
// loaded again) has stopped theirs already.
func (s *Service) answered(ctx context.Context, p Person, c Call) {
	if p.ID == c.StartedBy || slices.Contains(c.Joined, p.ID) {
		return
	}
	s.phones(ctx, []int64{p.ID}, push.Call{Room: c.Room, Call: c.ID, Caller: s.callName(ctx, c), State: push.CallAnswered, But: p.Session})
	s.heard(ctx, p, c.Room)
}

// heard takes a chat's calls in the bell as read once the person took the
// call, said no, or read the chat, where the call's line is (MarkRead):
// every phone showing "Call from" withdraws it. One nobody answered stays
// until then, as the missed call it is.
func (s *Service) heard(ctx context.Context, p Person, room int64) {
	s.bellRead(ctx, p.ID, "/talk/r/"+itoa(room), push.CallFrom, push.VideoCallFrom)
}

// bellRead marks the person's bell notifications that open link, with a
// subject beginning so, as read: what they tell of was read in Talk. Best
// effort, as the reading itself is done either way.
func (s *Service) bellRead(ctx context.Context, user int64, link string, begins ...string) {
	if s.d.Notify == nil {
		return
	}
	if err := s.d.Notify.ReadAt(ctx, user, "talk", link, begins...); err != nil {
		s.d.Log.Warn("talk: a notification not marked read", "link", link, "err", err)
	}
}

func (s *Service) joining(ctx context.Context, p Person, c Call) (Joining, error) {
	name := p.Username
	if people, err := store.New(s.d.Pool).TalkNames(ctx, []int64{p.ID}); err == nil && len(people) == 1 && people[0].DisplayName != "" {
		name = people[0].DisplayName
	}
	tok, err := s.callToken(ctx, store.New(s.d.Pool), c.ID, 0, p.ID, name)
	if err != nil {
		return Joining{}, err
	}
	return Joining{Call: c, URL: s.d.LiveKit.URL, Token: tok}, nil
}

// CallKey records a new key for a call in progress: the notice (seq) the
// person's device sealed it in, which names the call's first notice as
// its reference. Everyone in the call hears it and moves to that key.
func (s *Service) CallKey(ctx context.Context, p Person, room, call, seq int64) (Call, error) {
	q := store.New(s.d.Pool)
	row, err := q.TalkCallByID(ctx, store.TalkCallByIDParams{ID: call, RoomID: room})
	if err != nil {
		return Call{}, orNoCall(err)
	}
	if row.EndedAt != nil {
		return Call{}, ErrNoCall
	}
	if row.HostCall != nil {
		_, c, err := s.act(ctx, p, room, farAct{Do: "key", Call: *row.HostCall, Seq: seq})
		return c, err
	}
	if !slices.Contains(row.People, p.ID) {
		return Call{}, ErrBadCall
	}
	if err := s.checkNotice(ctx, q, p, room, seq, row.StartSeq); err != nil {
		return Call{}, err
	}
	row, err = q.TalkCallKey(ctx, store.TalkCallKeyParams{ID: call, KeySeq: seq})
	if db.NotFound(err) {
		// A newer key is in already (two members made one at once).
		row, err = q.TalkCallByID(ctx, store.TalkCallByIDParams{ID: call, RoomID: room})
	}
	if err != nil {
		return Call{}, err
	}
	c := callOf(row)
	s.tellCall(ctx, c, false, false)
	s.tellRecorder(ctx, c)
	return c, nil
}

// checkNotice: the message at seq is the person's own notice in the room
// with the reference given (0 for a call's first notice).
func (s *Service) checkNotice(ctx context.Context, q *store.Queries, p Person, room, seq, ref int64) error {
	n, err := q.TalkCallNotice(ctx, store.TalkCallNoticeParams{RoomID: room, Seq: seq})
	if db.NotFound(err) {
		return ErrBadCall
	}
	if err != nil {
		return err
	}
	if n.SenderID != p.ID || n.Kind != noticeKind || n.Ref != ref {
		return ErrBadCall
	}
	return nil
}

// CallsAt gives the calls a page of the chat shows the start notices of.
func (s *Service) CallsAt(ctx context.Context, room int64, seqs []int64) ([]Call, error) {
	rows, err := store.New(s.d.Pool).TalkCallsAt(ctx, store.TalkCallsAtParams{RoomID: room, Seqs: seqs})
	if err != nil {
		return nil, err
	}
	out := make([]Call, len(rows))
	for i, r := range rows {
		out[i] = callOf(r)
	}
	return out, nil
}

// liveCalls gives the calls going on in the person's rooms, by room.
func (s *Service) liveCalls(ctx context.Context, q *store.Queries, uid int64) (map[int64]Call, error) {
	if s.d.LiveKit == nil {
		return nil, nil
	}
	rows, err := q.TalkLiveCallsOf(ctx, uid)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]Call, len(rows))
	for _, r := range rows {
		out[r.RoomID] = callOf(r)
	}
	return out, nil
}

// How a call ends (docs/plans/talk.md, section 6, "Ending"): it is over
// the moment nobody is left in it, never a LiveKit timeout later.
//   - Hang up (LeaveCall, the client's Hang up): out of the call at once;
//     in a direct chat that ends it for both, as a phone call; elsewhere
//     it ends with the last one out.
//   - End for everyone (EndCall): a host of a group's or a meeting's
//     call ends it for all at once.
//   - The page going away (a reload, a closed tab: LeaveCall with hungUp
//     false): out of the call, but a direct call goes on for the other,
//     whose device waits a little for them to come back (a reload rejoins
//     by itself) before hanging up.
//   - LiveKit noticing someone gone (closed tab, lost network: the
//     participant_left webhook): out of the call; over if nobody is left.
//     Not when LiveKit still has them: they joined from another
//     device, and the call goes on there.
//   - Declined in a direct chat before anyone answered: over.
//   - LiveKit closing the room (room_finished): over.
//   - The sweep each minute (SweepCalls): a call LiveKit has nobody in
//     (a webhook lost, a caller whose page died before connecting) is
//     over; one whose people differ is corrected; a direct call nobody
//     answered within RingTimeout is over (no answer), whatever the
//     caller's device did, so nothing rings on for ever.
// Each end tells every member's tabs and phones, and closes the LiveKit
// room so a device still in it is disconnected too.

// LeaveCall is the person hanging up (hungUp), or their page going away.
// It gives the call as it is now, so the device that hung up shows the
// call's line at once.
func (s *Service) LeaveCall(ctx context.Context, p Person, room, call int64, hungUp bool) (Call, error) {
	if s.d.LiveKit == nil {
		return Call{}, ErrCallsOff
	}
	q := store.New(s.d.Pool)
	row, err := q.TalkCallByID(ctx, store.TalkCallByIDParams{ID: call, RoomID: room})
	if err != nil {
		return Call{}, orNoCall(err)
	}
	if row.EndedAt != nil {
		return callOf(row), nil
	}
	if row.HostCall != nil {
		_, c, err := s.act(ctx, p, room, farAct{Do: "leave", Call: *row.HostCall, Page: !hungUp})
		return c, err
	}
	left, err := q.TalkCallLeft(ctx, store.TalkCallLeftParams{ID: call, UserID: p.ID, HungUp: hungUp})
	if db.NotFound(err) {
		// Ended meanwhile (the other hung up at the same moment).
		current, err := q.TalkCallByID(ctx, store.TalkCallByIDParams{ID: call, RoomID: room})
		return callOf(current), orNoCall(err)
	}
	if err != nil {
		return Call{}, err
	}
	c := callOf(left)
	if c.EndedAt != nil {
		s.ended(ctx, c)
	} else {
		s.tellCall(ctx, c, false, false)
	}
	return c, nil
}

// EndCall ends a call for everyone in it at once (End for everyone): a
// host of a group's or a meeting's call (side.host: the starter or the
// chat's owners, the meeting's organiser and invitees), or either person
// in a direct call, where hanging up does the same. The others' devices
// hear it as the call over (its event, and LiveKit's room closing), and
// say "Call ended": nobody waits for anyone to come back. Ending a call
// already over gives it as it is.
func (s *Service) EndCall(ctx context.Context, side CallSide) (Call, error) {
	if !side.host && !side.direct {
		return Call{}, ErrNotHost
	}
	if side.call.HostCall != nil {
		_, c, err := s.act(ctx, Person{ID: side.me}, side.call.RoomID, farAct{Do: "end", Call: *side.call.HostCall})
		return c, err
	}
	row, err := store.New(s.d.Pool).TalkCallEnded(ctx, side.call.ID)
	if db.NotFound(err) {
		return callOf(side.call), nil
	}
	if err != nil {
		return Call{}, err
	}
	c := callOf(row)
	s.ended(ctx, c)
	return c, nil
}

// ended tells everyone a call is over and closes its LiveKit room.
func (s *Service) ended(ctx context.Context, c Call) {
	members := s.tellCall(ctx, c, false, false)
	// Every phone still ringing stops: those of people rung who never
	// joined. Never the starter's nor those of someone who answered, whose
	// phones have all stopped (iOS must show a call for every VoIP push,
	// so one here flashed an incoming call as the call ended).
	s.phones(ctx, ringingStill(members, c), push.Call{Room: c.Room, Call: c.ID, Caller: s.callName(ctx, c), State: push.CallEnd})
	if c.host != 0 {
		return // carried elsewhere
	}
	if err := s.d.LiveKit.deleteRoom(ctx, c.ID); err != nil {
		s.d.Log.Warn("talk: call's room not closed", "call", c.ID, "err", err)
	}
	s.closeBreakoutRooms(ctx, c.ID)
}

// SweepCalls checks the calls going on for more than a minute against
// LiveKit: one with nobody in its room is over, one whose people differ
// takes LiveKit's. It gives how many it ended. LiveKit not answering ends
// nothing.
func (s *Service) SweepCalls(ctx context.Context) (int, error) {
	if s.d.LiveKit == nil {
		return 0, nil
	}
	q := store.New(s.d.Pool)
	// Breakout rooms whose timer ran out: everyone back.
	if err := s.sweepBreakoutTimers(ctx, q); err != nil {
		return 0, err
	}
	rows, err := q.TalkCallsToCheck(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	// Direct calls nobody answered in time: over, before asking LiveKit.
	unanswered, err := q.TalkCallsUnanswered(ctx, RingTimeout.Seconds())
	if err != nil {
		return 0, err
	}
	for _, r := range unanswered {
		n++
		s.ended(ctx, callOf(r))
	}
	for _, r := range rows {
		if slices.ContainsFunc(unanswered, func(u store.TalkCall) bool { return u.ID == r.ID }) {
			continue
		}
		// Every room of the call: a split call's people are in its
		// breakout rooms (breakouts.go).
		in, err := s.peopleNow(ctx, q, r.ID)
		if err != nil {
			return n, err
		}
		if len(in) != 0 && sameSet(in, r.People) {
			continue
		}
		row, err := q.TalkCallPeople(ctx, store.TalkCallPeopleParams{ID: r.ID, People: in, Known: r.Revision})
		if db.NotFound(err) {
			continue // ended or changed while we checked the rooms
		}
		if err != nil {
			return n, err
		}
		c := callOf(row)
		if c.EndedAt != nil {
			n++
			s.ended(ctx, c)
		} else {
			s.tellCall(ctx, c, false, false)
		}
	}
	return n, nil
}

// sameSet: a and b hold the same ids, in any order.
func sameSet(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for _, x := range a {
		if !slices.Contains(b, x) {
			return false
		}
	}
	return true
}

// CallHook is a LiveKit webhook: someone came into a call or left it, or
// the call's room closed (everyone gone). Each changes the call's row and
// tells the room's members; anything else is ignored.
func (s *Service) CallHook(ctx context.Context, auth string, body []byte) error {
	if s.d.LiveKit == nil {
		return ErrCallsOff
	}
	h, err := s.d.LiveKit.readHook(auth, body)
	if err != nil {
		return err
	}
	// The recorder's browser is gone without a goodbye: LiveKit would keep
	// it, and the word Recording, in the call for another 20 s.
	if h.Event == "egress_ended" && h.Egress.ID != "" {
		return s.d.LiveKit.remove(ctx, h.Egress.Room, h.Egress.ID)
	}
	if h.Room == nil {
		return nil
	}
	call, n, ok := callOfRoom(h.Room.Name)
	if !ok {
		return nil
	}
	q := store.New(s.d.Pool)
	// Use a single read for both the breakout count and the call revision.
	// Never keep a database transaction open while asking LiveKit.
	snap, err := q.TalkCallSnapshot(ctx, call)
	if db.NotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	// Somebody put out of a meeting or taken out of the chat, or whose
	// account was disabled, comes back with the ticket they had.
	if h.Event == "participant_joined" && h.Participant != nil {
		if who, ok := userOf(h.Participant.Identity); ok {
			refused, err := q.TalkCallRefused(ctx, store.TalkCallRefusedParams{Who: who, Call: call})
			if err != nil {
				return err
			}
			if refused {
				return s.d.LiveKit.removeFrom(ctx, breakoutRoom(call, n), who)
			}
			if in, err := s.joinedModerated(ctx, q, call, n, who); err != nil || !in {
				return err
			}
		}
	}
	if handled, err := s.breakoutHook(ctx, q, call, n, h, snap); handled {
		return err
	}
	var row store.TalkCall
	switch h.Event {
	case "participant_joined", "participant_left":
		if h.Participant == nil {
			return nil
		}
		uid, ok := userOf(h.Participant.Identity)
		if !ok {
			return nil
		}
		if h.Event == "participant_joined" {
			row, err = q.TalkCallJoined(ctx, store.TalkCallJoinedParams{ID: call, UserID: uid})
		} else {
			in, listErr := s.d.LiveKit.participants(ctx, call)
			if listErr != nil || slices.Contains(in, uid) {
				return listErr
			}
			row, err = q.TalkCallLeft(ctx, store.TalkCallLeftParams{ID: call, UserID: uid, Known: snap.Revision})
		}
	case "room_finished":
		// A delayed finish can cross a new connection to the same room.
		// An unavailable server cannot confirm an empty room.
		in, listErr := s.d.LiveKit.participants(ctx, call)
		if listErr != nil || len(in) > 0 {
			return listErr
		}
		row, err = q.TalkCallRoomFinished(ctx, store.TalkCallRoomFinishedParams{ID: call, Known: snap.Revision})
	default:
		return nil
	}
	if db.NotFound(err) {
		// The call ended or a newer participant update won the race.
		return nil
	}
	if err != nil {
		return err
	}
	c := callOf(row)
	if c.EndedAt != nil {
		s.ended(ctx, c)
		return nil
	}
	s.tellCall(ctx, c, false, false)
	if h.Event == "participant_joined" {
		if uid, ok := userOf(h.Participant.Identity); ok {
			s.arrived(ctx, row.RoomID, uid)
		}
	}
	return nil
}

// leftRoom is called after uid was taken out of a room: out of its call
// too, and a member still in the call is asked to make a new key.
func (s *Service) leftRoom(ctx context.Context, room, uid int64) {
	if s.d.LiveKit == nil {
		return
	}
	row, err := store.New(s.d.Pool).TalkLiveCall(ctx, room)
	if err != nil || row.HostCall != nil {
		return
	}
	s.outOfCall(ctx, row.ID, uid)
	s.tellCall(ctx, callOf(row), false, true)
}

// outOfCall takes someone out of a call's rooms.
func (s *Service) outOfCall(ctx context.Context, call, uid int64) {
	if err := s.d.LiveKit.removeParticipant(ctx, call, uid); err != nil {
		s.d.Log.WarnContext(ctx, "talk: not taken out of the call", "call", call, "err", err)
	}
	s.removeFromBreakouts(ctx, call, uid)
}

// AccountDisabled takes somebody whose account was disabled out of the
// calls they are in: LiveKit asks nobody while they stay connected.
func (s *Service) AccountDisabled(ctx context.Context, uid int64, disabled bool) error {
	if !disabled || s.d.LiveKit == nil {
		return nil
	}
	calls, err := store.New(s.d.Pool).TalkCallsWith(ctx, uid)
	for _, call := range calls {
		s.outOfCall(ctx, call, uid)
	}
	return err
}

// ringHere notifies the people of this server among a call's members, but
// for who started it or was in it, in a room small enough (ringMembers).
func (s *Service) ringHere(ctx context.Context, c Call, members []int64) {
	if len(members) > ringMembers+1 {
		return
	}
	q := store.New(s.d.Pool)
	name := starter(ctx, q, c)
	far := map[int64]bool{}
	if r, err := q.TalkRoom(ctx, c.Room); err == nil && r.Far {
		if there, err := q.TalkFarMembers(ctx, c.Room); err == nil {
			for _, m := range there {
				far[m.UserID] = m.Kind == "remote"
			}
		}
	}
	others := slices.DeleteFunc(ringingStill(members, c), func(m int64) bool { return far[m] })
	// Hearth Talk on their phones rings like a phone call, closed or not.
	s.phones(ctx, others, push.Call{Room: c.Room, Call: c.ID, Caller: s.callName(ctx, c), Video: c.Video, State: push.CallRing})
	if s.d.Notify == nil {
		return
	}
	what := push.CallFrom
	if c.Video {
		what = push.VideoCallFrom
	}
	for _, m := range others {
		announce, err := s.d.Notify.Notify(ctx, nil, m, "talk", what+name, "/talk/r/"+itoa(c.Room))
		if err != nil {
			s.d.Log.Warn("talk: call not notified", "err", err)
			continue
		}
		announce()
	}
}

// callName is what phones call a call by: a group's or meeting's name,
// else the person's who started it. Told with every state, not only with
// the ringing: iOS shows a call for each push, and keeps its name in the
// Phone app.
func (s *Service) callName(ctx context.Context, c Call) string {
	q := store.New(s.d.Pool)
	if r, err := q.TalkRoom(ctx, c.Room); err == nil && r.Kind != "direct" && r.Name != "" {
		return r.Name
	}
	return starter(ctx, q, c)
}

// starter is the name of who started a call, here or on another server.
func starter(ctx context.Context, q *store.Queries, c Call) string {
	if people, err := q.TalkNames(ctx, []int64{c.StartedBy}); err == nil && len(people) == 1 {
		return cmp.Or(people[0].DisplayName, addressIn(people[0].Username), people[0].Username)
	}
	return ""
}

// ringingStill is whose phones a call may still ring: the members but its
// starter and everyone who joined it.
func ringingStill(members []int64, c Call) []int64 {
	out := make([]int64, 0, len(members))
	for _, m := range members {
		if m != c.StartedBy && !slices.Contains(c.Joined, m) {
			out = append(out, m)
		}
	}
	return out
}

// phones sends a call's state to people's Talk apps, when push is there.
func (s *Service) phones(ctx context.Context, users []int64, c push.Call) {
	if s.d.Phones == nil || len(users) == 0 {
		return
	}
	if r, err := store.New(s.d.Pool).TalkRoom(context.WithoutCancel(ctx), c.Room); err == nil {
		c.Between = between(r)
	}
	s.d.Phones.Call(users, c)
}

// SetPhones replaces where calls ring phones: tests record it.
func (s *Service) SetPhones(p Phones) {
	s.d.Phones = p
}

// tellCall sends a call's state to the room's members and gives them.
// ring: it just started; rekey: a member in it should seal a new key.
func (s *Service) tellCall(ctx context.Context, c Call, ring, rekey bool) []int64 {
	members, err := store.New(s.d.Pool).TalkMemberIDs(ctx, c.Room)
	if err != nil {
		s.d.Log.Warn("talk: call not told", "err", err)
		return nil
	}
	s.publish(ctx, members, event{T: "call", Room: c.Room, Call: &c, Ring: ring, Rekey: rekey})
	s.tellFarCall(ctx, c, ring, rekey, 0)
	return members
}

func orNoCall(err error) error {
	if db.NotFound(err) {
		return ErrNoCall
	}
	return err
}

// DeclineCall is the person saying no to a call ringing for them: their
// other tabs stop ringing. In a direct chat nobody else could answer, so
// a call not answered yet is over (the caller's device hangs up on the
// event, and LiveKit's room is closed whether it does or not).
func (s *Service) DeclineCall(ctx context.Context, p Person, room, call int64) error {
	q := store.New(s.d.Pool)
	row, err := q.TalkCallByID(ctx, store.TalkCallByIDParams{ID: call, RoomID: room})
	if err != nil {
		return orNoCall(err)
	}
	if row.EndedAt != nil {
		return nil
	}
	c := callOf(row)
	s.sayNo(ctx, call, p.ID)
	s.heard(ctx, p, room)
	if c.host != 0 {
		// Their other phones first: the host's word that it is over would be
		// a missed call to them.
		s.phones(ctx, []int64{p.ID}, push.Call{Room: room, Call: call, Caller: s.callName(ctx, c), State: push.CallAnswered, But: p.Session})
		_, _, err := s.act(ctx, p, room, farAct{Do: "decline", Call: c.host})
		return err
	}
	if c.AnsweredAt == nil && s.d.LiveKit != nil {
		r, err := q.TalkRoom(ctx, room)
		if err != nil {
			return err
		}
		if r.Kind == "direct" {
			if row, err = q.TalkCallEnded(ctx, call); err == nil {
				c = callOf(row)
				members, err := q.TalkMemberIDs(ctx, room)
				if err != nil {
					return err
				}
				s.publish(ctx, members, event{T: "call", Room: room, Call: &c, Declined: p.ID})
				s.tellFarCall(ctx, c, false, false, p.ID)
				s.phones(ctx, ringingStill(members, c), push.Call{Room: room, Call: call, Caller: s.callName(ctx, c), State: push.CallAnswered, But: p.Session})
				if err := s.d.LiveKit.deleteRoom(ctx, call); err != nil {
					s.d.Log.Warn("talk: call's room not closed", "call", call, "err", err)
				}
				return nil
			}
			if !db.NotFound(err) {
				return err
			}
			return nil // ended meanwhile
		}
	}
	members, err := q.TalkMemberIDs(ctx, room)
	if err != nil {
		return err
	}
	s.publish(ctx, members, event{T: "call", Room: room, Call: &c, Declined: p.ID})
	s.tellFarCall(ctx, c, false, false, p.ID)
	// Declined on one device: the person's others stop ringing. Dealt with
	// on another device is what "answered" says to them; "end" would leave
	// a missed call on each.
	s.phones(ctx, []int64{p.ID}, push.Call{Room: room, Call: call, Caller: s.callName(ctx, c), State: push.CallAnswered, But: p.Session})
	return nil
}

// userOf reads who is in a call back from a LiveKit identity
// (RoomToken's): a person's id, or a meeting's guest's id negated
// (meetings.go). Only a meeting's call has guests.
func userOf(identity string) (int64, bool) {
	id, err := strconv.ParseInt(identity, 10, 64)
	return id, err == nil && id != 0
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
