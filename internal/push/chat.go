package push

// A Talk chat's new messages (Maintainer, 2026-12-11: ordinary messages too,
// "one per chat"), in a browser and on Hearth Talk's phones (2026-12-16:
// "a chat app without them doesn't work"): one notification per chat, so
// a burst of messages is one notification brought up to date ("3 new
// messages"), never a pile. Talk tells who is to hear of a message (its
// members but the sender, on every device of theirs, and those who
// muted the chat: internal/talk messages.go); a person's messages in one
// chat are folded for chatDelay and sent once. Talk's messages are sealed
// end to end: a notification names the chat and who wrote, never what.
//
// Browsers: Web Push (web/public/sw.js shows it unless that chat is on
// screen in a Hearth tab in front).
//
// Phones: Hearth Talk itself, never the Hearth app. An iPhone gets an APNs
// alert on Talk's own topic (its chat token; the phone's Focus and do not
// disturb decide whether it sounds, as for any message) with the chat as
// its thread and collapse id; Android gets an FCM data message on Talk's
// one token, and the app shows the notification itself (it leaves out a
// chat on screen). When the person reads the chat on any device
// (ChatRead), the chats pushed to their phones since are cleared there: a
// background push on iOS, a data message on Android.

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db/store"
)

// ChatMessage is a new message in a chat as Talk gives it.
type ChatMessage struct {
	Room int64
	// Seq is its place in the chat, which a reading is measured against.
	Seq int64 `json:"-"`
	// Name is a group chat's name; empty for a direct chat, which is
	// named after whoever wrote.
	Name string
	// From is who wrote (their display name), or empty (a bot, a guest).
	From string
	// Between: an Encrypted chat between servers, which only phones whose
	// app says it can read them are told of.
	Between bool `json:",omitempty"`
}

// chatDelay is how long a chat's notification waits for more messages to
// fold in: a burst is one notification, the first still within a moment.
const chatDelay = time.Second

type chatKey struct{ user, room int64 }

// chatBurst is a person's messages in one chat waiting to be sent: the
// latest, and how many.
type chatBurst struct {
	last  ChatMessage
	count int
}

// ChatMessages queues a chat's new message for people's browsers and Talk
// phones, folded with the others of a moment in the same chat; it never
// waits.
func (s *Service) ChatMessages(users []int64, m ChatMessage) {
	s.chatMu.Lock()
	defer s.chatMu.Unlock()
	for _, u := range users {
		k := chatKey{u, m.Room}
		if b := s.chatDue[k]; b != nil {
			b.last, b.count = m, b.count+1
			continue
		}
		b := &chatBurst{last: m, count: 1}
		s.chatDue[k] = b
		time.AfterFunc(s.chatDelay, func() {
			s.chatMu.Lock()
			if s.chatDue[k] != b {
				// Read while it waited (ChatRead).
				s.chatMu.Unlock()
				return
			}
			delete(s.chatDue, k)
			s.chatShown[k] = true
			s.chatMu.Unlock()
			w := chatMessage(b.last, b.count)
			if s.d.Web != nil {
				s.enqueue(job{userID: k.user, web: []WebMessage{w}, webOpts: webSend{ttl: ttlNews, urgency: "normal"}}, "talk")
			}
			s.enqueue(job{userID: k.user, chat: &ChatPush{Room: k.room, Title: w.Title, Body: w.Body, Between: b.last.Between}}, "talk")
		})
	}
}

// ChatRead says a person read a chat up to seq (on any device): a
// notification still waiting to be sent of nothing newer is not sent, and if
// their Talk phones were told of its new messages since, those
// notifications are taken away. It never waits.
func (s *Service) ChatRead(userID, room, seq int64) {
	k := chatKey{userID, room}
	s.chatMu.Lock()
	if b := s.chatDue[k]; b != nil && b.last.Seq <= seq {
		delete(s.chatDue, k)
	}
	shown := s.chatShown[k]
	delete(s.chatShown, k)
	s.chatMu.Unlock()
	if shown {
		s.enqueue(job{userID: userID, chat: &ChatPush{Room: room, Read: true}}, "talk")
	}
}

// ChatPush is what a Talk phone is told of a chat: its new messages (the
// notification's title and text), or that it was read (Read: take its
// notifications away).
type ChatPush struct {
	Room  int64
	Title string
	Body  string
	Read  bool
	// Between as in ChatMessage.
	Between bool
	// Unread is the number for Talk's icon (SendChat reads it as it sends);
	// nil leaves the icon as it is.
	Unread *int64
	// Account as in Message.
	Account int64
}

// SendChat delivers a chat push to a person's Talk phones now: iPhones by
// their chat tokens, Android phones by Talk's token (a voip one).
func (s *Service) SendChat(ctx context.Context, userID int64, c ChatPush) (Report, error) {
	c.Account = userID
	// Talk counts for its icon only while it runs: closed, the number
	// comes with the push, up and down. It is of the chats the app shows.
	unread := map[bool]*int64{}
	forApp := func(d device) (ChatPush, error) {
		if c.Between && !d.talkServers {
			return c, errLeftOut
		}
		n, ok := unread[d.talkServers]
		if !ok {
			if got, err := store.New(s.d.Pool).TalkUnreadTotal(ctx, store.TalkUnreadTotalParams{UserID: userID, Between: d.talkServers}); err == nil {
				n = &got
			}
			unread[d.talkServers] = n
		}
		c := c
		c.Unread = n
		return c, nil
	}
	r, err := s.send(ctx, userID, KindChat, PlatformIOS, func(d device) error {
		c, err := forApp(d)
		if err != nil {
			return err
		}
		return s.d.APNs.SendChat(ctx, d.env, d.token, c)
	})
	if err != nil {
		return r, err
	}
	ra, err := s.send(ctx, userID, KindVoIP, PlatformAndroid, func(d device) error {
		c, err := forApp(d)
		if err != nil {
			return err
		}
		return s.d.FCM.SendChat(ctx, d.token, c)
	})
	r.Android = ra.Android
	return r, err
}

// chatThread is a chat's thread and collapse id on an iPhone, and its
// notification's tag on Android: one notification per chat.
func chatThread(room int64) string { return "talk-" + strconv.FormatInt(room, 10) }

// talkTopic is Hearth Talk's own APNs topic, its bundle ID: Apple names a
// VoIP topic after the app's bundle ID with ".voip" (PushKit), so Talk's
// is its VoIP topic without that ending.
func (a *APNs) talkTopic() string { return strings.TrimSuffix(a.voipTopic, ".voip") }

// SendChat delivers a chat push to one iPhone's Talk: new messages as an
// alert on Talk's topic (the chat its thread, so iOS groups them, and its
// collapse id, so a newer one replaces one not yet delivered), with the
// room for the tap; a read chat as a push that shows nothing and wakes
// Talk to take the chat's notifications away. Both set the number on
// Talk's icon.
func (a *APNs) SendChat(ctx context.Context, env, device string, c ChatPush) error {
	if a.voipTopic == "" {
		return errNoVoIP
	}
	host, ok := a.hosts[env]
	if !ok {
		return fmt.Errorf("apns: unknown environment %q", env)
	}
	thread := chatThread(c.Room)
	if c.Read {
		aps, pushType := map[string]any{"content-available": 1}, "background"
		if c.Unread != nil {
			// Apple takes a badge in an alert push only (as SendBadge).
			aps["badge"], pushType = *c.Unread, "alert"
		}
		body, err := json.Marshal(map[string]any{"aps": aps, "room": c.Room, "read": true, "account": c.Account})
		if err != nil {
			return err
		}
		return a.post(ctx, host, device, apnsHeaders{topic: a.talkTopic(), pushType: pushType, priority: "5"}, body)
	}
	var p struct {
		APS struct {
			Alert struct {
				Title string `json:"title"`
				Body  string `json:"body"`
			} `json:"alert"`
			Badge    *int64 `json:"badge,omitempty"`
			Sound    string `json:"sound"`
			ThreadID string `json:"thread-id"`
		} `json:"aps"`
		Room    int64 `json:"room"`
		Account int64 `json:"account"`
	}
	p.APS.Alert.Title, p.APS.Alert.Body = c.Title, c.Body
	p.APS.Badge = c.Unread
	p.APS.Sound, p.APS.ThreadID, p.Room, p.Account = "default", thread, c.Room, c.Account
	body, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return a.post(ctx, host, device, apnsHeaders{topic: a.talkTopic(), pushType: "alert", priority: "10", collapseID: thread}, body)
}

// chatTTL: a chat's notification is worth a day; its reading an hour (a
// phone offline longer clears it when Talk opens the chat).
const (
	chatTTL     = "86400s"
	chatReadTTL = "3600s"
)

// SendChat delivers a chat push to one Android phone's Talk as a data
// message (Talk shows the notification, one per chat, and leaves out a
// chat on its screen): new messages at high priority, as a message a
// person sees; a read chat at normal priority. Messages of one chat share
// a collapse key, so a phone offline gets the latest alone.
func (f *FCM) SendChat(ctx context.Context, device string, c ChatPush) error {
	var msg struct {
		Message struct {
			Token   string            `json:"token"`
			Data    map[string]string `json:"data"`
			Android struct {
				Priority    string `json:"priority"`
				TTL         string `json:"ttl"`
				CollapseKey string `json:"collapse_key"`
			} `json:"android"`
		} `json:"message"`
	}
	msg.Message.Token = device
	room := strconv.FormatInt(c.Room, 10)
	if c.Read {
		msg.Message.Data = map[string]string{"kind": "chat-read", "room": room}
		msg.Message.Android.Priority, msg.Message.Android.TTL = "normal", chatReadTTL
	} else {
		msg.Message.Data = map[string]string{"kind": "chat", "room": room, "title": c.Title, "body": c.Body}
		msg.Message.Android.Priority, msg.Message.Android.TTL = "high", chatTTL
	}
	msg.Message.Data["account"] = strconv.FormatInt(c.Account, 10)
	msg.Message.Android.CollapseKey = chatThread(c.Room)
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	return f.post(ctx, body)
}

// chatMessage is a chat's notification: the chat's name (or, for a
// direct chat, who wrote) over what came.
func chatMessage(m ChatMessage, count int) WebMessage {
	title, body := m.Name, "New message"
	if title == "" {
		title = m.From
	} else if m.From != "" {
		body = "New message from " + m.From
	}
	if title == "" {
		title = "Talk"
	}
	if count > 1 {
		body = strconv.Itoa(count) + " new messages"
	}
	room := strconv.FormatInt(m.Room, 10)
	return WebMessage{Kind: "talk", Title: title, Body: body, Tag: "hearth-talk:" + room, URL: "/talk/r/" + room, Room: m.Room}
}
