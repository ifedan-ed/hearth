package talk

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/plaintext"
	"hearth/internal/publink"
)

// Guests by link (docs/plans/talk-standard.md, "Guests"): a Standard
// group's link opens it to anyone, with no account. The visitor types a
// name and gets a token their browser keeps (only its SHA-256 is stored);
// with it they read the chat, its whole history, and write in it. The
// server writes a guest's messages itself, in the clear, with the guest's
// id negated as the sender and their name in the payload's "from", so
// the name stays on their messages after the guest is gone.
//
// A guest belongs to one room. A new link, or none, shuts every guest of
// the old one out (TalkSetAccess deletes them); so does the room's owner
// removing them, and a month unseen (GuestsGone).
//
// Guests take part in the chat itself, not its threads, reactions or
// calls; they have no event stream and ask for what is new.

// guestMessages is how many messages all of a room's guests together may
// send in a minute: more than a lively chat's guests type, far fewer than
// a script. Counted per room, not per guest: a link makes as many guests
// as its holder asks for, so a count per guest bounds nothing.
const guestMessages = 60

// MaxGuestName bounds a guest's name, in characters.
const MaxGuestName = 100

var (
	ErrNoGuest      = fault.New(401, "talk_no_guest", "Open the chat's link again")
	ErrBadGuestName = fault.Invalid("talk_bad_guest_name", "Type a name (at most 100 characters)")
	ErrGuestBusy    = fault.New(429, "talk_guest_busy", "Too many at once; try again in a few minutes")
)

// guestAllow is the one control on a chat's link (as every public page's,
// internal/publink): at most publink.Limit guests joining by one link in
// its window, and guestMessages messages a minute from a room's guests
// together (key "send:<room>").
func (s *Service) guestAllow(ctx context.Context, key string) error {
	l := publink.NewLimiter(s.d.KV, "talkguest")
	if strings.HasPrefix(key, "send:") {
		l = publink.NewLimiterOf(s.d.KV, "talkguest", guestMessages, time.Minute)
	}
	ok, err := l.Allow(ctx, key)
	if err != nil {
		s.d.Log.WarnContext(ctx, "talk: guest limit not counted", "err", err)
	}
	if !ok {
		return ErrGuestBusy
	}
	return nil
}

// Guest is a guest of a room, as its details show them.
type Guest struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// GuestSession is a guest's way in: the token to send with each request
// (header X-Talk-Guest) and who they are.
type GuestSession struct {
	Token string    `json:"token"`
	Guest Guest     `json:"guest"`
	Room  GuestRoom `json:"room"`
}

// GuestRoom is what a guest sees of the room: its name and description,
// and the names of everyone who writes in it, members and guests, by
// sender id (guests' negated), so the page names each message.
type GuestRoom struct {
	ID          int64            `json:"id"`
	Name        string           `json:"name"`
	Description string           `json:"description"`
	People      map[int64]string `json:"people"`
}

// GuestOf is a guest who sent their token, with the room they are in.
type GuestOf struct {
	Guest
	Room int64
}

func guestHash(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// LinkRoom is the Standard group a link opens to guests, and what the
// link's page shows before a name is typed. ErrNotJoinable otherwise,
// the same answer as a link that is not there.
func (s *Service) LinkRoom(ctx context.Context, link string) (OpenRoom, error) {
	q := store.New(s.d.Pool)
	id, err := q.TalkRoomByLink(ctx, &link)
	if db.NotFound(err) {
		return OpenRoom{}, ErrNotJoinable
	}
	if err != nil {
		return OpenRoom{}, err
	}
	r, err := q.TalkRoom(ctx, id)
	if err != nil {
		return OpenRoom{}, orNoRoomIfMissing(err)
	}
	if !r.Standard || r.Kind != "group" {
		return OpenRoom{}, ErrNotJoinable
	}
	return OpenRoom{ID: r.ID, Name: r.Name, Description: r.Description, Members: r.Members, Picture: pictureStamp(r.PictureAt)}, nil
}

// GuestJoin lets a visitor with a Standard group's link in under the
// name they typed, and gives them their token.
// user is the account signed in to in their browser, 0 for none: banned
// from the group (bans.go), it does not come in this way either.
func (s *Service) GuestJoin(ctx context.Context, link, name string, user int64) (GuestSession, error) {
	name = strings.Join(strings.Fields(plaintext.Typed(name)), " ")
	if name == "" || utf8.RuneCountInString(name) > MaxGuestName {
		return GuestSession{}, ErrBadGuestName
	}
	room, err := s.LinkRoom(ctx, link)
	if err != nil {
		return GuestSession{}, err
	}
	if user > 0 {
		if err := noneBanned(ctx, store.New(s.d.Pool), room.ID, []int64{user}, ErrBanned); err != nil {
			return GuestSession{}, err
		}
	}
	if err := s.guestAllow(ctx, "join:"+strconv.FormatInt(room.ID, 10)); err != nil {
		return GuestSession{}, err
	}
	raw := make([]byte, 32)
	_, _ = rand.Read(raw)
	token := base64.RawURLEncoding.EncodeToString(raw)
	row, err := store.New(s.d.Pool).TalkGuestAdd(ctx, store.TalkGuestAddParams{RoomID: room.ID, Name: name, TokenHash: guestHash(token), Link: link})
	if err != nil {
		return GuestSession{}, err
	}
	if err := s.tellMembers(ctx, room.ID); err != nil {
		return GuestSession{}, err
	}
	g := GuestOf{Guest: Guest{ID: row.ID, Name: name}, Room: room.ID}
	view, err := s.GuestView(ctx, g)
	return GuestSession{Token: token, Guest: g.Guest, Room: view}, err
}

// GuestByToken is the guest a token belongs to, while their room is
// still Standard and its link the one they came by; ErrNoGuest otherwise.
func (s *Service) GuestByToken(ctx context.Context, token string) (GuestOf, error) {
	if token == "" || len(token) > 64 {
		return GuestOf{}, ErrNoGuest
	}
	q := store.New(s.d.Pool)
	g, err := q.TalkGuestByToken(ctx, guestHash(token))
	if db.NotFound(err) {
		return GuestOf{}, ErrNoGuest
	}
	if err != nil {
		return GuestOf{}, err
	}
	// At most one write a minute (the statement's own condition).
	if err := q.TalkGuestSeen(ctx, g.ID); err != nil {
		return GuestOf{}, err
	}
	return GuestOf{Guest: Guest{ID: g.ID, Name: g.Name}, Room: g.RoomID}, nil
}

// GuestView is the room as its guest sees it: name, description and the
// names of the people in it or who wrote in it (members and guests).
func (s *Service) GuestView(ctx context.Context, g GuestOf) (GuestRoom, error) {
	q := store.New(s.d.Pool)
	r, err := q.TalkRoom(ctx, g.Room)
	if err != nil {
		return GuestRoom{}, orNoRoomIfMissing(err)
	}
	d, err := s.RoomDetails(ctx, g.Room)
	if err != nil {
		return GuestRoom{}, err
	}
	return GuestRoom{ID: r.ID, Name: r.Name, Description: r.Description, People: d.People}, nil
}

func displayName(display, username string) string {
	if display != "" {
		return display
	}
	return username
}

// GuestMessages is a page of the chat for its guest, as Messages pages it
// (before a point, newest first, or after one, oldest first), but only
// what a guest's page shows: written messages and their edits and
// deletions (kinds 1 to 3). Reactions and notices never leave by a guest
// route: a call's notice carries the call's media key (docs/talk-format.md,
// "Calls"), which is for the room's members.
func (s *Service) GuestMessages(ctx context.Context, g GuestOf, before, after int64, limit int) (Page, error) {
	q := store.New(s.d.Pool)
	out := Page{Messages: []Message{}, Signers: []Signer{}}
	// add takes one row more than the page holds as the sign of more.
	add := func(i int, seq, sender int64, kind int16, ref int64, body []byte, at time.Time, expires *time.Time) {
		if i == limit {
			out.More = true
			return
		}
		out.Messages = append(out.Messages, Message{Room: g.Room, Seq: seq, Sender: sender, Kind: kind, Ref: ref, At: at, Body: body, Expires: expires})
	}
	if after >= 0 {
		rows, err := q.TalkGuestMessagesAfter(ctx, store.TalkGuestMessagesAfterParams{RoomID: g.Room, Seq: after, Lim: int32(limit + 1)})
		if err != nil {
			return Page{}, err
		}
		for i, r := range rows {
			add(i, r.Seq, r.SenderID, r.Kind, r.Ref, r.Body, r.CreatedAt, r.ExpiresAt)
		}
		return out, s.cutQuotes(ctx, g.Room, out.Messages)
	}
	rows, err := q.TalkGuestMessagesBefore(ctx, store.TalkGuestMessagesBeforeParams{RoomID: g.Room, Seq: before, Lim: int32(limit + 1)})
	if err != nil {
		return Page{}, err
	}
	for i, r := range rows {
		add(i, r.Seq, r.SenderID, r.Kind, r.Ref, r.Body, r.CreatedAt, r.ExpiresAt)
	}
	return out, s.cutQuotes(ctx, g.Room, out.Messages)
}

// cutQuotes takes out of replies the quotes of messages that are gone
// (expired or deleted). A guest's page cannot ask which are, as a member's
// device does (Removed).
func (s *Service) cutQuotes(ctx context.Context, room int64, ms []Message) error {
	type quoting struct {
		at      int
		seq     int64
		head    Head
		payload map[string]json.RawMessage
	}
	var found []quoting
	var seqs []int64
	for i, m := range ms {
		pl, ok := ParsePlain(m.Body)
		if !ok || m.Kind != KindMessage {
			continue
		}
		f := quoting{at: i, head: pl.Head}
		var quote struct {
			Seq int64 `json:"seq"`
		}
		if json.Unmarshal(pl.Payload, &f.payload) != nil || f.payload["reply"] == nil {
			continue
		}
		// A quote that names no message counts as one of a message gone.
		_ = json.Unmarshal(f.payload["reply"], &quote)
		f.seq = quote.Seq
		found, seqs = append(found, f), append(seqs, f.seq)
	}
	if len(found) == 0 {
		return nil
	}
	gone, err := store.New(s.d.Pool).TalkGoneOf(ctx, store.TalkGoneOfParams{RoomID: room, Seqs: seqs})
	if err != nil {
		return err
	}
	for _, f := range found {
		if !slices.Contains(gone, f.seq) {
			continue
		}
		delete(f.payload, "reply")
		b, err := json.Marshal(f.payload)
		if err != nil {
			return err
		}
		ms[f.at].Body = PlainMessage(f.head, b)
	}
	return nil
}

// GuestSend writes a guest's message into their room: text, and a reply's
// quote, under the guest's name. client is the 16 bytes their page made,
// so a resend lands once.
func (s *Service) GuestSend(ctx context.Context, g GuestOf, text string, reply *Quote, client []byte) (Sent, error) {
	text = strings.TrimSpace(plaintext.Typed(text))
	if text == "" || len(client) != 16 {
		return Sent{}, ErrBadMessage
	}
	if err := s.guestAllow(ctx, "send:"+strconv.FormatInt(g.Room, 10)); err != nil {
		return Sent{}, err
	}
	payload := map[string]any{"v": 1, "text": text, "from": g.Name, "guest": true}
	if reply != nil {
		payload["reply"] = reply
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return Sent{}, err
	}
	h := Head{Kind: KindMessage, Room: g.Room, Sender: -g.ID, Client: client}
	body := PlainMessage(h, b)
	pl, ok := ParsePlain(body)
	if !ok {
		return Sent{}, ErrBadMessage
	}
	return s.sendPlain(ctx, -g.ID, true, pl, body)
}

// Quote is a reply's quote of the message it answers (docs/talk-format.md,
// "Replies").
type Quote struct {
	Seq  int64  `json:"seq" minimum:"1"`
	From string `json:"from" maxLength:"200"`
	Text string `json:"text" maxLength:"600"`
}

// RemoveGuest takes a guest out of a room (its owner).
func (s *Service) RemoveGuest(ctx context.Context, role string, room, guest int64) error {
	if role != "owner" {
		return ErrNotAllowed
	}
	n, err := store.New(s.d.Pool).TalkRemoveGuest(ctx, store.TalkRemoveGuestParams{RoomID: room, ID: guest})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNoRoom
	}
	return s.tellMembers(ctx, room)
}

// GuestsGone removes guests nobody has seen for a month (a daily job);
// their messages stay, named.
func (s *Service) GuestsGone(ctx context.Context) (int64, error) {
	return store.New(s.d.Pool).TalkGuestsGone(ctx)
}
