package push

// Browsers: every notification a browser shows for Hearth comes this one
// way (Maintainer, 2026-12-11: "use like another app notifs, let it not be
// fragmented, always use best web standards"). A browser subscribes with
// the Push API (web/src/shell/webPush.ts), the subscription is kept here
// bound to its session, and the bell's notifications, new mail and Talk's
// calls are sent to it by Web Push (webpush.go). The browser wakes
// Hearth's service worker (web/public/sw.js), which shows the message
// with registration.showNotification, as another app's do (the browser's own
// timed notification, then the notification centre), and one place that decides
// whether a tab in front already shows the news, so nothing shows twice.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/notifications"
)

// WebMessage is what the service worker receives (sw.js reads it).
type WebMessage struct {
	// Kind: "bell" (a notification of the bell), "mail", "call" or
	// "talk" (a chat's new messages, chat.go).
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Body  string `json:"body,omitempty"`
	// Tag names what the notification is about: a newer one with the same
	// tag replaces it, and the tabs close it by it (a bell notification
	// read elsewhere).
	Tag string `json:"tag"`
	// URL is the path a press opens.
	URL string `json:"url"`
	// Mail: the account and mailbox it arrived in. The worker asks a
	// Hearth tab in front whether it shows that mailbox (then the list
	// shows the mail, and nothing else does).
	Account int64  `json:"account,omitempty"`
	Mailbox string `json:"mailbox,omitempty"`
	// Call: ring, answered or end (call.go's states).
	State string `json:"state,omitempty"`
	// Talk: the chat a new message is in. The worker leaves it to a
	// Hearth tab in front that shows that chat.
	Room int64 `json:"room,omitempty"`
}

// MailItem is one arrived message as a mail notification needs it (the
// mail watcher's mailapp.NewMail, given by the app's wiring).
type MailItem struct {
	ID      string
	From    string
	Subject string
	Preview string
	Mailbox string
}

// mailOneByOne: up to this many arrive as notifications of their own;
// more are one ("5 new messages"), as a person reads them anyway in Mail.
const mailOneByOne = 3

// How long each kind is worth delivering to a browser that is off: a bell
// notification and mail for a day (the bell and the inbox have them after
// that), a ring only while it rings, a call's end a little longer.
const (
	ttlNews    = 24 * time.Hour
	ttlRing    = 30 * time.Second
	ttlCallEnd = 2 * time.Minute
)

// Mail queues new-mail notifications for a person's browsers; it never
// waits (the mail watcher calls it from its loop).
func (s *Service) Mail(userID, account int64, mails []MailItem) {
	if s.d.Web == nil || len(mails) == 0 {
		return
	}
	s.enqueue(job{userID: userID, web: mailMessages(account, mails), webOpts: webSend{ttl: ttlNews, urgency: "normal"}}, "mail")
}

// mailMessages is one notification per message, or one for them all when
// more than mailOneByOne arrive at once.
func mailMessages(account int64, mails []MailItem) []WebMessage {
	if len(mails) > mailOneByOne {
		senders, seen := "", map[string]bool{}
		for _, m := range mails {
			if m.From == "" || seen[m.From] || len(seen) == 4 {
				continue
			}
			if seen[m.From] = true; senders != "" {
				senders += ", "
			}
			senders += m.From
		}
		return []WebMessage{{Kind: "mail", Title: strconv.Itoa(len(mails)) + " new messages", Body: senders,
			Tag: "hearth-mail:group:" + strconv.FormatInt(account, 10), URL: "/mail", Account: account, Mailbox: mails[0].Mailbox}}
	}
	out := make([]WebMessage, 0, len(mails))
	for _, m := range mails {
		title := m.From
		if title == "" {
			title = "New message"
		}
		subject := m.Subject
		if subject == "" {
			subject = "(no subject)"
		}
		body := clip(subject+"\n"+m.Preview, 240)
		if m.Preview == "" {
			body = clip(subject, 240)
		}
		out = append(out, WebMessage{Kind: "mail", Title: title, Body: body,
			Tag: fmt.Sprintf("hearth-mail:%d:%s", account, m.ID), URL: fmt.Sprintf("/mail?open=%d:%s", account, url.QueryEscape(m.ID)),
			Account: account, Mailbox: m.Mailbox})
	}
	return out
}

// The subjects of the bell notification a ringing call makes (Talk's
// ring, internal/talk calls.go, writes them from these).
const (
	CallFrom      = "Call from "
	VideoCallFrom = "Video call from "
)

// isCall says whether a bell notification is a ringing call's.
func isCall(kind, subject string) bool {
	return kind == notifications.KindTalk && (strings.HasPrefix(subject, CallFrom) || strings.HasPrefix(subject, VideoCallFrom))
}

// bellMessage is a notification of the bell as a browser shows it: the
// instance's name over the subject, as on the phones. A call's bell
// notification takes the call's tag: the browser gets the call's own ring
// too (callMessage), and the two are one notification, not two.
func bellMessage(title string, n notifications.Notification) WebMessage {
	link := n.Link
	if link == "" || link[0] != '/' {
		link = "/"
	}
	tag := BellTag(n.ID)
	if room, ok := strings.CutPrefix(link, "/talk/r/"); ok && isCall(n.Kind, n.Subject) {
		tag = "hearth-call:" + room
	}
	return WebMessage{Kind: "bell", Title: title, Body: n.Subject, Tag: tag, URL: link}
}

// BellTag is the tag of a bell notification's browser notification (the
// tabs close it by this when it is read or removed elsewhere).
func BellTag(id int64) string { return "hearth-n:" + strconv.FormatInt(id, 10) }

// callMessage is a call's state as a browser shows it: a ring shows while
// the call rings; its end turns an unanswered ring into a missed call
// (sw.js), and an answer elsewhere takes the ring away.
func callMessage(c Call) (WebMessage, webSend) {
	m := WebMessage{Kind: "call", Title: c.Caller, Tag: "hearth-call:" + strconv.FormatInt(c.Room, 10),
		URL: "/talk/r/" + strconv.FormatInt(c.Room, 10), State: c.State}
	if m.Title == "" {
		m.Title = "Call"
	}
	o := webSend{ttl: ttlCallEnd, urgency: "high", topic: "call" + strconv.FormatInt(c.Room, 10)}
	if c.State == CallRing {
		m.Body, o.ttl = "Call", ttlRing
		if c.Video {
			m.Body = "Video call"
		}
	}
	return m, o
}

// SendWeb delivers messages to every live browser subscription of a
// person now. Subscriptions whose session ended, or that the push
// service calls gone, are deleted.
func (s *Service) SendWeb(ctx context.Context, userID int64, msgs []WebMessage, o webSend) (Count, error) {
	var c Count
	if s.d.Web == nil || len(msgs) == 0 {
		return c, nil
	}
	q := store.New(s.d.Pool)
	subs, err := q.ListWebPushSubscriptions(ctx, userID)
	if err != nil {
		return c, err
	}
	payloads := make([][]byte, 0, len(msgs))
	for _, m := range msgs {
		b, err := json.Marshal(m)
		if err != nil {
			return c, err
		}
		payloads = append(payloads, b)
	}
	for _, sub := range subs {
		alive, err := s.d.Sessions.Alive(ctx, sub.SessionID)
		if err != nil {
			return c, err
		}
		if !alive {
			if err := q.DeleteWebPushSubscriptionByEndpoint(ctx, sub.Endpoint); err != nil {
				return c, err
			}
			continue
		}
		for _, p := range payloads {
			serr := s.d.Web.Send(ctx, sub.Endpoint, sub.P256dh, sub.Auth, p, o)
			switch {
			case serr == nil:
				c.Sent++
			case errors.Is(serr, ErrUnregistered):
				c.Failed++
				if err := q.DeleteWebPushSubscriptionByEndpoint(ctx, sub.Endpoint); err != nil {
					return c, err
				}
			default:
				c.Failed++
				s.d.Log.Warn("web push not delivered", "user", userID, "err", serr)
			}
			if errors.Is(serr, ErrUnregistered) {
				break
			}
		}
		if c.Sent > 0 {
			_ = q.TouchWebPushSubscription(ctx, sub.ID)
		}
	}
	return c, nil
}

var (
	errWebOff = fault.New(404, "web_push_off", "This server does not send browser notifications")
	errWebSub = fault.New(400, "bad_subscription", "Not a browser push subscription")
)

// WebKey is the VAPID public key browsers subscribe with (errWebOff when
// browser notifications are not set up).
func (s *Service) WebKey() (string, error) {
	if s.d.Web == nil {
		return "", errWebOff
	}
	return s.d.Web.PublicKey(), nil
}

// RegisterWeb keeps a browser's push subscription for a person's browser
// session. The endpoint must be a browser push service's (an address
// anywhere else would have the server post there), and the keys a P-256
// point and a 16-byte secret.
func (s *Service) RegisterWeb(ctx context.Context, userID int64, sessionID, endpoint, p256dh, auth string) error {
	if s.d.Web == nil {
		return errWebOff
	}
	if _, err := s.d.Web.checkEndpoint(endpoint); err != nil {
		return errWebSub
	}
	if k, err := b64(p256dh); err != nil || len(k) != 65 || k[0] != 4 {
		return errWebSub
	}
	if a, err := b64(auth); err != nil || len(a) != 16 {
		return errWebSub
	}
	q := store.New(s.d.Pool)
	if err := s.mayTakeWeb(ctx, q, userID, endpoint); err != nil {
		return err
	}
	return q.UpsertWebPushSubscription(ctx, store.UpsertWebPushSubscriptionParams{UserID: userID, SessionID: sessionID,
		Endpoint: endpoint, P256dh: p256dh, Auth: auth})
}

// mayTakeWeb: a subscription another account registered moves only once
// the session that registered it has ended (a browser signed into another
// account), as a phone's token does (mayTake).
func (s *Service) mayTakeWeb(ctx context.Context, q *store.Queries, userID int64, endpoint string) error {
	rows, err := q.WebPushSubscriptionByEndpoint(ctx, endpoint)
	if err != nil || len(rows) == 0 || rows[0].UserID == userID {
		return err
	}
	alive, err := s.d.Sessions.Alive(ctx, rows[0].SessionID)
	if err != nil {
		return err
	}
	if alive {
		return errTokenTaken
	}
	return nil
}

// UnregisterWeb forgets one of a person's browser subscriptions (the
// browser's switch turned off). Forgetting an unknown one is no error.
func (s *Service) UnregisterWeb(ctx context.Context, userID int64, endpoint string) error {
	_, err := store.New(s.d.Pool).DeleteWebPushSubscription(ctx, store.DeleteWebPushSubscriptionParams{UserID: userID, Endpoint: endpoint})
	return err
}

// clip shortens s to at most n runes.
func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
