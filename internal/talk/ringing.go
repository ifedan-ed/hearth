package talk

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/kv"
)

// Ringing is the calls ringing for a person now, as the events that rang
// when they started. A browser's stream opens with them: a call that
// started while the stream was down (another network, a computer waking, a
// deploy) or before the page was there would never ring in it, though it
// stood in the chat as going on. A repeat is harmless: a tab rings once
// for a call. Phones hear of a call by push and are not told again.
//
// A meeting's call rings nobody (it has no starter), a call the person
// was in or said no to does not come back.
func (s *Service) Ringing(ctx context.Context, uid int64) []events.Event {
	if s.d.LiveKit == nil {
		return nil
	}
	rows, err := store.New(s.d.Pool).TalkLiveCallsOf(ctx, uid)
	if err != nil {
		s.d.Log.Warn("talk: calls ringing not read", "err", err)
		return nil
	}
	var out []events.Event
	for _, r := range rows {
		c := callOf(r)
		if c.StartedBy == 0 || c.StartedBy == uid || time.Since(c.StartedAt) >= RingTimeout ||
			slices.Contains(c.Joined, uid) || slices.Contains(c.People, uid) || s.saidNo(ctx, c.ID, uid) {
			continue
		}
		data, err := json.Marshal(event{T: "call", Room: c.Room, Call: &c, Ring: true})
		if err != nil {
			continue
		}
		out = append(out, events.Event{Type: events.Talk, Data: data})
	}
	return out
}

func noKey(call, uid int64) string {
	return kv.Prefix + "talk:no:" + strconv.FormatInt(call, 10) + ":" + strconv.FormatInt(uid, 10)
}

// sayNo keeps for as long as a call can ring that the person declined it.
func (s *Service) sayNo(ctx context.Context, call, uid int64) {
	if err := s.d.KV.Do(ctx, s.d.KV.B().Set().Key(noKey(call, uid)).Value("1").Ex(RingTimeout).Build()).Error(); err != nil {
		s.d.Log.Warn("talk: a declined call not kept", "err", err)
	}
}

func (s *Service) saidNo(ctx context.Context, call, uid int64) bool {
	n, err := s.d.KV.Do(ctx, s.d.KV.B().Exists().Key(noKey(call, uid)).Build()).AsInt64()
	return err == nil && n > 0
}
