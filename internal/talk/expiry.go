package talk

import (
	"context"
	"errors"
	"math"
	"slices"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/notifications"
	"hearth/internal/ocm"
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
// In a chat between servers the host gives each message its time to go, and
// every server sweeps its own copy, so one that is cut off does too. A
// message that had expired before a server got it goes there as its place
// alone. Only with servers that say they do this (ocm.TalkExpiryType).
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
	// ErrExpires: a server that keeps its own copy of the chat does not
	// take away what expires (an older Hearth).
	ErrExpires = fault.New(409, "talk_expires", "The other server cannot take away messages that expire yet. It needs a newer Hearth")
)

// SetExpiry sets how long messages sent from now on stay in the chat: by
// either person of a direct chat, by a group's owner. The one who changed
// it says so in the chat from their device, as with the Copilot's switch.
func (s *Service) SetExpiry(ctx context.Context, p Person, role string, room int64, seconds int32) error {
	if !slices.Contains(expirySeconds, seconds) {
		return ErrBadExpiry
	}
	r, err := store.New(s.d.Pool).TalkRoom(ctx, room)
	switch {
	case err != nil:
		return orNoRoomIfMissing(err)
	case !r.Far:
		return s.setExpiry(ctx, role, room, seconds, nil)
	case r.Kind != "direct" && role != "owner":
		return ErrNotAllowed
	}
	if err := s.canFar(ctx, p.ID); err != nil {
		return err
	}
	if r.Host != "" {
		return s.sayExpiry(ctx, p.ID, room, seconds)
	}
	return s.setFarExpiry(ctx, role, room, seconds)
}

// sayExpiry sets it on the chat's host, whose answer sets it here.
func (s *Service) sayExpiry(ctx context.Context, user, room int64, seconds int32) error {
	f, err := store.New(s.d.Pool).TalkFarChat(ctx, store.TalkFarChatParams{UserID: user, RoomID: room})
	switch {
	case err != nil:
		return orNoRoomIfMissing(err)
	case f.State != "accepted":
		return ErrNotYet
	}
	if err := s.sweepThere(ctx, []string{f.Host}); err != nil {
		return err
	}
	if err := s.toldFar(ctx, user, f); err != nil {
		return err
	}
	_, err = s.say(ctx, user, room, f, farSay{Expire: &seconds}, false)
	return err
}

// setFarExpiry sets it for a chat with people of other servers numbered
// here, and tells those servers; one that is away hears it with the next
// message, which has its own time to go in any case.
func (s *Service) setFarExpiry(ctx context.Context, role string, room int64, seconds int32) error {
	var servers []string
	if seconds > 0 {
		var err error
		if servers, err = farServers(ctx, store.New(s.d.Pool), room); err != nil {
			return err
		}
		if err := s.sweepThere(ctx, servers); err != nil {
			return err
		}
	}
	if err := s.setExpiry(ctx, role, room, seconds, servers); err != nil {
		return err
	}
	s.background(ctx, "how long messages stay", func(ctx context.Context) error {
		return s.tellAll(ctx, room, "", farUpdate{Server: s.d.Servers.Host(), Room: room, Expire: &seconds})
	})
	return nil
}

// farServers are the other servers with people in a chat.
func farServers(ctx context.Context, q *store.Queries, room int64) ([]string, error) {
	members, err := q.TalkFarMembers(ctx, room)
	var out []string
	for _, m := range members {
		if m.Kind != "remote" {
			continue
		}
		id, err := ocm.ParseCloudID(addressIn(m.Username))
		if err != nil {
			return nil, ErrExpires // an address nobody can be asked at
		}
		if !slices.Contains(out, id.Server) {
			out = append(out, id.Server)
		}
	}
	return out, err
}

// sweepThere refuses servers that do not take away what expires.
func (s *Service) sweepThere(ctx context.Context, servers []string) error {
	for _, server := range servers {
		protocols, err := s.talkThere(ctx, ocm.CloudID{Server: server}.BaseURL())
		if err != nil {
			return err
		}
		if protocols[ocm.TalkExpiryType] == nil {
			return ErrExpires
		}
	}
	return nil
}

// setExpiry sets it in the database. asked are the other servers that said
// they take away what expires: with people of another one in the chat since,
// it is refused.
func (s *Service) setExpiry(ctx context.Context, role string, room int64, seconds int32, asked []string) error {
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		r, err := q.TalkRoomForUpdate(ctx, room)
		switch {
		case err != nil:
			return orNoRoomIfMissing(err)
		case r.Kind != "direct" && r.Kind != "self" && (r.Kind != "group" || role != "owner"):
			return ErrNotAllowed
		case r.Host != "":
			return ErrOnlyHere
		}
		if seconds > 0 {
			now, err := farServers(ctx, q, room)
			if err != nil {
				return err
			}
			if slices.ContainsFunc(now, func(server string) bool { return !slices.Contains(asked, server) }) {
				return ErrExpires
			}
		}
		return q.TalkSetExpiry(ctx, store.TalkSetExpiryParams{ID: room, ExpireSecs: seconds})
	})
	if err != nil {
		return err
	}
	return s.tellMembers(ctx, room)
}

// takeExpiry keeps how long messages stay in a chat, as its host says.
func (s *Service) takeExpiry(ctx context.Context, r store.TalkRoom, seconds int32, members []int64) error {
	if r.Host == "" || seconds == r.ExpireSecs || seconds < 0 || seconds > expirySeconds[len(expirySeconds)-1] {
		return nil
	}
	if err := store.New(s.d.Pool).TalkSetExpiry(ctx, store.TalkSetExpiryParams{ID: r.ID, ExpireSecs: seconds}); err != nil {
		return err
	}
	s.publish(ctx, members, event{T: "room", Room: r.ID})
	return nil
}

// gone says whether a message from another server has expired already.
func (m farMessage) gone() bool {
	return m.Kind == kindExpired || m.Expires != nil && !m.Expires.After(time.Now())
}

// takeGone keeps the place of such a message. A reply's is not kept: its
// thread's count of replies never had it.
func takeGone(ctx context.Context, q *store.Queries, room int64, m farMessage) error {
	if m.Ref > 0 || len(m.Client) != 16 {
		return q.TalkPassOver(ctx, store.TalkPassOverParams{ID: room, Seq: m.Seq})
	}
	return q.TalkPutExpired(ctx, store.TalkPutExpiredParams{RoomID: room, Seq: m.Seq, Num: m.Num, ClientID: m.Client, At: m.At})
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
	if err := q.TalkExpireCopies(ctx); err != nil {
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
			s.d.Phones.ChatRead(m.UserID, room, math.MaxInt64)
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
