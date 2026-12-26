package talk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/ocm"
)

// What the servers of a chat between servers say to each other
// (docs/talk-servers.md). The server the chat was started on, its host,
// numbers the messages. It sends them to the others in that order, and
// every server keeps its own copy with those numbers, so that references,
// read points and searches are the same everywhere and nothing waits for
// another server but sending. Two calls carry it, both signed
// (internal/ocm):
//
//	host to follower   POST <endPoint>/talk/update   what is new in the chat
//	follower to host   POST <endPoint>/talk/say      what somebody there does
//
// The host keeps how far each follower has the chat (talk_followers) and
// sends all after that: at once, and again each minute while a server has
// not all of it (FarSweep). A message a follower has already is passed
// over, so sending twice does no harm.

const (
	// farBatch and farBytes bound the messages of one update.
	farBatch = 100
	farBytes = 512 << 10
	// FarBody is the largest body of the two calls.
	FarBody = 1 << 20
	// FarSweepKind is the job of FarSweep.
	FarSweepKind = "talk.servers"
)

// farMessage is a message as servers give it to each other: as in
// talk_messages, but for its sender, who is an address ("": the server
// wrote it).
type farMessage struct {
	Seq     int64     `json:"seq,omitempty"`
	Num     int64     `json:"num,omitempty"`
	At      time.Time `json:"at,omitzero"`
	From    string    `json:"from,omitempty"`
	Kind    int16     `json:"kind"`
	Ref     int64     `json:"ref,omitempty"`
	Client  []byte    `json:"client"`
	Payload []byte    `json:"payload"`
}

// farMember is somebody in the chat: their name, and how far they read.
type farMember struct {
	Address     string `json:"address"`
	DisplayName string `json:"displayName"`
	Read        int64  `json:"read"`
}

// farUpdate is what is new in a chat: the messages after one the follower
// has, in order.
type farUpdate struct {
	// Server is the host, Room the chat's number there.
	Server   string       `json:"server"`
	Room     int64        `json:"room"`
	After    int64        `json:"after"`
	Messages []farMessage `json:"messages,omitempty"`
	Members  []farMember  `json:"members,omitempty"`
	// Typing is somebody writing now.
	Typing string `json:"typing,omitempty"`
}

// farHas is a follower's answer: the last message it has.
type farHas struct {
	Seq int64 `json:"seq"`
}

// farSay is what somebody of a follower does in the chat: any of a
// message to store, a read point, and writing now.
type farSay struct {
	Room int64  `json:"room"`
	From string `json:"from"`
	// After is the last message the follower has: the answer goes on from
	// there.
	After   int64       `json:"after"`
	Message *farMessage `json:"message,omitempty"`
	Read    int64       `json:"read,omitempty"`
	Typing  bool        `json:"typing,omitempty"`
}

// farSaid is the host's answer to it.
type farSaid struct {
	Sent   *Sent     `json:"sent,omitempty"`
	Update farUpdate `json:"update"`
}

// onlyHere says whether a message holds something of this server alone,
// which nobody elsewhere could open: a file kept with the chat, a card of
// something in Hearth, a poll, a notice about the room.
func onlyHere(kind int16, payload []byte) bool {
	if kind == KindNotice {
		return true
	}
	var top map[string]json.RawMessage
	_ = json.Unmarshal(payload, &top)
	for _, k := range []string{"file", "voice", "pic", "card", "poll"} {
		if _, ok := top[k]; ok {
			return true
		}
	}
	return false
}

// SendFar is Send for a chat with people of other servers. Where another
// server numbers it, the message goes there and comes back with its
// number; when that server is away, nothing is sent (ErrAway) and the
// device keeps it to send again, stored once by its client id.
func (s *Service) SendFar(ctx context.Context, p Person, room int64, body []byte) (Sent, error) {
	pl, err := checkPlain(p, room, body)
	if err != nil {
		return Sent{}, err
	}
	if onlyHere(pl.Head.Kind, pl.Payload) {
		return Sent{}, ErrOnlyHere
	}
	if err := s.canFar(ctx, p.ID); err != nil {
		return Sent{}, err
	}
	f, err := store.New(s.d.Pool).TalkFarDirect(ctx, store.TalkFarDirectParams{UserID: p.ID, RoomID: room})
	if err != nil {
		return Sent{}, orNoRoomIfMissing(err)
	}
	if f.State != "asked" && f.State != "accepted" {
		return Sent{}, ErrDeclined
	}
	if f.Host == "" {
		return s.sendPlain(ctx, p.ID, false, pl, body)
	}
	if err := s.notHeld(ctx, p.ID, pl.Head.Kind); err != nil {
		return Sent{}, err
	}
	if !f.Told {
		// The host does not know yet that the chat was accepted.
		if err := s.tellAccepted(ctx, p.ID, f.FarID); err != nil {
			return Sent{}, err
		}
	}
	h := pl.Head
	said, err := s.say(ctx, p.ID, room, f, farSay{Message: &farMessage{Kind: h.Kind, Ref: h.Ref, Client: h.Client, Payload: pl.Payload}}, false)
	if err != nil {
		return Sent{}, err
	}
	if said.Sent == nil {
		return Sent{}, ErrAway
	}
	return *said.Sent, nil
}

// farRefusals are the host's refusals handed on to the sender as they are.
var farRefusals = map[string]error{}

func init() {
	for _, f := range []*fault.Error{ErrNotYours, ErrNoThread, ErrBadMessage, ErrNoRoom, ErrOnlyHere} {
		farRefusals[f.Code] = f
	}
}

// say does something in a chat on its host, for user, and takes what is
// new in it from the answer.
func (s *Service) say(ctx context.Context, user, room int64, f store.TalkFarDirectRow, in farSay, quiet bool) (farSaid, error) {
	u, err := store.New(s.d.Pool).GetUser(ctx, user)
	if err != nil {
		return farSaid{}, err
	}
	in.Room, in.From, in.After = f.HostRoom, s.addressHere(u.Username), f.LastSeq
	status, data, err := s.d.Servers.Post(ctx, ocm.CloudID{Server: f.Host}.BaseURL(), "/talk/say", in)
	if err != nil {
		s.d.Log.WarnContext(ctx, "talk: a chat's server is away", "room", room, "err", err)
		return farSaid{}, ErrAway
	}
	var said farSaid
	if status != http.StatusOK {
		var no struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(data, &no)
		if err, ok := farRefusals[no.Code]; ok && status < 500 {
			return said, err
		}
		s.d.Log.WarnContext(ctx, "talk: a chat's server refused", "room", room, "status", status, "code", no.Code)
		if status == http.StatusForbidden {
			return said, ErrDeclined
		}
		return said, ErrAway
	}
	if err := json.Unmarshal(data, &said); err != nil {
		return said, ErrAway
	}
	// What was said is stored there whether or not the answer is of use.
	if _, err := s.take(ctx, room, said.Update, quiet); err != nil {
		s.d.Log.WarnContext(ctx, "talk: a chat's news not kept", "room", room, "err", err)
	}
	return said, nil
}

// Said does here what somebody of another server says in a chat numbered
// here, and answers with what is new in it.
func (s *Service) Said(ctx context.Context, from ocm.Request) (any, error) {
	if s.d.Servers == nil || !s.d.Servers.Enabled() {
		return nil, ErrFarOff
	}
	var in farSay
	if err := json.Unmarshal(from.Body, &in); err != nil {
		return nil, ErrBadMessage
	}
	id, err := ocm.ParseCloudID(in.From)
	if err != nil {
		return nil, ErrBadMessage
	}
	if signed, err := s.d.Servers.Proven(ctx, from, id.BaseURL()); err != nil || !signed {
		return nil, ocm.ErrNotProven
	}
	q := store.New(s.d.Pool)
	local, far, err := s.hostedPair(ctx, q, in.Room, id)
	if err != nil {
		return nil, err
	}
	if _, err := q.TalkFollower(ctx, store.TalkFollowerParams{RoomID: in.Room, Server: far.Server}); err != nil {
		return nil, orNoRoomIfMissing(err)
	}
	if err := s.canFar(ctx, local); err != nil {
		return nil, err
	}
	out := farSaid{}
	if m := in.Message; m != nil {
		if len(m.Client) != 16 {
			return nil, ErrBadMessage
		}
		body := PlainMessage(Head{Kind: m.Kind, Room: in.Room, Sender: far.ID, Ref: m.Ref, Client: m.Client}, m.Payload)
		pl, err := checkPlain(Person{ID: far.ID}, in.Room, body)
		if err != nil {
			return nil, err
		}
		if onlyHere(m.Kind, m.Payload) {
			return nil, ErrOnlyHere
		}
		sent, err := s.sendPlain(ctx, far.ID, false, pl, body)
		if err != nil {
			return nil, err
		}
		out.Sent = &sent
	}
	if in.Read > 0 {
		if err := s.farRead(ctx, in.Room, far.ID, in.Read); err != nil {
			return nil, err
		}
	}
	if in.Typing {
		s.publish(ctx, []int64{local}, event{T: "typing", Room: in.Room, User: far.ID})
	}
	out.Update, _, err = s.updateFor(ctx, in.Room, max(0, in.After))
	return out, err
}

// updateFor is what is new in a chat numbered here after a message, and
// the chat's last number.
func (s *Service) updateFor(ctx context.Context, room, after int64) (farUpdate, int64, error) {
	q := store.New(s.d.Pool)
	out := farUpdate{Server: s.d.Servers.Host(), Room: room, After: after}
	r, err := q.TalkRoom(ctx, room)
	if err != nil {
		return out, 0, orNoRoomIfMissing(err)
	}
	members, err := q.TalkFarMembers(ctx, room)
	if err != nil {
		return out, 0, err
	}
	address := map[int64]string{}
	for _, m := range members {
		a := addressIn(m.Username)
		if a == "" {
			a = s.addressHere(m.Username)
		}
		address[m.UserID] = a
		out.Members = append(out.Members, farMember{Address: a, DisplayName: displayName(m.DisplayName, strings.TrimPrefix(m.Username, "@")), Read: m.ReadSeq})
	}
	rows, err := q.TalkMessagesFor(ctx, store.TalkMessagesForParams{RoomID: room, Seq: after, Limit: farBatch})
	if err != nil {
		return out, 0, err
	}
	size := 0
	for _, m := range rows {
		pl, ok := ParsePlain(m.Body)
		if !ok {
			return out, 0, fmt.Errorf("message %d is not one of a Standard chat", m.Seq)
		}
		if size += len(pl.Payload); size > farBytes && len(out.Messages) > 0 {
			break
		}
		out.Messages = append(out.Messages, farMessage{Seq: m.Seq, Num: m.Num, At: m.CreatedAt, From: address[m.SenderID], Kind: m.Kind, Ref: m.Ref,
			Client: m.ClientID, Payload: pl.Payload})
	}
	return out, r.LastSeq, nil
}

// Updated takes what is new in a chat another server numbers.
func (s *Service) Updated(ctx context.Context, from ocm.Request) (any, error) {
	if s.d.Servers == nil || !s.d.Servers.Enabled() {
		return nil, ErrFarOff
	}
	var u farUpdate
	if err := json.Unmarshal(from.Body, &u); err != nil {
		return nil, ErrBadMessage
	}
	host, err := ocm.ParseCloudID("chat@" + u.Server)
	if err != nil {
		return nil, ErrBadMessage
	}
	if signed, err := s.d.Servers.Proven(ctx, from, host.BaseURL()); err != nil || !signed {
		return nil, ocm.ErrNotProven
	}
	q := store.New(s.d.Pool)
	r, err := q.TalkRoomByHost(ctx, store.TalkRoomByHostParams{Host: serverName(host.Server), HostRoom: u.Room})
	if err != nil {
		return nil, orNoRoomIfMissing(err)
	}
	members, err := q.TalkFarMembers(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	for _, m := range members {
		if m.Kind != "remote" {
			if err := s.canFar(ctx, m.UserID); err != nil {
				return nil, err
			}
		}
	}
	seq, err := s.take(ctx, r.ID, u, false)
	return farHas{Seq: seq}, err
}

// take keeps what is new in a chat another server numbers, and gives the
// last message there is here now. The messages must go on from one that
// is here, else none is taken and the host sends from there. quiet: what
// was written before the person accepted the chat, which rings nothing.
func (s *Service) take(ctx context.Context, room int64, u farUpdate, quiet bool) (int64, error) {
	members, err := store.New(s.d.Pool).TalkFarMembers(ctx, room)
	if err != nil {
		return 0, err
	}
	who := map[string]store.TalkFarMembersRow{}
	ids := make([]int64, 0, len(members))
	for _, m := range members {
		a := addressIn(m.Username)
		if a == "" {
			a = s.addressHere(m.Username)
		}
		who[strings.ToLower(a)] = m
		ids = append(ids, m.UserID)
	}
	find := func(address string) (store.TalkFarMembersRow, bool) {
		id, err := ocm.ParseCloudID(address)
		if err != nil {
			return store.TalkFarMembersRow{}, false
		}
		m, ok := who[strings.ToLower(id.User)+"@"+serverName(id.Server)]
		return m, ok
	}
	type kept struct {
		h    Head
		body []byte
		row  store.TalkSendRow
	}
	var news []kept
	var last int64
	err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		news = nil
		r, err := q.TalkRoomForUpdate(ctx, room)
		if err != nil {
			return orNoRoomIfMissing(err)
		}
		if last = r.LastSeq; r.Host == "" || u.After > last {
			return nil
		}
		for _, m := range u.Messages {
			if m.Seq <= last {
				continue
			}
			last = m.Seq
			var sender int64
			from, known := find(m.From)
			if known {
				sender = from.UserID
			}
			body := PlainMessage(Head{Kind: m.Kind, Room: room, Sender: sender, Ref: m.Ref, Client: m.Client}, m.Payload)
			pl, ok := ParsePlain(body)
			if ok = ok && len(m.Client) == 16 && (m.From == "" || known && fromMember(m.Payload)); ok {
				at := m.At
				row, err := q.TalkSend(ctx, store.TalkSendParams{RoomID: room, SenderID: sender, ClientID: m.Client, Kind: m.Kind, Ref: m.Ref, Body: body,
					Standard: true, System: sender == 0, Words: Words(m.Kind, m.Payload), AtSeq: m.Seq, AtNum: m.Num, At: &at})
				if err != nil && !db.NotFound(err) {
					return err
				}
				if ok = err == nil; ok {
					news = append(news, kept{pl.Head, body, row})
				}
				if ok && (m.Kind == KindEdit || m.Kind == KindDelete) {
					if err := q.TalkClearWords(ctx, store.TalkClearWordsParams{RoomID: room, Ref: m.Ref, Seq: m.Seq}); err != nil {
						return err
					}
				}
			}
			if !ok {
				if err := q.TalkPassOver(ctx, store.TalkPassOverParams{ID: room, Seq: m.Seq}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	for _, k := range news {
		if quiet {
			k.row.Notified = nil
		}
		s.delivered(ctx, nil, k.h, k.body, k.row)
	}
	renamed := false
	for _, m := range u.Members {
		p, ok := find(m.Address)
		if !ok || p.Kind != "remote" {
			continue
		}
		if m.DisplayName != "" && m.DisplayName != p.DisplayName {
			if err := store.New(s.d.Pool).TalkNameFarPerson(ctx, store.TalkNameFarPersonParams{ID: p.UserID, DisplayName: m.DisplayName}); err != nil {
				return last, err
			}
			renamed = true
		}
		if m.Read > p.ReadSeq {
			if err := s.farRead(ctx, room, p.UserID, m.Read); err != nil {
				return last, err
			}
		}
	}
	if renamed {
		s.publish(ctx, ids, event{T: "room", Room: room})
	}
	if u.Typing != "" {
		if p, ok := find(u.Typing); ok && p.Kind == "remote" {
			s.publish(ctx, ids, event{T: "typing", Room: room, User: p.UserID})
		}
	}
	return last, nil
}

// farRead moves the read point of somebody of another server.
func (s *Service) farRead(ctx context.Context, room, user, seq int64) error {
	q := store.New(s.d.Pool)
	got, err := q.TalkMarkRead(ctx, store.TalkMarkReadParams{RoomID: room, UserID: user, Seq: seq})
	if err != nil {
		return orNoRoomIfMissing(err)
	}
	members, err := q.TalkMemberIDs(ctx, room)
	if err != nil {
		return err
	}
	s.publish(ctx, members, event{T: "read", Room: room, User: user, Seq: got.ReadSeq, N: got.ReadMsgs})
	return nil
}

// tellFar tells the other server how far somebody here read, or that they
// are writing (read 0). A read point that gets lost comes with the next
// message.
func (s *Service) tellFar(ctx context.Context, user, room, read int64) {
	s.background(ctx, "a read point or writing", func(ctx context.Context) error {
		if s.canFar(ctx, user) != nil {
			return nil
		}
		q := store.New(s.d.Pool)
		f, err := q.TalkFarDirect(ctx, store.TalkFarDirectParams{UserID: user, RoomID: room})
		if err != nil || f.State != "accepted" || !f.Told {
			return err
		}
		if f.Host != "" {
			_, err := s.say(ctx, user, room, f, farSay{Read: read, Typing: read == 0}, false)
			return err
		}
		u, err := q.GetUser(ctx, user)
		if err != nil {
			return err
		}
		up := farUpdate{Server: s.d.Servers.Host(), Room: room}
		if me := s.addressHere(u.Username); read > 0 {
			up.Members = []farMember{{Address: me, DisplayName: displayName(u.DisplayName, u.Username), Read: read}}
		} else {
			up.Typing = me
		}
		followers, err := q.TalkFollowers(ctx, room)
		if err != nil {
			return err
		}
		for _, to := range followers {
			if _, _, perr := s.d.Servers.Post(ctx, ocm.CloudID{Server: to.Server}.BaseURL(), "/talk/update", up); perr != nil {
				err = perr
			}
		}
		return err
	})
}

// reach sends a chat numbered here to its other servers, in the
// background. Asked for again while it is at it, it goes round once more.
func (s *Service) reach(room int64) {
	s.mu.Lock()
	_, at := s.reaching[room]
	s.reaching[room] = at
	s.mu.Unlock()
	if at {
		return
	}
	s.background(context.Background(), "a chat's messages", func(ctx context.Context) error {
		for {
			followers, err := store.New(s.d.Pool).TalkFollowers(ctx, room)
			for _, f := range followers {
				err = errors.Join(err, s.bring(ctx, room, f.Server))
			}
			s.mu.Lock()
			again := s.reaching[room] && err == nil
			if again {
				s.reaching[room] = false
			} else {
				delete(s.reaching, room)
			}
			s.mu.Unlock()
			if !again {
				return err
			}
		}
	})
}

// bring sends a server all it lacks of a chat numbered here.
func (s *Service) bring(ctx context.Context, room int64, server string) error {
	q := store.New(s.d.Pool)
	key := store.TalkFollowerParams{RoomID: room, Server: server}
	for {
		f, err := q.TalkFollower(ctx, key)
		if err != nil {
			return err
		}
		u, last, err := s.updateFor(ctx, room, f.SentSeq)
		if err != nil || last <= f.SentSeq {
			return err
		}
		if len(u.Messages) == 0 {
			// Numbers nobody has a message of any more.
			return q.TalkFollowerHas(ctx, store.TalkFollowerHasParams{RoomID: room, Server: server, Seq: last})
		}
		status, data, err := s.d.Servers.Post(ctx, ocm.CloudID{Server: server}.BaseURL(), "/talk/update", u)
		var has farHas
		switch {
		case err == nil && status == http.StatusNotFound:
			return s.leftFar(ctx, room, server)
		case err == nil && status != http.StatusOK:
			err = fmt.Errorf("answered %d", status)
		case err == nil:
			if err = json.Unmarshal(data, &has); err == nil && has.Seq == f.SentSeq {
				err = errors.New("took nothing")
			}
		}
		if err != nil {
			return errors.Join(err, q.TalkFollowerAway(ctx, store.TalkFollowerAwayParams(key)))
		}
		// A server put back from a copy says it has less than it had, and
		// is sent the rest again.
		if err := q.TalkFollowerHas(ctx, store.TalkFollowerHasParams{RoomID: room, Server: server, Seq: has.Seq}); err != nil {
			return err
		}
	}
}

// leftFar: a server says it does not have the chat any more, so the
// person there is gone. What was said stays here.
func (s *Service) leftFar(ctx context.Context, room int64, server string) error {
	q := store.New(s.d.Pool)
	if err := q.TalkDropFollower(ctx, store.TalkDropFollowerParams{RoomID: room, Server: server}); err != nil {
		return err
	}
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

// FarSweep tells other servers what they have not heard yet: that a chat
// was accepted, and the messages one that was away lacks.
func (s *Service) FarSweep(ctx context.Context) error {
	if s.d.Servers == nil || !s.d.Servers.Enabled() {
		return nil
	}
	q := store.New(s.d.Pool)
	untold, err := q.TalkUntold(ctx)
	if err != nil {
		return err
	}
	for _, c := range untold {
		if err := s.tellAccepted(ctx, c.UserID, c.FarID); err != nil {
			s.d.Log.WarnContext(ctx, "talk: another server not told that a chat was accepted", "err", err)
		}
	}
	behind, err := q.TalkFollowersBehind(ctx)
	if err != nil {
		return err
	}
	for _, f := range behind {
		if err := s.bring(ctx, f.RoomID, f.Server); err != nil {
			s.d.Log.WarnContext(ctx, "talk: a chat not brought to another server", "room", f.RoomID, "err", err)
		}
	}
	return nil
}
