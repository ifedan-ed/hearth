package talk

import (
	"context"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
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
// room's current one; and delivers it to every member's open tabs.
func (s *Service) Send(ctx context.Context, p Person, room int64, body []byte, gen *NewGeneration) (Sent, error) {
	h, ok := ParseMessage(body)
	if !ok || h.Room != room || h.Sender != p.ID {
		return Sent{}, ErrBadMessage
	}
	q := store.New(s.d.Pool)
	key, err := q.TalkSenderKey(ctx, p.ID)
	if db.NotFound(err) {
		return Sent{}, ErrNoKeys
	}
	if err != nil {
		return Sent{}, err
	}
	if h.SenderPgen != key.Pgen || !VerifyMessage(key.PublicBundle, body) {
		return Sent{}, ErrBadMessage
	}
	// A deletion (a tombstone naming a message; the sealed message itself
	// is never removed) is refused while the sender is under a legal hold
	// (O7), so their devices keep showing what was said. Only deletions
	// ask: a written message's send keeps its statements.
	if h.Kind == KindDelete {
		if held, err := q.UserHeld(ctx, p.ID); err != nil || held {
			if err != nil {
				return Sent{}, err
			}
			return Sent{}, ErrHeld
		}
	}
	params := store.TalkSendParams{RoomID: room, Gen: h.Generation, SenderID: p.ID, ClientID: h.Client, Kind: h.Kind, Ref: h.Ref, Body: body}
	var row store.TalkSendRow
	if gen != nil {
		row, err = s.sendWithGeneration(ctx, p, key, gen, params)
	} else {
		row, err = q.TalkSend(ctx, params)
	}
	switch {
	case db.IsUniqueViolation(err) || (err != nil && db.NotFound(err)):
		return s.resent(ctx, p, room, h, body, err)
	case err != nil:
		return Sent{}, err
	}
	fp, _ := Fingerprint(key.PublicBundle)
	s.publish(ctx, row.Members, event{T: "message", Room: room, Message: &Message{Room: room, Seq: row.Seq, Sender: p.ID,
		Kind: h.Kind, Ref: h.Ref, Gen: h.Generation, At: row.CreatedAt, Body: body},
		Signer: &Signer{User: p.ID, Pgen: key.Pgen, Key: SignerKey(key.PublicBundle), Fingerprint: fp}})
	return Sent{Seq: row.Seq, At: row.CreatedAt}, nil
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
	if _, err := q.TalkMemberRole(ctx, store.TalkMemberRoleParams{RoomID: room, UserID: p.ID}); err != nil {
		return Sent{}, orNoRoomIfMissing(err)
	}
	return Sent{}, ErrStale
}

// sendWithGeneration keeps a new generation and the message in one
// transaction under the room's lock: the generation must be the next one,
// signed by the sender, with a wrap for every member who has keys and for
// nobody else.
func (s *Service) sendWithGeneration(ctx context.Context, p Person, key store.TalkSenderKeyRow, g *NewGeneration, params store.TalkSendParams) (store.TalkSendRow, error) {
	var row store.TalkSendRow
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		r, err := q.TalkRoomForUpdate(ctx, params.RoomID)
		if err != nil {
			return err
		}
		if g.Gen != r.Gen+1 || params.Gen != g.Gen {
			return ErrStale
		}
		if !VerifyGeneration(key.PublicBundle, params.RoomID, g.Gen, p.ID, key.Pgen, g.Commitment, g.Signature) {
			return ErrBadKeys
		}
		members, err := q.TalkMemberKeys(ctx, params.RoomID)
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
		if err := q.TalkInsertGeneration(ctx, store.TalkInsertGenerationParams{RoomID: params.RoomID, Gen: g.Gen, CreatorID: p.ID,
			CreatorPgen: key.Pgen, Commitment: g.Commitment, Signature: g.Signature}); err != nil {
			return err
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
			if err := q.TalkInsertRoomKey(ctx, store.TalkInsertRoomKeyParams{RoomID: params.RoomID, Gen: g.Gen, UserID: w.User, Wrap: w.Wrap}); err != nil {
				return err
			}
		}
		if err := q.TalkSetGeneration(ctx, store.TalkSetGenerationParams{ID: params.RoomID, Gen: g.Gen}); err != nil {
			return err
		}
		row, err = q.TalkSend(ctx, params)
		return err
	})
	return row, err
}

// Page is a run of messages with the signing keys of their senders.
type Page struct {
	Messages []Message `json:"messages"`
	Signers  []Signer  `json:"signers"`
	// More: there are more in the direction asked.
	More bool `json:"more"`
}

// Messages gives up to limit messages before seq (newest first: scrolling
// back) or, with after set, after it (oldest first: catching up after
// being away). Two statements whatever the room's size.
func (s *Service) Messages(ctx context.Context, room, before, after int64, limit int) (Page, error) {
	q := store.New(s.d.Pool)
	out := Page{Messages: []Message{}}
	want := map[[2]int64]bool{}
	add := func(seq, sender int64, kind int16, ref int64, gen int32, body []byte, at time.Time) {
		out.Messages = append(out.Messages, Message{Room: room, Seq: seq, Sender: sender, Kind: kind, Ref: ref, Gen: gen, At: at, Body: body})
		h := HeadOf(body)
		want[[2]int64{h.Sender, int64(h.SenderPgen)}] = true
	}
	if after >= 0 {
		rows, err := q.TalkMessagesAfter(ctx, store.TalkMessagesAfterParams{RoomID: room, Seq: after, Limit: int32(limit + 1)})
		if err != nil {
			return Page{}, err
		}
		for i, r := range rows {
			if i == limit {
				out.More = true
				break
			}
			add(r.Seq, r.SenderID, r.Kind, r.Ref, r.Gen, r.Body, r.CreatedAt)
		}
	} else {
		rows, err := q.TalkMessagesBefore(ctx, store.TalkMessagesBeforeParams{RoomID: room, Seq: before, Limit: int32(limit + 1)})
		if err != nil {
			return Page{}, err
		}
		for i, r := range rows {
			if i == limit {
				out.More = true
				break
			}
			add(r.Seq, r.SenderID, r.Kind, r.Ref, r.Gen, r.Body, r.CreatedAt)
		}
	}
	var err error
	out.Signers, err = s.signers(ctx, want)
	return out, err
}

// MarkRead moves the person's read point in a room (never back, never past
// the last message) and tells their other devices and the room's members,
// with the count of written messages read (event.N) so a device knows the
// unread count without counting reactions.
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
	return got.ReadSeq, nil
}

// Typing tells the room's other members the person is typing, unless they
// keep that to themselves. The client says it at most every few seconds
// while typing; nothing is stored.
func (s *Service) Typing(ctx context.Context, p Person, room int64) error {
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
	return nil
}
