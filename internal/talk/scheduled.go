package talk

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
)

// Messages sent later (docs/plans/talk.md, "Threads and send later"). The
// server cannot write a message, so the sender's device seals it when it
// is written, in the room's current key generation, and the server keeps
// the sealed bytes with the time to send them (talk_scheduled). At that
// time the jobs process puts them into the room exactly as a send would
// (TalkSend, the same checks), from a keyed job per message
// (ReleaseKind) and a sweep each minute for one whose job was lost
// (ReleaseDueKind); both are rows in Postgres, so a restart or a deploy
// loses nothing.
//
// If the room's keys moved on before the time (someone was taken out),
// the message is not sent in keys they still hold: it is marked stale and
// the sender's device seals it again (in the new generation) when it next
// sees it, and sends it at once if its time has passed. A sender who left
// the room loses the message.

// The jobs: one release per message at its time, and the sweep.
const (
	ReleaseKind    = "talk.release"
	ReleaseDueKind = "talk.release_due"
	// maxAhead is how far ahead a message may be set.
	maxAhead = 366 * 24 * time.Hour
)

// Scheduled is one of the person's messages to send later: the sealed
// message (the device opens it to show or edit it), its time, and
// whether it waits to be sealed again.
type Scheduled struct {
	ID      int64     `json:"id"`
	At      time.Time `json:"at"`
	Stale   bool      `json:"stale"`
	Message Message   `json:"message"`
}

// releasePayload is a release job's payload.
type releasePayload struct {
	ID int64 `json:"id"`
}

// Schedule keeps a sealed written message to send at the given time (a
// time already past sends at once), after the same checks as a send;
// with gen, the room's next key generation is kept with it (a room whose
// keys must move on first, or a new one). The same message again gives
// the one kept.
func (s *Service) Schedule(ctx context.Context, p Person, room int64, body []byte, at time.Time, gen *NewGeneration) (Scheduled, error) {
	now := time.Now()
	if at.After(now.Add(maxAhead)) || at.IsZero() {
		return Scheduled{}, ErrBadTime
	}
	at = maxTime(at, now)
	h, seat, key, err := s.checkAny(ctx, p, room, body)
	if err != nil {
		return Scheduled{}, err
	}
	if h.Kind != KindMessage || (gen != nil && IsPlain(body)) {
		return Scheduled{}, ErrBadMessage
	}
	params := store.TalkScheduleParams{RoomID: room, SenderID: p.ID, ClientID: h.Client, Ref: h.Ref, Gen: h.Generation, Body: body, SendAt: at}
	keep, err := s.scheduledKey(ctx, p, room, seat, key, gen, h.Generation)
	if err != nil {
		return Scheduled{}, err
	}
	var row store.TalkScheduleRow
	err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		if err := keep(q); err != nil {
			return err
		}
		row, err = q.TalkSchedule(ctx, params)
		return err
	})
	if db.NotFound(err) {
		return Scheduled{}, ErrStale
	}
	if err != nil {
		return Scheduled{}, err
	}
	if err := s.queueRelease(ctx, row.ID, row.SendAt); err != nil {
		return Scheduled{}, err
	}
	s.publish(ctx, []int64{p.ID}, event{T: "scheduled", Room: room})
	return Scheduled{ID: row.ID, At: row.SendAt, Message: Message{Room: room, Sender: p.ID, Kind: KindMessage, Ref: h.Ref, Gen: h.Generation, Body: body}}, nil
}

// scheduledKey gives what keeps the generation made with a message to send
// later, in the message's transaction. In an Encrypted chat another server
// numbers it is kept there first, and comes back from there.
func (s *Service) scheduledKey(ctx context.Context, p Person, room int64, at seat, key store.TalkSenderKeyRow, gen *NewGeneration, used int32) (func(*store.Queries) error, error) {
	none := func(*store.Queries) error { return nil }
	if gen == nil {
		return none, nil
	}
	if at.room != room {
		f, err := store.New(s.d.Pool).TalkFarChat(ctx, store.TalkFarChatParams{UserID: p.ID, RoomID: room})
		if err != nil {
			return nil, orNoRoomIfMissing(err)
		}
		if f.Host != "" {
			g, err := s.generationOut(ctx, p, room, at, key, gen, used)
			if err != nil {
				return nil, err
			}
			_, err = s.sayKeyed(ctx, p.ID, room, f, farSay{Generation: g})
			return none, err
		}
	}
	return func(q *store.Queries) error {
		// The others hear of it by the sweep, or with the next message.
		return s.keepGeneration(ctx, q, at, p, key, gen, used, room)
	}, nil
}

// queueRelease has the message released at its time (a keyed job: moved,
// not doubled, when the time changes).
func (s *Service) queueRelease(ctx context.Context, id int64, at time.Time) error {
	if s.d.Jobs == nil {
		return nil
	}
	_, err := s.d.Jobs.Enqueue(ctx, ReleaseKind, strconv.FormatInt(id, 10), releasePayload{ID: id}, at)
	return err
}

// ScheduledOf lists the person's messages to send later in a room,
// soonest first, with their own signing key so a device opens them.
func (s *Service) ScheduledOf(ctx context.Context, user, room int64) ([]Scheduled, []Signer, error) {
	rows, err := store.New(s.d.Pool).TalkScheduledOf(ctx, store.TalkScheduledOfParams{SenderID: user, RoomID: room})
	if err != nil {
		return nil, nil, err
	}
	out := make([]Scheduled, len(rows))
	want := signersOf{}
	for i, r := range rows {
		out[i] = Scheduled{ID: r.ID, At: r.SendAt, Stale: r.Stale, Message: Message{Room: room, Sender: user, Kind: KindMessage, Ref: r.Ref, Gen: r.Gen, Body: r.Body}}
		want.add(room, user, r.Body)
	}
	signers, err := s.signers(ctx, want)
	return out, signers, err
}

// ScheduleEdit gives one of the person's messages to send later a new
// text (sealed again by their device, in the room's current generation,
// or with the next one in gen) and/or a new time.
func (s *Service) ScheduleEdit(ctx context.Context, p Person, room, id int64, body []byte, at *time.Time, gen *NewGeneration) (Scheduled, error) {
	params := store.TalkScheduleEditParams{ID: id, SenderID: p.ID, RoomID: room}
	if at != nil {
		if at.After(time.Now().Add(maxAhead)) || at.IsZero() {
			return Scheduled{}, ErrBadTime
		}
		t := maxTime(*at, time.Now())
		params.SendAt = &t
	}
	keep := func(*store.Queries) error { return nil }
	if body != nil {
		h, seat, key, err := s.checkAny(ctx, p, room, body)
		if err != nil {
			return Scheduled{}, err
		}
		if h.Kind != KindMessage || (gen != nil && IsPlain(body)) {
			return Scheduled{}, ErrBadMessage
		}
		params.Body, params.ClientID, params.Gen, params.Ref = body, h.Client, &h.Generation, &h.Ref
		if keep, err = s.scheduledKey(ctx, p, room, seat, key, gen, h.Generation); err != nil {
			return Scheduled{}, err
		}
	} else if gen != nil {
		return Scheduled{}, ErrBadMessage
	}
	var row store.TalkScheduleEditRow
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		if err := keep(q); err != nil {
			return err
		}
		var err error
		row, err = q.TalkScheduleEdit(ctx, params)
		return err
	})
	if db.NotFound(err) {
		// Not the person's, or the text is in keys that moved on.
		if mine, err := s.isScheduled(ctx, p.ID, room, id); err != nil || !mine {
			return Scheduled{}, firstErr(err, ErrNoScheduled)
		}
		return Scheduled{}, ErrStale
	}
	if err != nil {
		return Scheduled{}, err
	}
	if err := s.queueRelease(ctx, row.ID, row.SendAt); err != nil {
		return Scheduled{}, err
	}
	s.publish(ctx, []int64{p.ID}, event{T: "scheduled", Room: room})
	return Scheduled{ID: row.ID, At: row.SendAt, Stale: row.Stale}, nil
}

// isScheduled: id is one of the person's messages to send later in room.
func (s *Service) isScheduled(ctx context.Context, user, room, id int64) (bool, error) {
	rows, err := store.New(s.d.Pool).TalkScheduledOf(ctx, store.TalkScheduledOfParams{SenderID: user, RoomID: room})
	for _, r := range rows {
		if r.ID == id {
			return true, err
		}
	}
	return false, err
}

func firstErr(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// ScheduleNow sends one of the person's messages to send later at once.
// A message waiting to be sealed again is refused (ErrStale) until the
// device has done so.
func (s *Service) ScheduleNow(ctx context.Context, p Person, room, id int64) (Sent, error) {
	n, err := store.New(s.d.Pool).TalkScheduleNow(ctx, store.TalkScheduleNowParams{ID: id, SenderID: p.ID, RoomID: room})
	if err != nil {
		return Sent{}, err
	}
	if n == 0 {
		// Not the person's, or waiting to be sealed again.
		if mine, err := s.isScheduled(ctx, p.ID, room, id); err != nil || !mine {
			return Sent{}, firstErr(err, ErrNoScheduled)
		}
		return Sent{}, ErrStale
	}
	r, err := s.Release(ctx, id)
	if err != nil {
		return Sent{}, err
	}
	switch r.Outcome {
	case ReleasedSent, ReleasedAlready:
		return r.Sent, nil
	case ReleasedStale:
		return Sent{}, ErrStale
	default:
		return Sent{}, ErrNoScheduled
	}
}

// ScheduleDelete deletes one of the person's messages to send later.
func (s *Service) ScheduleDelete(ctx context.Context, p Person, room, id int64) error {
	n, err := store.New(s.d.Pool).TalkScheduleDelete(ctx, store.TalkScheduleDeleteParams{ID: id, SenderID: p.ID, RoomID: room})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNoScheduled
	}
	if s.d.Jobs != nil {
		if _, err := s.d.Jobs.Cancel(ctx, ReleaseKind, strconv.FormatInt(id, 10)); err != nil {
			s.d.Log.Warn("talk: release job not cancelled", "scheduled", id, "err", err)
		}
	}
	s.publish(ctx, []int64{p.ID}, event{T: "scheduled", Room: room})
	return nil
}

// Released says what a release did.
type Released struct {
	Outcome ReleaseOutcome
	Sent    Sent
}

// ReleaseOutcome is how a release ended.
type ReleaseOutcome int

const (
	// ReleasedNone: nothing due under that id (sent, deleted, moved
	// later, waiting to be sealed again, or being released elsewhere).
	ReleasedNone ReleaseOutcome = iota
	// ReleasedSent: it is in the room now.
	ReleasedSent
	// ReleasedAlready: its device had sent it already (sealed again and
	// sent at once): kept once, the row gone.
	ReleasedAlready
	// ReleasedStale: the room's keys moved on; it waits for the device.
	ReleasedStale
	// ReleasedGone: its sender is no longer in the room; dropped.
	ReleasedGone
)

// Release puts one due message to send later into its room, under a
// lock of its row, through the same statement as a send. Run by the
// release job, the sweep and Send now.
//
// One for a chat with people of other servers goes as any message there
// (SendFar), outside the transaction: the server it goes to keeps it once
// by its client id, whoever sends it. While that server is away it stays,
// and the sweep tries again.
func (s *Service) Release(ctx context.Context, id int64) (Released, error) {
	var out Released
	var due store.TalkScheduledDueRow
	var row store.TalkSendRow
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		var err error
		due, err = q.TalkScheduledDue(ctx, id)
		if db.NotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if due.Far {
			return nil
		}
		// Sent already under its client id (its device sealed it again and
		// sent it): kept once.
		if prev, err := q.TalkMessageByClient(ctx, store.TalkMessageByClientParams{RoomID: due.RoomID, SenderID: due.SenderID, ClientID: due.ClientID}); err == nil {
			out = Released{Outcome: ReleasedAlready, Sent: Sent{Seq: prev.Seq, At: prev.CreatedAt, Again: true}}
			return q.TalkScheduledGone(ctx, id)
		} else if !db.NotFound(err) {
			return err
		}
		params := store.TalkSendParams{RoomID: due.RoomID, Gen: due.Gen, SenderID: due.SenderID, ClientID: due.ClientID,
			Kind: KindMessage, Ref: due.Ref, Body: due.Body, Later: true}
		if pl, ok := ParsePlain(due.Body); ok {
			params.Standard, params.Words = true, Words(KindMessage, pl.Payload)
		}
		row, err = q.TalkSend(ctx, params)
		if err == nil {
			out = Released{Outcome: ReleasedSent, Sent: Sent{Seq: row.Seq, At: row.CreatedAt}}
			return q.TalkScheduledGone(ctx, id)
		}
		if !db.NotFound(err) {
			return err
		}
		// Not sent: the sender left the room, or its keys moved on (or the
		// thread's root is gone, which leaves it to the device too).
		if _, err := q.TalkMemberRole(ctx, store.TalkMemberRoleParams{RoomID: due.RoomID, UserID: due.SenderID}); db.NotFound(err) {
			out.Outcome = ReleasedGone
			return q.TalkScheduledGone(ctx, id)
		} else if err != nil {
			return err
		}
		out.Outcome = ReleasedStale
		return q.TalkScheduledStale(ctx, id)
	})
	if err == nil && due.Far {
		sent, err := s.SendFar(ctx, Person{ID: due.SenderID}, due.RoomID, due.Body, nil, "")
		switch {
		case err == nil:
			out = Released{Outcome: ReleasedSent, Sent: sent}
		case errors.Is(err, ErrNoRoom), errors.Is(err, ErrDeclined), errors.Is(err, ErrNoThread), errors.Is(err, ErrOnlyHere), errors.Is(err, ErrBadMessage),
			errors.Is(err, ErrNoUpload): // its file is gone, and comes no more
			out.Outcome = ReleasedGone
		case errors.Is(err, ErrStale):
			out.Outcome = ReleasedStale
			if err := store.New(s.d.Pool).TalkScheduledStale(ctx, id); err != nil {
				return out, err
			}
			s.publish(ctx, []int64{due.SenderID}, event{T: "scheduled", Room: due.RoomID})
			return out, nil
		default:
			s.d.Log.WarnContext(ctx, "talk: a message sent later waits for another server", "room", due.RoomID, "err", err)
			return out, ErrAway
		}
		if err := store.New(s.d.Pool).TalkScheduledGone(ctx, id); err != nil {
			return out, err
		}
		s.publish(ctx, []int64{due.SenderID}, event{T: "scheduled", Room: due.RoomID})
		return out, nil
	}
	if err != nil || out.Outcome == ReleasedNone {
		return out, err
	}
	if out.Outcome == ReleasedSent {
		h := HeadOf(due.Body)
		signers, err := s.signers(ctx, signersOf{{0, h.Sender, h.SenderPgen}: true})
		if err == nil && IsPlain(due.Body) {
			s.delivered(ctx, nil, h, due.Body, row)
			if pl, ok := ParsePlain(due.Body); ok {
				s.answerers(ctx, h, pl.Payload, row.Seq)
			}
		} else if err == nil && len(signers) == 1 {
			s.delivered(ctx, &signers[0], h, due.Body, row)
		} else {
			s.d.Log.Warn("talk: sent later but not delivered", "room", due.RoomID, "err", err)
		}
	}
	s.publish(ctx, []int64{due.SenderID}, event{T: "scheduled", Room: due.RoomID})
	return out, nil
}

// ReleaseJob is the release job's handler.
func (s *Service) ReleaseJob(ctx context.Context, payload json.RawMessage) error {
	var p releasePayload
	if err := json.Unmarshal(payload, &p); err != nil || p.ID <= 0 {
		return nil
	}
	_, err := s.Release(ctx, p.ID)
	return err
}

// ReleaseDue releases every message whose time has come and that is still
// kept (the sweep: a job lost between its row and its enqueue, or a
// release that failed for good). One that fails holds up no other, and is
// tried again by the next sweep. Gives how many went.
func (s *Service) ReleaseDue(ctx context.Context) (int, error) {
	ids, err := store.New(s.d.Pool).TalkScheduledDueIDs(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, id := range ids {
		r, err := s.Release(ctx, id)
		if err != nil {
			if !errors.Is(err, ErrAway) { // that one is logged already
				s.d.Log.WarnContext(ctx, "talk: a message sent later not released", "scheduled", id, "err", err)
			}
			continue
		}
		if r.Outcome == ReleasedSent {
			n++
		}
	}
	return n, nil
}
