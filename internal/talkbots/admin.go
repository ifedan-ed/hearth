package talkbots

import (
	"context"
	"slices"
	"strings"
	"unicode/utf8"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Administration, Talk, Bots: the admins make, change and delete bots of
// either kind and choose the rooms outgoing bots are in. Each change is
// in the audit log; a secret is given back only when it is made.

// NewBot is a bot to make.
type NewBot struct {
	Kind string `json:"kind" enum:"webhook,outgoing"`
	Name string `json:"name" minLength:"1" maxLength:"100"`
	// Room: a webhook's room (a Standard chat).
	Room int64 `json:"room,omitempty"`
	// URL, AllowPrivate, AnyRoom and Rooms: an outgoing bot's.
	URL          string  `json:"url,omitempty" maxLength:"2048"`
	AllowPrivate bool    `json:"allowPrivate,omitempty"`
	AnyRoom      bool    `json:"anyRoom,omitempty"`
	Rooms        []int64 `json:"rooms,omitempty" maxItems:"500"`
	// PerMinute: 0 takes DefaultPerMinute.
	PerMinute int `json:"perMinute,omitempty" minimum:"0" maximum:"600"`
}

// BotChange is a change to a bot; what is nil stays. Rooms, when given,
// replace an outgoing bot's rooms.
type BotChange struct {
	Name         *string  `json:"name,omitempty" minLength:"1" maxLength:"100"`
	Enabled      *bool    `json:"enabled,omitempty"`
	URL          *string  `json:"url,omitempty" maxLength:"2048"`
	AllowPrivate *bool    `json:"allowPrivate,omitempty"`
	AnyRoom      *bool    `json:"anyRoom,omitempty"`
	Rooms        *[]int64 `json:"rooms,omitempty" maxItems:"500"`
	PerMinute    *int     `json:"perMinute,omitempty" minimum:"1" maximum:"600"`
}

// ErrBadURL: an outgoing bot's address is not one Hearth may send to.
var ErrBadURL = fault.Invalid("talk_bad_bot_url", "Give the bot's web address (http or https)")

func cleanName(n string) (string, error) {
	n = strings.TrimSpace(n)
	if n == "" || utf8.RuneCountInString(n) > 100 {
		return "", ErrBadBot
	}
	return n, nil
}

// checkURL judges an outgoing bot's address as an admin typed it: the
// fetcher's own rules (http or https, no user name or password, an IP
// address on the open internet unless private networks are allowed).
func (s *Service) checkURL(raw string, allowPrivate bool) (string, error) {
	f := s.d.Fetch
	if allowPrivate {
		f = s.d.Private
	}
	u, err := f.Check(raw)
	if err != nil {
		return "", ErrBadURL
	}
	return u.String(), nil
}

// standardRooms checks every room is a Standard chat.
func standardRooms(ctx context.Context, q *store.Queries, rooms []int64) error {
	if len(rooms) == 0 {
		return nil
	}
	n, err := q.TalkStandardCount(ctx, rooms)
	if err != nil {
		return err
	}
	if n != int64(len(rooms)) {
		return ErrBadRooms
	}
	return nil
}

// Create makes a bot and gives its secret, once.
func (s *Service) Create(ctx context.Context, actor audit.Actor, n NewBot) (Secret, error) {
	name, err := cleanName(n.Name)
	if err != nil {
		return Secret{}, err
	}
	per := n.PerMinute
	if per == 0 {
		per = DefaultPerMinute
	}
	if per < 1 || per > 600 {
		return Secret{}, ErrBadRate
	}
	rooms := slices.Compact(slices.Sorted(slices.Values(n.Rooms)))
	switch n.Kind {
	case "webhook":
		if n.Room <= 0 || n.URL != "" || len(rooms) > 0 {
			return Secret{}, ErrBadRooms
		}
		return s.makeHook(ctx, actor, n.Room, name, int32(per))
	case "outgoing":
	default:
		return Secret{}, ErrBadKind
	}
	url, err := s.checkURL(n.URL, n.AllowPrivate)
	if err != nil {
		return Secret{}, err
	}
	secret := newSecret()
	var out Secret
	err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		if err := standardRooms(ctx, q, rooms); err != nil {
			return err
		}
		by := actorID(actor)
		// The secret is sealed to the bot's id, which the row gives: a
		// placeholder first, in the same transaction.
		row, err := q.TalkBotCreate(ctx, store.TalkBotCreateParams{Kind: "outgoing", Name: name, Url: &url, SecretSealed: []byte{0},
			AllowPrivate: n.AllowPrivate, AnyRoom: n.AnyRoom, PerMinute: int32(per), CreatedBy: by})
		if err != nil {
			return err
		}
		sealed, err := s.d.Box.Seal([]byte(secret), secretContext(row.ID))
		if err != nil {
			return err
		}
		if err := q.TalkBotSetSecret(ctx, store.TalkBotSetSecretParams{ID: row.ID, SecretSealed: sealed}); err != nil {
			return err
		}
		for _, r := range rooms {
			if err := q.TalkBotRoomAdd(ctx, store.TalkBotRoomAddParams{BotID: row.ID, RoomID: r, AddedBy: by}); err != nil {
				return err
			}
		}
		out.Bot.ID = row.ID
		return audit.Record(ctx, q, actor, audit.TalkBotMade, target(row.ID, name), map[string]any{"kind": "outgoing", "rooms": rooms,
			"anyRoom": n.AnyRoom, "allowPrivate": n.AllowPrivate, "perMinute": per})
	})
	if err != nil {
		return Secret{}, err
	}
	s.changed()
	b, err := s.Get(ctx, out.Bot.ID)
	return Secret{Bot: b, Secret: secret}, err
}

// makeHook makes a webhook into a Standard room (an admin's, or the
// room's owner's from its details).
func (s *Service) makeHook(ctx context.Context, actor audit.Actor, room int64, name string, per int32) (Secret, error) {
	token := newToken()
	var id int64
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		if err := standardRooms(ctx, q, []int64{room}); err != nil {
			return err
		}
		row, err := q.TalkBotCreate(ctx, store.TalkBotCreateParams{Kind: "webhook", Name: name, RoomID: &room, TokenHash: tokenHash(token),
			PerMinute: per, CreatedBy: actorID(actor)})
		if err != nil {
			return err
		}
		id = row.ID
		return audit.Record(ctx, q, actor, audit.TalkBotMade, target(id, name), map[string]any{"kind": "webhook", "room": room})
	})
	if err != nil {
		return Secret{}, err
	}
	b, err := s.Get(ctx, id)
	return Secret{Bot: b, Hook: HookPath(token)}, err
}

func actorID(a audit.Actor) *int64 {
	if a.ID == 0 {
		return nil
	}
	return &a.ID
}

// List is every bot, for Administration.
func (s *Service) List(ctx context.Context) ([]Bot, error) {
	q := store.New(s.d.Pool)
	rows, err := q.TalkBots(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Bot, len(rows))
	var ids []int64
	at := map[int64]int{}
	for i, r := range rows {
		b := Bot{ID: r.ID, Kind: r.Kind, Name: r.Name, Enabled: r.Enabled, AllowPrivate: r.AllowPrivate, AnyRoom: r.AnyRoom,
			PerMinute: int(r.PerMinute), CreatedAt: r.CreatedAt, CreatedBy: r.CreatedByName, Rooms: []RoomRef{}}
		if r.RoomID != nil {
			b.Room = &RoomRef{ID: *r.RoomID, Name: r.RoomName}
		}
		if r.Url != nil {
			b.URL = *r.Url
		}
		out[i] = b
		if r.Kind == "outgoing" {
			ids = append(ids, r.ID)
			at[r.ID] = i
		}
	}
	if len(ids) > 0 {
		in, err := q.TalkBotRoomsOf(ctx, ids)
		if err != nil {
			return nil, err
		}
		for _, r := range in {
			b := &out[at[r.BotID]]
			b.Rooms = append(b.Rooms, RoomRef{ID: r.RoomID, Name: r.Name})
		}
	}
	return out, nil
}

// Get is one bot as Administration shows it.
func (s *Service) Get(ctx context.Context, id int64) (Bot, error) {
	all, err := s.List(ctx)
	if err != nil {
		return Bot{}, err
	}
	for _, b := range all {
		if b.ID == id {
			return b, nil
		}
	}
	return Bot{}, ErrNoBot
}

// Change changes a bot. A webhook keeps its room; an outgoing bot's
// address is judged again when it or the private switch changes.
func (s *Service) Change(ctx context.Context, actor audit.Actor, id int64, c BotChange) (Bot, error) {
	q := store.New(s.d.Pool)
	b, err := q.TalkBot(ctx, id)
	if db.NotFound(err) {
		return Bot{}, ErrNoBot
	}
	if err != nil {
		return Bot{}, err
	}
	p := store.TalkBotUpdateParams{ID: id, Name: b.Name, Enabled: b.Enabled, Url: b.Url, AllowPrivate: b.AllowPrivate, AnyRoom: b.AnyRoom, PerMinute: b.PerMinute}
	what := map[string]any{}
	if c.Name != nil {
		if p.Name, err = cleanName(*c.Name); err != nil {
			return Bot{}, err
		}
		what["name"] = p.Name
	}
	if c.Enabled != nil {
		p.Enabled, what["enabled"] = *c.Enabled, *c.Enabled
	}
	if c.PerMinute != nil {
		if *c.PerMinute < 1 || *c.PerMinute > 600 {
			return Bot{}, ErrBadRate
		}
		p.PerMinute, what["perMinute"] = int32(*c.PerMinute), *c.PerMinute
	}
	outgoing := b.Kind == "outgoing"
	if !outgoing && (c.URL != nil || c.AllowPrivate != nil || c.AnyRoom != nil || c.Rooms != nil) {
		return Bot{}, ErrBadKind
	}
	if c.AllowPrivate != nil {
		p.AllowPrivate, what["allowPrivate"] = *c.AllowPrivate, *c.AllowPrivate
	}
	if c.AnyRoom != nil {
		p.AnyRoom, what["anyRoom"] = *c.AnyRoom, *c.AnyRoom
	}
	if outgoing && (c.URL != nil || c.AllowPrivate != nil) {
		raw := *b.Url
		if c.URL != nil {
			raw = *c.URL
			// The address may carry a secret of the bot's own: the log
			// says only that it changed.
			what["url"] = "changed"
		}
		u, err := s.checkURL(raw, p.AllowPrivate)
		if err != nil {
			return Bot{}, err
		}
		p.Url = &u
	}
	var rooms []int64
	if c.Rooms != nil {
		rooms = slices.Compact(slices.Sorted(slices.Values(*c.Rooms)))
		what["rooms"] = rooms
	}
	err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		if err := q.TalkBotUpdate(ctx, p); err != nil {
			return err
		}
		if c.Rooms != nil {
			if err := standardRooms(ctx, q, rooms); err != nil {
				return err
			}
			if err := q.TalkBotRoomsKeep(ctx, store.TalkBotRoomsKeepParams{BotID: id, Keep: append([]int64{}, rooms...)}); err != nil {
				return err
			}
			for _, r := range rooms {
				if err := q.TalkBotRoomAdd(ctx, store.TalkBotRoomAddParams{BotID: id, RoomID: r, AddedBy: actorID(actor)}); err != nil {
					return err
				}
			}
		}
		return audit.Record(ctx, q, actor, audit.TalkBotChanged, target(id, p.Name), what)
	})
	if err != nil {
		return Bot{}, err
	}
	s.changed()
	return s.Get(ctx, id)
}

// Delete deletes a bot; its messages stay in their rooms, named.
func (s *Service) Delete(ctx context.Context, actor audit.Actor, id int64) error {
	defer s.changed()
	return db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		b, err := q.TalkBot(ctx, id)
		if db.NotFound(err) {
			return ErrNoBot
		}
		if err != nil {
			return err
		}
		if _, err := q.TalkBotDelete(ctx, id); err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.TalkBotDeleted, target(id, b.Name), map[string]any{"kind": b.Kind})
	})
}

// NewSecret makes a bot's secret anew (a webhook's address, an outgoing
// bot's signing secret) and gives it, once; the old one stops working.
func (s *Service) NewSecret(ctx context.Context, actor audit.Actor, id int64) (Secret, error) {
	var out Secret
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		b, err := q.TalkBot(ctx, id)
		if db.NotFound(err) {
			return ErrNoBot
		}
		if err != nil {
			return err
		}
		if b.Kind == "webhook" {
			token := newToken()
			out.Hook = HookPath(token)
			err = q.TalkBotSetToken(ctx, store.TalkBotSetTokenParams{ID: id, TokenHash: tokenHash(token)})
		} else {
			out.Secret = newSecret()
			var sealed []byte
			if sealed, err = s.d.Box.Seal([]byte(out.Secret), secretContext(id)); err == nil {
				err = q.TalkBotSetSecret(ctx, store.TalkBotSetSecretParams{ID: id, SecretSealed: sealed})
			}
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.TalkBotSecret, target(id, b.Name), nil)
	})
	if err != nil {
		return Secret{}, err
	}
	out.Bot, err = s.Get(ctx, id)
	return out, err
}

// Room is a Standard group an admin may put a bot into.
type Room struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Members int32  `json:"members"`
}

// likeEscape keeps a person's % and _ literal in an ILIKE pattern.
var likeEscape = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// Rooms is the Standard groups whose names hold q (the most recently
// used with no words), at most 20, for choosing a bot's rooms.
func (s *Service) Rooms(ctx context.Context, q string) ([]Room, error) {
	st := store.New(s.d.Pool)
	out := []Room{}
	if q = strings.TrimSpace(q); q == "" {
		rows, err := st.TalkStandardRooms(ctx, 20)
		for _, r := range rows {
			out = append(out, Room{ID: r.ID, Name: r.Name, Members: r.Members})
		}
		return out, err
	}
	rows, err := st.TalkStandardRoomsNamed(ctx, store.TalkStandardRoomsNamedParams{Q: likeEscape.Replace(q), Lim: 20})
	for _, r := range rows {
		out = append(out, Room{ID: r.ID, Name: r.Name, Members: r.Members})
	}
	return out, err
}
