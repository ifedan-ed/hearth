package talk

import (
	"context"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/push"
)

// Messages: sending (idempotent by client id, one order per room), pages
// back and forward, read points and typing. The server's part of a send
// is three statements on the common path (the room's access check, the
// sender's key, the send itself): docs/performance.md, "Talk".

// Message is one stored message as devices receive it: the sealed bytes
// and what the server gave (the sequence number and the time).
type Message struct {
	Room   int64     `json:"room"`
	Seq    int64     `json:"seq"`
	Sender int64     `json:"sender"`
	Kind   int16     `json:"kind"`
	Ref    int64     `json:"ref,omitempty"`
	Gen    int32     `json:"gen"`
	At     time.Time `json:"at"`
	Body   []byte    `json:"body"`
	// Expires: when the message goes, given to a guest's page (guests.go),
	// which hears of nothing by itself.
	Expires *time.Time `json:"expires,omitempty"`
	// Thread: a thread's root, its replies so far (threads.go).
	Thread *ThreadInfo `json:"thread,omitempty"`
}

// ThreadInfo is what a root shows of its thread: how many replies, the
// last one's time and how many the person has not read (0 when they are
// not in it).
type ThreadInfo struct {
	Replies int64     `json:"replies"`
	LastAt  time.Time `json:"lastAt"`
	Unread  int64     `json:"unread"`
}

// NewGeneration is a room key generation a sender makes with a message
// (the room's first, or the next after a member left): the commitment,
// the sender's signature and a wrap for every member who has Talk keys.
type NewGeneration struct {
	Gen        int32      `json:"gen"`
	Commitment []byte     `json:"commitment"`
	Signature  []byte     `json:"signature"`
	Wraps      []UserWrap `json:"wraps"`
}

// UserWrap is a generation wrapped for one member.
type UserWrap struct {
	User int64  `json:"user"`
	Wrap []byte `json:"wrap"`
}

// Sent is the answer to a send.
type Sent struct {
	Seq int64     `json:"seq"`
	At  time.Time `json:"at"`
	// Again: this client id was stored before (a resend); nothing new.
	Again bool `json:"again"`
}

// Send stores a sealed message in the room after checking, without keys,
// its layout, that its header names this room and sender, that the
// sender's current identity signed it and that its generation is the
// room's current one; and delivers it to every member's open tabs. A
// reply in a thread (a written message whose ref names a root) must name
// a written message of the chat itself, and an edit or a deletion a
// message the sender wrote (ErrNotYours otherwise, in both kinds of room:
// TalkSend's own condition).
//
// A Standard room's message (in the clear, plain.go) is checked for its
// layout, its header and a payload a member may send; it carries no
// generation.
func (s *Service) Send(ctx context.Context, p Person, room int64, body []byte, gen *NewGeneration) (Sent, error) {
	if IsPlain(body) {
		if gen != nil {
			return Sent{}, ErrBadMessage
		}
		pl, err := checkPlain(p, room, body)
		if err != nil {
			return Sent{}, err
		}
		return s.sendPlain(ctx, p.ID, false, pl, body)
	}
	return s.sendSealed(ctx, p, room, seat{room, p.ID}, body, gen, "")
}

// sendSealed is Send for a sealed message, which must name the room and its
// sender as at does. media is the details' section that lists it, for a
// chat between servers (farkeys.go): kept before the others hear of it.
func (s *Service) sendSealed(ctx context.Context, p Person, room int64, at seat, body []byte, gen *NewGeneration, media string) (Sent, error) {
	h, key, err := s.checkSealed(ctx, p, at, body)
	if err != nil {
		return Sent{}, err
	}
	// A deletion (a tombstone naming a message; the sealed message itself
	// is never removed) is refused while the sender is under a legal hold
	// (O7), so their devices keep showing what was said. Only deletions
	// ask: a written message's send keeps its statements.
	if err := s.notHeld(ctx, p.ID, h.Kind); err != nil {
		return Sent{}, err
	}
	params := store.TalkSendParams{RoomID: room, Gen: h.Generation, SenderID: p.ID, ClientID: h.Client, Kind: h.Kind, Ref: h.Ref, Body: body}
	var row store.TalkSendRow
	if gen != nil {
		err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
			if err := s.keepGeneration(ctx, q, at, p, key, gen, h.Generation, room); err != nil {
				return err
			}
			row, err = q.TalkSend(ctx, params)
			return err
		})
	} else {
		row, err = store.New(s.d.Pool).TalkSend(ctx, params)
	}
	switch {
	case db.IsUniqueViolation(err) || (err != nil && db.NotFound(err)):
		return s.resent(ctx, p, room, h, body, err)
	case err != nil:
		return Sent{}, err
	}
	if media != "" {
		if err := s.MarkMedia(ctx, p, room, row.Seq, media); err != nil {
			return Sent{}, err
		}
	}
	fp, _ := Fingerprint(key.PublicBundle)
	signer := &Signer{User: p.ID, Pgen: key.Pgen, Key: SignerKey(key.PublicBundle), Fingerprint: fp}
	if at.room != room {
		signer.Room, signer.Number = room, at.me
	}
	h.Room, h.Sender = room, p.ID
	s.delivered(ctx, signer, h, body, row)
	return Sent{Seq: row.Seq, At: row.CreatedAt}, nil
}

// notHeld refuses a deletion (a tombstone naming a message; the message
// itself is never removed) while the sender is under a legal hold (O7),
// so their devices keep showing what was said. Only deletions ask: a
// written message's send keeps its statements.
func (s *Service) notHeld(ctx context.Context, user int64, kind int16) error {
	if kind != KindDelete || user <= 0 {
		return nil
	}
	held, err := store.New(s.d.Pool).UserHeld(ctx, user)
	if err != nil {
		return err
	}
	if held {
		return ErrHeld
	}
	return nil
}

// checkPlain is what the server checks of a member's message to a
// Standard room: its layout, that its header names this room and this
// sender, and that its payload carries nothing only the server writes.
func checkPlain(p Person, room int64, body []byte) (Plain, error) {
	pl, ok := ParsePlain(body)
	if !ok || pl.Head.Room != room || pl.Head.Sender != p.ID || !fromMember(pl.Payload) {
		return Plain{}, ErrBadMessage
	}
	return pl, nil
}

// sendPlain stores a Standard room's message in one statement (two for an
// edit or a deletion, which take the message's old words out of the
// search) and delivers it. system: the server wrote it (a bot, the
// Copilot, a guest), so the sender is no member.
func (s *Service) sendPlain(ctx context.Context, sender int64, system bool, pl Plain, body []byte) (Sent, error) {
	h := pl.Head
	if err := s.notHeld(ctx, sender, h.Kind); err != nil {
		return Sent{}, err
	}
	params := store.TalkSendParams{RoomID: h.Room, Gen: 0, SenderID: sender, ClientID: h.Client, Kind: h.Kind, Ref: h.Ref, Body: body,
		Standard: true, System: system, Words: Words(h.Kind, pl.Payload)}
	var row store.TalkSendRow
	var err error
	if (h.Kind == KindEdit || h.Kind == KindDelete) && h.Ref > 0 {
		err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
			if row, err = q.TalkSend(ctx, params); err != nil {
				return err
			}
			return q.TalkClearWords(ctx, store.TalkClearWordsParams{RoomID: h.Room, Ref: h.Ref, Seq: row.Seq})
		})
	} else {
		row, err = store.New(s.d.Pool).TalkSend(ctx, params)
	}
	switch {
	case db.IsUniqueViolation(err) || (err != nil && db.NotFound(err)):
		return s.resent(ctx, Person{ID: sender}, h.Room, h, body, err)
	case err != nil:
		return Sent{}, err
	}
	s.delivered(ctx, nil, h, body, row)
	if !system {
		s.answerers(ctx, h, pl.Payload, row.Seq)
	}
	return Sent{Seq: row.Seq, At: row.CreatedAt}, nil
}

// answerers gives a member's message in a Standard room to those who answer it:
// the Copilot, if it is asked, and the room's bots. The message is kept by
// now, so a sender whose connection ends at once stops nothing.
func (s *Service) answerers(ctx context.Context, h Head, payload []byte, seq int64) {
	ctx = context.WithoutCancel(ctx)
	s.copilotAsked(ctx, h, payload, seq)
	if s.watch != nil && h.Kind == KindMessage && h.Sender > 0 {
		s.watch.MemberWrote(ctx, Written{Room: h.Room, Seq: seq, Sender: h.Sender, Ref: h.Ref})
	}
}

// checkAny checks a message of either kind (a sealed one, or a Standard
// room's in the clear, which has no signing key): what a message to send
// later may be.
func (s *Service) checkAny(ctx context.Context, p Person, room int64, body []byte) (Head, seat, store.TalkSenderKeyRow, error) {
	if IsPlain(body) {
		pl, err := checkPlain(p, room, body)
		return pl.Head, seat{}, store.TalkSenderKeyRow{}, err
	}
	at, err := s.seatOf(ctx, room, p.ID)
	if err != nil {
		return Head{}, at, store.TalkSenderKeyRow{}, err
	}
	h, key, err := s.checkSealed(ctx, p, at, body)
	return h, at, key, err
}

// checkSealed is what the server checks of a sealed message before
// keeping it, without keys: its layout, that its header names this room
// and this sender (at), and that the sender's current identity signed it.
// Gives the header and the sender's key.
func (s *Service) checkSealed(ctx context.Context, p Person, at seat, body []byte) (Head, store.TalkSenderKeyRow, error) {
	h, ok := ParseMessage(body)
	if !ok || h.Room != at.room || h.Sender != at.me {
		return Head{}, store.TalkSenderKeyRow{}, ErrBadMessage
	}
	key, err := store.New(s.d.Pool).TalkSenderKey(ctx, p.ID)
	if db.NotFound(err) {
		return Head{}, key, ErrNoKeys
	}
	if err != nil {
		return Head{}, key, err
	}
	if h.SenderPgen != key.Pgen || !VerifyMessage(key.PublicBundle, body) {
		return Head{}, key, ErrBadMessage
	}
	return h, key, nil
}

// delivered tells the room's members of a message just stored (with its
// thread's count and who is in it, for a reply; with the thread's root
// and its count without the reply, for a reply's deletion) and, for a
// reply, has the thread's people told a little later (threads.go).
//
// signer is the sender's signing key for a sealed message, nil for a
// Standard room's.
func (s *Service) delivered(ctx context.Context, signer *Signer, h Head, body []byte, row store.TalkSendRow) {
	ev := event{T: "message", Room: h.Room, N: row.Num, Later: row.Later, Message: &Message{Room: h.Room, Seq: row.Seq, Sender: h.Sender,
		Kind: h.Kind, Ref: h.Ref, Gen: h.Generation, At: row.CreatedAt, Body: body}, Signer: signer}
	if row.Replies > 0 {
		ev.Replies, ev.Following = row.Replies, row.Following
		s.replied(ctx, h.Room, h.Ref)
	}
	if h.Kind == KindDelete && h.Ref > 0 {
		// A device holds a reply's root only when the thread is open, so
		// the event names it. A failed lookup leaves the count as it was
		// until the chat is next loaded: the deletion itself still goes.
		t, err := store.New(s.d.Pool).TalkDeletedReply(ctx, store.TalkDeletedReplyParams{RoomID: h.Room, Seq: h.Ref})
		switch {
		case err == nil:
			ev.Root, ev.Replies = t.Root, t.Shown
		case !db.NotFound(err):
			s.d.Log.WarnContext(ctx, "talk: a deleted reply's thread not counted", "room", h.Room, "err", err)
		}
	}
	s.publish(ctx, row.Members, ev)
	if row.Far {
		s.reach(h.Room)
	}
	if h.Kind == KindMessage && h.Ref == 0 && s.d.Phones != nil {
		// A written message outside a thread (a thread's replies are told
		// by threads.go): its notification, from what the send's own
		// statement gave (TalkSend), so a send stays three statements.
		s.tellMessage(h.Room, row)
	}
	if h.Kind == KindDelete && h.Ref > 0 {
		// After the deletion itself, so a device has it before the pins.
		s.unpinDeleted(ctx, h.Room, h.Ref, row.Members)
	}
}

// tellMessage has a chat's new message notified to its members' browsers
// (push.Service.ChatMessages: one notification per chat, a burst folded
// into it, queued without waiting): everyone in it but the sender and
// those who muted it, with the chat's name, or for a direct chat the
// sender's, never the words. Who and the names come with the send
// (TalkSend's notified, room_kind, room_name and sender_name), read in the
// statement that stored the message: no statement of its own.
func (s *Service) tellMessage(room int64, row store.TalkSendRow) {
	if len(row.Notified) == 0 {
		return
	}
	m := push.ChatMessage{Room: room, Seq: row.Seq, From: row.SenderName, Between: row.Between}
	if row.RoomKind != "direct" {
		m.Name = row.RoomName
	}
	s.d.Phones.ChatMessages(row.Notified, m)
}

// resent tells apart why a send stored nothing: the same message stored
// before (answered as it was then), the generation moved on (the device
// makes the next one and sends again), or the room is gone.
func (s *Service) resent(ctx context.Context, p Person, room int64, h Head, body []byte, cause error) (Sent, error) {
	q := store.New(s.d.Pool)
	prev, err := q.TalkMessageByClient(ctx, store.TalkMessageByClientParams{RoomID: room, SenderID: p.ID, ClientID: h.Client})
	if err == nil {
		return Sent{Seq: prev.Seq, At: prev.CreatedAt, Again: true}, nil
	}
	if !db.NotFound(err) {
		return Sent{}, err
	}
	if db.IsUniqueViolation(cause) {
		return Sent{}, cause
	}
	// About a message that has expired (expiry.go).
	if h.Ref > 0 {
		if m, err := q.TalkMessageAt(ctx, store.TalkMessageAtParams{RoomID: room, Seq: h.Ref}); err == nil && m.Kind == kindExpired {
			return Sent{}, ErrNoMessage
		}
	}
	// A reply whose root is not a written message of the chat.
	if h.Kind == KindMessage && h.Ref > 0 {
		if _, err := q.TalkThreadRoot(ctx, store.TalkThreadRootParams{RoomID: room, Seq: h.Ref}); db.NotFound(err) {
			return Sent{}, ErrNoThread
		} else if err != nil {
			return Sent{}, err
		}
	}
	// An edit or a deletion of a message that is not the sender's own, or
	// of none: TalkSend stores neither.
	if h.Kind == KindEdit || h.Kind == KindDelete {
		m, err := q.TalkMessageAt(ctx, store.TalkMessageAtParams{RoomID: room, Seq: h.Ref})
		if db.NotFound(err) || (err == nil && m.SenderID != p.ID) {
			return Sent{}, ErrNotYours
		}
		if err != nil {
			return Sent{}, err
		}
	}
	r, err := q.TalkRoom(ctx, room)
	if err != nil {
		return Sent{}, orNoRoomIfMissing(err)
	}
	// A sealed message to a Standard room, or one in the clear to an
	// Encrypted room: never sent, whatever the keys.
	if r.Standard != IsPlain(body) {
		return Sent{}, ErrBadMessage
	}
	if p.ID > 0 && !r.Standard {
		if _, err := q.TalkMemberRole(ctx, store.TalkMemberRoleParams{RoomID: room, UserID: p.ID}); err != nil {
			return Sent{}, orNoRoomIfMissing(err)
		}
	}
	if r.Standard {
		// Nothing about keys can stop a Standard room's message: the
		// sender is not (or no longer) in it.
		return Sent{}, ErrNoRoom
	}
	return Sent{}, ErrStale
}

// keepGeneration keeps a new generation in the transaction q, under the
// room's lock: it must be the next one, signed by its maker, with a wrap
// for every member who has keys and for nobody else; used is the
// generation the message with it is sealed in, which must be this one.
func (s *Service) keepGeneration(ctx context.Context, q *store.Queries, at seat, p Person, key store.TalkSenderKeyRow, g *NewGeneration, used int32, room int64) error {
	r, err := q.TalkRoomForUpdate(ctx, room)
	if err != nil {
		return err
	}
	// Somebody of another server came in meanwhile (groups.go).
	if between(r) != (at.room != room) {
		return ErrStale
	}
	if err := checkGeneration(ctx, q, r, at, key, g, used); err != nil {
		return err
	}
	if err := q.TalkInsertGeneration(ctx, store.TalkInsertGenerationParams{RoomID: room, Gen: g.Gen, CreatorID: p.ID,
		CreatorPgen: key.Pgen, Commitment: g.Commitment, Signature: g.Signature}); err != nil {
		return err
	}
	for _, w := range g.Wraps {
		if err := q.TalkInsertRoomKey(ctx, store.TalkInsertRoomKeyParams{RoomID: room, Gen: g.Gen, UserID: w.User, Wrap: w.Wrap}); err != nil {
			return err
		}
	}
	return q.TalkSetGeneration(ctx, store.TalkSetGenerationParams{ID: room, Gen: g.Gen})
}

// checkGeneration is what the server checks of a new generation of r's key.
func checkGeneration(ctx context.Context, q *store.Queries, r store.TalkRoom, at seat, key store.TalkSenderKeyRow, g *NewGeneration, used int32) error {
	if g.Gen != r.Gen+1 || used != g.Gen {
		return ErrStale
	}
	if !VerifyGeneration(key.PublicBundle, at.room, g.Gen, at.me, key.Pgen, g.Commitment, g.Signature) {
		return ErrBadKeys
	}
	members, err := q.TalkMemberKeys(ctx, r.ID)
	if err != nil {
		return err
	}
	if len(g.Wraps) != len(members) {
		return ErrStale
	}
	fp := make(map[int64]string, len(members))
	for _, m := range members {
		fp[m.UserID] = m.Fingerprint
	}
	for _, w := range g.Wraps {
		f, ok := fp[w.User]
		if !ok {
			return ErrStale
		}
		if !WrapFor(w.Wrap, f) {
			return ErrBadKeys
		}
		delete(fp, w.User)
	}
	return nil
}

// Page is a run of messages with the signing keys of their senders.
type Page struct {
	Messages []Message `json:"messages"`
	Signers  []Signer  `json:"signers"`
	// More: there are more in the direction asked.
	More bool `json:"more"`
}

// Messages gives up to limit of the chat's messages before seq (newest
// first: scrolling back) or, with after set, after it (oldest first:
// catching up after being away), each thread's root with its count and
// user's unread in it. Replies in threads are the thread's (Thread). Two
// statements whatever the room's size.
func (s *Service) Messages(ctx context.Context, user, room, before, after int64, limit int) (Page, error) {
	q := store.New(s.d.Pool)
	out := Page{Messages: []Message{}}
	want := signersOf{}
	add := func(seq, sender int64, kind int16, ref int64, gen int32, body []byte, at time.Time, replies int64, threadAt *time.Time, unread int64) {
		m := Message{Room: room, Seq: seq, Sender: sender, Kind: kind, Ref: ref, Gen: gen, At: at, Body: body}
		if replies > 0 && threadAt != nil {
			// Never more unread than replies shown: a deleted reply left
			// the count but not the read point (talk_threads.replies).
			m.Thread = &ThreadInfo{Replies: replies, LastAt: *threadAt, Unread: min(max(0, unread), replies)}
		}
		out.Messages = append(out.Messages, m)
		want.add(room, sender, body)
	}
	if after >= 0 {
		rows, err := q.TalkMessagesAfter(ctx, store.TalkMessagesAfterParams{UserID: user, RoomID: room, Seq: after, Lim: int32(limit + 1)})
		if err != nil {
			return Page{}, err
		}
		for i, r := range rows {
			if i == limit {
				out.More = true
				break
			}
			add(r.Seq, r.SenderID, r.Kind, r.Ref, r.Gen, r.Body, r.CreatedAt, r.Replies, r.ThreadAt, r.ThreadUnread)
		}
	} else {
		rows, err := q.TalkMessagesBefore(ctx, store.TalkMessagesBeforeParams{UserID: user, RoomID: room, Seq: before, Lim: int32(limit + 1)})
		if err != nil {
			return Page{}, err
		}
		for i, r := range rows {
			if i == limit {
				out.More = true
				break
			}
			add(r.Seq, r.SenderID, r.Kind, r.Ref, r.Gen, r.Body, r.CreatedAt, r.Replies, r.ThreadAt, r.ThreadUnread)
		}
	}
	var err error
	out.Signers, err = s.signers(ctx, want)
	return out, err
}

// MarkRead moves the person's read point in a room (never back, never past
// the last message) and tells their other devices and the room's members,
// with the count of written messages read (event.N) so a device knows the
// unread count without counting reactions; the chat's notifications on
// their Talk phones are taken away (push.Service.ChatRead), and its calls
// in the bell are read. A reminder set for oneself stays: the chat does
// not show it.
func (s *Service) MarkRead(ctx context.Context, p Person, room, seq int64) (int64, error) {
	q := store.New(s.d.Pool)
	got, err := q.TalkMarkRead(ctx, store.TalkMarkReadParams{RoomID: room, UserID: p.ID, Seq: seq})
	if err != nil {
		return 0, orNoRoomIfMissing(err)
	}
	members, err := q.TalkMemberIDs(ctx, room)
	if err != nil {
		return got.ReadSeq, err
	}
	s.publish(ctx, members, event{T: "read", Room: room, User: p.ID, Seq: got.ReadSeq, N: got.ReadMsgs})
	// Read here, so the chat's notifications on the person's phones go.
	if s.d.Phones != nil {
		s.d.Phones.ChatRead(p.ID, room, got.ReadSeq)
	}
	s.heard(ctx, p, room)
	if got.Far && got.ReadSeq > 0 {
		s.tellFar(ctx, p.ID, room, got.ReadSeq)
	}
	return got.ReadSeq, nil
}

// Typing tells the room's other members the person is typing, unless they
// keep that to themselves. The client says it at most every few seconds
// while typing; nothing is stored. far: people of other servers are in
// the room.
func (s *Service) Typing(ctx context.Context, p Person, room int64, far bool) error {
	q := store.New(s.d.Pool)
	sw, err := q.TalkPresenceSwitches(ctx, []int64{p.ID})
	if err != nil || len(sw) == 0 || !sw[0].ShowTyping {
		return err
	}
	members, err := q.TalkMemberIDs(ctx, room)
	if err != nil {
		return err
	}
	others := members[:0]
	for _, m := range members {
		if m != p.ID {
			others = append(others, m)
		}
	}
	s.publish(ctx, others, event{T: "typing", Room: room, User: p.ID})
	if far {
		s.tellFar(ctx, p.ID, room, 0)
	}
	return nil
}
