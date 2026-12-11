package push

// A Talk chat's new messages in a browser (Maintainer, 2026-12-11: ordinary
// messages too, "one per chat"): one notification per chat, its tag the
// chat's, so a burst of messages is one notification brought up to date
// ("3 new messages"), never a pile. Talk tells who is to hear of a
// message (its members but the sender and those who muted the chat:
// internal/talk messages.go); a person's messages in one chat are folded
// for chatDelay and sent once. The worker (web/public/sw.js) shows it
// unless that chat is on screen in a Hearth tab in front. Talk's messages
// are sealed end to end: the notification names the chat and who wrote,
// never what.

import (
	"strconv"
	"time"
)

// ChatMessage is a new message in a chat as Talk gives it.
type ChatMessage struct {
	Room int64
	// Name is a group chat's name; empty for a direct chat, which is
	// named after whoever wrote.
	Name string
	// From is who wrote (their display name), or empty (a bot, a guest).
	From string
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

// ChatMessages queues a chat's new message for people's browsers, folded
// with the others of a moment in the same chat; it never waits.
func (s *Service) ChatMessages(users []int64, m ChatMessage) {
	if s.d.Web == nil {
		return
	}
	s.chatMu.Lock()
	defer s.chatMu.Unlock()
	for _, u := range users {
		k := chatKey{u, m.Room}
		if b := s.chatDue[k]; b != nil {
			b.last, b.count = m, b.count+1
			continue
		}
		s.chatDue[k] = &chatBurst{last: m, count: 1}
		time.AfterFunc(s.chatDelay, func() {
			s.chatMu.Lock()
			b := s.chatDue[k]
			delete(s.chatDue, k)
			s.chatMu.Unlock()
			s.enqueue(job{userID: k.user, web: []WebMessage{chatMessage(b.last, b.count)}, webOpts: webSend{ttl: ttlNews, urgency: "normal"}}, "talk")
		})
	}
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
