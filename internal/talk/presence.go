package talk

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strconv"
	"time"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/db/store"
	"hearth/internal/kv"
)

// Presence ("online activity", Maintainer 2026-11-28): a person is online
// while one of their tabs or apps holds the event stream, away when their
// client says they are idle, and otherwise offline since the last stream
// ended (last seen). Each stream is a member of a sorted set in Valkey
// scored by when it lapses; the stream renews it at every ping, so a
// crashed instance's streams lapse by themselves and every instance sees
// the same answer. Nothing of it is in Postgres.

// streamLife is how long a stream counts without a renewal: a little over
// two of the stream's pings (25 s), so one lost ping does not flicker.
const streamLife = 70 * time.Second

// awayLife bounds how long "away" stays without being said again.
const awayLife = 2 * time.Hour

// seenLife is how long a last-seen time is kept.
const seenLife = 400 * 24 * time.Hour

// PresenceState is what others see of someone, after their switches.
type PresenceState struct {
	User int64 `json:"user"`
	// State: "online", "away" or "offline"; "" when they hide it.
	State string `json:"state"`
	// LastSeen: when their last stream ended, while offline, unless they
	// hide it.
	LastSeen *time.Time `json:"lastSeen,omitempty"`
}

// Presence keeps the streams in Valkey.
type Presence struct{ kv valkey.Client }

func newPresence(c valkey.Client) *Presence { return &Presence{kv: c} }

func onKey(uid int64) string   { return kv.Prefix + "talk:on:" + strconv.FormatInt(uid, 10) }
func awayKey(uid int64) string { return kv.Prefix + "talk:away:" + strconv.FormatInt(uid, 10) }
func seenKey(uid int64) string { return kv.Prefix + "talk:seen:" + strconv.FormatInt(uid, 10) }

// live counts a person's streams that have not lapsed, dropping lapsed
// ones on the way.
func (p *Presence) live(ctx context.Context, uid int64) (int64, error) {
	now := strconv.FormatInt(time.Now().UnixMilli(), 10)
	cmds := valkey.Commands{
		p.kv.B().Zremrangebyscore().Key(onKey(uid)).Min("-inf").Max(now).Build(),
		p.kv.B().Zcard().Key(onKey(uid)).Build(),
	}
	res := p.kv.DoMulti(ctx, cmds...)
	return res[1].AsInt64()
}

// add renews (or adds) one stream.
func (p *Presence) add(ctx context.Context, uid int64, stream string) error {
	until := float64(time.Now().Add(streamLife).UnixMilli())
	res := p.kv.DoMulti(ctx,
		p.kv.B().Zadd().Key(onKey(uid)).ScoreMember().ScoreMember(until, stream).Build(),
		p.kv.B().Pexpire().Key(onKey(uid)).Milliseconds(streamLife.Milliseconds()).Build())
	return res[0].Error()
}

// remove takes a stream away and, if it was the last, keeps the time.
func (p *Presence) remove(ctx context.Context, uid int64, stream string) (last bool, err error) {
	if err := p.kv.Do(ctx, p.kv.B().Zrem().Key(onKey(uid)).Member(stream).Build()).Error(); err != nil {
		return false, err
	}
	n, err := p.live(ctx, uid)
	if err != nil || n > 0 {
		return false, err
	}
	now := strconv.FormatInt(time.Now().Unix(), 10)
	return true, p.kv.Do(ctx, p.kv.B().Set().Key(seenKey(uid)).Value(now).Ex(seenLife).Build()).Error()
}

// setAway marks or clears "away".
func (p *Presence) setAway(ctx context.Context, uid int64, away bool) error {
	if !away {
		return p.kv.Do(ctx, p.kv.B().Del().Key(awayKey(uid)).Build()).Error()
	}
	return p.kv.Do(ctx, p.kv.B().Set().Key(awayKey(uid)).Value("1").Ex(awayLife).Build()).Error()
}

// states reads people's presence as stored, before anyone's switches.
func (p *Presence) states(ctx context.Context, ids []int64) (map[int64]PresenceState, error) {
	out := make(map[int64]PresenceState, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	now := strconv.FormatInt(time.Now().UnixMilli(), 10)
	cmds := make(valkey.Commands, 0, 3*len(ids))
	for _, id := range ids {
		cmds = append(cmds,
			p.kv.B().Zcount().Key(onKey(id)).Min("("+now).Max("+inf").Build(),
			p.kv.B().Exists().Key(awayKey(id)).Build(),
			p.kv.B().Get().Key(seenKey(id)).Build())
	}
	res := p.kv.DoMulti(ctx, cmds...)
	for i, id := range ids {
		on, err := res[3*i].AsInt64()
		if err != nil {
			return nil, err
		}
		st := PresenceState{User: id, State: "offline"}
		if on > 0 {
			st.State = "online"
			if away, _ := res[3*i+1].AsInt64(); away > 0 {
				st.State = "away"
			}
		} else if s, err := res[3*i+2].ToString(); err == nil {
			if sec, err := strconv.ParseInt(s, 10, 64); err == nil {
				t := time.Unix(sec, 0).UTC()
				st.LastSeen = &t
			}
		}
		out[id] = st
	}
	return out, nil
}

// Stream is one open event stream's part in presence; the stream renews
// it at each ping and closes it when it ends.
type Stream struct {
	s   *Service
	uid int64
	id  string
}

// StreamOpened counts a new event stream of a person as presence, and
// tells their contacts when they were not online before.
func (s *Service) StreamOpened(ctx context.Context, uid int64) *Stream {
	var b [12]byte
	_, _ = rand.Read(b[:])
	st := &Stream{s: s, uid: uid, id: hex.EncodeToString(b[:])}
	before, err := s.presence.live(ctx, uid)
	if err == nil {
		err = s.presence.add(ctx, uid, st.id)
	}
	if err != nil {
		s.d.Log.Warn("talk: presence not kept", "err", err)
		return st
	}
	if before == 0 {
		s.announce(ctx, uid)
	}
	return st
}

// Beat renews the stream (at each of the stream's pings).
func (st *Stream) Beat(ctx context.Context) {
	if err := st.s.presence.add(ctx, st.uid, st.id); err != nil {
		st.s.d.Log.Warn("talk: presence not renewed", "err", err)
	}
}

// Close ends the stream's presence; with no other stream left, the person
// is offline and their contacts hear it.
func (st *Stream) Close() {
	// The request's context is over by now; a short one of its own.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	last, err := st.s.presence.remove(ctx, st.uid, st.id)
	if err != nil {
		st.s.d.Log.Warn("talk: presence not ended", "err", err)
		return
	}
	if last {
		st.s.announce(ctx, st.uid)
	}
}

// SetAway is the person's client saying they are idle, or back.
func (s *Service) SetAway(ctx context.Context, p Person, away bool) error {
	if err := s.presence.setAway(ctx, p.ID, away); err != nil {
		return err
	}
	s.announce(ctx, p.ID)
	return nil
}

// announce tells a person's contacts their presence now, as they may see
// it (an empty state when the person hides it, so a switch turned off
// takes effect on screens already open).
func (s *Service) announce(ctx context.Context, uid int64) {
	q := store.New(s.d.Pool)
	states, err := s.PresenceOf(ctx, []int64{uid})
	if err != nil {
		return
	}
	contacts, err := q.TalkContacts(ctx, uid)
	if err != nil || len(contacts) == 0 {
		return
	}
	st := states[uid]
	s.publish(ctx, contacts, event{T: "presence", Presence: &st})
}

// PresenceOf gives people's presence as others may see it: their online
// state only when they show it, their last seen only when they show that.
// People who never set Talk up show nothing.
func (s *Service) PresenceOf(ctx context.Context, ids []int64) (map[int64]PresenceState, error) {
	out := make(map[int64]PresenceState, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	sw, err := store.New(s.d.Pool).TalkPresenceSwitches(ctx, ids)
	if err != nil {
		return nil, err
	}
	shown := make([]int64, 0, len(sw))
	lastSeen := map[int64]bool{}
	for _, r := range sw {
		if r.ShowOnline {
			shown = append(shown, r.UserID)
			lastSeen[r.UserID] = r.ShowLastSeen
		}
	}
	states, err := s.presence.states(ctx, shown)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		st, ok := states[id]
		if !ok {
			out[id] = PresenceState{User: id}
			continue
		}
		if !lastSeen[id] {
			st.LastSeen = nil
		}
		out[id] = st
	}
	return out, nil
}
