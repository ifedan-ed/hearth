package talk

import (
	"context"
	"slices"
	"strings"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
)

// What an admin does with Talk's rooms (Administration > Talk > Chats,
// and `hearth talk`): make a group chat owned by someone else, with the
// members chosen, and give a chat's ownership to one of its members. A
// service that posts into a chat (a webhook, a bot) needs a room some
// person owns and the right people are in; and a chat whose owner left or
// moved on needs someone to own it again. Neither gives the admin
// anything of the room's messages: the admin is never a member, and a
// room made so starts with no keys, as any new room does (its first
// sender makes generation 1 for everyone in it).

// AdminRoom is a group chat as Administration lists it.
type AdminRoom struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Members  int32  `json:"members"`
	Standard bool   `json:"standard"`
	// Owner is the chat's owner; nil when the owner left it.
	Owner *Peer `json:"owner,omitempty"`
}

// likeEscape keeps a person's % and _ literal in an ILIKE pattern.
var likeEscape = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// AdminRooms is the group chats whose names hold q (the most recently
// used with no words), at most 20.
func (s *Service) AdminRooms(ctx context.Context, q string) ([]AdminRoom, error) {
	st := store.New(s.d.Pool)
	out := []AdminRoom{}
	add := func(id int64, name string, members int32, standard bool, owner int64, username, display string) {
		r := AdminRoom{ID: id, Name: name, Members: members, Standard: standard}
		if owner != 0 {
			r.Owner = &Peer{User: owner, Username: username, DisplayName: display}
		}
		out = append(out, r)
	}
	if q = strings.TrimSpace(q); q == "" {
		rows, err := st.TalkAdminRoomsRecent(ctx, 20)
		for _, r := range rows {
			add(r.ID, r.Name, r.Members, r.Standard, r.OwnerID, r.OwnerUsername, r.OwnerDisplayName)
		}
		return out, err
	}
	rows, err := st.TalkAdminRoomsNamed(ctx, store.TalkAdminRoomsNamedParams{Q: likeEscape.Replace(q), Lim: 20})
	for _, r := range rows {
		add(r.ID, r.Name, r.Members, r.Standard, r.OwnerID, r.OwnerUsername, r.OwnerDisplayName)
	}
	return out, err
}

// RoomMade is a group chat an admin makes for someone.
type RoomMade struct {
	// Owner owns it (an account, not a guest), and is in it.
	Owner int64
	Name  string
	// Members besides the owner.
	Members []int64
	// Standard: the room's kind; nil takes a group's default (Standard).
	Standard *bool
}

// MakeRoomFor makes a group chat owned by n.Owner with n.Members in it,
// as though the owner had made it, and writes it in the audit log as the
// admin's. Everyone in it hears of it at once (it is in their lists).
func (s *Service) MakeRoomFor(ctx context.Context, admin audit.Actor, n RoomMade) (int64, error) {
	if err := s.isOwnerKind(ctx, n.Owner); err != nil {
		return 0, err
	}
	nr := NewRoom{Kind: "group", Name: n.Name, Members: n.Members, Standard: n.Standard}
	id, err := s.CreateRoom(ctx, Person{ID: n.Owner}, nr)
	if err != nil {
		return 0, err
	}
	members := slices.DeleteFunc(slices.Compact(slices.Sorted(slices.Values(n.Members))), func(id int64) bool { return id == n.Owner })
	return id, audit.Record(ctx, store.New(s.d.Pool), admin, audit.TalkRoomMadeFor, audit.TalkRoomTarget(id),
		map[string]any{"owner": n.Owner, "members": members, "standard": nr.standardOf()})
}

// isOwnerKind refuses an owner who is not an enabled account of kind
// user: a guest owns nothing in Talk.
func (s *Service) isOwnerKind(ctx context.Context, uid int64) error {
	people, err := store.New(s.d.Pool).TalkPeople(ctx, []int64{uid})
	if err != nil {
		return err
	}
	if len(people) != 1 || people[0].Kind == "guest" {
		return ErrBadOwner
	}
	return nil
}

// SetOwner gives a group chat's ownership to one of its members (an
// account, not a guest); whoever owned it stays in it as a member. It is
// how a chat whose owner left gets one again, and how an admin hands a
// chat over. Under the room's lock; written in the audit log in the same
// transaction; the members' lists show the new owner at once.
func (s *Service) SetOwner(ctx context.Context, admin audit.Actor, room, uid int64) error {
	if err := s.isOwnerKind(ctx, uid); err != nil {
		return err
	}
	var everyone []int64
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		r, err := q.TalkRoomForUpdate(ctx, room)
		if err != nil {
			return orNoRoomIfMissing(err)
		}
		if r.Kind != "group" {
			return ErrNotGroup
		}
		if _, err := q.TalkMemberRole(ctx, store.TalkMemberRoleParams{RoomID: room, UserID: uid}); err != nil {
			if db.NotFound(err) {
				return ErrBadOwner
			}
			return err
		}
		before, err := q.TalkOwners(ctx, room)
		if err != nil {
			return err
		}
		if _, err := q.TalkSetOwner(ctx, store.TalkSetOwnerParams{RoomID: room, UserID: uid}); err != nil {
			return err
		}
		if everyone, err = q.TalkMemberIDs(ctx, room); err != nil {
			return err
		}
		return audit.Record(ctx, q, admin, audit.TalkOwnerChanged, audit.TalkRoomTarget(room), map[string]any{"from": before, "to": uid})
	})
	if err != nil {
		return err
	}
	s.publish(ctx, everyone, event{T: "room", Room: room})
	return nil
}
