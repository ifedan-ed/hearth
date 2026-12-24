package talk

// Pinned messages (migration 00212): any member pins a written message of
// the chat, and everyone in it sees the message in the chat's pinned bar.
// The server keeps only which message is pinned, by whom and when; the
// message itself stays as it was sent (sealed in an Encrypted chat), and
// the pins list hands it over with the pin so a device opens it like any
// other. A message deleted for everyone loses its pin (delivered).

import (
	"context"
	"time"

	"hearth/internal/db/store"
)

// Pin is one pinned message of a chat, as the pinned bar shows it.
type Pin struct {
	Seq int64 `json:"seq"`
	// By: who pinned it.
	By int64     `json:"by"`
	At time.Time `json:"at"`
	// Message: the pinned message as stored, opened on the device.
	Message Message `json:"message"`
}

// Pins is a chat's pinned messages with the signing keys their senders
// sealed them with, as a page of messages carries them.
type Pins struct {
	Pins    []Pin    `json:"pins"`
	Signers []Signer `json:"signers"`
}

// Pins lists a chat's pinned messages as user has them, the newest pin first.
func (s *Service) Pins(ctx context.Context, user, room int64) (Pins, error) {
	rows, err := store.New(s.d.Pool).TalkPins(ctx, store.TalkPinsParams{RoomID: room, UserID: user})
	if err != nil {
		return Pins{}, err
	}
	out := Pins{Pins: make([]Pin, len(rows))}
	want := map[[2]int64]bool{}
	for i, r := range rows {
		out.Pins[i] = Pin{Seq: r.Seq, By: r.PinnedBy, At: r.PinnedAt, Message: Message{
			Room: room, Seq: r.Seq, Sender: r.SenderID, Kind: r.Kind, Ref: r.Ref, Gen: r.Gen, At: r.CreatedAt, Body: r.Body}}
		h := HeadOf(r.Body)
		want[[2]int64{h.Sender, int64(h.SenderPgen)}] = true
	}
	out.Signers, err = s.signers(ctx, want)
	return out, err
}

// SetPin pins a written message of the chat (on) or takes its pin away,
// and tells everyone in the chat. Pinning a pinned message, or unpinning
// one that is not, changes nothing and is not an error.
func (s *Service) SetPin(ctx context.Context, p Person, room, seq int64, on bool) error {
	q := store.New(s.d.Pool)
	if on {
		n, err := q.TalkPin(ctx, store.TalkPinParams{RoomID: room, Seq: seq, PinnedBy: p.ID})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNoMessage
		}
	} else if _, err := q.TalkUnpin(ctx, store.TalkUnpinParams{RoomID: room, Seq: seq}); err != nil {
		return err
	}
	s.pinsChanged(ctx, q, room, nil)
	return nil
}

// unpinDeleted takes the pin from a message deleted for everyone, telling
// the chat's members when it had one. A failure leaves the pin stored,
// where the pins list leaves it out anyway.
func (s *Service) unpinDeleted(ctx context.Context, room, seq int64, members []int64) {
	q := store.New(s.d.Pool)
	n, err := q.TalkUnpin(ctx, store.TalkUnpinParams{RoomID: room, Seq: seq})
	if err != nil {
		s.d.Log.WarnContext(ctx, "talk: a deleted message's pin not removed", "room", room, "err", err)
		return
	}
	if n > 0 {
		s.pinsChanged(ctx, q, room, members)
	}
}

// pinsChanged tells a chat's members (read when not given) that its pins
// changed; their devices take the list again.
func (s *Service) pinsChanged(ctx context.Context, q *store.Queries, room int64, members []int64) {
	if members == nil {
		var err error
		if members, err = q.TalkMemberIDs(ctx, room); err != nil {
			s.d.Log.WarnContext(ctx, "talk: pins' members not read", "room", room, "err", err)
			return
		}
	}
	s.publish(ctx, members, event{T: "pins", Room: room})
}
