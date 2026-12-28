package talk

import (
	"context"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/notifications"
)

// "Delete for me" (docs/decisions.md): messages a person removes for
// themselves, anyone's, one or many at once. The server leaves them, and
// what refers to them, out of all it gives that person, on every device
// (talk_removed); the others keep them and are not told. It goes by the
// messages' numbers, so it is the same in an Encrypted and a Standard
// room, and nothing leaves the server, so a legal hold does not matter.
//
// Devices that keep messages follow in two ways: the event "removed" as
// it happens, and, after being offline, the list's count per room
// (RoomView.Removed), which differs from what the device holds when it
// missed one: it then takes the room's whole set (Removed).

// Remove removes messages of the room for the person and gives how many
// of the room they have removed in all. Safe to repeat: a message removed
// before, or that there is no more, is passed over.
func (s *Service) Remove(ctx context.Context, p Person, room int64, seqs []int64) (int64, error) {
	var threads []int64
	var groups []store.TalkRemovedByThreadRow
	var total int64
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		fresh, err := q.TalkRemove(ctx, store.TalkRemoveParams{UserID: p.ID, RoomID: room, Seqs: seqs})
		if err != nil {
			return err
		}
		if len(fresh) > 0 {
			if threads, err = q.TalkRemoveThreads(ctx, store.TalkRemoveThreadsParams{RoomID: room, UserID: p.ID, Seqs: fresh}); err != nil {
				return err
			}
			if err := q.TalkRemoveReadReplies(ctx, store.TalkRemoveReadRepliesParams{RoomID: room, UserID: p.ID, Seqs: fresh}); err != nil {
				return err
			}
			if groups, err = q.TalkRemovedByThread(ctx, store.TalkRemovedByThreadParams{RoomID: room, UserID: p.ID, Seqs: fresh}); err != nil {
				return err
			}
		}
		total, err = q.TalkRemovedCount(ctx, store.TalkRemovedCountParams{UserID: p.ID, RoomID: room})
		return err
	})
	if err != nil {
		return 0, err
	}
	for _, g := range groups {
		s.publish(ctx, []int64{p.ID}, event{T: "removed", Room: room, Seqs: g.Seqs, Root: g.Root, Replies: g.Replies, N: total})
	}
	// The bell's notices of threads that went with their first message.
	for _, root := range threads {
		if s.d.Notify == nil {
			break
		}
		if err := s.d.Notify.RemoveAt(ctx, []int64{p.ID}, notifications.KindTalk, threadLink(room, root)); err != nil {
			s.d.Log.WarnContext(ctx, "talk: a removed thread's notices not removed", "room", room, "err", err)
		}
	}
	return total, nil
}

// Removed gives the numbers of all the messages of the room the person
// removed for themselves, in order.
// With of, instead which of those messages are gone for them in any way
// (expired, deleted, removed): a reply's quote goes with the message it
// quotes, and in an Encrypted chat only a device sees which that is.
func (s *Service) Removed(ctx context.Context, user, room int64, of []int64) ([]int64, error) {
	if len(of) > 0 {
		return store.New(s.d.Pool).TalkGoneOf(ctx, store.TalkGoneOfParams{UserID: user, RoomID: room, Seqs: of})
	}
	return store.New(s.d.Pool).TalkRemovedSeqs(ctx, store.TalkRemovedSeqsParams{UserID: user, RoomID: room})
}
