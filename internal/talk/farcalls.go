package talk

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/ocm"
	"hearth/internal/push"
)

// Calls in chats between servers (docs/talk-servers.md, "Calls"). The
// chat's host carries them with its LiveKit, as it numbers the messages. A
// person of another server asks their own server as for any call; it hands
// that on (farAct, in /talk/say), and the host does it for them as for its
// own people and answers with a token. What becomes of the call the host
// tells the other servers (farCall, in /talk/update), and each keeps a copy
// with its own ids and rings its own people.
//
// The media key is in the call's notices, which go as messages do: sealed
// in an Encrypted chat, so that neither server can open it.

// ErrNoCallsThere: the other server cannot carry or take part in calls.
var ErrNoCallsThere = fault.New(409, "talk_no_calls_there", "The other server does not take calls")

// farAct is what somebody of another server does with a call: "start" one
// from the notice at Seq, "join", "key" (the notice at Seq has a new key),
// "decline", "leave" (Page: only their page went away) or "end" it for
// everyone; or "state", nothing but how it is.
type farAct struct {
	Do    string `json:"do"`
	Call  int64  `json:"call,omitempty"`
	Seq   int64  `json:"seq,omitempty"`
	Video bool   `json:"video,omitempty"`
	Page  bool   `json:"page,omitempty"`
}

// farCall is a call as its host tells the other servers, with people by
// address. Who started it is whose notice it began with.
type farCall struct {
	Call     int64 `json:"call"`
	StartSeq int64 `json:"startSeq"`
	KeySeq   int64 `json:"keySeq"`
	Video    bool  `json:"video,omitempty"`
	// At is the host's time as it read this: the newest word counts, and
	// the other times are against it.
	At         time.Time  `json:"at"`
	StartedAt  time.Time  `json:"startedAt"`
	AnsweredAt *time.Time `json:"answeredAt,omitempty"`
	EndedAt    *time.Time `json:"endedAt,omitempty"`
	People     []string   `json:"people,omitempty"`
	Joined     []string   `json:"joined,omitempty"`
	// Ring, Rekey and Declined as in event.
	Ring     bool   `json:"ring,omitempty"`
	Rekey    bool   `json:"rekey,omitempty"`
	Declined string `json:"declined,omitempty"`
}

// callsURL is where this server's calls are carried, as others are told.
func (s *Service) callsURL() string {
	if s.d.LiveKit == nil {
		return ""
	}
	return ocm.CallsAddress(s.d.LiveKit.URL)
}

// CallServers are the addresses the person's page may reach for the calls
// of their chats with other servers.
func (s *Service) CallServers(ctx context.Context, user int64) ([]string, error) {
	if s.d.LiveKit == nil || s.d.Servers == nil || !s.d.Servers.Enabled() {
		return nil, nil
	}
	return store.New(s.d.Pool).TalkCallServers(ctx, user)
}

// mayCall refuses a call's first notice, before it is in the chat, where
// there could be no call: this server has none, or the host or the other
// person's server has none. In a group those who can take part do.
func (s *Service) mayCall(ctx context.Context, room int64, f store.TalkFarChatRow) error {
	switch {
	case s.d.LiveKit == nil:
		return ErrCallsOff
	case f.State != "accepted":
		return ErrNotYet
	case f.Host != "" && f.CallsUrl == "" || f.Host == "" && s.callsURL() == "":
		return ErrNoCallsThere
	case f.Host != "" || f.Kind != "direct":
		return nil
	}
	who, err := s.people(ctx, room)
	if err != nil {
		return err
	}
	for address, m := range who {
		if m.Kind != "remote" {
			continue
		}
		id, err := ocm.ParseCloudID(address)
		if err != nil {
			return ErrNoCallsThere
		}
		protocols, err := s.talkThere(ctx, id.BaseURL())
		if err != nil {
			return err
		}
		if protocols[ocm.TalkCallsType] == nil {
			return ErrNoCallsThere
		}
	}
	return nil
}

// act has the chat's host do something with a call for somebody here, and
// gives the call as it is here then.
func (s *Service) act(ctx context.Context, p Person, room int64, do farAct) (farSaid, Call, error) {
	if err := s.canFar(ctx, p.ID); err != nil {
		return farSaid{}, Call{}, err
	}
	q := store.New(s.d.Pool)
	f, err := q.TalkFarChat(ctx, store.TalkFarChatParams{UserID: p.ID, RoomID: room})
	if err != nil {
		return farSaid{}, Call{}, orNoCall(err)
	}
	if f.State != "accepted" {
		return farSaid{}, Call{}, ErrDeclined
	}
	said, err := s.say(ctx, p.ID, room, f, farSay{Call: &do}, false)
	if err != nil {
		return said, Call{}, err
	}
	if said.Update.Call == nil {
		return said, Call{}, ErrAway
	}
	row, err := q.TalkCallThere(ctx, store.TalkCallThereParams{RoomID: room, HostCall: said.Update.Call.Call})
	if db.NotFound(err) {
		return said, Call{}, ErrAway // it was not taken (takeCall)
	}
	return said, callOf(row), err
}

// enter is act for "start" and "join": it gives what the device needs to
// go in.
func (s *Service) enter(ctx context.Context, p Person, room int64, do farAct) (Joining, error) {
	said, c, err := s.act(ctx, p, room, do)
	if err != nil {
		return Joining{}, err
	}
	r, err := store.New(s.d.Pool).TalkRoom(ctx, room)
	if err != nil {
		return Joining{}, orNoRoomIfMissing(err)
	}
	if said.Token == "" || r.CallsUrl == "" {
		return Joining{}, ErrAway
	}
	if c.StartedBy != p.ID {
		s.answered(ctx, p, c)
	}
	return Joining{Call: c, URL: r.CallsUrl, Token: said.Token}, nil
}

// did does here what somebody of another server does with a call of a chat
// numbered here. It gives the call, and a token when they go in. role is
// theirs in the chat.
func (s *Service) did(ctx context.Context, far store.TalkFarPersonRow, role string, room int64, a farAct) (int64, string, error) {
	p := Person{ID: far.ID, Username: addressIn(far.Username)}
	var j Joining
	var err error
	switch a.Do {
	case "start":
		j, err = s.StartCall(ctx, p, room, a.Seq, a.Video)
		return j.Call.ID, j.Token, err
	case "join":
		j, err = s.JoinCall(ctx, p, room, a.Call)
		return a.Call, j.Token, err
	case "key":
		_, err = s.CallKey(ctx, p, room, a.Call, a.Seq)
	case "decline":
		err = s.DeclineCall(ctx, p, room, a.Call)
	case "leave":
		_, err = s.LeaveCall(ctx, p, room, a.Call, !a.Page)
	case "end":
		var side CallSide
		if side, err = s.ChatCallSide(ctx, p, role, room, a.Call); err == nil {
			_, err = s.EndCall(ctx, side)
		}
	case "state":
	default:
		err = ErrBadCall
	}
	return a.Call, "", err
}

// farCallNow is a call of a chat numbered here as other servers are told.
func (s *Service) farCallNow(ctx context.Context, room, call int64) (*farCall, error) {
	now, err := store.New(s.d.Pool).TalkCallNow(ctx, store.TalkCallNowParams{ID: call, RoomID: room})
	if err != nil {
		return nil, orNoCall(err)
	}
	who, err := s.people(ctx, room)
	if err != nil {
		return nil, err
	}
	names := make(map[int64]string, len(who))
	for address, m := range who {
		names[m.UserID] = address
	}
	addresses := func(ids []int64) []string {
		var out []string
		for _, id := range ids {
			if names[id] != "" {
				out = append(out, names[id])
			}
		}
		return out
	}
	c := now.TalkCall
	return &farCall{Call: c.ID, StartSeq: c.StartSeq, KeySeq: c.KeySeq, Video: c.Video, At: now.At, StartedAt: c.StartedAt,
		AnsweredAt: c.AnsweredAt, EndedAt: c.EndedAt, People: addresses(c.People), Joined: addresses(c.Joined)}, nil
}

// tellFarCall tells the other servers of a chat numbered here how a call
// in it is, each after the messages it lacks, where the call's key is.
func (s *Service) tellFarCall(ctx context.Context, c Call, ring, rekey bool, declined int64) {
	if c.host != 0 || s.d.Servers == nil || !s.d.Servers.Enabled() {
		return
	}
	followers, err := store.New(s.d.Pool).TalkFollowers(ctx, c.Room)
	if err != nil {
		s.d.Log.WarnContext(ctx, "talk: a call not told to other servers", "call", c.ID, "err", err)
	}
	for _, f := range followers {
		s.background(ctx, "a call", func(ctx context.Context) error {
			if err := s.bring(ctx, c.Room, f.Server); err != nil {
				return err
			}
			now, err := s.farCallNow(ctx, c.Room, c.ID)
			if err != nil {
				return err
			}
			now.Ring, now.Rekey = ring && now.EndedAt == nil, rekey
			if declined != 0 {
				who, err := s.people(ctx, c.Room)
				if err != nil {
					return err
				}
				for address, m := range who {
					if m.UserID == declined {
						now.Declined = address
					}
				}
			}
			status, _, err := s.d.Servers.Post(ctx, ocm.CloudID{Server: f.Server}.BaseURL(), "/talk/update",
				farUpdate{Server: s.d.Servers.Host(), Room: c.Room, Call: now})
			if err == nil && status != http.StatusOK {
				err = fmt.Errorf("answered %d", status)
			}
			return err
		})
	}
}

// takeCall keeps what the host of a chat says of a call in it, and tells
// and rings the people here.
func (s *Service) takeCall(ctx context.Context, r store.TalkRoom, who farPeople, in farCall) error {
	if s.d.LiveKit == nil {
		return nil // no calls here
	}
	q := store.New(s.d.Pool)
	first, err := q.TalkCallNotice(ctx, store.TalkCallNoticeParams{RoomID: r.ID, Seq: in.StartSeq})
	if err == nil && in.KeySeq != in.StartSeq {
		var key store.TalkCallNoticeRow
		key, err = q.TalkCallNotice(ctx, store.TalkCallNoticeParams{RoomID: r.ID, Seq: in.KeySeq})
		if err == nil && (key.Kind != noticeKind || key.Ref != in.StartSeq) {
			return ErrBadCall
		}
	}
	if err != nil && !db.NotFound(err) {
		return err
	}
	if err != nil || first.Kind != noticeKind || first.Ref != 0 || in.Call <= 0 || in.At.IsZero() {
		return ErrBadCall
	}
	id := func(address string) int64 {
		if m, ok := who.find(address); ok {
			return m.UserID
		}
		return 0
	}
	ids := func(addresses []string) []int64 {
		out := []int64{}
		for _, a := range addresses {
			if u := id(a); u != 0 && !slices.Contains(out, u) {
				out = append(out, u)
			}
		}
		return out
	}
	// The host's clock may be another than this one, but hardly by an hour.
	shift := time.Since(in.At)
	if shift.Abs() > time.Hour {
		return ErrBadCall
	}
	here := func(t *time.Time) *time.Time {
		if t == nil {
			return nil
		}
		at := t.Add(shift)
		return &at
	}
	var row, before store.TalkCall
	var ended, late bool
	err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		row, before, ended, late = store.TalkCall{}, store.TalkCall{}, false, false
		if _, err := q.TalkRoomForUpdate(ctx, r.ID); err != nil {
			return orNoRoomIfMissing(err)
		}
		had, err := q.TalkCallStartedAt(ctx, store.TalkCallStartedAtParams{RoomID: r.ID, StartSeq: in.StartSeq})
		switch {
		case err == nil && (had.HostCall == nil || *had.HostCall != in.Call):
			return ErrBadCall
		case err == nil:
			row, err = q.TalkCallTold(ctx, store.TalkCallToldParams{ID: had.ID, KeySeq: in.KeySeq, AnsweredAt: here(in.AnsweredAt), EndedAt: here(in.EndedAt),
				People: ids(in.People), Joined: ids(in.Joined), ToldAt: &in.At})
			if db.NotFound(err) {
				row, late = had, true // over already, or this is older than what is known
				return nil
			}
			ended = row.EndedAt != nil
			return err
		case !db.NotFound(err):
			return err
		}
		over := here(in.EndedAt)
		live, err := q.TalkLiveCall(ctx, r.ID)
		switch {
		case err == nil && live.StartSeq > in.StartSeq:
			if over == nil {
				now := time.Now()
				over = &now // another began since
			}
		case err == nil:
			// Nobody said that the one before is over.
			if before, err = q.TalkCallEnded(ctx, live.ID); err != nil {
				return err
			}
		case !db.NotFound(err):
			return err
		}
		var starter *int64
		if first.SenderID > 0 {
			starter = &first.SenderID
		}
		row, err = q.TalkCopyCall(ctx, store.TalkCopyCallParams{RoomID: r.ID, StartSeq: in.StartSeq, KeySeq: in.KeySeq, StartedBy: starter, Video: in.Video,
			StartedAt: *here(&in.StartedAt), AnsweredAt: here(in.AnsweredAt), EndedAt: over, People: ids(in.People), Joined: ids(in.Joined), HostCall: in.Call, ToldAt: &in.At})
		return err
	})
	if err != nil {
		return err
	}
	if before.ID != 0 {
		s.ended(ctx, callOf(before))
	}
	c := callOf(row)
	// It rings on the newest word only, and nobody who has been in it.
	ring := in.Ring && !late && c.EndedAt == nil
	var rings []int64
	ev := event{T: "call", Room: r.ID, Call: &c, Rekey: in.Rekey && c.EndedAt == nil, Declined: id(in.Declined)}
	if ring {
		rings = ringingStill(who.locals(), c)
	}
	s.publish(ctx, slices.DeleteFunc(who.locals(), func(u int64) bool { return slices.Contains(rings, u) }), ev)
	ev.Ring = true
	s.publish(ctx, rings, ev)
	if ended {
		still := slices.DeleteFunc(ringingStill(who.locals(), c), func(u int64) bool { return u == id(in.Declined) })
		s.phones(ctx, still, push.Call{Room: c.Room, Call: c.ID, Caller: s.callName(ctx, c), State: push.CallEnd})
	}
	if ring {
		if err := q.TalkUnhideAll(ctx, r.ID); err != nil {
			return err
		}
		s.ringHere(ctx, c, who.locals())
	}
	return nil
}

// sweepCopies asks the hosts of the calls still going on here how they are:
// that one ended may not have come through.
func (s *Service) sweepCopies(ctx context.Context) error {
	q := store.New(s.d.Pool)
	rows, err := q.TalkCallCopies(ctx)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if _, _, err := s.act(ctx, Person{ID: r.UserID}, r.RoomID, farAct{Do: "state", Call: r.HostCall}); errors.Is(err, ErrNoCall) || errors.Is(err, ErrNoRoom) {
			if row, err := q.TalkCallEnded(ctx, r.ID); err == nil {
				s.ended(ctx, callOf(row))
			} else if !db.NotFound(err) {
				return err
			}
		} else if err != nil {
			s.d.Log.WarnContext(ctx, "talk: a call of another server not asked after", "room", r.RoomID, "err", err)
		}
	}
	return nil
}
