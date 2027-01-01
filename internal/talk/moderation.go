package talk

import (
	"context"
	"slices"
	"time"

	"golang.org/x/sync/errgroup"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Moderation of a call (docs/decisions.md, "Talk's calls: moderation"): a
// host mutes someone or everyone, turns off a camera or a shared screen,
// sets whether the others may use the microphone, camera and screen
// sharing, lets one person use them all the same, and removes someone from
// the call. The hosts are those of the breakout rooms (CallSide): in a chat
// whoever started the call and the chat's owners, in a meeting its
// organiser and the Hearth people its event invites. Nothing here applies
// to them, and a call of two has none of it.
//
// LiveKit enforces it. The rights are in every token this server makes
// (callToken), so a reload, another device or a breakout room gives nothing
// back, and a change reaches those already in the call as their permission
// there (applyRules), which takes away what they are sending. A token made
// before a change lasts minutes: whoever comes in with one gets the rights
// of now, or is put out again (joinedModerated, LiveKit's webhook).
//
// A host may also lock the call, so nobody new gets a token (shutTo); who
// was in it before comes back as always, and a host always comes in. And a
// host may keep the whiteboard's drawing to the hosts. The board goes
// between the devices, which Hearth and LiveKit cannot look into, so the
// devices hold that one: they drop what anybody else draws (board.ts).
// Everyone's device hears of both with the breakout rooms' plan (Breakouts).
//
// Muting only mutes, as LiveKit does it: whoever may use the microphone can
// turn it on again themselves, and nobody else can.

// ModerationTopic is the data channel topic that says a call's moderation
// changed, for the other hosts' pages to read it again.
const ModerationTopic = "hearth.moderation"

// MutedTopic tells someone that a host turned off what they were sending
// ({"source":"mic"}): for LiveKit a track of theirs is muted, whoever did it.
const MutedTopic = "hearth.muted"

var (
	ErrModerateDirect = fault.Invalid("talk_moderate_direct", "A call of two has no host")
	ErrBadModeration  = fault.Invalid("talk_bad_moderation", "That is not something a host can do")
	ErrNotInCall      = fault.New(409, "talk_not_in_call", "They are no longer in the call")
	ErrHostStays      = fault.New(409, "talk_host_stays", "A host of the call cannot be removed")
	// ErrPutOut: a host removed the person from this call.
	ErrPutOut = fault.New(403, "talk_call_removed", "The host removed you from this call")
	// ErrLocked: a host locked the call, and the person was not in it.
	ErrLocked = fault.New(403, "talk_call_locked", "The host locked this call. Nobody new can join.")
)

// Rights are what someone in a call may send.
type Rights struct {
	Mic    bool `json:"mic"`
	Camera bool `json:"camera"`
	Screen bool `json:"screen"`
}

var allRights = Rights{Mic: true, Camera: true, Screen: true}

// The sources a host names, with LiveKit's names for them: a shared screen
// is its picture and its sound.
var sources = map[string][]string{
	"mic":    {"MICROPHONE"},
	"camera": {"CAMERA"},
	"screen": {"SCREEN_SHARE", "SCREEN_SHARE_AUDIO"},
}

// Allowed is someone who may use something the call's others may not.
type Allowed struct {
	Who int64 `json:"who"`
	Rights
}

// CallName is someone by the name the call shows.
type CallName struct {
	Who  int64  `json:"who"`
	Name string `json:"name"`
}

// Moderation is a call's moderation as its hosts see it.
type Moderation struct {
	Version int64 `json:"version"`
	// Others: what those who do not host the call may use.
	Others Rights `json:"others"`
	// Board: whether they may draw on the whiteboard. Locked: nobody new
	// comes in.
	Board   bool      `json:"board"`
	Locked  bool      `json:"locked"`
	Allowed []Allowed `json:"allowed"`
	Hosts   []int64   `json:"hosts"`
	// Removed: who was removed from a chat's call and may be let back in. (A
	// meeting's are turned away from the meeting: DecideLobby.)
	Removed []CallName `json:"removed"`
}

// HostAct is one thing a host does.
type HostAct struct {
	Do     string `json:"do" enum:"mute,set,allow,remove,return,lock,board" doc:"mute: turn off a source of who, or everyone's microphone; set: whether the others may use a source (on); allow: whether who may use it all the same (on); remove who from the call; return: let who back in; lock: nobody new joins (on), or open again; board: whether the others may draw on the whiteboard (on)"`
	Source string `json:"source,omitempty" enum:"mic,camera,screen"`
	Who    int64  `json:"who,omitempty" doc:"As the call knows them; none with mute: everyone but the asker"`
	On     bool   `json:"on,omitempty"`
}

// moderates refuses anyone but a host of a call that has hosts and is
// carried here.
func moderates(side CallSide) error {
	switch {
	case side.direct:
		return ErrModerateDirect
	case side.call.HostCall != nil:
		return ErrOnlyHere
	case !side.host:
		return ErrNotHost
	}
	return nil
}

// ModerationOf is the call's moderation, for a host.
func (s *Service) ModerationOf(ctx context.Context, side CallSide) (Moderation, error) {
	if err := moderates(side); err != nil {
		return Moderation{}, err
	}
	q := store.New(s.d.Pool)
	r, err := rulesOf(ctx, q, side.call.ID)
	if err != nil {
		return Moderation{}, err
	}
	out := Moderation{Version: r.version, Others: r.others, Board: r.board, Locked: r.locked, Allowed: []Allowed{}, Hosts: r.hosts, Removed: []CallName{}}
	if r.version == 0 {
		out.Hosts = side.hosts // read already
	}
	var gone []int64
	for _, p := range r.people {
		if p.Removed {
			gone = append(gone, p.Who)
		} else if p.Mic || p.Camera || p.Screen {
			out.Allowed = append(out.Allowed, Allowed{Who: p.Who, Rights: Rights{Mic: p.Mic, Camera: p.Camera, Screen: p.Screen}})
		}
	}
	names, err := s.callNames(ctx, q, gone)
	if err != nil {
		return Moderation{}, err
	}
	for _, who := range gone {
		out.Removed = append(out.Removed, CallName{Who: who, Name: names[who]})
	}
	return out, nil
}

// Moderate does one thing for a host and gives the moderation after it.
func (s *Service) Moderate(ctx context.Context, side CallSide, act HostAct) (Moderation, error) {
	if err := moderates(side); err != nil {
		return Moderation{}, err
	}
	_, known := sources[act.Source]
	in := slices.Contains(side.call.People, act.Who) || slices.Contains(side.call.Joined, act.Who)
	on := func(source string) *bool {
		if act.Source != source {
			return nil
		}
		return &act.On
	}
	var err error
	switch {
	case act.Do == "mute" && known && (in || act.Who == 0 && act.Source == "mic"):
		err = s.mute(ctx, side, act.Who, act.Source)
	case act.Do == "set" && known:
		err = s.changeRules(ctx, side.call.ID, 0, func(q *store.Queries) error {
			if _, err := q.TalkCallSetRules(ctx, store.TalkCallSetRulesParams{CallID: side.call.ID, Mic: on("mic"), Camera: on("camera"), Screen: on("screen")}); err != nil || !act.On {
				return err
			}
			return q.TalkCallNoExceptions(ctx, store.TalkCallNoExceptionsParams{CallID: side.call.ID,
				Mic: act.Source == "mic", Camera: act.Source == "camera", Screen: act.Source == "screen"})
		})
	case act.Do == "lock":
		err = s.changeForAll(ctx, store.TalkCallSetRulesParams{CallID: side.call.ID, Locked: &act.On})
	case act.Do == "board":
		err = s.changeForAll(ctx, store.TalkCallSetRulesParams{CallID: side.call.ID, Board: &act.On})
	case act.Do == "allow" && known && in:
		err = s.changePerson(ctx, store.TalkCallSetPersonParams{CallID: side.call.ID, Who: act.Who, Mic: on("mic"), Camera: on("camera"), Screen: on("screen")})
	case act.Do == "remove" && slices.Contains(side.hosts, act.Who):
		err = ErrHostStays
	case act.Do == "remove" && side.meeting:
		err = s.turnAway(ctx, store.New(s.d.Pool), side.call.RoomID, []int64{act.Who})
	case act.Do == "remove" && in, act.Do == "return" && act.Who != 0 && !side.meeting:
		gone := act.Do == "remove"
		err = s.changePerson(ctx, store.TalkCallSetPersonParams{CallID: side.call.ID, Who: act.Who, Removed: &gone})
	case act.Who != 0 && !in:
		err = ErrNotInCall
	default:
		err = ErrBadModeration
	}
	if err != nil {
		return Moderation{}, err
	}
	return s.ModerationOf(ctx, side)
}

// changeForAll changes the lock or the whiteboard, which LiveKit has no part
// in, and tells everyone in the call.
func (s *Service) changeForAll(ctx context.Context, p store.TalkCallSetRulesParams) error {
	q := store.New(s.d.Pool)
	r, err := q.TalkCallSetRules(ctx, p)
	if err != nil {
		return err
	}
	rooms, err := s.breakoutRooms(ctx, q, p.CallID)
	s.tellRooms(p.CallID, rooms, ModerationTopic, r.Version)
	s.tellRooms(p.CallID, rooms, BreakoutTopic, r.Version)
	return err
}

// changePerson changes something about one person in the call.
func (s *Service) changePerson(ctx context.Context, p store.TalkCallSetPersonParams) error {
	return s.changeRules(ctx, p.CallID, p.Who, func(q *store.Queries) error {
		if _, err := q.TalkCallSetRules(ctx, store.TalkCallSetRulesParams{CallID: p.CallID}); err != nil {
			return err
		}
		return q.TalkCallSetPerson(ctx, p)
	})
}

// changeRules makes a change to a call's moderation, carries it out in
// LiveKit (for one person, or all: 0) and tells the hosts.
func (s *Service) changeRules(ctx context.Context, call, who int64, change func(q *store.Queries) error) error {
	if err := db.InTx(ctx, s.d.Pool, change); err != nil {
		return err
	}
	// Kept now, so it is carried out whatever becomes of the request.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	r, err := s.applyRules(ctx, call, who)
	s.tellRooms(call, r.rooms, ModerationTopic, r.version)
	return err
}

// callRules is a call's moderation as it is kept. Version 0: none.
type callRules struct {
	version int64
	others  Rights
	board   bool
	locked  bool
	people  []store.TalkCallPerson
	hosts   []int64
	rooms   int // breakout rooms, filled by applyRules
}

// rulesOf reads a call's moderation: one small read for a call nobody
// moderated, as most are.
func rulesOf(ctx context.Context, q *store.Queries, call int64) (callRules, error) {
	row, err := q.TalkCallRules(ctx, call)
	if db.NotFound(err) {
		return callRules{others: allRights, board: true}, nil
	}
	if err != nil {
		return callRules{}, err
	}
	r := callRules{version: row.Version, others: Rights{Mic: row.Mic, Camera: row.Camera, Screen: row.Screen}, board: row.Board, locked: row.Locked}
	if r.people, err = q.TalkCallPeopleRules(ctx, call); err != nil {
		return callRules{}, err
	}
	r.hosts, err = q.TalkCallHosts(ctx, call)
	return r, err
}

// of is what who may send in the call, and false when a host removed them.
func (r callRules) of(who int64) (Rights, bool) {
	if r.version == 0 || slices.Contains(r.hosts, who) {
		return allRights, true
	}
	may, in := r.others, true
	for _, p := range r.people {
		if p.Who == who {
			may = Rights{Mic: may.Mic || p.Mic, Camera: may.Camera || p.Camera, Screen: may.Screen || p.Screen}
			in = !p.Removed
		}
	}
	return may, in
}

// shutTo: the call is locked, and who is new to it. in: who was in it.
func (r callRules) shutTo(who int64, in []int64) bool {
	return r.locked && !slices.Contains(r.hosts, who) && !slices.Contains(in, who)
}

// callToken is a person's way into one of a call's rooms (0: the main
// room), with what they may send there; ErrPutOut for one a host removed,
// ErrLocked for someone new in a locked call. in: who was in it already.
func (s *Service) callToken(ctx context.Context, q *store.Queries, call int64, n int, who int64, name string, in []int64) (string, error) {
	r, err := rulesOf(ctx, q, call)
	if err != nil {
		return "", err
	}
	may, stays := r.of(who)
	if !stays {
		return "", ErrPutOut
	}
	if r.shutTo(who, in) {
		return "", ErrLocked
	}
	return s.d.LiveKit.RoomToken(call, n, who, name, may)
}

// applyRules gives those in the call's rooms (or only who) their rights
// and puts out whoever was removed. Two hosts may change something at
// once: a version that moved on meanwhile is carried out as well, so the
// last word stands whichever finishes last.
func (s *Service) applyRules(ctx context.Context, call, who int64) (callRules, error) {
	q := store.New(s.d.Pool)
	for {
		r, err := rulesOf(ctx, q, call)
		if err != nil {
			return r, err
		}
		if r.rooms, err = s.breakoutRooms(ctx, q, call); err != nil {
			return r, err
		}
		err = s.inEveryRoom(ctx, call, r.rooms, func(ctx context.Context, room string, p participant) error {
			if who != 0 && p.id != who {
				return nil
			}
			return s.giveRights(ctx, room, p.id, r)
		})
		if err != nil {
			return r, err
		}
		if now, err := q.TalkCallRules(ctx, call); err != nil || now.Version == r.version {
			return r, err
		}
	}
}

// giveRights carries the rules out for one person in one room.
func (s *Service) giveRights(ctx context.Context, room string, who int64, r callRules) error {
	may, in := r.of(who)
	if !in {
		return s.d.LiveKit.removeFrom(ctx, room, who)
	}
	return s.d.LiveKit.allow(ctx, room, who, may)
}

// joinedModerated is someone coming into a room of the call, perhaps with a
// token from before a change. false: they were removed, and are out again.
func (s *Service) joinedModerated(ctx context.Context, q *store.Queries, call int64, n int, who int64) (bool, error) {
	r, err := rulesOf(ctx, q, call)
	if err != nil || r.version == 0 {
		return true, err
	}
	_, in := r.of(who)
	return in, s.giveRights(ctx, breakoutRoom(call, n), who, r)
}

// mute turns off what someone sends from a source, or everyone but the
// host who asks (who 0), in every room of the call.
func (s *Service) mute(ctx context.Context, side CallSide, who int64, source string) error {
	rooms, err := s.breakoutRooms(ctx, store.New(s.d.Pool), side.call.ID)
	if err != nil {
		return err
	}
	return s.inEveryRoom(ctx, side.call.ID, rooms, func(ctx context.Context, room string, p participant) error {
		if p.id == side.me && who == 0 || who != 0 && p.id != who {
			return nil
		}
		sent := false
		for _, t := range p.Tracks {
			if t.Muted || !slices.Contains(sources[source], t.Source) {
				continue
			}
			if err := s.d.LiveKit.muteTrack(ctx, room, p.id, t.Sid); err != nil {
				return err
			}
			sent = true
		}
		if !sent {
			return nil
		}
		return s.d.LiveKit.sendTo(ctx, room, MutedTopic, []byte(`{"source":"`+source+`"}`), p.id)
	})
}

// inEveryRoom does something about each person in the call's rooms, a few
// at a time.
func (s *Service) inEveryRoom(ctx context.Context, call int64, rooms int, do func(ctx context.Context, room string, p participant) error) error {
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(8)
	for n := 0; n <= rooms; n++ {
		room := breakoutRoom(call, n)
		in, err := s.d.LiveKit.peopleIn(ctx, room)
		if err != nil {
			g.Go(func() error { return err })
			break
		}
		for _, p := range in {
			g.Go(func() error { return do(ctx, room, p) })
		}
	}
	return g.Wait()
}
