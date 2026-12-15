// Package events is the live event stream: something happens on any
// instance (a notification, a session ended), and every open tab of the
// people it concerns hears of it at once, without polling.
//
// Each browser tab holds one server-sent events stream (internal/httpapi)
// to whichever instance it reached. Events go through one Valkey pub/sub
// channel, so an event published on one instance reaches tabs connected to
// any other. Each instance subscribes once and hands each event to the
// local tabs it targets. One channel for everyone is simple and right while
// people are few; per-person channels are the step up when it is not.
package events

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/kv"
)

// channel carries every event.
const channel = kv.Prefix + "events"

// Event types the web app knows.
const (
	// Notification: a new notification; Data is the notification.
	Notification = "notification"
	// Notifications: the person's notifications changed somewhere (read,
	// dismissed or cleared in another tab or app); data is
	// notifications.Change, and the bell applies it to its list.
	Notifications = "notifications"
	// SessionEnded: this tab's session was ended (signed out elsewhere,
	// revoked, the account disabled); the tab goes back to sign-in.
	SessionEnded = "session_ended"
	// Files: something changed in files one can see; the tab reloads the
	// folder it shows (data: files.FileEvent).
	Files = "files"
	// Photos: what one's Photos timeline shows changed (an upload indexed,
	// a date read); the timeline fetches its spine again.
	Photos = "photos"
	// Talk: something in Talk changed for this person (data: {"t": kind,
	// "room": id, ...}; internal/talk). A new message carries its sealed
	// bytes, so the tab fetches nothing to show it.
	Talk = "talk"
	// Ping keeps the stream open through proxies and tells the tab it is
	// alive.
	Ping = "ping"
	// Scanner: admins only; the virus scanner stopped or started answering
	// (data: {"down": bool}); the web app shows a banner while it is down.
	Scanner = "scanner"
)

// Event is one thing that happened, as a tab receives it.
type Event struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data,omitempty"`
}

// envelope is an event on the wire, with whom it is for.
type envelope struct {
	Users    []int64  `json:"u"`
	Sessions []string `json:"s,omitempty"`
	Event
}

// Hub fans events out to this instance's streams.
type Hub struct {
	kv  valkey.Client
	log *slog.Logger

	mu   sync.Mutex
	subs map[int64]map[*Sub]struct{}
	// closed: the instance is shutting down; no new streams, open ones end.
	closed bool
	// resync: the mark this instance publishes after its subscription was
	// lost, until it hears it back (empty when none is due; see Run).
	resync string
}

// resyncType marks the message an instance sends itself to learn that its
// subscription is back (Run); it reaches no tab.
const resyncType = "_resync"

// Sub is one tab's stream.
type Sub struct {
	userID    int64
	sessionID string
	// C delivers the events; it is closed when the subscriber falls too
	// far behind (the tab reconnects and reloads what it shows).
	C    chan Event
	once sync.Once
}

// NewHub makes a Hub; Run must be started for it to receive anything.
func NewHub(c valkey.Client, log *slog.Logger) *Hub {
	return &Hub{kv: c, log: log, subs: map[int64]map[*Sub]struct{}{}}
}

// Publish sends an event to every tab of the given people. With sessions
// set, only tabs of those sessions get it.
func (h *Hub) Publish(ctx context.Context, users []int64, sessions []string, typ string, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	msg, err := json.Marshal(envelope{Users: users, Sessions: sessions, Event: Event{Type: typ, Data: raw}})
	if err != nil {
		return err
	}
	return h.kv.Do(ctx, h.kv.B().Publish().Channel(channel).Message(string(msg)).Build()).Error()
}

// Run subscribes and delivers until ctx ends, reconnecting after a lost
// connection.
//
// Events published while the subscription is down are gone, and a stream
// that stayed open hears no hello, so its tab or app would never read
// again what it shows. So once the subscription is back, every stream open
// on this instance is ended, as Shutdown ends them (but new ones are
// taken): each client reconnects, gets its hello and reads again. "Back"
// is known by hearing this instance's own mark on the channel (resyncUntilHeard);
// ending the streams earlier would let them reconnect into the same gap.
func (h *Hub) Run(ctx context.Context) {
	for ctx.Err() == nil {
		err := h.kv.Receive(ctx, h.kv.B().Subscribe().Channel(channel).Build(), func(m valkey.PubSubMessage) {
			h.deliver(m.Message)
		})
		if ctx.Err() != nil {
			return
		}
		h.log.Warn("event stream subscription lost; retrying", "err", err)
		go h.resyncUntilHeard(ctx, h.newResync())
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
}

// newResync makes the mark for this loss; an older one still being sent
// gives up for it.
func (h *Hub) newResync() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	mark := hex.EncodeToString(b)
	h.mu.Lock()
	h.resync = mark
	h.mu.Unlock()
	return mark
}

// resyncUntilHeard publishes mark on the channel every resyncEvery until
// deliver has heard it (the subscription is back and has ended the open
// streams), a newer loss replaced it, or ctx ends.
func (h *Hub) resyncUntilHeard(ctx context.Context, mark string) {
	t := time.NewTicker(resyncEvery)
	defer t.Stop()
	for {
		h.mu.Lock()
		due := h.resync == mark
		h.mu.Unlock()
		if !due {
			return
		}
		_ = h.Publish(ctx, nil, nil, resyncType, mark)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// resyncEvery is how often the mark is sent while the subscription is not
// back yet.
var resyncEvery = 200 * time.Millisecond

// Subscribers counts the instances subscribed to the stream (readiness
// check, tests).
func (h *Hub) Subscribers(ctx context.Context) (int64, error) {
	// PUBSUB NUMSUB answers [channel, count].
	arr, err := h.kv.Do(ctx, h.kv.B().PubsubNumsub().Channel(channel).Build()).ToArray()
	if err != nil || len(arr) != 2 {
		return 0, err
	}
	return arr[1].AsInt64()
}

func (h *Hub) deliver(raw string) {
	var env envelope
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		h.log.Error("bad event on the stream", "err", err)
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if env.Type == resyncType {
		var mark string
		if json.Unmarshal(env.Data, &mark) == nil && mark != "" && mark == h.resync {
			// The subscription is back: every stream open here may have
			// missed events while it was down, so each is ended and its
			// client reconnects and reads again.
			h.resync = ""
			for _, set := range h.subs {
				for s := range set {
					h.removeLocked(s)
				}
			}
		}
		return
	}
	for _, uid := range env.Users {
		for s := range h.subs[uid] {
			if len(env.Sessions) > 0 && !contains(env.Sessions, s.sessionID) {
				continue
			}
			select {
			case s.C <- env.Event:
			default:
				// Too far behind: drop it rather than hold everyone up.
				h.removeLocked(s)
			}
		}
	}
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// Subscribe opens a stream for one tab. Close it with Unsubscribe.
func (h *Hub) Subscribe(userID int64, sessionID string) *Sub {
	s := &Sub{userID: userID, sessionID: sessionID, C: make(chan Event, 32)}
	h.mu.Lock()
	if h.closed {
		// Draining: the stream ends at once and the browser reconnects to
		// another instance.
		h.mu.Unlock()
		s.once.Do(func() { close(s.C) })
		return s
	}
	if h.subs[userID] == nil {
		h.subs[userID] = map[*Sub]struct{}{}
	}
	h.subs[userID][s] = struct{}{}
	h.mu.Unlock()
	streams.Inc()
	return s
}

// Shutdown ends every open stream on this instance and refuses new ones,
// so a draining instance (SIGTERM in Kubernetes, a deploy) lets its tabs
// go: their browsers reconnect, through the load balancer, to an instance
// that stays. Events published meanwhile reach them there.
func (h *Hub) Shutdown() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for _, set := range h.subs {
		for s := range set {
			h.removeLocked(s)
		}
	}
}

// Unsubscribe closes a tab's stream.
func (h *Hub) Unsubscribe(s *Sub) {
	h.mu.Lock()
	h.removeLocked(s)
	h.mu.Unlock()
}

func (h *Hub) removeLocked(s *Sub) {
	s.once.Do(func() {
		delete(h.subs[s.userID], s)
		if len(h.subs[s.userID]) == 0 {
			delete(h.subs, s.userID)
		}
		close(s.C)
		streams.Dec()
	})
}
