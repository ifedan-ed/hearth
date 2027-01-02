// Package talk is Talk's server (phase 9; docs/plans/talk.md): rooms,
// members, sealed messages in one order per room, read points, room key
// generations and their wraps, key requests for people who joined before
// they had keys, and presence. It reads and checks what it can without
// keys (layouts, membership, the current generation, senders'
// signatures) and stores sealed bytes as the sender's device made them;
// it never opens a message. The one key it can release is the sealed
// copy of a person's unlock key (keys.go), on by default, to a full
// session only and each time in the audit log (decisions.md, "Talk: the
// server, the keys and the threat model").
//
// Delivery is the one event stream (internal/events): every change is one
// "talk" event to the members it concerns, carrying the sealed message
// itself, so a tab needs no second connection and no fetch per message.
//
// Not independently reviewed yet (the plan's step T14).
package talk

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/valkey-io/valkey-go"

	"hearth/internal/bigbluebutton"
	"hearth/internal/conferenceauth"
	"hearth/internal/conferences"
	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/fault"
	"hearth/internal/imageops"
	"hearth/internal/jitsi"
	"hearth/internal/ocm"
	"hearth/internal/plugnmeet"
	"hearth/internal/push"
	"hearth/internal/secretbox"
	"hearth/internal/stickers"
	"hearth/internal/telegram"
)

// Deps is what the service is built on.
type Deps struct {
	Pool *pgxpool.Pool
	KV   valkey.Client
	// Box seals the sealed copies of unlock keys with the master key.
	Box *secretbox.Box
	Hub *events.Hub
	// SealedCopyDefault: whether a new Talk account keeps the sealed copy
	// (TALK_SEALED_COPY_DEFAULT).
	SealedCopyDefault bool
	// TwoFactor tells whether an account has a second factor, for "Require
	// two-factor to open messages".
	TwoFactor TwoFactor
	// GiphyKey: GIPHY_API_KEY, handed to the browser while the admins have
	// GIFs on (media.go); "" when the server has none.
	GiphyKey string
	// Images is the picture engine, which alone decodes a conversation's
	// picture and makes it small (nil: pictures cannot be set).
	Images *imageops.Engine
	// Telegram reads sticker packs from Telegram's Bot API with the
	// admin's bot token (stickersets.go); nil: no token, so no pack the
	// server does not have can be added.
	Telegram *telegram.Client
	// Stickers converts a pack's files to WebP (internal/stickers); nil
	// without the picture engine.
	Stickers *stickers.Converter
	// Xkcd is where xkcd's comics come from (zero: xkcd.com; tests set a
	// stand-in).
	Xkcd XkcdSite
	// LiveKit carries calls (calls.go); nil: no calls on this server.
	LiveKit *LiveKit
	// Recorder: LiveKit's recorder is set up, so hosts may record their
	// calls (recording.go); nil: they cannot.
	Recorder *Recorder
	// PlugNmeet only handles meetings whose organiser selected this connection.
	PlugNmeet     *plugnmeet.Service
	BigBlueButton *bigbluebutton.Service
	// Jitsi is the configured Jitsi Meet server (nil: none).
	Jitsi       *jitsi.Service
	Grants      *conferenceauth.Service
	Conferences *conferences.Service
	// Notify puts a ringing call under the people's bell (and on their
	// phones); internal/notifications.
	Notify Notifier
	// Links reads a page for a link's preview (preview.go); nil: none.
	Links Links
	// Phones rings Hearth Talk on people's phones, closed apps included
	// (internal/push: APNs VoIP and high-priority FCM, straight from
	// Hearth); nil: calls ring open apps and tabs only.
	Phones Phones
	// Asker is the Copilot answering in Standard rooms (standard.go); nil:
	// no Copilot on this server.
	Asker Asker
	// Servers is this server among the others (internal/ocm), for chats
	// with their people (far.go, servers.go); nil: none.
	Servers *ocm.Service
	// MayFederate refuses who may not deal with other servers, by their
	// organisation's policy (nil: everybody may).
	MayFederate func(ctx context.Context, userID int64) error
	// AcceptShare accepts a file somebody of another server shared with a
	// person here in a chat (farfiles.go): whose it is, by address, and the
	// share's number there.
	AcceptShare func(ctx context.Context, userID int64, owner, share string) error
	// Origin is the server's public address (https://hearth.example.org),
	// for meetings' links (meetings.go).
	Origin string
	// Jobs runs what is due later: messages sent later (scheduled.go) and
	// the word to a thread's people (threads.go).
	Jobs Jobs
	Log  *slog.Logger
}

// Jobs is what Talk asks of the jobs runner (internal/jobs).
type Jobs interface {
	Enqueue(ctx context.Context, kind, key string, payload any, runAt time.Time) (int64, error)
	Cancel(ctx context.Context, kind, key string) (bool, error)
	RunNow(ctx context.Context, kind, key string) (bool, error)
}

// Notifier is what Talk asks of Hearth's notifications.
type Notifier interface {
	Notify(ctx context.Context, q *store.Queries, userID int64, kind, subject, link string) (func(), error)
	// ReadAt marks a person's notifications of a kind and place, with a
	// subject beginning so, as read.
	ReadAt(ctx context.Context, userID int64, kind, link string, begins ...string) error
	// RemoveAt takes away people's notifications of a kind that open link
	// or something in it.
	RemoveAt(ctx context.Context, userIDs []int64, kind, link string) error
}

// Phones is what Talk asks of Hearth's push: a call's state to people's
// Talk apps and browsers (push.Service.Call), and a chat's new message to
// their browsers (push.Service.ChatMessages). It never waits, and carries
// no key and no message's words.
type Phones interface {
	Call(users []int64, c push.Call)
	ChatMessages(users []int64, m push.ChatMessage)
	// ChatRead: a person read a chat up to seq; what their Talk phones show
	// of it goes, and what was about to be sent of it is not.
	ChatRead(userID, room, seq int64)
}

// TwoFactor is what Talk asks of Hearth's sign-in.
type TwoFactor interface {
	HasSecondFactor(ctx context.Context, userID int64) (bool, error)
}

// Service is Talk on the server.
type Service struct {
	d        Deps
	presence *Presence
	// dial is the deployment's dial-in as last read (dialin_settings.go).
	dial dialCache
	// watch hears of members' written messages in Standard rooms (Talk's
	// outgoing bots, internal/talkbots); nil: nobody listens.
	watch Watcher
	// reaching holds the chats being sent now, and to which server; true:
	// once more after that (servers.go).
	mu       sync.Mutex
	reaching map[reached]bool
}

// Watcher hears of each written message a member sends into a Standard
// room, after it is stored. It must not be slow: it runs on the send's
// request, so it only queues work (internal/talkbots queues a job per
// bot to tell, and nothing when the room has none).
type Watcher interface {
	MemberWrote(ctx context.Context, w Written)
}

// Written is a member's written message as a Watcher hears of it.
type Written struct {
	Room, Seq, Sender int64
	// Ref is the thread's root for a reply, 0 in the chat.
	Ref int64
}

// Watch sets the one Watcher; called once at start, before any request.
func (s *Service) Watch(w Watcher) { s.watch = w }

// New makes the Service.
func New(d Deps) *Service {
	return &Service{d: d, presence: newPresence(d.KV), reaching: map[reached]bool{}}
}

// Person is who a call is for: the signed-in person and what their
// session proved.
type Person struct {
	ID       int64
	Username string
	// SecondFactor: this session's sign-in passed a second factor.
	SecondFactor bool
	// SSO: this session signed in through the organisation's sign-in.
	SSO bool
	// Session is the session's id (the device tag is derived from it).
	Session string
	// NoBetween: they ask from an app that cannot read Encrypted chats
	// between servers (farkeys.go), so those are left out.
	NoBetween bool
}

// Refusals. Messages are for people; codes for the client.
var (
	ErrNoKeys     = fault.New(404, "talk_no_keys", "Talk is not set up for you yet")
	ErrHasKeys    = fault.Conflict("talk_has_keys", "Talk is already set up")
	ErrBadKeys    = fault.Invalid("talk_bad_keys", "The keys are not valid")
	ErrNoRoom     = fault.New(404, "talk_no_room", "That chat is not there")
	ErrBadMessage = fault.Invalid("talk_bad_message", "The message is not valid")
	// ErrHeld: a person under a legal hold (O7) deletes no message;
	// their sealed messages stay as they are.
	ErrHeld = fault.New(403, "legal_hold", "Your organisation keeps your messages: they cannot be deleted")
	// ErrNotYours: an edit or a deletion names a message someone else
	// wrote, or none.
	ErrNotYours     = fault.New(403, "talk_not_yours", "Only your own messages can be changed")
	ErrStale        = fault.Conflict("talk_stale_keys", "The chat's keys changed; send again")
	ErrNoSealedCopy = fault.New(409, "talk_no_sealed_copy", "Open your messages with your passkey")
	ErrNeedsTwo     = fault.New(403, "talk_needs_two_factor", "This sign-in did not use two-factor. Sign in again with two-factor")
	ErrNotAllowed   = fault.New(403, "talk_not_allowed", "Only the chat's owner can do that")
	// ErrNotForGuests: a guest's account changes no group's name,
	// description or picture.
	ErrNotForGuests = fault.New(403, "talk_not_for_guests", "A guest cannot change that")
	ErrBadMembers   = fault.Invalid("talk_bad_members", "Choose people to chat with")
	ErrNotHidable   = fault.Invalid("talk_not_hidable", "Only a direct chat or Note to self can be hidden; leave a group instead")
	ErrBadName      = fault.Invalid("talk_bad_name", "Name the chat (at most 200 characters)")
	ErrCopilotOff   = fault.New(403, "talk_copilot_off", "Copilot is off in this chat")
	// ErrNoThread: the message named as a thread's root is not a written
	// message of the chat.
	ErrNoThread = fault.New(404, "talk_no_thread", "That thread is not there")
	// ErrBadTime: a message to send later needs a time within a year.
	ErrBadTime = fault.Invalid("talk_bad_time", "Choose a time within a year")
	// ErrNoScheduled: not one of the person's messages to send later.
	ErrNoScheduled = fault.New(404, "talk_no_scheduled", "That message is not there")
	// ErrNoMessage: no written message of the chat has that number (or it
	// was deleted).
	ErrNoMessage = fault.New(404, "talk_no_message", "That message is not there")
)

// event is the data of a "talk" event; T says which kind.
type event struct {
	T string `json:"t"`
	// Room the event is about.
	Room int64 `json:"room"`
	// Message: a new message (t "message").
	Message *Message `json:"message,omitempty"`
	// User and Seq: a read point moved (t "read") or who is typing (t
	// "typing").
	User int64 `json:"user,omitempty"`
	Seq  int64 `json:"seq,omitempty"`
	// N counts written messages outside threads through this message or
	// read point. A duplicate delivery has the same cumulative number.
	N int64 `json:"n,omitempty"`
	// Later: a message sent at its time (scheduled.go), so its sender has
	// not read what came before it.
	Later bool `json:"later,omitempty"`
	// Signer: the sender's signing key, with a new message, so a device
	// meeting them for the first time opens it with no fetch.
	Signer *Signer `json:"signer,omitempty"`
	// Presence: someone's presence changed (t "presence").
	Presence *PresenceState `json:"presence,omitempty"`
	// Call: a call's state changed (t "call"); Ring: it just started;
	// Rekey: someone was taken out, and a member in it seals a new key;
	// Declined: who said no (in a direct chat, the call is over).
	Call     *Call `json:"call,omitempty"`
	Ring     bool  `json:"ring,omitempty"`
	Rekey    bool  `json:"rekey,omitempty"`
	Declined int64 `json:"declined,omitempty"`
	// Replies and Following: with a reply in a thread, the thread's
	// replies now and who is in it (threads.go). With a reply's deletion,
	// Root names its thread and Replies is the count without it (absent:
	// none left).
	Replies   int64   `json:"replies,omitempty"`
	Following []int64 `json:"following,omitempty"`
	// Root: a thread's root (t "thread_read": the person read it; or a
	// deleted reply's, above).
	Root int64 `json:"root,omitempty"`
	// Seqs: messages the person removed for themselves (t "removed",
	// remove.go; to their own devices alone). N is then how many of the
	// room they have removed in all; for replies, Root names the thread
	// and Replies is the count left to them (absent: none).
	Seqs []int64 `json:"seqs,omitempty"`
	// Bot: with "typing", the one writing is the server's ("copilot")
	// rather than a person (standard.go).
	Bot string `json:"bot,omitempty"`
}

// publish sends one Talk event to people, logging a failure: the stream
// is a hint and every client catches up from the API, so a lost event
// costs a moment, never a message.
func (s *Service) publish(ctx context.Context, users []int64, ev event) {
	if len(users) == 0 {
		return
	}
	if err := s.d.Hub.Publish(ctx, users, nil, events.Talk, ev); err != nil {
		s.d.Log.Warn("talk: event not published", "t", ev.T, "err", err)
	}
}
