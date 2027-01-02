package talkbots

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/jobs"
	"hearth/internal/talk"
)

// Outgoing bots. Each member's written message in a room with outgoing
// bots in it is a job per bot (DeliverKind), queued on the send's
// request without a statement when the room has none (the delivery
// table, talkbots.go). The job reads the message, sends it to the bot's
// address as JSON, signed, and posts the bot's answer into the room:
//
//	POST <the bot's address>
//	Content-Type: application/json
//	X-Hearth-Timestamp: 1764842400
//	X-Hearth-Signature: sha256=<hex HMAC-SHA256(secret, timestamp + "." + body)>
//
//	{"bot":7,"room":12,"seq":345,"thread":0,
//	 "sender":{"id":3,"name":"Ada Lovelace"},
//	 "text":"Deploy please","at":"2026-12-04T10:00:00Z"}
//
// A 200 answer of {"text": "..."} is posted into the room (in the
// thread the message was in) as the bot; any other 2xx posts nothing. A
// 5xx, a timeout or an address that could not be reached is tried again
// (DeliverAttempts in all); a 4xx, a redirect or an address refused is
// not. A delivery that failed for good is in the audit log.

// DeliverKind is the job sending one message to one outgoing bot.
const DeliverKind = "talk.bot_deliver"

// Delivery bounds: the whole exchange, the answer read, the tries.
const (
	DeliverTimeout  = 10 * time.Second
	maxAnswer       = 64 << 10
	DeliverAttempts = 3
)

// delivery is one job: a message to a bot.
type delivery struct {
	Bot    int64 `json:"bot"`
	Room   int64 `json:"room"`
	Seq    int64 `json:"seq"`
	Sender int64 `json:"sender"`
	Ref    int64 `json:"ref,omitempty"`
}

// Outgoing is the JSON a bot is sent.
type Outgoing struct {
	Bot    int64     `json:"bot"`
	Room   int64     `json:"room"`
	Seq    int64     `json:"seq"`
	Thread int64     `json:"thread"`
	Sender Sender    `json:"sender"`
	Text   string    `json:"text"`
	At     time.Time `json:"at"`
}

// Sender is who wrote the message a bot is sent.
type Sender struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// Sign is a delivery's X-Hearth-Signature: "sha256=" and the hex
// HMAC-SHA256, keyed with the bot's secret, of the timestamp (the
// X-Hearth-Timestamp header, Unix seconds), a dot and the body as sent.
// The bot checks it the same way and refuses an old timestamp, so a
// delivery seen once cannot be sent again later.
func Sign(secret []byte, timestamp string, body []byte) string {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(timestamp))
	m.Write([]byte{'.'})
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

// MemberWrote queues a delivery to each outgoing bot in the room
// (talk.Watcher). Nothing is read or written when the room has none.
func (s *Service) MemberWrote(ctx context.Context, w talk.Written) {
	for _, bot := range s.botsIn(ctx, w.Room) {
		key := strconv.FormatInt(bot, 10) + ":" + strconv.FormatInt(w.Room, 10) + ":" + strconv.FormatInt(w.Seq, 10)
		if _, err := s.d.Jobs.Enqueue(ctx, DeliverKind, key, delivery{Bot: bot, Room: w.Room, Seq: w.Seq, Sender: w.Sender, Ref: w.Ref}, time.Now()); err != nil {
			s.d.Log.WarnContext(ctx, "talkbots: delivery not queued", "bot", bot, "room", w.Room, "err", err)
		}
	}
}

// errDelivery is a delivery's failure in words the audit log and the
// job's record may keep: never the address (it may carry a secret of the
// bot's own) or the message.
type errDelivery struct{ why string }

func (e errDelivery) Error() string { return "the bot " + e.why }

// DeliverJob sends one message to one bot and posts its answer (the
// job's handler).
func (s *Service) DeliverJob(ctx context.Context, raw json.RawMessage) error {
	var d delivery
	if err := json.Unmarshal(raw, &d); err != nil {
		return jobs.Permanent(err)
	}
	b, err := store.New(s.d.Pool).TalkBotDelivery(ctx, store.TalkBotDeliveryParams{ID: d.Bot, RoomID: d.Room})
	if db.NotFound(err) {
		// Turned off, deleted or taken out of the room since.
		return nil
	}
	if err != nil {
		return err
	}
	msg, err := s.d.Talk.MessageText(ctx, d.Room, d.Seq)
	if err != nil {
		if _, ok := fault.As(err); ok {
			// The room is gone or no longer has the message.
			return nil
		}
		return err
	}
	secret, err := s.d.Box.Open(b.SecretSealed, secretContext(b.ID))
	if err != nil {
		return jobs.Permanent(errDelivery{"secret does not open"})
	}
	body, err := json.Marshal(Outgoing{Bot: b.ID, Room: d.Room, Seq: d.Seq, Thread: d.Ref, Sender: Sender{ID: d.Sender, Name: msg.From}, Text: msg.Text, At: msg.At.UTC()})
	if err != nil {
		return jobs.Permanent(err)
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	h := http.Header{"Content-Type": {"application/json"}, "X-Hearth-Timestamp": {ts}, "X-Hearth-Signature": {Sign(secret, ts, body)}}
	f := s.d.Fetch
	if b.AllowPrivate {
		f = s.d.Private
	}
	cctx, cancel := context.WithTimeout(ctx, DeliverTimeout)
	defer cancel()
	status, answer, err := f.Post(cctx, *b.Url, h, body, maxAnswer)
	switch {
	case err != nil:
		if f, ok := fault.As(err); ok && (f.Code == "link_private" || f.Code == "link_address" || f.Code == "link_scheme" || f.Code == "link_credentials" || f.Code == "link_too_long") {
			return jobs.Permanent(errDelivery{"could not be sent to: " + f.Code})
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errDelivery{"did not answer: " + reason(err)}
	case status >= 500:
		return errDelivery{"answered " + strconv.Itoa(status)}
	case status != http.StatusOK && (status < 200 || status > 299):
		return jobs.Permanent(errDelivery{"answered " + strconv.Itoa(status)})
	case status != http.StatusOK:
		return nil
	}
	var a struct {
		Text string `json:"text"`
	}
	if len(strings.TrimSpace(string(answer))) == 0 || json.Unmarshal(answer, &a) != nil {
		return nil
	}
	text := strings.TrimSpace(a.Text)
	if text == "" {
		return nil
	}
	if utf8.RuneCountInString(text) > MaxText {
		text = string([]rune(text)[:MaxText])
	}
	if err := s.allow(ctx, b.ID, b.Name, b.PerMinute); err != nil {
		return nil
	}
	if _, err := s.d.Talk.Post(ctx, d.Room, talk.Poster{Bot: "bot", Name: b.Name}, talk.KindMessage, d.Ref, map[string]any{"text": text}); err != nil {
		if _, ok := fault.As(err); ok {
			return jobs.Permanent(errDelivery{"answer was not posted: " + reason(err)})
		}
		return err
	}
	return nil
}

// DeliverFailed records a delivery that failed for good (the job kind's
// OnFail): the bot, the room and why, never the address or the message.
func (s *Service) DeliverFailed(ctx context.Context, raw json.RawMessage, err error) {
	var d delivery
	_ = json.Unmarshal(raw, &d)
	why := "error"
	var e errDelivery
	if errors.As(err, &e) {
		why = e.why
	}
	name := ""
	if b, gerr := store.New(s.d.Pool).TalkBot(ctx, d.Bot); gerr == nil {
		name = b.Name
	}
	s.record(ctx, audit.Actor{}, audit.TalkBotPostFail, d.Bot, name, map[string]any{"room": d.Room, "seq": d.Seq, "reason": why})
}
