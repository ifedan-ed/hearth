package talkbots

import (
	"context"
	"time"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/talk"
)

// A room's bots, from its details: every member sees which bots are in
// the room (an outgoing bot is sent what they write); its owner makes
// and deletes the room's webhooks and adds or takes out the bots an
// admin let into any Standard chat.

// RoomBot is a bot as a room's details show it.
type RoomBot struct {
	ID      int64  `json:"id"`
	Kind    string `json:"kind" enum:"webhook,outgoing"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	// In: an outgoing bot is in this room (otherwise the owner may add
	// it). A webhook is always the room's.
	In        bool      `json:"in"`
	CreatedAt time.Time `json:"createdAt"`
}

// RoomBots is a room's bots and whether the person may change them.
type RoomBots struct {
	Bots []RoomBot `json:"bots"`
	// Manage: the person is the room's owner.
	Manage bool `json:"manage"`
}

// ForRoom is a Standard room's bots (none in an Encrypted one, which
// cannot have any).
func (s *Service) ForRoom(ctx context.Context, role string, room int64) (RoomBots, error) {
	if err := s.standard(ctx, room); err != nil {
		return RoomBots{}, err
	}
	rows, err := store.New(s.d.Pool).TalkRoomBots(ctx, room)
	if err != nil {
		return RoomBots{}, err
	}
	out := RoomBots{Bots: make([]RoomBot, 0, len(rows)), Manage: role == "owner"}
	for _, r := range rows {
		out.Bots = append(out.Bots, RoomBot{ID: r.ID, Kind: r.Kind, Name: r.Name, Enabled: r.Enabled, In: r.Kind == "webhook" || r.InRoom, CreatedAt: r.CreatedAt})
	}
	return out, nil
}

// standard refuses an Encrypted room (talk.ErrNotStandard).
func (s *Service) standard(ctx context.Context, room int64) error {
	ok, err := s.d.Talk.IsStandard(ctx, room)
	if err == nil && !ok {
		return talk.ErrNotStandard
	}
	return err
}

// MakeHook makes a webhook into the room (its owner) and gives its
// address, once.
func (s *Service) MakeHook(ctx context.Context, actor audit.Actor, role string, room int64, name string) (Secret, error) {
	if role != "owner" {
		return Secret{}, ErrNotOwner
	}
	n, err := cleanName(name)
	if err != nil {
		return Secret{}, err
	}
	if err := s.standard(ctx, room); err != nil {
		return Secret{}, err
	}
	return s.makeHook(ctx, actor, room, n, DefaultPerMinute)
}

// DeleteHook deletes one of the room's webhooks (its owner).
func (s *Service) DeleteHook(ctx context.Context, actor audit.Actor, role string, room, id int64) error {
	if role != "owner" {
		return ErrNotOwner
	}
	b, err := store.New(s.d.Pool).TalkBot(ctx, id)
	if db.NotFound(err) || (err == nil && (b.Kind != "webhook" || b.RoomID == nil || *b.RoomID != room)) {
		return ErrNoBot
	}
	if err != nil {
		return err
	}
	return s.Delete(ctx, actor, id)
}

// AddToRoom puts an outgoing bot that may go in any Standard chat into
// the room (its owner).
func (s *Service) AddToRoom(ctx context.Context, actor audit.Actor, role string, room, id int64) error {
	if role != "owner" {
		return ErrNotOwner
	}
	if err := s.standard(ctx, room); err != nil {
		return err
	}
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		b, err := q.TalkBot(ctx, id)
		if db.NotFound(err) {
			return ErrNoBot
		}
		if err != nil {
			return err
		}
		if b.Kind != "outgoing" || !b.AnyRoom || !b.Enabled {
			return ErrNotAllowedHere
		}
		if err := q.TalkBotRoomAdd(ctx, store.TalkBotRoomAddParams{BotID: id, RoomID: room, AddedBy: actorID(actor)}); err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.TalkBotRoomIn, target(id, b.Name), map[string]any{"room": room})
	})
	if err == nil {
		s.changed()
	}
	return err
}

// RemoveFromRoom takes an outgoing bot out of the room (its owner), the
// rooms an admin chose included: the owner decides what reads their
// room.
func (s *Service) RemoveFromRoom(ctx context.Context, actor audit.Actor, role string, room, id int64) error {
	if role != "owner" {
		return ErrNotOwner
	}
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		b, err := q.TalkBot(ctx, id)
		if db.NotFound(err) {
			return ErrNoBot
		}
		if err != nil {
			return err
		}
		n, err := q.TalkBotRoomRemove(ctx, store.TalkBotRoomRemoveParams{BotID: id, RoomID: room})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNoBot
		}
		return audit.Record(ctx, q, actor, audit.TalkBotRoomOut, target(id, b.Name), map[string]any{"room": room})
	})
	if err == nil {
		s.changed()
	}
	return err
}
