package talk

import (
	"context"
	"slices"
	"strconv"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
)

// Rooms and their members. A room is direct (two people; one Standard
// and one Encrypted room per pair at most) or a group (named, with an owner). Making a room needs no keys:
// the first message's sender makes generation 1 (rotate is set on a new
// room), so a room can be started with people who have not opened Talk.

// maxMembers bounds a group made or grown in one request.
const maxMembers = 5000

// Authorize says whether the person is a member of the room: the access
// rule of every route that names a room (internal/httpapi, TalkRoom). It
// gives their role, and whether people of other servers are in the room.
func (s *Service) Authorize(ctx context.Context, uid, room int64) (Membership, error) {
	a, err := store.New(s.d.Pool).TalkMemberAccess(ctx, store.TalkMemberAccessParams{RoomID: room, UserID: uid})
	if db.NotFound(err) {
		return Membership{}, ErrNoRoom
	}
	return Membership(a), err
}

// Membership is what a member is in a room.
type Membership struct {
	Role string
	// Far: people of other servers are in it (servers.go); Elsewhere: one of
	// those servers numbers it.
	Far, Elsewhere bool
}

// NewRoom is a room to make.
type NewRoom struct {
	// Kind: "direct" or "group".
	Kind string
	// Name and Description of a group.
	Name        string
	Description string
	// Members besides the maker: one for a direct room; any number,
	// none too, for a group (people are added later).
	Members []int64
	// Open: who can find a group and join it by themselves.
	Open Openness
	// Standard: the room's kind (plain.go), chosen when it is made and
	// never changed. Nil takes the kind's default (StandardByDefault).
	Standard *bool
}

// StandardByDefault is a new room's kind when the maker chose none
// (Maintainer, 2026-12-04): a one-to-one chat is Encrypted; a group, and so
// one open to a team, is Standard.
func StandardByDefault(kind string) bool { return kind == "group" }

// standardOf is the kind a new room is made as.
func (n NewRoom) standardOf() bool {
	if n.Standard != nil {
		return *n.Standard
	}
	return StandardByDefault(n.Kind)
}

// A pair's direct rooms: at most one of each kind, Standard and
// Encrypted (Maintainer, 2026-12-09), held by the unique index
// talk_rooms_direct_pair_kind on the pair and the kind. Their keys
// (direct_key, itself unique, which Note to self's ON CONFLICT needs):
// the pair's first chat is "<low>:<high>", the key one chat per pair
// had before, so a release from before both kinds still finds it; a
// second chat, of the other kind, has its kind after the pair.

// directKey is the key of a pair's first direct room.
func directKey(a, b int64) string {
	low, high := pair(a, b)
	return low + ":" + high
}

// pair is the two ids as text, lower first: the first two fields of
// every key of the pair's direct rooms.
func pair(a, b int64) (low, high string) {
	if a > b {
		a, b = b, a
	}
	return strconv.FormatInt(a, 10), strconv.FormatInt(b, 10)
}

// secondKey is the key of a pair's second direct room, of kind standard.
func secondKey(a, b int64, standard bool) string {
	if standard {
		return directKey(a, b) + ":standard"
	}
	return directKey(a, b) + ":encrypted"
}

// pickDirect is the pair's room that a request for a direct chat means
// (decisions.md, "Two direct chats per pair"): the one of the kind asked
// for; with no kind asked, the one that exists, Standard first. False:
// none fits, so one is made.
func pickDirect(rooms []store.TalkDirectRoomsRow, want *bool) (int64, bool) {
	var found *store.TalkDirectRoomsRow
	for i, r := range rooms {
		switch {
		case want != nil && r.Standard == *want:
			return r.ID, true
		case want == nil && (found == nil || r.Standard):
			found = &rooms[i]
		}
	}
	if found == nil {
		return 0, false
	}
	return found.ID, true
}

// CreateRoom makes a room with the person as owner: a direct room (one
// of each kind per pair; one that exists already is given back as it
// is, pickDirect) or a group, which may start with the person alone
// (conversations.go).
func (s *Service) CreateRoom(ctx context.Context, p Person, n NewRoom) (int64, error) {
	members := slices.DeleteFunc(slices.Compact(slices.Sorted(slices.Values(n.Members))), func(id int64) bool { return id == p.ID })
	switch {
	case n.Kind == "direct" && (len(members) != 1 || n.Open != Openness{}), n.Kind == "group" && len(members) > maxMembers,
		n.Kind != "direct" && n.Kind != "group":
		return 0, ErrBadMembers
	}
	q := store.New(s.d.Pool)
	if len(members) > 0 {
		people, err := q.TalkPeople(ctx, members)
		if err != nil {
			return 0, err
		}
		if len(people) != len(members) {
			return 0, ErrBadMembers
		}
	}
	if n.Kind == "group" {
		return s.createGroup(ctx, p, n, members)
	}
	return s.openDirect(ctx, p, members[0], n)
}

// openDirect gives the pair's direct room that n means, making it when
// there is none. Two starts at once (both people, or two tabs) race on
// the keys' and the index's uniqueness: the one that lost looks again
// and finds the winner's room, or, when the winner made the other kind,
// makes its own as the pair's second.
func (s *Service) openDirect(ctx context.Context, p Person, peer int64, n NewRoom) (int64, error) {
	q := store.New(s.d.Pool)
	low, high := pair(p.ID, peer)
	for try := 0; ; try++ {
		rooms, err := q.TalkDirectRooms(ctx, store.TalkDirectRoomsParams{Low: low, High: high})
		if err != nil {
			return 0, err
		}
		if id, ok := pickDirect(rooms, n.Standard); ok {
			// Started again: back in the person's list if they had hidden it.
			return id, s.unhide(ctx, p, id)
		}
		standard := n.standardOf()
		key := directKey(p.ID, peer)
		if len(rooms) > 0 {
			key = secondKey(p.ID, peer, standard)
		}
		id, err := s.makeDirect(ctx, p, peer, key, standard)
		// Two lookups and a lost race at most: past that, something
		// other than a race is wrong, and it is said.
		if db.IsUniqueViolation(err) && try < 2 {
			continue
		}
		if err != nil {
			return 0, err
		}
		s.publish(ctx, []int64{peer, p.ID}, event{T: "room", Room: id})
		return id, nil
	}
}

// makeDirect makes a direct room under key with its two members.
func (s *Service) makeDirect(ctx context.Context, p Person, peer int64, key string, standard bool) (int64, error) {
	var id int64
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		r, err := q.TalkCreateRoom(ctx, store.TalkCreateRoomParams{Kind: "direct", DirectKey: &key, CreatedBy: &p.ID, Members: 2, Standard: standard})
		if err != nil {
			return err
		}
		id = r.ID
		if err := q.TalkAddMember(ctx, store.TalkAddMemberParams{RoomID: id, UserID: p.ID, Role: "owner"}); err != nil {
			return err
		}
		return q.TalkAddMember(ctx, store.TalkAddMemberParams{RoomID: id, UserID: peer, Role: "member"})
	})
	return id, err
}

// Member is one member as a room's details show them.
type Member struct {
	User        int64  `json:"user"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Guest       bool   `json:"guest"`
	Role        string `json:"role"`
	ReadSeq     int64  `json:"readSeq"`
	// Pending: no Talk keys yet, so they see the room without its
	// messages until they open Talk and a member's device answers.
	Pending bool `json:"pending"`
}

// Details is a room's members (the first 500, by name) and, in a
// Standard room, the guests who came by its link (guests.go).
type Details struct {
	Members []Member `json:"members"`
	Guests  []Guest  `json:"guests"`
	// People names everyone who is in the room or wrote in it, by sender
	// id (guests' negated), so the messages of who left keep their name.
	People map[int64]string `json:"people"`
}

// RoomDetails gives a room's members.
func (s *Service) RoomDetails(ctx context.Context, room int64) (Details, error) {
	rows, err := store.New(s.d.Pool).TalkMembers(ctx, store.TalkMembersParams{RoomID: room, Limit: 500})
	if err != nil {
		return Details{}, err
	}
	out := Details{Members: make([]Member, len(rows)), Guests: []Guest{}, People: map[int64]string{}}
	ids := make([]int64, len(rows))
	for i, r := range rows {
		if r.DisplayName == "" {
			r.DisplayName = addressIn(r.Username)
		}
		out.Members[i] = Member{User: r.UserID, Username: r.Username, DisplayName: r.DisplayName, Guest: r.Kind == "guest",
			Role: r.Role, ReadSeq: r.ReadSeq, Pending: !r.HasKeys && (r.Kind != "remote" || !r.Standard)}
		ids[i], out.People[r.UserID] = r.UserID, displayName(r.DisplayName, r.Username)
	}
	others, err := store.New(s.d.Pool).TalkOtherWriters(ctx, store.TalkOtherWritersParams{RoomID: room, Members: ids})
	if err != nil {
		return Details{}, err
	}
	for _, w := range others {
		out.People[w.SenderID] = "Deleted account"
		if w.Found {
			out.People[w.SenderID] = displayName(displayName(w.DisplayName, addressIn(w.Username)), w.Username)
		}
	}
	guests, err := store.New(s.d.Pool).TalkGuests(ctx, store.TalkGuestsParams{RoomID: room, Limit: 500})
	for _, g := range guests {
		out.Guests = append(out.Guests, Guest{ID: g.ID, Name: g.Name})
		out.People[-g.ID] = g.Name
	}
	return out, err
}

// GenWrap is a room key generation wrapped for one person.
type GenWrap struct {
	Gen  int32  `json:"gen"`
	Wrap []byte `json:"wrap"`
}

// Joiner is someone to add, with every generation wrapped for them by the
// adding member's device (they read the history from before they joined;
// Maintainer, 2026-11-28). Someone without Talk keys comes with no wraps.
type Joiner struct {
	User  int64     `json:"user"`
	Wraps []GenWrap `json:"wraps,omitempty"`
}

// checkWraps holds wraps to exactly one per generation 1..gen, each for
// the identity fp.
func checkWraps(wraps []GenWrap, gen int32, fp string) error {
	if int32(len(wraps)) != gen {
		return ErrStale
	}
	seen := make(map[int32]bool, len(wraps))
	for _, w := range wraps {
		if w.Gen < 1 || w.Gen > gen || seen[w.Gen] || !WrapFor(w.Wrap, fp) {
			return ErrBadKeys
		}
		seen[w.Gen] = true
	}
	return nil
}

// checkJoiner is checkWraps for somebody who comes in: with every
// generation if they have keys (fp) and the room has any, else none.
func checkJoiner(wraps []GenWrap, gen int32, fp string) error {
	if fp != "" && gen > 0 {
		return checkWraps(wraps, gen, fp)
	}
	if len(wraps) > 0 {
		return ErrBadKeys
	}
	return nil
}

// AddMembers adds people to a group. Under the room's lock, so the
// generation the wraps cover cannot move meanwhile.
func (s *Service) AddMembers(ctx context.Context, p Person, room int64, joiners []Joiner) error {
	if len(joiners) == 0 || len(joiners) > maxMembers {
		return ErrBadMembers
	}
	ids := make([]int64, len(joiners))
	for i, j := range joiners {
		ids[i] = j.User
	}
	q := store.New(s.d.Pool)
	far, err := q.TalkFarContacts(ctx, store.TalkFarContactsParams{UserID: p.ID, Ids: ids})
	if err != nil {
		return err
	}
	if len(far) > 0 {
		if err := s.addFar(ctx, p, room, far, joiners); err != nil {
			return err
		}
		of := func(id int64) bool {
			return slices.ContainsFunc(far, func(f store.TalkFarContactsRow) bool { return f.ID == id })
		}
		joiners = slices.DeleteFunc(slices.Clone(joiners), func(j Joiner) bool { return of(j.User) })
		if ids = slices.DeleteFunc(ids, of); len(ids) == 0 {
			return nil
		}
	}
	people, err := q.TalkPeople(ctx, ids)
	if err != nil {
		return err
	}
	if len(people) != len(slices.Compact(slices.Sorted(slices.Values(ids)))) {
		return ErrBadMembers
	}
	keys, err := q.TalkPublicKeys(ctx, ids)
	if err != nil {
		return err
	}
	fp := map[int64]string{}
	for _, k := range keys {
		fp[k.UserID] = k.Fingerprint
	}
	var everyone []int64
	reach := false
	err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		r, err := q.TalkRoomForUpdate(ctx, room)
		if err != nil {
			return err
		}
		if r.Kind != "group" {
			return ErrNotAllowed
		}
		if err := noneBanned(ctx, q, room, ids, ErrBannedPerson); err != nil {
			return err
		}
		if reach = r.Far; reach {
			for _, id := range ids {
				if err := s.canFar(ctx, id); err != nil {
					return err
				}
			}
		}
		for _, j := range joiners {
			if err := checkJoiner(j.Wraps, r.Gen, fp[j.User]); err != nil {
				return err
			}
			if err := q.TalkAddMember(ctx, store.TalkAddMemberParams{RoomID: room, UserID: j.User, Role: "member", ReadSeq: 0}); err != nil {
				return err
			}
			for _, w := range j.Wraps {
				if err := q.TalkInsertRoomKey(ctx, store.TalkInsertRoomKeyParams{RoomID: room, Gen: w.Gen, UserID: j.User, Wrap: w.Wrap}); err != nil {
					return err
				}
			}
		}
		if err := q.TalkCountMembers(ctx, room); err != nil {
			return err
		}
		everyone, err = q.TalkMemberIDs(ctx, room)
		return err
	})
	if err != nil {
		return err
	}
	s.publish(ctx, everyone, event{T: "room", Room: room})
	if reach {
		s.reach(room)
	}
	return nil
}

// RemoveMember takes someone out of a group: themselves (leaving) or, by
// its owner, anyone else. The next sender makes a new generation, so they
// open nothing sent after. Under the room's lock; the members and the one
// removed hear of it (the removed person's list drops the room).
func (s *Service) RemoveMember(ctx context.Context, p Person, role string, room, uid int64) error {
	if uid != p.ID && role != "owner" {
		return ErrNotAllowed
	}
	return s.takeOut(ctx, p, room, uid, false)
}

// takeOut is RemoveMember and Ban once allowed: with ban, a group of this
// server keeps them out from then on (bans.go).
func (s *Service) takeOut(ctx context.Context, p Person, room, uid int64, ban bool) error {
	var everyone []int64
	var r store.TalkRoom
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		var err error
		if r, err = q.TalkRoomForUpdate(ctx, room); err != nil {
			return orNoRoomIfMissing(err)
		}
		// Nobody leaves a direct chat or a Note to self.
		if r.Kind != "group" {
			return ErrNotAllowed
		}
		if ban && r.Host != "" {
			return ErrOnlyHere
		}
		n, err := q.TalkRemoveMember(ctx, store.TalkRemoveMemberParams{RoomID: room, UserID: uid})
		if err != nil || n == 0 {
			return orNoRoom(err)
		}
		if ban {
			if err := q.TalkBan(ctx, store.TalkBanParams{RoomID: room, UserID: uid}); err != nil {
				return err
			}
		}
		if err := q.TalkDeleteRequest(ctx, store.TalkDeleteRequestParams{RoomID: room, UserID: uid}); err != nil {
			return err
		}
		if err := q.TalkMarkRotate(ctx, room); err != nil {
			return err
		}
		if err := q.TalkCountMembers(ctx, room); err != nil {
			return err
		}
		everyone, err = q.TalkMemberIDs(ctx, room)
		return err
	})
	if err != nil {
		return err
	}
	s.publish(ctx, append(everyone, uid), event{T: "room", Room: room})
	s.leftRoom(ctx, room, uid)
	switch {
	case r.Host != "":
		s.sayLeft(ctx, r, s.addressHere(p.Username))
		return s.dropCopy(ctx, room)
	case r.Far:
		s.reach(room)
	}
	return nil
}

func orNoRoom(err error) error {
	if err == nil {
		return ErrNoRoom
	}
	return err
}

// AnswerRequest is a member's device giving a pending member every
// generation of the room, wrapped for their identity.
func (s *Service) AnswerRequest(ctx context.Context, p Person, room, uid int64, wraps []GenWrap) error {
	q := store.New(s.d.Pool)
	keys, err := q.TalkPublicKeys(ctx, []int64{uid})
	if err != nil {
		return err
	}
	if len(keys) != 1 {
		return ErrNoKeys
	}
	reach := false
	err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		r, err := q.TalkRoomForUpdate(ctx, room)
		if err != nil {
			return err
		}
		if _, err := q.TalkMemberRole(ctx, store.TalkMemberRoleParams{RoomID: room, UserID: uid}); err != nil {
			return orNoRoomIfMissing(err)
		}
		reach = between(r)
		if err := checkWraps(wraps, r.Gen, keys[0].Fingerprint); err != nil {
			return err
		}
		for _, w := range wraps {
			if err := q.TalkInsertRoomKey(ctx, store.TalkInsertRoomKeyParams{RoomID: room, Gen: w.Gen, UserID: uid, Wrap: w.Wrap}); err != nil {
				return err
			}
		}
		return q.TalkDeleteRequest(ctx, store.TalkDeleteRequestParams{RoomID: room, UserID: uid})
	})
	if err != nil {
		return err
	}
	s.publish(ctx, []int64{uid, p.ID}, event{T: "room", Room: room})
	if reach {
		s.reach(room)
	}
	return nil
}

func orNoRoomIfMissing(err error) error {
	if db.NotFound(err) {
		return ErrNoRoom
	}
	return err
}

// Peer is the other person of a direct room.
type Peer struct {
	User        int64          `json:"user"`
	Username    string         `json:"username"`
	DisplayName string         `json:"displayName"`
	Presence    *PresenceState `json:"presence,omitempty"`
	// Address is a person's of another server (name@server). State is then
	// "asked" while they have not answered, and "refused" when they do not
	// take messages; empty once they accepted.
	Address string `json:"address,omitempty"`
	State   string `json:"state,omitempty" enum:"asked,refused"`
}

// RoomView is one room in the list.
type RoomView struct {
	ID      int64     `json:"id"`
	Kind    string    `json:"kind"`
	Name    string    `json:"name"`
	Gen     int32     `json:"gen"`
	Rotate  bool      `json:"rotate"`
	LastSeq int64     `json:"lastSeq"`
	LastAt  time.Time `json:"lastAt"`
	Members int32     `json:"members"`
	ReadSeq int64     `json:"readSeq"`
	// Msgs is how many written messages (kind 1) the room has; Unread how
	// many of them come after the person's read point. Reactions count in
	// neither.
	Msgs   int64  `json:"msgs"`
	Unread int64  `json:"unread"`
	Role   string `json:"role"`
	// Last is the last message people wrote (sealed; the device opens it
	// for the list's line).
	Last *Message `json:"last,omitempty"`
	Peer *Peer    `json:"peer,omitempty"`
	// Waiting: the person lacks this room's keys (they joined before
	// having Talk keys) until a member's device gives them.
	Waiting bool `json:"waiting"`
	// Copilot: the Copilot is in this room (copilot.go).
	Copilot bool `json:"copilot"`
	// Standard: the server can read this room (plain.go); otherwise it is
	// Encrypted. Fixed when the room is made.
	Standard bool `json:"standard"`
	// Description, Open, Link and Picture: a group's (conversations.go).
	// Picture changes when the picture does (0: none); Link is the
	// token of its link, if it has one.
	Description string   `json:"description,omitempty"`
	Open        Openness `json:"open"`
	Link        string   `json:"link,omitempty"`
	Picture     int64    `json:"picture,omitempty"`
	// Call is the call going on in the room, if any (calls.go).
	Call *Call `json:"call,omitempty"`
	// ThreadUnread: replies the person has not read in the room's threads
	// they are in (threads.go); Scheduled and ScheduledStale: their
	// messages to send later here, and how many of them wait to be sealed
	// again (scheduled.go).
	// Favourite: among the person's favourites, listed first; PeerRead:
	// in a direct chat, how far the other person has read (the quiet
	// "read" mark under one's own messages).
	Favourite bool `json:"favourite"`
	// Muted: the person muted the chat (every device of theirs): its
	// thread replies bring no notification, and the apps leave it out of
	// their unread badge.
	Muted bool `json:"muted"`
	// Cleared: the person deleted the chat up to this message, and it came
	// back: a device drops what it still holds up to it. UnreadMark: they
	// marked it unread; Unread is then at least 1.
	Cleared    int64 `json:"cleared,omitempty"`
	UnreadMark bool  `json:"unreadMark,omitempty"`
	// Removed: how many of the room's messages are gone for the person:
	// those they removed for themselves (remove.go) and those that expired
	// (expiry.go); a device that knows of another number takes the set
	// again. Expire: how many seconds after they are sent messages expire
	// (absent: never).
	Removed        int64 `json:"removed,omitempty"`
	Expire         int32 `json:"expire,omitempty"`
	PeerRead       int64 `json:"peerRead,omitempty"`
	ThreadUnread   int64 `json:"threadUnread"`
	Scheduled      int64 `json:"scheduled"`
	ScheduledStale int64 `json:"scheduledStale"`
	// Pinned: the room has pinned messages (pins.go). A chat opened with
	// none asks for no pins: opening a room stays one request.
	Pinned bool `json:"pinned,omitempty"`
	// Elsewhere: one of those servers is the chat's own (servers.go), where
	// a group is named and its people are added and taken out.
	Elsewhere bool `json:"elsewhere,omitempty"`
	// Calls: in a room with people of other servers, that there can be calls
	// in it (farcalls.go).
	Calls bool `json:"calls,omitempty"`
	// Far: people of other servers are in the room. Polls, pins, bots, the
	// Copilot, a call's breakout rooms and cards of anything but a file shared with everybody in
	// it are refused there (talk_only_here).
	Far bool `json:"far,omitempty"`
	// Sealing: an Encrypted chat with people of other servers, and what
	// messages and keys name it and the person by (farkeys.go).
	Sealing *Sealing `json:"sealing,omitempty"`
}

// RoomKey is one of the person's wraps, with its generation's record.
type RoomKey struct {
	Room        int64  `json:"room"`
	Gen         int32  `json:"gen"`
	Wrap        []byte `json:"wrap"`
	Creator     int64  `json:"creator"`
	CreatorPgen int32  `json:"creatorPgen"`
	Commitment  []byte `json:"commitment"`
	Signature   []byte `json:"signature"`
}

// KeyRequest is a pending member the person's device can give keys to.
type KeyRequest struct {
	Room   int64  `json:"room"`
	User   int64  `json:"user"`
	Pgen   int32  `json:"pgen"`
	Public []byte `json:"public"`
}

// List is everything Talk's first screen needs, in one answer: the
// person's state, their rooms, the room keys their device lacks (added
// after keysAfter), the signing keys of the people in the lines shown,
// and the key requests their device can answer.
type List struct {
	Me       Me           `json:"me"`
	Rooms    []RoomView   `json:"rooms"`
	Keys     []RoomKey    `json:"keys"`
	KeysTo   int64        `json:"keysTo"`
	Signers  []Signer     `json:"signers"`
	Requests []KeyRequest `json:"requests"`
	// Calls: this server has calls (a LiveKit); the Call button shows.
	Calls bool `json:"calls"`
	// Asking: people of other servers who ask to chat, for the person to
	// accept or decline (far.go).
	Asking []Asking `json:"asking"`
}

// Rooms gives the person's list. Its statements do not grow with the
// number of rooms: the person, the rooms, the keys after n, the signers,
// the requests, the direct peers' presence switches and, with calls on,
// the calls going on.
func (s *Service) Rooms(ctx context.Context, p Person, keysAfter int64) (List, error) {
	me, err := s.MeOf(ctx, p)
	if err != nil {
		return List{}, err
	}
	q := store.New(s.d.Pool)
	rows, err := q.TalkRoomList(ctx, p.ID)
	if err != nil {
		return List{}, err
	}
	out := List{Me: me, Rooms: make([]RoomView, len(rows)), Keys: []RoomKey{}, Requests: []KeyRequest{}, KeysTo: keysAfter, Calls: s.CallsOn()}
	live, err := s.liveCalls(ctx, q, p.ID)
	if err != nil {
		return List{}, err
	}
	if out.Asking, err = s.Asked(ctx, p.ID); err != nil {
		return List{}, err
	}
	want := signersOf{}
	var peers []int64
	left := map[int64]bool{}
	if p.NoBetween {
		rows = slices.DeleteFunc(rows, func(r store.TalkRoomListRow) bool { return r.Far && !r.Standard })
		out.Rooms = out.Rooms[:len(rows)]
		out.Asking = slices.DeleteFunc(out.Asking, func(a Asking) bool { return a.Encrypted })
		if left, err = s.Between(ctx, p.ID); err != nil {
			return List{}, err
		}
	}
	for i, r := range rows {
		v := RoomView{ID: r.ID, Kind: r.Kind, Name: r.Name, Gen: r.Gen, Rotate: r.Rotate, LastSeq: r.LastSeq, LastAt: r.LastAt,
			Members: r.Members, ReadSeq: r.ReadSeq, Msgs: r.Msgs, Unread: max(0, r.Msgs-r.ReadMsgs-r.RemovedUnread), Role: r.Role, Waiting: r.Waiting, Copilot: r.Copilot, Standard: r.Standard,
			ThreadUnread: max(0, r.ThreadUnread), Scheduled: r.Scheduled, ScheduledStale: r.ScheduledStale,
			Favourite: r.Favourite, Muted: r.Muted, PeerRead: r.PeerRead, Pinned: r.Pinned, Far: r.Far, Elsewhere: r.Elsewhere}
		v.Cleared, v.UnreadMark, v.Removed, v.Expire = r.ClearedSeq, r.UnreadMark, r.Removed, r.ExpireSecs
		if r.UnreadMark {
			v.Unread = max(1, v.Unread)
		}
		v.Description, v.Picture, v.Open.Org = r.Description, pictureStamp(r.PictureAt), r.OpenOrg
		if r.OpenTeam != nil {
			v.Open.Team = *r.OpenTeam
		}
		if r.LinkToken != nil {
			v.Link = *r.LinkToken
		}
		if r.LastBody != nil {
			h := HeadOf(r.LastBody)
			v.Last = &Message{Room: r.ID, Seq: r.LastMsgSeq, Sender: r.LastSender, Kind: KindMessage, Gen: h.Generation, At: r.LastMsgAt, Body: r.LastBody}
			want.add(r.ID, r.LastSender, r.LastBody)
		}
		v.Calls = r.Far && out.Calls && (r.Host == "" || r.CallsUrl != "")
		if between := r.Far && !r.Standard; between {
			v.Sealing = &Sealing{Host: s.hostName(r.Host), Room: r.HostRoom, Me: r.Number}
			if r.Host == "" {
				v.Sealing.Room = r.ID
			}
		}
		if c, ok := live[r.ID]; ok {
			v.Call = &c
		}
		if r.PeerID != 0 {
			v.Peer = &Peer{User: r.PeerID, Username: r.PeerUsername, DisplayName: r.PeerDisplayName}
			if r.Far {
				v.Peer.Address = addressIn(r.PeerUsername)
				if v.Peer.DisplayName == "" {
					v.Peer.DisplayName = v.Peer.Address
				}
				if v.Peer.State = r.FarState; r.FarState == "accepted" {
					v.Peer.State = ""
				} else if r.FarState != "asked" {
					v.Peer.State = "refused"
				}
			}
			peers = append(peers, r.PeerID)
		}
		out.Rooms[i] = v
	}
	if me.Ready {
		keys, err := q.TalkRoomKeysAfter(ctx, store.TalkRoomKeysAfterParams{UserID: p.ID, N: keysAfter})
		if err != nil {
			return List{}, err
		}
		for _, k := range keys {
			out.KeysTo = max(out.KeysTo, k.N)
			if left[k.RoomID] {
				continue
			}
			out.Keys = append(out.Keys, RoomKey{Room: k.RoomID, Gen: k.Gen, Wrap: k.Wrap, Creator: k.CreatorID, CreatorPgen: k.CreatorPgen,
				Commitment: k.Commitment, Signature: k.Signature})
			w := signerOf{0, k.CreatorID, k.CreatorPgen}
			if k.Far {
				w.room = k.RoomID
			}
			want[w] = true
		}
		reqs, err := q.TalkOpenRequests(ctx, p.ID)
		if err != nil {
			return List{}, err
		}
		for _, r := range reqs {
			if left[r.RoomID] {
				continue
			}
			out.Requests = append(out.Requests, KeyRequest{Room: r.RoomID, User: r.UserID, Pgen: r.Pgen, Public: r.PublicBundle})
		}
	}
	if out.Signers, err = s.signers(ctx, want); err != nil {
		return List{}, err
	}
	pres, err := s.PresenceOf(ctx, peers)
	if err != nil {
		return List{}, err
	}
	for i := range out.Rooms {
		if pr := out.Rooms[i].Peer; pr != nil {
			st := pres[pr.User]
			pr.Presence = &st
		}
	}
	return out, nil
}

// Hide takes a direct chat or the person's Note to self out of their
// list (every device of theirs) until a new written message comes in it,
// as one puts away a conversation that is over; nothing is deleted, and
// the other person's list is untouched. Starting the chat again (New
// chat, Note to self) or a call in it brings it back at once. A group is
// left instead (RemoveMember).
func (s *Service) Hide(ctx context.Context, p Person, room int64) error {
	n, err := store.New(s.d.Pool).TalkHide(ctx, store.TalkHideParams{RoomID: room, UserID: p.ID})
	if err != nil {
		return err
	}
	if n == 0 {
		// The route has checked membership: the room is of another kind.
		return ErrNotHidable
	}
	s.publish(ctx, []int64{p.ID}, event{T: "room", Room: room})
	return nil
}

// unhide puts a room the person hid back in their list.
func (s *Service) unhide(ctx context.Context, p Person, room int64) error {
	if err := store.New(s.d.Pool).TalkUnhide(ctx, store.TalkUnhideParams{RoomID: room, UserID: p.ID}); err != nil {
		return err
	}
	s.publish(ctx, []int64{p.ID}, event{T: "room", Room: room})
	return nil
}

// SetMuted mutes a room for the person or not, on all their devices, and
// tells their other tabs and apps. Calls still ring in a muted chat: a
// call is someone reaching for the person now.
func (s *Service) SetMuted(ctx context.Context, p Person, room int64, on bool) error {
	n, err := store.New(s.d.Pool).TalkSetMuted(ctx, store.TalkSetMutedParams{RoomID: room, UserID: p.ID, Muted: on})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNoRoom
	}
	s.publish(ctx, []int64{p.ID}, event{T: "room", Room: room})
	return nil
}

// SetFavourite puts a room among the person's favourites (listed first)
// or takes it out, and tells their other tabs.
func (s *Service) SetFavourite(ctx context.Context, p Person, room int64, on bool) error {
	n, err := store.New(s.d.Pool).TalkSetFavourite(ctx, store.TalkSetFavouriteParams{RoomID: room, UserID: p.ID, Favourite: on})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNoRoom
	}
	s.publish(ctx, []int64{p.ID}, event{T: "room", Room: room})
	return nil
}
