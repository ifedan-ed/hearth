package talk

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
)

// Threads (docs/plans/talk.md, "Threads and send later"): a thread is the
// replies to one written message of the chat, its root. A reply is a
// written message whose header's reference names the root, so the server
// files it under its thread without reading it, as it does a reaction
// under its message. TalkSend keeps the thread's count and who is in it
// (the root's writer and everyone who replied) in the same statement as
// the reply; replies never count as the room's unread, only the thread's.
// The people in a thread are told of new replies once per burst, a
// little after the first (talk.thread_notify), never per reply.

// ThreadNotifyKind is the job that tells a thread's people of replies
// they have not read; ThreadNotifyAfter how long after a reply it runs,
// so a burst of replies is one notification.
const (
	ThreadNotifyKind  = "talk.thread_notify"
	ThreadNotifyAfter = 15 * time.Second
)

// ThreadPage is a thread as a device opens it: the root, the replies and
// the reactions on them after a point, oldest first, with their senders'
// keys; the thread's count and the person's unread in it.
type ThreadPage struct {
	Page
	Replies int64 `json:"replies"`
	Unread  int64 `json:"unread"`
	// In: the person is in the thread (they wrote its root or replied).
	In bool `json:"in"`
}

// Thread gives a page of a thread after seq (0: from its root).
func (s *Service) Thread(ctx context.Context, user, room, root, after int64, limit int) (ThreadPage, error) {
	q := store.New(s.d.Pool)
	out := ThreadPage{Page: Page{Messages: []Message{}}}
	rows, err := q.TalkThreadMessages(ctx, store.TalkThreadMessagesParams{RoomID: room, UserID: user, After: after, Root: root, Lim: int32(limit + 1)})
	if err != nil {
		return ThreadPage{}, err
	}
	want := signersOf{}
	for i, r := range rows {
		if i == limit {
			out.More = true
			break
		}
		out.Messages = append(out.Messages, Message{Room: room, Seq: r.Seq, Sender: r.SenderID, Kind: r.Kind, Ref: r.Ref, Gen: r.Gen, At: r.CreatedAt, Body: r.Body})
		want.add(room, r.SenderID, r.Body)
	}
	if after == 0 && (len(out.Messages) == 0 || out.Messages[0].Seq != root || out.Messages[0].Kind != KindMessage || out.Messages[0].Ref != 0) {
		return ThreadPage{}, ErrNoThread
	}
	t, err := q.TalkThread(ctx, store.TalkThreadParams{UserID: user, RoomID: room, Root: root})
	switch {
	case db.NotFound(err):
		// A message nobody has replied to yet: a thread of none.
	case err != nil:
		return ThreadPage{}, err
	default:
		out.Replies, out.In = t.Replies, t.ReadReplies >= 0
		if out.In {
			out.Unread = max(0, t.Replies-t.ReadReplies)
		}
	}
	out.Signers, err = s.signers(ctx, want)
	return out, err
}

// MyThread is one thread the person is in, as the Threads view lists it:
// its room, root (sealed, for its line), count, unread and last reply.
type MyThread struct {
	Room    int64     `json:"room"`
	Root    Message   `json:"root"`
	Replies int64     `json:"replies"`
	Unread  int64     `json:"unread"`
	LastAt  time.Time `json:"lastAt"`
}

// MyThreads lists the threads the person is in, in the rooms they are
// still in, the most recent reply first: two statements.
func (s *Service) MyThreads(ctx context.Context, p Person) ([]MyThread, []Signer, error) {
	rows, err := store.New(s.d.Pool).TalkMyThreads(ctx, p.ID)
	if err != nil {
		return nil, nil, err
	}
	if p.NoBetween {
		left, err := s.Between(ctx, p.ID)
		if err != nil {
			return nil, nil, err
		}
		rows = slices.DeleteFunc(rows, func(r store.TalkMyThreadsRow) bool { return left[r.RoomID] })
	}
	out := make([]MyThread, len(rows))
	want := signersOf{}
	for i, r := range rows {
		out[i] = MyThread{Room: r.RoomID, Replies: r.Shown, Unread: min(max(0, r.Replies-r.ReadReplies), r.Shown), LastAt: r.LastAt,
			Root: Message{Room: r.RoomID, Seq: r.RootSeq, Sender: r.SenderID, Kind: KindMessage, Gen: r.Gen, At: r.CreatedAt, Body: r.Body}}
		want.add(r.RoomID, r.SenderID, r.Body)
	}
	signers, err := s.signers(ctx, want)
	return out, signers, err
}

// ThreadRead marks every reply of a thread the person is in as read and
// tells their other devices; its notice in the bell is read with it. A
// thread they are not in has nothing to mark: no error.
func (s *Service) ThreadRead(ctx context.Context, user, room, root int64) error {
	_, err := store.New(s.d.Pool).TalkThreadRead(ctx, store.TalkThreadReadParams{RoomID: room, Root: root, UserID: user})
	if db.NotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	s.publish(ctx, []int64{user}, event{T: "thread_read", Room: room, Root: root})
	s.bellRead(ctx, user, threadLink(room, root), threadNews)
	return nil
}

// threadKey is the key of a thread's notify job.
func threadKey(room, root int64) string { return fmt.Sprintf("%d:%d", room, root) }

// threadNews begins the subject of a thread's notice in the bell, and
// threadLink is where it leads; reading the thread finds it by both.
const threadNews = "New replies in a thread"

func threadLink(room, root int64) string {
	return fmt.Sprintf("/talk/r/%d?thread=%d", room, root)
}

// replied has the thread's people told of a reply a little later: one
// keyed job per thread, so a burst of replies is one job, moved on by
// each.
func (s *Service) replied(ctx context.Context, room, root int64) {
	if s.d.Jobs == nil {
		return
	}
	if _, err := s.d.Jobs.Enqueue(ctx, ThreadNotifyKind, threadKey(room, root), map[string]string{"key": threadKey(room, root)}, time.Now().Add(ThreadNotifyAfter)); err != nil {
		s.d.Log.Warn("talk: thread notice not queued", "room", room, "err", err)
	}
}

// NotifyThread tells each person in a thread who has replies they have
// neither read nor been told of, once: the job ThreadNotifyKind, keyed
// "<room>:<root>". The notification names the room, never a message:
// the server cannot read one.
func (s *Service) NotifyThread(ctx context.Context, key string) error {
	a, b, ok := strings.Cut(key, ":")
	room, err1 := strconv.ParseInt(a, 10, 64)
	root, err2 := strconv.ParseInt(b, 10, 64)
	if !ok || err1 != nil || err2 != nil || s.d.Notify == nil {
		return nil
	}
	q := store.New(s.d.Pool)
	r, err := q.TalkRoomName(ctx, room)
	if db.NotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	who, err := q.TalkThreadToNotify(ctx, store.TalkThreadToNotifyParams{RoomID: room, Root: root})
	if err != nil {
		return err
	}
	subject := threadNews
	if r.Kind != "direct" && r.Name != "" {
		subject = threadNews + " in " + r.Name
	}
	for _, w := range who {
		announce, err := s.d.Notify.Notify(ctx, nil, w.UserID, "talk", subject, threadLink(room, root))
		if err != nil {
			// All of them count as told already: a retry would find nobody.
			s.d.Log.WarnContext(ctx, "talk: somebody not told of a thread's replies", "room", room, "user", w.UserID, "err", err)
			continue
		}
		announce()
	}
	return nil
}
