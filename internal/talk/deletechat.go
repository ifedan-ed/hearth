package talk

import (
	"context"
	"math"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/notifications"
)

// Deleting a chat (docs/decisions.md, "Deleting a chat"). For oneself, any
// chat: its history is not given to the person again on any device
// (talk_members.cleared_seq) and it leaves their list until its next
// written message; they stay in it, and the others keep all of it. For
// everyone, a group, by its owner: the room goes with everything in it.
// Both are the same in an Encrypted and a Standard room: what is kept or
// not goes by the messages' numbers, never by their words.

// ErrCallGoing: a chat is not deleted under a call.
var ErrCallGoing = fault.Conflict("talk_call_going", "A call is going on in this chat. End it first.")

// errRoomHeld: somebody's messages here are kept for the organisation.
var errRoomHeld = fault.New(403, "legal_hold", "Your organisation keeps this chat: it cannot be deleted for everyone")

// noCall refuses while a call goes on in the room; one that never got
// anyone in and is a minute old does not count.
func noCall(ctx context.Context, q *store.Queries, room int64) error {
	if err := q.TalkEndStaleCall(ctx, room); err != nil {
		return err
	}
	if _, err := q.TalkLiveCall(ctx, room); err == nil {
		return ErrCallGoing
	} else if !db.NotFound(err) {
		return err
	}
	return nil
}

// ClearRoom deletes a chat for the person alone: the history, their place
// in its threads, their messages to send later in it and its notices in
// their bell. In a direct chat and a Note to self, what nobody can read
// any more (every member deleted it) is taken off the server too, unless
// one of them is under a legal hold. The other person of a direct chat is
// told nothing.
func (s *Service) ClearRoom(ctx context.Context, p Person, room int64) error {
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		// Under the room's lock no message can be numbered meanwhile.
		r, err := q.TalkRoomForUpdate(ctx, room)
		if err != nil {
			return orNoRoomIfMissing(err)
		}
		if r.Kind == "meeting" {
			return ErrNotAllowed
		}
		if err := noCall(ctx, q, room); err != nil {
			return err
		}
		n, err := q.TalkClear(ctx, store.TalkClearParams{RoomID: room, UserID: p.ID})
		if err != nil || n == 0 {
			return orNoRoom(err)
		}
		if err := q.TalkClearThreads(ctx, store.TalkClearThreadsParams{RoomID: room, UserID: p.ID}); err != nil {
			return err
		}
		if err := q.TalkClearScheduled(ctx, store.TalkClearScheduledParams{RoomID: room, SenderID: p.ID}); err != nil {
			return err
		}
		empty, err := q.TalkAllCleared(ctx, room)
		if err != nil || !empty {
			return err
		}
		if held, err := q.TalkRoomHeld(ctx, room); err != nil || held {
			return err
		}
		for _, f := range []func(context.Context, int64) error{q.TalkEmptyMedia, q.TalkEmptyPins, q.TalkEmptyThreads, q.TalkEmptyAttachments, q.TalkEmptyMessages} {
			if err := f(ctx, room); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.roomGone(ctx, []int64{p.ID}, room)
	return nil
}

// DeleteRoom deletes a group for everyone in it, by its owner: messages,
// files, keys, calls' lines, links and bots, with nothing left to bring
// back. Refused while a call goes on, and while anyone who is in it or
// wrote in it is under a legal hold.
func (s *Service) DeleteRoom(ctx context.Context, role string, room int64) error {
	var members []int64
	far := false
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		r, err := q.TalkRoomForUpdate(ctx, room)
		if err != nil {
			return orNoRoomIfMissing(err)
		}
		if r.Kind != "group" || role != "owner" {
			return ErrNotAllowed
		}
		if err := noCall(ctx, q, room); err != nil {
			return err
		}
		if held, err := q.TalkRoomHeld(ctx, room); err != nil {
			return err
		} else if held {
			return errRoomHeld
		}
		if members, err = q.TalkMemberIDs(ctx, room); err != nil {
			return err
		}
		far = r.Far
		n, err := q.TalkDeleteRoom(ctx, room)
		if err != nil || n == 0 {
			return orNoRoom(err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.d.Log.InfoContext(ctx, "talk: a group deleted for everyone", "room", room, "members", len(members))
	s.roomGone(ctx, members, room)
	if far {
		s.background(ctx, "a deleted group", s.tellGone)
	}
	return nil
}

// roomGone tells people's devices that a chat left their list, and takes
// what still tells of it from their phones and their bell. Best effort:
// the deletion is done.
func (s *Service) roomGone(ctx context.Context, users []int64, room int64) {
	s.publish(ctx, users, event{T: "room", Room: room})
	if s.d.Phones != nil {
		for _, u := range users {
			s.d.Phones.ChatRead(u, room, math.MaxInt64)
		}
	}
	if s.d.Notify == nil {
		return
	}
	if err := s.d.Notify.RemoveAt(ctx, users, notifications.KindTalk, "/talk/r/"+itoa(room)); err != nil {
		s.d.Log.WarnContext(ctx, "talk: notices of a deleted chat not removed", "room", room, "err", err)
	}
}

// MarkUnread marks a chat unread for the person, on all their devices, to
// come back to: the list counts one, until they read it again. The other
// person of a direct chat still sees it read.
func (s *Service) MarkUnread(ctx context.Context, p Person, room int64) error {
	n, err := store.New(s.d.Pool).TalkMarkUnread(ctx, store.TalkMarkUnreadParams{RoomID: room, UserID: p.ID})
	if err != nil || n == 0 {
		return orNoRoom(err)
	}
	s.publish(ctx, []int64{p.ID}, event{T: "room", Room: room})
	return nil
}
