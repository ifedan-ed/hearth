package talk

import (
	"context"
	"errors"
	"slices"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/notifications"
)

// Messages that expire (docs/decisions.md, "Talk: messages that expire"):
// a chat's setting, off at first, gives every written message sent from
// then on a time to go (TalkSend). A sweep each minute (Expire) empties
// what is due on the server and has every device drop it.
//
// An Encrypted chat's messages are sealed by their senders, so the server
// cannot write the tombstone an ordinary deletion is. It says it the way
// "Delete for me" does (remove.go), to everyone: the event "removed" now,
// and the list's count for a device that was away. Every app follows
// that already.
//
// What somebody under a legal hold wrote stays until they are released.

// ExpireKind is the sweep's job.
const ExpireKind = "talk.expire"

// kindExpired is the kind of a message's place once it has expired.
const kindExpired = 0

// expireBatch is how many of a chat's messages go in one transaction, and
// so in one event.
const expireBatch = 200

// expirySeconds are the choices: never, an hour, eight hours, a day, a
// week, four weeks.
var expirySeconds = []int32{0, 3600, 8 * 3600, 86400, 7 * 86400, 28 * 86400}

var (
	ErrBadExpiry = fault.Invalid("talk_bad_expiry", "Choose one of the times offered")
	// ErrExpires: another server keeps its own copy of a chat with its
	// people, and is not told what expires.
	ErrExpires = fault.New(409, "talk_expires", "People of other servers cannot be added to a chat whose messages expire")
)

// SetExpiry sets how long messages sent from now on stay in the chat: by
// either person of a direct chat, by a group's owner. The one who changed
// it says so in the chat from their device, as with the Copilot's switch.
func (s *Service) SetExpiry(ctx context.Context, role string, room int64, seconds int32) error {
	if !slices.Contains(expirySeconds, seconds) {
		return ErrBadExpiry
	}
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		r, err := q.TalkRoomForUpdate(ctx, room)
		switch {
		case err != nil:
			return orNoRoomIfMissing(err)
		case r.Kind != "direct" && r.Kind != "self" && (r.Kind != "group" || role != "owner"):
			return ErrNotAllowed
		case r.Far:
			return ErrOnlyHere
		}
		return q.TalkSetExpiry(ctx, store.TalkSetExpiryParams{ID: room, ExpireSecs: seconds})
	})
	if err != nil {
		return err
	}
	return s.tellMembers(ctx, room)
}

// notExpiring refuses a chat whose messages expire, or did.
func notExpiring(ctx context.Context, q *store.Queries, room int64) error {
	if on, err := q.TalkExpires(ctx, room); err != nil {
		return orNoRoomIfMissing(err)
	} else if on {
		return ErrExpires
	}
	return nil
}

// FilesWith has the files uploaded for the person's message go when it
// does. The server cannot see them in a sealed message, so the device
// names them.
func (s *Service) FilesWith(ctx context.Context, p Person, room, seq int64, files []int64) error {
	return store.New(s.d.Pool).TalkFilesWith(ctx, store.TalkFilesWithParams{RoomID: room, Seq: seq, SenderID: p.ID, Files: files})
}

// Expire takes away the messages and files whose time has come, in every
// chat, and gives how many messages went.
func (s *Service) Expire(ctx context.Context) (int, error) {
	q := store.New(s.d.Pool)
	if _, err := q.TalkExpireFiles(ctx); err != nil {
		return 0, err
	}
	rooms, err := q.TalkRoomsExpiring(ctx)
	if err != nil {
		return 0, err
	}
	total := 0
	var failed error
	for _, room := range rooms {
		for {
			n, err := s.expireSome(ctx, room)
			total += n
			// One chat's trouble keeps no other from its turn.
			failed = errors.Join(failed, err)
			if err != nil || n < expireBatch {
				break
			}
		}
	}
	return total, failed
}

// expireSome takes up to expireBatch due messages out of one chat with all
// that hangs on them, and tells its members.
func (s *Service) expireSome(ctx context.Context, room int64) (int, error) {
	var seqs, roots []int64
	var following []store.TalkExpireThreadMembersRow
	var pins int64
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		// Under the room's lock no message can refer to one of these
		// meanwhile (TalkSend takes it too).
		if _, err := q.TalkRoomForUpdate(ctx, room); db.NotFound(err) {
			return nil
		} else if err != nil {
			return err
		}
		rows, err := q.TalkExpire(ctx, store.TalkExpireParams{RoomID: room, Lim: expireBatch})
		if err != nil || len(rows) == 0 {
			return err
		}
		for _, r := range rows {
			seqs = append(seqs, r.Seq)
			if r.Ref > 0 && !slices.Contains(roots, r.Ref) {
				roots = append(roots, r.Ref)
			}
		}
		if following, err = q.TalkExpireThreadMembers(ctx, store.TalkExpireThreadMembersParams{RoomID: room, Seqs: seqs}); err != nil {
			return err
		}
		if err := q.TalkExpireThreads(ctx, store.TalkExpireThreadsParams{RoomID: room, Seqs: seqs}); err != nil {
			return err
		}
		if err := q.TalkExpireReadReplies(ctx, store.TalkExpireReadRepliesParams{RoomID: room, Seqs: seqs, Roots: roots}); err != nil {
			return err
		}
		if pins, err = q.TalkExpirePins(ctx, store.TalkExpirePinsParams{RoomID: room, Seqs: seqs}); err != nil {
			return err
		}
		return q.TalkExpireRest(ctx, store.TalkExpireRestParams{RoomID: room, Seqs: seqs})
	})
	if err != nil || len(seqs) == 0 {
		return 0, err
	}
	return len(seqs), s.tellExpired(ctx, room, seqs, following, pins > 0)
}

// tellExpired tells a chat's members, each with how many messages are gone
// for them, and takes away the notifications that spoke of the messages.
func (s *Service) tellExpired(ctx context.Context, room int64, seqs []int64, following []store.TalkExpireThreadMembersRow, pins bool) error {
	q := store.New(s.d.Pool)
	members, err := q.TalkExpiredFor(ctx, room)
	if err != nil {
		return err
	}
	// Who removed nothing for themselves hears the same as the others; who
	// did has counts of their own.
	var same, everyone []int64
	var gone int64
	say := func(as int64, to []int64, n int64) error {
		groups, err := q.TalkRemovedByThread(ctx, store.TalkRemovedByThreadParams{RoomID: room, UserID: as, Seqs: seqs})
		for _, g := range groups {
			s.publish(ctx, to, event{T: "removed", Room: room, Seqs: g.Seqs, Root: g.Root, Replies: g.Replies, N: n})
		}
		return err
	}
	for _, m := range members {
		everyone = append(everyone, m.UserID)
		if !m.Own {
			same, gone = append(same, m.UserID), m.Gone
		} else if err := say(m.UserID, []int64{m.UserID}, m.Gone); err != nil {
			return err
		}
		if m.Read && s.d.Phones != nil {
			s.d.Phones.ChatRead(m.UserID, room)
		}
	}
	if len(same) > 0 {
		if err := say(0, same, gone); err != nil {
			return err
		}
	}
	if pins {
		s.pinsChanged(ctx, q, room, everyone)
	}
	if s.d.Notify == nil {
		return nil
	}
	of := map[int64][]int64{}
	for _, f := range following {
		of[f.RootSeq] = append(of[f.RootSeq], f.UserID)
	}
	for root, users := range of {
		if err := s.d.Notify.RemoveAt(ctx, users, notifications.KindTalk, threadLink(room, root)); err != nil {
			s.d.Log.WarnContext(ctx, "talk: an expired thread's notices not removed", "room", room, "err", err)
		}
	}
	return nil
}
