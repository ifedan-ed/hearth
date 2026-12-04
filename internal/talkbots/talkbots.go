// Package talkbots is Talk's bots (docs/plans/talk-standard.md, section
// 4): what writes into a Standard room besides its members.
//
//   - Webhooks (hook.go): a secret address, made by an admin or the
//     room's owner, that posts into one room. Only the token's SHA-256 is
//     kept, so the address is shown once; a wrong or removed token
//     answers as a route that is not there.
//   - Outgoing bots (deliver.go): an address an admin sets, sent each
//     member's written message in the rooms the bot is in, signed with
//     HMAC-SHA256 over the time and the body; what it answers is posted
//     back. Each delivery is a job; the address is reached only through
//     internal/linkfetch (the open internet, unless the admin allows a
//     private network for that bot).
//   - Commands (commands.go): /poll and /remind, sent by the web to their
//     own route rather than as a message, so the command's words never
//     stay in the chat.
//
// Everything is written by the server through talk.Service.Post (sender
// 0, the payload naming the bot), only in Standard rooms: an Encrypted
// room has no bots and takes no commands, since the server cannot read
// it. Admins control which bots exist and where (admin.go); room owners
// add the bots an admin let into any room, and make webhooks for their
// rooms (rooms.go). Every change and every post that failed is in the
// audit log; secrets are shown once and never logged.
package talkbots

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/valkey-io/valkey-go"

	"hearth/internal/audit"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/linkfetch"
	"hearth/internal/publink"
	"hearth/internal/secretbox"
	"hearth/internal/talk"
)

// Deps is what the service is built on.
type Deps struct {
	Pool *pgxpool.Pool
	KV   valkey.Client
	// Box seals outgoing bots' secrets with the master key: signing needs
	// them back, so they cannot be kept as hashes.
	Box  *secretbox.Box
	Talk *talk.Service
	Jobs talk.Jobs
	// Notify carries "/remind me" to the person (internal/notifications).
	Notify talk.Notifier
	// Fetch reaches bots on the open internet; Private any address, for a
	// bot whose admin allowed a private network (and tests on one
	// machine).
	Fetch, Private *linkfetch.Fetcher
	Log            *slog.Logger
}

// Service is Talk's bots.
type Service struct {
	d Deps
	// pairs is which outgoing bots are in which rooms, kept a few seconds
	// (deliver.go).
	pairs pairs
}

// New makes the service and has Talk tell it of members' messages.
func New(d Deps) *Service {
	s := &Service{d: d}
	d.Talk.Watch(s)
	return s
}

// Refusals.
var (
	ErrNoBot   = fault.New(404, "talk_no_bot", "That bot is not there")
	ErrBadBot  = fault.Invalid("talk_bad_bot", "Name the bot (at most 100 characters)")
	ErrBadKind = fault.Invalid("talk_bad_bot_kind", "A bot is a webhook or an outgoing bot")
	ErrBadRate = fault.Invalid("talk_bad_bot_rate", "Choose 1 to 600 messages a minute")
	// ErrBadRooms: a room chosen is not a Standard chat.
	ErrBadRooms = fault.Invalid("talk_bad_bot_rooms", "Bots go only into Standard chats")
	// ErrNotOwner: only a room's owner adds bots to it and makes its
	// webhooks.
	ErrNotOwner = fault.New(403, "talk_not_allowed", "Only the chat's owner can do that")
	// ErrNotAllowedHere: the bot is not one owners may add.
	ErrNotAllowedHere = fault.New(403, "talk_bot_not_allowed", "That bot cannot be added to chats")
	// ErrBusy: the bot posted its most for this minute.
	ErrBusy = fault.New(429, "talk_bot_busy", "Too many messages; try again in a minute")
)

// DefaultPerMinute is a new bot's limit of posts a minute: far more than
// a build server or a monitor sends, far fewer than a loop.
const DefaultPerMinute = 20

// Bot is a bot as Administration shows it. Its secret never is.
type Bot struct {
	ID      int64  `json:"id"`
	Kind    string `json:"kind" enum:"webhook,outgoing"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	// Room: a webhook's room.
	Room *RoomRef `json:"room,omitempty"`
	// URL, AllowPrivate, AnyRoom and Rooms: an outgoing bot's.
	URL          string    `json:"url,omitempty"`
	AllowPrivate bool      `json:"allowPrivate"`
	AnyRoom      bool      `json:"anyRoom"`
	Rooms        []RoomRef `json:"rooms"`
	PerMinute    int       `json:"perMinute"`
	CreatedAt    time.Time `json:"createdAt"`
	CreatedBy    string    `json:"createdBy"`
}

// RoomRef is a room by id and name.
type RoomRef struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// Secret is what is shown once, when a bot is made or its secret made
// anew: a webhook's address (the path; the page puts its own origin in
// front) or an outgoing bot's signing secret.
type Secret struct {
	Bot    Bot    `json:"bot"`
	Hook   string `json:"hook,omitempty"`
	Secret string `json:"secret,omitempty"`
}

// HookPath is a webhook's address on this server for a token.
func HookPath(token string) string { return "/api/v1/talk/hooks/" + token }

// newToken is a webhook's token: 32 random bytes, URL-safe.
func newToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// newSecret is an outgoing bot's signing secret: 32 random bytes in hex.
func newSecret() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func tokenHash(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// secretContext binds a sealed secret to its bot.
func secretContext(id int64) string { return "talk:bot:" + strconv.FormatInt(id, 10) }

// SealedColumns are the bots' secrets sealed with the master key
// (internal/reseal).
var SealedColumns = []secretbox.Column{
	{Table: "talk_bots", Column: "secret_sealed", Fields: []string{"id"}, Context: secretbox.ByID(secretContext)},
}

func target(id int64, name string) audit.Target {
	return audit.Target{Type: "talk_bot", ID: id, Name: name}
}

// record writes one line of the audit log, outside any transaction (a
// failure post or a change already made); a failure to write it is
// logged, never the bot's secret.
func (s *Service) record(ctx context.Context, actor audit.Actor, action string, id int64, name string, details map[string]any) {
	if err := audit.Record(ctx, store.New(s.d.Pool), actor, action, target(id, name), details); err != nil {
		s.d.Log.WarnContext(ctx, "talkbots: audit not recorded", "action", action, "bot", id, "err", err)
	}
}

// allow counts one post of a bot against its limit a minute. A refusal
// is in the audit log once a minute per bot, so a loop hammering a
// webhook cannot fill the log.
func (s *Service) allow(ctx context.Context, id int64, name string, perMinute int32) error {
	key := strconv.FormatInt(id, 10)
	ok, err := publink.NewLimiterOf(s.d.KV, "talkbot", int64(perMinute), time.Minute).Allow(ctx, key)
	if err != nil {
		s.d.Log.WarnContext(ctx, "talkbots: limit not counted", "bot", id, "err", err)
	}
	if ok {
		return nil
	}
	if first, _ := publink.NewLimiterOf(s.d.KV, "talkbotaudit", 1, time.Minute).Allow(ctx, key); first {
		s.record(ctx, audit.Actor{}, audit.TalkBotPostFail, id, name, map[string]any{"reason": "over its limit a minute"})
	}
	return ErrBusy
}

// pairs is the delivery table: which outgoing bots are in which rooms.
// Each process keeps it pairsFresh at most (web and jobs run apart, and
// a change on another instance reaches this one by the time alone); a
// change made here empties it at once.
type pairs struct {
	mu    sync.Mutex
	at    time.Time
	rooms map[int64][]int64
}

const pairsFresh = 15 * time.Second

// changed forgets the delivery table after a change to bots or rooms.
func (s *Service) changed() {
	s.pairs.mu.Lock()
	s.pairs.at = time.Time{}
	s.pairs.mu.Unlock()
}

// botsIn is the outgoing bots on in a room, from the delivery table (one
// statement per pairsFresh for the whole server, none per message).
func (s *Service) botsIn(ctx context.Context, room int64) []int64 {
	s.pairs.mu.Lock()
	defer s.pairs.mu.Unlock()
	if time.Since(s.pairs.at) > pairsFresh {
		rows, err := store.New(s.d.Pool).TalkBotPairs(ctx)
		if err != nil {
			s.d.Log.WarnContext(ctx, "talkbots: bots not read", "err", err)
			return nil
		}
		m := make(map[int64][]int64, len(rows))
		for _, r := range rows {
			m[r.RoomID] = append(m[r.RoomID], r.BotID)
		}
		s.pairs.rooms, s.pairs.at = m, time.Now()
	}
	return s.pairs.rooms[room]
}
