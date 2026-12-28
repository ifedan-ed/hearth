package talk

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/ocm"
)

// Groups with people of other servers. A group lives on the server it was
// made on, its host: that is where people are added, taken out and the
// name and picture changed. Somebody there adds a person of another server
// they already chat with: the group is offered to that person's server as
// a chat is (far.go), which puts them in its copy without asking.
//
// Every change of the group counts up talk_rooms.rev. A follower that has
// not the last one is sent the whole of it (farGroup and all members), and
// its copy is made the same. The offer to a new member names a number
// first, so that a list of members made before it does not take them out
// again.

// farGroup is a group's name, description and picture.
type farGroup struct {
	Rev         int64  `json:"rev"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	PictureType string `json:"pictureType,omitempty"`
	Picture     []byte `json:"picture,omitempty"`
}

// farPictures are the picture types taken from another server.
var farPictures = []string{"image/webp", "image/png", "image/jpeg"}

// addFar adds people of other servers, contacts of the person who adds
// them, to a group. When one of the servers is away nobody is added.
// joiners has an Encrypted group's keys for them, as AddMembers takes them.
func (s *Service) addFar(ctx context.Context, p Person, room int64, people []store.TalkFarContactsRow, joiners []Joiner) error {
	if err := s.canFar(ctx, p.ID); err != nil {
		return err
	}
	q := store.New(s.d.Pool)
	r, err := q.TalkRoom(ctx, room)
	switch {
	case err != nil:
		return orNoRoomIfMissing(err)
	case r.Kind != "group":
		return ErrNotAllowed
	case r.Host != "":
		return ErrOnlyHere
	case !r.Standard && !r.Far && r.Gen > 0:
		return ErrStandardOnly
	case !r.Standard && (r.OpenOrg || r.OpenTeam != nil || r.LinkToken != nil):
		return ErrOnlyHere
	}
	expires, err := q.TalkExpires(ctx, room)
	if err != nil {
		return orNoRoomIfMissing(err)
	}
	if expires {
		var servers []string
		for _, f := range people {
			servers = append(servers, f.Server)
		}
		if err := s.sweepThere(ctx, servers); err != nil {
			return err
		}
	}
	ids := make([]int64, len(people))
	for i, f := range people {
		ids[i] = f.ID
		if !r.Standard {
			if err := s.takesTalk(ctx, ocm.CloudID{Server: f.Server}.BaseURL(), true); err != nil {
				return err
			}
		}
	}
	if err := noneBanned(ctx, q, room, ids, ErrBannedPerson); err != nil {
		return err
	}
	fp := map[int64]string{}
	if !r.Standard {
		keys, err := s.PublicKeys(ctx, ids)
		if err != nil {
			return err
		}
		for _, k := range keys {
			fp[k.User] = k.Fingerprint
		}
	}
	wraps := map[int64][]GenWrap{}
	for _, j := range joiners {
		wraps[j.User] = j.Wraps
	}
	// check says whether everybody comes with the keys of all there is, the
	// room's last generation being gen: before the servers are told, and
	// again when they are put in.
	check := func(gen int32) error {
		for _, id := range ids {
			if err := checkJoiner(wraps[id], gen, fp[id]); err != nil {
				return err
			}
		}
		return nil
	}
	if err := check(r.Gen); err != nil {
		return err
	}
	if !r.Far {
		// From now on everybody in it chats with other servers.
		if err := noCall(ctx, q, room); err != nil {
			return err
		}
		members, err := q.TalkMemberIDs(ctx, room)
		if err != nil {
			return err
		}
		for _, m := range members {
			if err := s.canFar(ctx, m); err != nil {
				return err
			}
		}
	}
	rev, err := q.TalkNextRev(ctx, room)
	if err != nil {
		return orNoRoomIfMissing(err)
	}
	var told []string
	for _, f := range people {
		to, err := ocm.ParseCloudID(addressIn(f.Username))
		if err == nil {
			err = s.offerChat(ctx, p.ID, to, room, r.Name, rev, !r.Standard)
		}
		if err != nil {
			return errors.Join(err, s.takeBack(ctx, room, told))
		}
		told = append(told, f.Server)
	}
	var everyone []int64
	err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		now, err := q.TalkRoomForUpdate(ctx, room)
		if err != nil {
			return orNoRoomIfMissing(err)
		}
		if !now.Standard && !now.Far && now.Gen > 0 {
			return ErrStandardOnly
		}
		// Banned, or its messages set to expire, meanwhile.
		if on, err := q.TalkExpires(ctx, room); err != nil {
			return err
		} else if on && !expires {
			return ErrExpires
		}
		if err := noneBanned(ctx, q, room, ids, ErrBannedPerson); err != nil {
			return err
		}
		if err := check(now.Gen); err != nil {
			return err
		}
		if err := q.TalkSetFar(ctx, room); err != nil {
			return err
		}
		for _, f := range people {
			if err := q.TalkAddMember(ctx, store.TalkAddMemberParams{RoomID: room, UserID: f.ID, Role: "member"}); err != nil {
				return err
			}
			for _, w := range wraps[f.ID] {
				if err := q.TalkInsertRoomKey(ctx, store.TalkInsertRoomKeyParams{RoomID: room, Gen: w.Gen, UserID: f.ID, Wrap: w.Wrap}); err != nil {
					return err
				}
			}
			if err := q.TalkAddFollower(ctx, store.TalkAddFollowerParams{RoomID: room, Server: f.Server}); err != nil {
				return err
			}
			if err := q.TalkDropGone(ctx, store.TalkDropGoneParams{Server: f.Server, Room: room}); err != nil {
				return err
			}
		}
		if err := q.TalkCountMembers(ctx, room); err != nil {
			return err
		}
		everyone, err = q.TalkMemberIDs(ctx, room)
		return err
	})
	if err != nil {
		return errors.Join(err, s.takeBack(ctx, room, told))
	}
	s.publish(ctx, everyone, event{T: "room", Room: room})
	s.reach(room)
	return nil
}

// takeBack tells servers offered a group that nobody of theirs came into
// it after all. One that has it already for others is put right by the
// next change.
func (s *Service) takeBack(ctx context.Context, room int64, servers []string) error {
	q := store.New(s.d.Pool)
	for _, server := range servers {
		if _, err := q.TalkFollower(ctx, store.TalkFollowerParams{RoomID: room, Server: server}); db.NotFound(err) {
			if err := q.TalkAddGone(ctx, store.TalkAddGoneParams{Server: server, Room: room}); err != nil {
				return err
			}
		}
	}
	s.background(ctx, "a group not joined", s.tellGone)
	return nil
}

// invited puts somebody here in a group of another server, added by far,
// whom they chat with. From anybody else it is dropped, and the server
// hears nothing of it.
func (s *Service) invited(ctx context.Context, user int64, far store.TalkFarPersonRow, hostRoom int64, o offer) error {
	c, err := store.New(s.d.Pool).TalkContact(ctx, store.TalkContactParams{UserID: user, FarID: far.ID})
	if err != nil && !db.NotFound(err) {
		return err
	}
	if err != nil || c.State != "accepted" {
		s.d.Log.InfoContext(ctx, "talk: a group offered dropped: they do not chat")
		return nil
	}
	name, _, err := checkAbout(o.Name, "")
	if err != nil {
		return errOffer
	}
	var room int64
	for try := 0; ; try++ {
		err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
			r, err := q.TalkRoomByHost(ctx, store.TalkRoomByHostParams{Host: far.Server, HostRoom: hostRoom})
			if room = r.ID; db.NotFound(err) {
				room, err = q.TalkCreateFarGroup(ctx, store.TalkCreateFarGroupParams{Name: name, Standard: !o.Protocol.Talk.Encrypted, Host: far.Server, HostRoom: hostRoom})
			} else if err == nil && (r.Kind != "group" || r.Standard == o.Protocol.Talk.Encrypted) {
				return errOffer
			}
			if err != nil {
				return err
			}
			if err := q.TalkAddMember(ctx, store.TalkAddMemberParams{RoomID: room, UserID: user, Role: "member"}); err != nil {
				return err
			}
			if err := q.TalkCountMembers(ctx, room); err != nil {
				return err
			}
			return q.TalkHasRev(ctx, store.TalkHasRevParams{ID: room, Rev: o.Protocol.Talk.Rev})
		})
		// Two of them added at once, and the other made the copy first; or a
		// copy nobody came into is being deleted.
		if !db.IsUniqueViolation(err) && !db.IsForeignKeyViolation(err) || try > 1 {
			break
		}
	}
	if err != nil {
		return err
	}
	return s.tellMembers(ctx, room)
}

// takeGroup makes the copy of a group the same as on its host.
func (s *Service) takeGroup(ctx context.Context, r store.TalkRoom, u farUpdate) error {
	g := u.Group
	if g.Rev <= r.Rev {
		return nil
	}
	name, description, err := checkAbout(g.Name, g.Description)
	if err != nil {
		return ErrBadMessage
	}
	who, err := s.people(ctx, r.ID)
	if err != nil {
		return err
	}
	roles := map[int64]string{}
	var gone []string
	for _, m := range u.Members {
		p, ok := who.find(m.Address)
		if !ok {
			id, err := ocm.ParseCloudID(m.Address)
			if err != nil {
				continue
			}
			if ocm.SameServer(id.Server, s.d.Servers.Host()) {
				gone = append(gone, m.Address) // they left, and the host has not heard
				continue
			}
			far, err := s.farPerson(ctx, id, "", "")
			if err != nil {
				return err
			}
			p.UserID, p.Kind = far.ID, "remote"
		}
		roles[p.UserID] = "member"
		if p.Kind == "remote" && m.Role == "owner" {
			roles[p.UserID] = "owner"
		}
	}
	var everyone, out []int64
	err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		now, err := q.TalkRoomForUpdate(ctx, r.ID)
		if err != nil {
			return orNoRoomIfMissing(err)
		}
		if g.Rev <= now.Rev {
			return nil
		}
		if err := q.TalkSetAbout(ctx, store.TalkSetAboutParams{ID: r.ID, Name: name, Description: description}); err != nil {
			return err
		}
		pic, err := q.TalkPicture(ctx, r.ID)
		if err != nil && !db.NotFound(err) {
			return err
		}
		switch keep := len(g.Picture) > 0 && len(g.Picture) <= MaxPicture && slices.Contains(farPictures, g.PictureType); {
		case keep && !bytes.Equal(pic.Data, g.Picture):
			err = q.TalkPutPicture(ctx, store.TalkPutPictureParams{ID: r.ID, Mime: g.PictureType, Data: g.Picture})
		case !keep && len(pic.Data) > 0:
			err = q.TalkDeletePicture(ctx, r.ID)
		default:
			err = nil
		}
		if err != nil {
			return err
		}
		had, err := q.TalkMemberIDs(ctx, r.ID)
		if err != nil {
			return err
		}
		for _, id := range had {
			if roles[id] == "" {
				out = append(out, id)
				if _, err := q.TalkRemoveMember(ctx, store.TalkRemoveMemberParams{RoomID: r.ID, UserID: id}); err != nil {
					return err
				}
			}
		}
		for id, role := range roles {
			if !slices.Contains(had, id) {
				err = q.TalkAddMember(ctx, store.TalkAddMemberParams{RoomID: r.ID, UserID: id, Role: role})
			} else {
				err = q.TalkMemberRoleSet(ctx, store.TalkMemberRoleSetParams{RoomID: r.ID, UserID: id, Role: role})
			}
			if err != nil {
				return err
			}
		}
		if len(out) > 0 {
			// The next message is under a key they do not have, whatever the
			// host says of it.
			if err := q.TalkMarkRotate(ctx, r.ID); err != nil {
				return err
			}
		}
		if err := q.TalkCountMembers(ctx, r.ID); err != nil {
			return err
		}
		if err := q.TalkHasRev(ctx, store.TalkHasRevParams{ID: r.ID, Rev: g.Rev}); err != nil {
			return err
		}
		everyone, err = q.TalkMemberIDs(ctx, r.ID)
		return err
	})
	if err != nil {
		return err
	}
	s.publish(ctx, everyone, event{T: "room", Room: r.ID})
	if len(out) > 0 {
		s.roomGone(ctx, out, r.ID)
	}
	for _, address := range gone {
		s.sayLeft(ctx, r, address)
	}
	return nil
}

// sayLeft tells a group's host that somebody here left it. When the host
// is away, it hears so at its next change of the group, which names them.
func (s *Service) sayLeft(ctx context.Context, r store.TalkRoom, address string) {
	s.background(ctx, "somebody left a group", func(ctx context.Context) error {
		a := answer{NotificationType: "SHARE_DECLINED", ResourceType: OfferType, ProviderID: itoa(r.HostRoom)}
		a.Notification.Message, a.Notification.File.ProviderID, a.Notification.User = a.NotificationType, a.ProviderID, address
		_, _, err := s.d.Servers.Post(ctx, ocm.CloudID{Server: r.Host}.BaseURL(), "/notifications", a)
		return err
	})
}

// dropCopy deletes the copy of another server's group that nobody here is
// in any more, unless somebody who wrote in it is under a legal hold.
func (s *Service) dropCopy(ctx context.Context, room int64) error {
	return db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		if _, err := q.TalkRoomForUpdate(ctx, room); err != nil {
			return orNoRoomIfMissing(err)
		}
		members, err := q.TalkFarMembers(ctx, room)
		if err != nil || slices.ContainsFunc(members, func(m store.TalkFarMembersRow) bool { return m.Kind != "remote" }) {
			return err
		}
		if held, err := q.TalkRoomHeld(ctx, room); err != nil || held {
			return err
		}
		_, err = q.TalkDeleteRoom(ctx, room)
		return err
	})
}

// goneFar hears that a chat was deleted on the server that numbered it. A
// group's copy goes too; while somebody in it is under a legal hold it is
// refused, and the other server asks again. What was said between two
// people stays.
func (s *Service) goneFar(ctx context.Context, from ocm.Request, a answer) error {
	host, err := ocm.ParseCloudID("chat@" + a.SenderDomain)
	room, rerr := strconv.ParseInt(a.ProviderID, 10, 64)
	if err != nil || rerr != nil {
		return ErrNoRoom
	}
	if signed, err := s.d.Servers.Proven(ctx, from, host.BaseURL()); err != nil || !signed {
		return ocm.ErrNotProven
	}
	q := store.New(s.d.Pool)
	r, err := q.TalkRoomByHost(ctx, store.TalkRoomByHostParams{Host: serverName(host.Server), HostRoom: room})
	if db.NotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if r.Kind == "direct" {
		return s.endFar(ctx, r.ID)
	}
	members, err := q.TalkMemberIDs(ctx, r.ID)
	if err != nil {
		return err
	}
	if held, err := q.TalkRoomHeld(ctx, r.ID); err != nil {
		return err
	} else if held {
		return errRoomHeld
	}
	if _, err := q.TalkDeleteRoom(ctx, r.ID); err != nil {
		return err
	}
	s.roomGone(ctx, members, r.ID)
	return nil
}

// tellGone tells other servers of the chats deleted here that they have a
// copy of (talk_gone).
func (s *Service) tellGone(ctx context.Context) error {
	q := store.New(s.d.Pool)
	rows, err := q.TalkGone(ctx)
	if err != nil {
		return err
	}
	away := map[string]bool{}
	for _, g := range rows {
		if away[g.Server] {
			continue
		}
		a := answer{NotificationType: "SHARE_UNSHARED", SenderDomain: s.d.Servers.Host(), ResourceType: OfferType, ProviderID: itoa(g.Room)}
		a.Notification.Message, a.Notification.File.ProviderID = a.NotificationType, a.ProviderID
		status, _, perr := s.d.Servers.Post(ctx, ocm.CloudID{Server: g.Server}.BaseURL(), "/notifications", a)
		if perr == nil && status < 300 {
			err = errors.Join(err, q.TalkDropGone(ctx, store.TalkDropGoneParams(g)))
			continue
		}
		if away[g.Server] = perr != nil; perr == nil {
			perr = fmt.Errorf("answered %d", status)
		}
		s.d.Log.WarnContext(ctx, "talk: another server not told that a chat is gone", "room", g.Room, "err", perr)
		err = errors.Join(err, q.TalkGoneAway(ctx, store.TalkGoneAwayParams(g)))
	}
	return err
}

// endFar: the other person of a direct chat is not there any more. What
// was said stays here.
func (s *Service) endFar(ctx context.Context, room int64) error {
	q := store.New(s.d.Pool)
	members, err := q.TalkFarMembers(ctx, room)
	if err != nil {
		return err
	}
	var here, there int64
	for _, m := range members {
		if m.Kind == "remote" {
			there = m.UserID
		} else {
			here = m.UserID
		}
	}
	if err := q.TalkSetContact(ctx, store.TalkSetContactParams{UserID: here, FarID: there, State: "refused", Told: true}); err != nil {
		return err
	}
	s.publish(ctx, []int64{here}, event{T: "room", Room: room})
	return nil
}

// leftFar: a server says it does not have the chat any more, so the people
// there are gone from it.
func (s *Service) leftFar(ctx context.Context, room int64, server string) error {
	var everyone []int64
	kind := ""
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		r, err := q.TalkRoomForUpdate(ctx, room)
		if err != nil {
			return orNoRoomIfMissing(err)
		}
		kind = r.Kind
		if err := q.TalkDropFollower(ctx, store.TalkDropFollowerParams{RoomID: room, Server: server}); err != nil || kind != "group" {
			return err
		}
		if everyone, err = q.TalkMemberIDs(ctx, room); err != nil {
			return err
		}
		left, err := q.TalkFarMembersOf(ctx, store.TalkFarMembersOfParams{RoomID: room, Server: server})
		if err != nil {
			return err
		}
		for _, id := range left {
			if _, err := q.TalkRemoveMember(ctx, store.TalkRemoveMemberParams{RoomID: room, UserID: id}); err != nil {
				return err
			}
			if err := q.TalkDeleteRequest(ctx, store.TalkDeleteRequestParams{RoomID: room, UserID: id}); err != nil {
				return err
			}
		}
		if err := q.TalkMarkRotate(ctx, room); err != nil {
			return err
		}
		if err := q.TalkCountMembers(ctx, room); err != nil {
			return err
		}
		return q.TalkNotFar(ctx, room)
	})
	if err != nil {
		return err
	}
	if kind != "group" {
		return s.endFar(ctx, room)
	}
	s.publish(ctx, everyone, event{T: "room", Room: room})
	s.reach(room)
	return nil
}

// farPeople are the members of a chat by address, in lower case.
type farPeople map[string]store.TalkFarMembersRow

// people reads them.
func (s *Service) people(ctx context.Context, room int64) (farPeople, error) {
	members, err := store.New(s.d.Pool).TalkFarMembers(ctx, room)
	who := make(farPeople, len(members))
	for _, m := range members {
		who[strings.ToLower(s.address(m.Username))] = m
	}
	return who, err
}

// address is a username's, of here or of another server.
func (s *Service) address(username string) string {
	if a := addressIn(username); a != "" {
		return a
	}
	return s.addressHere(username)
}

func (w farPeople) find(address string) (store.TalkFarMembersRow, bool) {
	id, err := ocm.ParseCloudID(address)
	if err != nil {
		return store.TalkFarMembersRow{}, false
	}
	m, ok := w[strings.ToLower(id.User)+"@"+serverName(id.Server)]
	return m, ok
}

// locals are those of this server.
func (w farPeople) locals() []int64 {
	var out []int64
	for _, m := range w {
		if m.Kind != "remote" {
			out = append(out, m.UserID)
		}
	}
	return out
}

func (w farPeople) ids() []int64 {
	out := make([]int64, 0, len(w))
	for _, m := range w {
		out = append(out, m.UserID)
	}
	return out
}
