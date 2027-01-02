package talk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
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
// over, so sending twice does no harm. Groups are in groups.go, what a
// message carries besides words in farfiles.go.

const (
	// farBatch and farBytes bound the messages of one update.
	farBatch = 100
	farBytes = 512 << 10
	// FarBody is the largest body of the two calls: a group's 5,000 members
	// and its picture are the most.
	FarBody = 2 << 20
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
	Payload []byte    `json:"payload,omitempty"`
	// Body is, in an Encrypted chat, the sealed message instead, and Media
	// the details' section that lists it (farkeys.go).
	Body  []byte `json:"body,omitempty"`
	Media string `json:"media,omitempty"`
	// Expires is when it goes, on every server (expiry.go). One that is gone
	// already has kind 0, and neither sender nor text.
	Expires *time.Time `json:"expires,omitempty"`
}

// farMember is somebody in the chat: their name, and how far they read.
type farMember struct {
	Address     string `json:"address"`
	DisplayName string `json:"displayName"`
	Read        int64  `json:"read"`
	Role        string `json:"role,omitempty"`
	// Number is the host's for them.
	Number int64 `json:"number,omitempty"`
}

// farUpdate is what is new in a chat: the messages after one the follower
// has, in order.
type farUpdate struct {
	// Server is the host, Room the chat's number there.
	Server   string       `json:"server"`
	Room     int64        `json:"room"`
	After    int64        `json:"after"`
	Messages []farMessage `json:"messages,omitempty"`
	// Members are all of them in a direct chat and beside Group, else those
	// there is something to say of.
	Members []farMember `json:"members,omitempty"`
	// Group is there when it changed (groups.go).
	Group *farGroup `json:"group,omitempty"`
	// Typing is somebody writing now.
	Typing string `json:"typing,omitempty"`
	// Call is a call in the chat as it is now, and Calls the address the
	// host carries its calls at (farcalls.go).
	Call  *farCall `json:"call,omitempty"`
	Calls string   `json:"calls,omitempty"`
	// Expire is how many seconds messages stay in the chat, 0 for good.
	Expire *int32 `json:"expire,omitempty"`
	// An Encrypted chat's keys (farkeys.go): its generation, whether the
	// next message needs a new one, the generations after those the follower
	// has, its people's wraps, and how far those go.
	Gen         int32           `json:"gen,omitempty"`
	Rotate      bool            `json:"rotate,omitempty"`
	Generations []farGeneration `json:"generations,omitempty"`
	Wraps       []farWrap       `json:"wraps,omitempty"`
	Keys        int64           `json:"keys,omitempty"`
}

// news says whether there is something to take in it.
func (u farUpdate) news() bool {
	return u.Group != nil || len(u.Messages) > 0 || len(u.Generations) > 0 || len(u.Wraps) > 0
}

// farHas is a follower's answer: the last message it has, the last change
// of the group, and how far it has an Encrypted chat's keys.
type farHas struct {
	Seq  int64 `json:"seq"`
	Rev  int64 `json:"rev,omitempty"`
	Gen  int32 `json:"gen,omitempty"`
	Keys int64 `json:"keys,omitempty"`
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
	// Gen is the last generation the follower has; Generation a new one.
	Gen        int32          `json:"gen,omitempty"`
	Generation *farGeneration `json:"generation,omitempty"`
	// Call is something done with a call (farcalls.go).
	Call *farAct `json:"call,omitempty"`
	// Expire sets how long messages stay, in a chat of two.
	Expire *int32 `json:"expire,omitempty"`
}

// farSaid is the host's answer to it. Token lets who asked into a call.
type farSaid struct {
	Sent   *Sent     `json:"sent,omitempty"`
	Token  string    `json:"token,omitempty"`
	Update farUpdate `json:"update"`
}

// SendFar is Send for a chat with people of other servers. Where another
// server numbers it, the message goes there and comes back with its
// number; when that server is away, nothing is sent (ErrAway) and the
// device keeps it to send again, stored once by its client id. gen and
// media are for an Encrypted chat (farkeys.go).
func (s *Service) SendFar(ctx context.Context, p Person, room int64, body []byte, gen *NewGeneration, media string) (Sent, error) {
	if !IsPlain(body) {
		if err := s.canFar(ctx, p.ID); err != nil {
			return Sent{}, err
		}
		f, err := store.New(s.d.Pool).TalkFarChat(ctx, store.TalkFarChatParams{UserID: p.ID, RoomID: room})
		switch {
		case err != nil:
			return Sent{}, orNoRoomIfMissing(err)
		case f.Standard:
			return Sent{}, ErrBadMessage
		case f.State != "asked" && f.State != "accepted":
			return Sent{}, ErrDeclined
		}
		return s.sendFarSealed(ctx, p, room, f, body, gen, media)
	}
	if gen != nil {
		return Sent{}, ErrBadMessage
	}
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
	q := store.New(s.d.Pool)
	f, err := q.TalkFarChat(ctx, store.TalkFarChatParams{UserID: p.ID, RoomID: room})
	if err != nil {
		return Sent{}, orNoRoomIfMissing(err)
	}
	if f.State != "asked" && f.State != "accepted" {
		return Sent{}, ErrDeclined
	}
	if !f.Standard {
		return Sent{}, ErrBadMessage
	}
	if pl.Head.Kind == KindNotice && pl.Head.Ref == 0 && callNotice(pl.Payload) {
		if err := s.mayCall(ctx, room, f); err != nil {
			return Sent{}, err
		}
	}
	if f.Host == "" {
		return s.sendPlain(ctx, p.ID, false, pl, body)
	}
	if err := s.notHeld(ctx, p.ID, pl.Head.Kind); err != nil {
		return Sent{}, err
	}
	if err := s.toldFar(ctx, p.ID, f); err != nil {
		return Sent{}, err
	}
	u, err := q.GetUser(ctx, p.ID)
	if err != nil {
		return Sent{}, err
	}
	payload, err := s.hostFiles(ctx, q, p.ID, room, f, farOut(pl.Payload, s.addressHere(u.Username)))
	if err != nil {
		return Sent{}, err
	}
	h := pl.Head
	said, err := s.say(ctx, p.ID, room, f, farSay{Message: &farMessage{Kind: h.Kind, Ref: h.Ref, Client: h.Client, Payload: payload}}, false)
	if err != nil {
		return Sent{}, err
	}
	if said.Sent == nil {
		return Sent{}, ErrAway
	}
	return *said.Sent, nil
}

// toldFar makes sure the host knows that the chat was accepted.
func (s *Service) toldFar(ctx context.Context, user int64, f store.TalkFarChatRow) error {
	if f.Told {
		return nil
	}
	return s.tellAccepted(ctx, user, f.FarID)
}

// farRefusals are the host's refusals handed on to the sender as they are.
var farRefusals = map[string]error{}

func init() {
	for _, f := range []*fault.Error{ErrNotYours, ErrNoThread, ErrNoMessage, ErrBadExpiry, ErrBadMessage, ErrNoRoom, ErrOnlyHere, ErrStale, ErrCallsOff, ErrNoCall, ErrBadCall, ErrNotHost, ErrPutOut} {
		farRefusals[f.Code] = f
	}
}

// sayWait is how long a chat's server has to answer what somebody does.
const sayWait = 10 * time.Second

// say does something in a chat on its host, for user, and takes what is
// new in it from the answer.
func (s *Service) say(ctx context.Context, user, room int64, f store.TalkFarChatRow, in farSay, quiet bool) (farSaid, error) {
	u, err := store.New(s.d.Pool).GetUser(ctx, user)
	if err != nil {
		return farSaid{}, err
	}
	in.Room, in.From, in.After, in.Gen = f.HostRoom, s.addressHere(u.Username), f.LastSeq, f.Gen
	// Somebody waits for this. What did arrive after all is stored once,
	// however often it is sent.
	asking, cancel := context.WithTimeout(ctx, sayWait)
	defer cancel()
	status, data, err := s.d.Servers.Post(asking, ocm.CloudID{Server: f.Host}.BaseURL(), "/talk/say", in)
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

// hear takes what is new in a chat from its host, for somebody in it.
func (s *Service) hear(ctx context.Context, user, room int64, quiet bool) error {
	f, err := store.New(s.d.Pool).TalkFarChat(ctx, store.TalkFarChatParams{UserID: user, RoomID: room})
	if err != nil || f.Host == "" {
		return err
	}
	_, err = s.say(ctx, user, room, f, farSay{}, quiet)
	return err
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
	far, r, locals, err := s.hosted(ctx, q, in.Room, id)
	if err != nil {
		return nil, err
	}
	follower, err := s.following(ctx, q, r, far, locals)
	if err != nil {
		return nil, err
	}
	if err := s.mayAny(ctx, locals); err != nil {
		return nil, err
	}
	if err := s.keysThere(ctx, r, in.Gen); err != nil {
		return nil, err
	}
	out := farSaid{}
	if !r.Standard {
		if out.Sent, err = s.saidSealed(ctx, far, in); err != nil {
			return nil, err
		}
	} else if m := in.Message; m != nil {
		if len(m.Client) != 16 {
			return nil, ErrBadMessage
		}
		if onlyHere(m.Kind, m.Payload) {
			return nil, ErrOnlyHere
		}
		body := PlainMessage(Head{Kind: m.Kind, Room: in.Room, Sender: far.ID, Ref: m.Ref, Client: m.Client}, s.farIn(m.Payload, addressIn(farName(id))))
		pl, err := checkPlain(Person{ID: far.ID}, in.Room, body)
		if err != nil {
			return nil, err
		}
		who, err := s.people(ctx, in.Room)
		if err != nil {
			return nil, err
		}
		s.takeShares(ctx, pl.Payload, who)
		sent, err := s.sendPlain(ctx, far.ID, false, pl, body)
		if err != nil {
			return nil, err
		}
		if err := s.farPart(ctx, pl.Head, sent.Seq, pl.Payload); err != nil {
			return nil, err
		}
		out.Sent = &sent
	}
	var call int64
	if in.Call != nil {
		role, err := q.TalkMemberRole(ctx, store.TalkMemberRoleParams{RoomID: in.Room, UserID: far.ID})
		if err != nil {
			return nil, orNoRoomIfMissing(err)
		}
		if call, out.Token, err = s.did(ctx, far, role, in.Room, *in.Call); err != nil {
			return nil, err
		}
	}
	if in.Expire != nil {
		if r.Kind != "direct" {
			return nil, ErrNotAllowed
		}
		if !slices.Contains(expirySeconds, *in.Expire) {
			return nil, ErrBadExpiry
		}
		if err := s.setFarExpiry(ctx, "", in.Room, *in.Expire); err != nil {
			return nil, err
		}
	}
	if in.Read > 0 {
		if err := s.farRead(ctx, in.Room, far.ID, in.Read); err != nil {
			return nil, err
		}
	}
	if in.Typing {
		s.publish(ctx, locals, event{T: "typing", Room: in.Room, User: far.ID})
	}
	if in.Read > 0 || in.Typing {
		s.background(ctx, "a read point or writing", func(ctx context.Context) error {
			return s.tellFollowers(ctx, in.Room, far.Server, farMember{Address: addressIn(far.Username), DisplayName: far.DisplayName, Read: in.Read})
		})
	}
	out.Update, _, err = s.updateFor(ctx, in.Room, far.Server, farHas{Seq: max(0, in.After), Rev: math.MaxInt64, Gen: max(0, in.Gen), Keys: follower.SentKeys})
	if err == nil && call != 0 {
		if out.Update.Call, err = s.farCallNow(ctx, in.Room, call); err == nil && in.Call.Do == "decline" {
			out.Update.Call.Declined = addressIn(far.Username)
		}
	}
	return out, err
}

// following is a follower as the host has it. Two people who know each
// other already chat without asking, so the first word from the other
// server is what shows that it has the chat.
func (s *Service) following(ctx context.Context, q *store.Queries, r store.TalkRoom, far store.TalkFarPersonRow, locals []int64) (store.TalkFollower, error) {
	key := store.TalkFollowerParams{RoomID: r.ID, Server: far.Server}
	f, err := q.TalkFollower(ctx, key)
	if db.NotFound(err) && r.Kind == "direct" {
		c, cerr := q.TalkContact(ctx, store.TalkContactParams{UserID: locals[0], FarID: far.ID})
		if cerr != nil || c.State != "accepted" {
			return f, orNoRoomIfMissing(errors.Join(cerr, err))
		}
		if err := q.TalkAddFollower(ctx, store.TalkAddFollowerParams(key)); err != nil {
			return f, err
		}
		f, err = q.TalkFollower(ctx, key)
	}
	return f, orNoRoomIfMissing(err)
}

// updateFor is what is new in a chat numbered here for a server that has
// some of it, and the chat as it is. A group that changed goes without
// messages: they follow.
func (s *Service) updateFor(ctx context.Context, room int64, server string, has farHas) (farUpdate, store.TalkRoom, error) {
	q := store.New(s.d.Pool)
	out := farUpdate{Server: s.d.Servers.Host(), Room: room, After: has.Seq, Keys: has.Keys, Calls: s.callsURL()}
	r, err := q.TalkRoom(ctx, room)
	if err != nil {
		return out, r, orNoRoomIfMissing(err)
	}
	out.Expire = &r.ExpireSecs
	changed := r.Kind == "group" && has.Rev < r.Rev
	if changed || r.Kind == "direct" {
		members, err := q.TalkFarMembers(ctx, room)
		if err != nil {
			return out, r, err
		}
		for _, m := range members {
			out.Members = append(out.Members, farMember{Address: s.address(m.Username), DisplayName: displayName(m.DisplayName, strings.TrimPrefix(m.Username, "@")), Read: m.ReadSeq, Role: m.Role, Number: m.UserID})
		}
	}
	if changed {
		pic, err := q.TalkPicture(ctx, room)
		if err != nil && !db.NotFound(err) {
			return out, r, err
		}
		out.Group = &farGroup{Rev: r.Rev, Name: r.Name, Description: r.Description, PictureType: pic.Mime, Picture: pic.Data}
		return out, r, nil
	}
	if between(r) {
		if all, err := s.keysFor(ctx, q, r, server, has, &out); err != nil || !all {
			return out, r, err
		}
	}
	rows, err := q.TalkMessagesFor(ctx, store.TalkMessagesForParams{RoomID: room, Seq: has.Seq, Limit: farBatch})
	if err != nil {
		return out, r, err
	}
	var ids []int64
	for _, m := range rows {
		if m.SenderID > 0 && !slices.Contains(ids, m.SenderID) {
			ids = append(ids, m.SenderID)
		}
	}
	writers, err := q.TalkFarWriters(ctx, store.TalkFarWritersParams{RoomID: room, Ids: ids})
	if err != nil {
		return out, r, err
	}
	address := map[int64]string{}
	for _, w := range writers {
		a := s.address(w.Username)
		if !validAddress(a) {
			continue // somebody whose address is another's now
		}
		address[w.UserID] = a
		if w.Member && r.Kind == "group" {
			out.Members = append(out.Members, farMember{Address: a, DisplayName: displayName(w.DisplayName, strings.TrimPrefix(w.Username, "@")), Read: w.ReadSeq, Number: w.UserID})
		}
	}
	size := 0
	for _, m := range rows {
		if m.Kind == kindExpired {
			out.Messages = append(out.Messages, farMessage{Seq: m.Seq, Num: m.Num, At: m.CreatedAt, Ref: m.Ref, Client: m.ClientID})
			continue
		}
		if !r.Standard {
			if size += len(m.Body); size > farBytes && len(out.Messages) > 0 {
				break
			}
			out.Messages = append(out.Messages, farMessage{Seq: m.Seq, Num: m.Num, At: m.CreatedAt, From: address[m.SenderID], Kind: m.Kind, Ref: m.Ref,
				Client: m.ClientID, Body: m.Body, Media: m.Media, Expires: m.ExpiresAt})
			continue
		}
		pl, ok := ParsePlain(m.Body)
		if !ok {
			return out, r, fmt.Errorf("message %d is not one of a Standard chat", m.Seq)
		}
		from := address[m.SenderID]
		payload := farOut(pl.Payload, from)
		if m.SenderID > 0 && from == "" {
			top := object(payload)
			top["from"] = raw("Deleted account")
			payload = raw(top)
		}
		if size += len(payload); size > farBytes && len(out.Messages) > 0 {
			break
		}
		out.Messages = append(out.Messages, farMessage{Seq: m.Seq, Num: m.Num, At: m.CreatedAt, From: from, Kind: m.Kind, Ref: m.Ref,
			Client: m.ClientID, Payload: payload, Expires: m.ExpiresAt})
	}
	// The call that began in these messages, for a server that was away or
	// is new in the group.
	if n := len(out.Messages); n > 0 && s.d.LiveKit != nil {
		live, err := q.TalkLiveCall(ctx, room)
		if err == nil && live.StartSeq > has.Seq && live.KeySeq <= out.Messages[n-1].Seq {
			out.Call, err = s.farCallNow(ctx, room, live.ID)
		}
		if err != nil && !db.NotFound(err) {
			return out, r, err
		}
	}
	return out, r, nil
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
	who, err := s.people(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	if err := s.mayAny(ctx, who.locals()); err != nil {
		return nil, err
	}
	if u.Group != nil && r.Kind == "group" {
		if err := s.takeGroup(ctx, r, u); err != nil {
			return nil, err
		}
		if who, err = s.people(ctx, r.ID); err != nil {
			return nil, err
		}
		if len(who.locals()) == 0 {
			return nil, errors.Join(ErrNoRoom, s.dropCopy(ctx, r.ID))
		}
	}
	return s.take(ctx, r.ID, u, false)
}

// farNews is a message of another server that was kept.
type farNews struct {
	head   Head
	body   []byte
	row    store.TalkSendRow
	media  string
	signer *Signer
	// payload is a Standard message's.
	payload []byte
}

// take keeps what is new in a chat another server numbers, and gives what
// there is of it here now. The messages must go on from one that is here,
// else none is taken and the host sends from there. quiet: what was
// written before the person accepted the chat, which rings nothing.
func (s *Service) take(ctx context.Context, room int64, u farUpdate, quiet bool) (farHas, error) {
	who, err := s.people(ctx, room)
	if err != nil {
		return farHas{}, err
	}
	r, err := store.New(s.d.Pool).TalkRoom(ctx, room)
	if err != nil {
		return farHas{}, orNoRoomIfMissing(err)
	}
	var news []farNews
	var has farHas
	if r.Standard {
		has, news, err = s.takePlain(ctx, r, u, who)
	} else if has, news, err = s.takeSealed(ctx, r, u); err == nil {
		// Whose keys were asked for may be somebody else now.
		who, err = s.people(ctx, room)
	}
	if err != nil {
		return farHas{}, err
	}
	for _, k := range news {
		// What was written before the group came here rings nothing either.
		if quiet || k.row.CreatedAt.Before(r.CreatedAt) {
			k.row.Notified = nil
		}
		if k.payload != nil {
			s.takeShares(ctx, k.payload, who)
			k.media = mediaOf(k.payload)
		}
		if k.media != "" && k.head.Kind == KindMessage {
			if err := s.MarkMedia(ctx, Person{ID: k.head.Sender}, room, k.row.Seq, k.media); err != nil {
				return has, err
			}
		}
		s.delivered(ctx, k.signer, k.head, k.body, k.row)
	}
	if u.Expire != nil {
		if err := s.takeExpiry(ctx, r, *u.Expire, who.ids()); err != nil {
			return has, err
		}
	}
	if slices.ContainsFunc(u.Messages, farMessage.gone) {
		// No message is told of, but the unread count moved.
		s.publish(ctx, who.ids(), event{T: "room", Room: room})
	}
	if u.Calls != r.CallsUrl && ocm.CallsAddress(u.Calls) != "" {
		if err := store.New(s.d.Pool).TalkSetCallsURL(ctx, store.TalkSetCallsURLParams{ID: room, CallsUrl: ocm.CallsAddress(u.Calls)}); err != nil {
			return has, err
		}
	}
	if u.Call != nil {
		if err := s.takeCall(ctx, r, who, *u.Call); err != nil {
			return has, err
		}
	}
	return has, s.takePeople(ctx, r, u, who)
}

// takePlain keeps a Standard chat's messages.
func (s *Service) takePlain(ctx context.Context, r store.TalkRoom, u farUpdate, who farPeople) (farHas, []farNews, error) {
	// writer is whom a message is from: a member, or somebody of another
	// server who has left the group. Somebody of this one who is not in it
	// is named in words (0).
	writer := func(m farMessage) (int64, []byte, bool) {
		if m.From == "" {
			return 0, m.Payload, true
		}
		if !fromMember(m.Payload) {
			return 0, nil, false
		}
		if p, ok := who.find(m.From); ok {
			return p.UserID, m.Payload, true
		}
		id, err := ocm.ParseCloudID(m.From)
		if err != nil || r.Kind != "group" {
			return 0, nil, false
		}
		if ocm.SameServer(id.Server, s.d.Servers.Host()) {
			top := object(m.Payload)
			top["from"] = raw(id.User)
			return 0, raw(top), true
		}
		far, err := s.farPerson(ctx, id, "", "")
		return far.ID, m.Payload, err == nil
	}
	type from struct {
		id      int64
		payload []byte
		ok      bool
	}
	writers := make([]from, len(u.Messages))
	for i, m := range u.Messages {
		if m.Seq > r.LastSeq {
			writers[i].id, writers[i].payload, writers[i].ok = writer(m)
		}
	}
	var news []farNews
	var has farHas
	room := r.ID
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		news = nil
		r, err := q.TalkRoomForUpdate(ctx, room)
		if err != nil {
			return orNoRoomIfMissing(err)
		}
		if has = (farHas{Seq: r.LastSeq, Rev: r.Rev}); r.Host == "" || u.After > r.LastSeq {
			return nil
		}
		for i, m := range u.Messages {
			if m.Seq <= has.Seq {
				continue
			}
			has.Seq = m.Seq
			if m.gone() {
				if err := takeGone(ctx, q, room, m); err != nil {
					return err
				}
				continue
			}
			w := writers[i]
			ok := w.ok && len(m.Client) == 16 && (m.Kind != KindNotice || farNotice(m.Payload))
			var pl Plain
			var body []byte
			if ok {
				payload, err := localFiles(ctx, q, room, s.farIn(w.payload, m.From))
				if err != nil {
					return err
				}
				body = PlainMessage(Head{Kind: m.Kind, Room: room, Sender: w.id, Ref: m.Ref, Client: m.Client}, payload)
				pl, ok = ParsePlain(body)
			}
			if ok {
				at := m.At
				row, err := q.TalkSend(ctx, store.TalkSendParams{RoomID: room, SenderID: w.id, ClientID: m.Client, Kind: m.Kind, Ref: m.Ref, Body: body,
					Standard: true, System: w.id == 0 || r.Kind == "group", Words: Words(m.Kind, pl.Payload), AtSeq: m.Seq, AtNum: m.Num, At: &at, Expires: m.Expires})
				if err != nil && !db.NotFound(err) {
					return err
				}
				if ok = err == nil; ok {
					news = append(news, farNews{head: pl.Head, body: body, row: row, payload: pl.Payload})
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
	return has, news, err
}

// takePeople keeps what an update says of the people in a chat: names, how
// far they read, and who is writing.
func (s *Service) takePeople(ctx context.Context, r store.TalkRoom, u farUpdate, who farPeople) error {
	room, renamed := r.ID, false
	for _, m := range u.Members {
		p, ok := who.find(m.Address)
		if !ok || p.Kind != "remote" {
			continue
		}
		// A server names its own people; another's only while they have no
		// name here.
		id, _ := ocm.ParseCloudID(m.Address)
		if m.DisplayName != "" && m.DisplayName != p.DisplayName && (serverName(id.Server) == r.Host || p.DisplayName == "") {
			if err := store.New(s.d.Pool).TalkNameFarPerson(ctx, store.TalkNameFarPersonParams{ID: p.UserID, DisplayName: m.DisplayName}); err != nil {
				return err
			}
			renamed = true
		}
		if m.Read > p.ReadSeq {
			if err := s.farRead(ctx, room, p.UserID, m.Read); err != nil {
				return err
			}
		}
	}
	if renamed {
		s.publish(ctx, who.ids(), event{T: "room", Room: room})
	}
	if u.Typing != "" {
		if p, ok := who.find(u.Typing); ok && p.Kind == "remote" {
			s.publish(ctx, who.ids(), event{T: "typing", Room: room, User: p.UserID})
		}
	}
	return nil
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

// tellFar tells the other servers how far somebody here read, or that they
// are writing (read 0). A read point that gets lost comes with the next
// message.
func (s *Service) tellFar(ctx context.Context, user, room, read int64) {
	s.background(ctx, "a read point or writing", func(ctx context.Context) error {
		if s.canFar(ctx, user) != nil {
			return nil
		}
		q := store.New(s.d.Pool)
		f, err := q.TalkFarChat(ctx, store.TalkFarChatParams{UserID: user, RoomID: room})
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
		return s.tellFollowers(ctx, room, "", farMember{Address: s.addressHere(u.Username), DisplayName: displayName(u.DisplayName, u.Username), Read: read})
	})
}

// tellFollowers tells the servers of a chat numbered here, but for one,
// that somebody read up to m.Read, or is writing (0).
func (s *Service) tellFollowers(ctx context.Context, room int64, but string, m farMember) error {
	up := farUpdate{Server: s.d.Servers.Host(), Room: room}
	if m.Read > 0 {
		up.Members = []farMember{m}
	} else {
		up.Typing = m.Address
	}
	return s.tellAll(ctx, room, but, up)
}

// tellAll sends one word to the servers of a chat numbered here, but for
// one, and not to those that are away.
func (s *Service) tellAll(ctx context.Context, room int64, but string, up farUpdate) error {
	followers, err := store.New(s.d.Pool).TalkFollowers(ctx, room)
	errs := make([]error, len(followers))
	var all sync.WaitGroup
	for i, to := range followers {
		// One that is away hears of it with the next message.
		if to.Server != but && to.Tries == 0 {
			all.Go(func() {
				_, _, errs[i] = s.d.Servers.Post(ctx, ocm.CloudID{Server: to.Server}.BaseURL(), "/talk/update", up)
			})
		}
	}
	all.Wait()
	return errors.Join(append(errs, err)...)
}

// reached is a chat being sent to a server.
type reached struct {
	room   int64
	server string
}

// reach sends a chat numbered here to its other servers, in the
// background, each on its own: one that is away holds up no other. Those
// that have the group go before those that join it: a server that joins
// asks the others for their people's keys, which they give only once they
// know that somebody of its own is in the chat.
func (s *Service) reach(room int64) {
	s.background(context.Background(), "a chat's messages", func(ctx context.Context) error {
		followers, err := store.New(s.d.Pool).TalkFollowers(ctx, room)
		errs := make([]error, len(followers))
		for _, joining := range []bool{false, true} {
			var all sync.WaitGroup
			for i, f := range followers {
				if (f.SentRev == 0) == joining {
					all.Go(func() { errs[i] = s.reachOne(ctx, room, f.Server) })
				}
			}
			all.Wait()
		}
		return errors.Join(append(errs, err)...)
	})
}

// reachOne sends a chat to one server. Asked for again while it is at it,
// it goes round once more.
func (s *Service) reachOne(ctx context.Context, room int64, server string) error {
	key := reached{room, server}
	s.mu.Lock()
	_, at := s.reaching[key]
	s.reaching[key] = at
	s.mu.Unlock()
	if at {
		return nil
	}
	for {
		err := s.bring(ctx, room, server)
		s.mu.Lock()
		again := s.reaching[key] && err == nil
		if again {
			s.reaching[key] = false
		} else {
			delete(s.reaching, key)
		}
		s.mu.Unlock()
		if !again {
			return err
		}
	}
}

// retrySoon is when a server that did not take a chat's news is tried again.
const retrySoon = 10 * time.Second

// noChat says whether an answer is a Hearth's own word that it does not
// have a chat. A proxy whose Hearth is being restarted may answer 404 too.
func noChat(status int, answer []byte) bool {
	var no struct {
		Code string `json:"code"`
	}
	return status == http.StatusNotFound && json.Unmarshal(answer, &no) == nil && no.Code == ErrNoRoom.Code
}

// dropEmpty ends sending a group to a server nobody of which is in it any
// more, and says whether it did. Such a server says itself that the group
// is gone there; what it is sent does not hang on that.
func (s *Service) dropEmpty(ctx context.Context, room int64, server string) (gone bool, err error) {
	err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		// Under the room's lock nobody of theirs is added meanwhile.
		if _, err := q.TalkRoomForUpdate(ctx, room); err != nil {
			return orNoRoomIfMissing(err)
		}
		there, err := q.TalkFarMembersOf(ctx, store.TalkFarMembersOfParams{RoomID: room, Server: server})
		if gone = err == nil && len(there) == 0; !gone {
			return err
		}
		if err := q.TalkDropFollower(ctx, store.TalkDropFollowerParams{RoomID: room, Server: server}); err != nil {
			return err
		}
		return q.TalkNotFar(ctx, room)
	})
	return gone, err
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
		sent := farHas{Seq: f.SentSeq, Rev: f.SentRev, Gen: f.SentGen, Keys: f.SentKeys}
		u, r, err := s.updateFor(ctx, room, server, sent)
		if err != nil || r.LastSeq <= f.SentSeq && !u.news() {
			return err
		}
		asks := !u.news() && asksKeys(r, f.SentSeq)
		if !u.news() && !asks {
			// Numbers nobody has a message of any more.
			return q.TalkFollowerHas(ctx, store.TalkFollowerHasParams{RoomID: room, Server: server, Seq: r.LastSeq, Rev: f.SentRev, Gen: f.SentGen, Keys: f.SentKeys})
		}
		status, data, err := s.d.Servers.Post(ctx, ocm.CloudID{Server: server}.BaseURL(), "/talk/update", u)
		var has farHas
		switch {
		case err == nil && noChat(status, data):
			return s.leftFar(ctx, room, server)
		case err != nil:
			err = errors.Join(ErrAway, err)
		case status == http.StatusNotFound || status >= http.StatusBadGateway && status <= http.StatusGatewayTimeout:
			// Its proxy is there, its Hearth is not.
			err = fmt.Errorf("%w: answered %d", ErrAway, status)
		case status != http.StatusOK:
			err = fmt.Errorf("answered %d", status)
		default:
			if err = json.Unmarshal(data, &has); err == nil && has == sent && !asks {
				err = errors.New("took nothing")
			}
		}
		if err != nil {
			if f.Tries == 0 {
				// Often only a moment's trouble: once more soon. After that
				// FarSweep, which comes by each minute, is enough.
				time.AfterFunc(retrySoon, func() {
					s.background(context.Background(), "a chat's messages", func(ctx context.Context) error { return s.reachOne(ctx, room, server) })
				})
			}
			return errors.Join(err, q.TalkFollowerAway(ctx, store.TalkFollowerAwayParams(key)))
		}
		if u.Group != nil {
			if gone, err := s.dropEmpty(ctx, room, server); err != nil || gone {
				return err
			}
		}
		if err := s.keysThere(ctx, r, has.Gen); err != nil {
			return err
		}
		if asks {
			return q.TalkFollowerHas(ctx, store.TalkFollowerHasParams{RoomID: room, Server: server, Seq: r.LastSeq, Rev: f.SentRev, Gen: max(f.SentGen, has.Gen), Keys: f.SentKeys})
		}
		// A server put back from a copy says it has less than it had, and
		// is sent the rest again, with all its keys.
		if has.Seq < f.SentSeq || has.Gen < f.SentGen {
			has.Keys = 0
		}
		if err := q.TalkFollowerHas(ctx, store.TalkFollowerHasParams{RoomID: room, Server: server, Seq: has.Seq, Rev: has.Rev, Gen: has.Gen, Keys: min(has.Keys, u.Keys)}); err != nil {
			return err
		}
	}
}

// FarSweep tells other servers what they have not heard yet: that a chat
// was accepted, that one was deleted, and what one that was away lacks.
func (s *Service) FarSweep(ctx context.Context) error {
	if s.d.Servers == nil || !s.d.Servers.Enabled() {
		return nil
	}
	q := store.New(s.d.Pool)
	if err := s.bringAll(ctx, q); err != nil {
		return err
	}
	untold, err := q.TalkUntold(ctx)
	if err != nil {
		return err
	}
	for _, c := range untold {
		if err := s.tellAccepted(ctx, c.UserID, c.FarID); err != nil {
			s.d.Log.WarnContext(ctx, "talk: another server not told that a chat was accepted", "err", err)
		}
	}
	if err := s.tellGone(ctx); err != nil {
		return err
	}
	if err := s.learnRoom(ctx, 0); err != nil {
		s.d.Log.WarnContext(ctx, "talk: people's keys not learned", "err", err)
	}
	if err := s.sweepCopies(ctx); err != nil {
		return err
	}
	numberless, err := q.TalkNumberless(ctx)
	if err != nil {
		return err
	}
	for _, n := range numberless {
		if err := s.hear(ctx, n.UserID, n.ID, false); err != nil {
			s.d.Log.WarnContext(ctx, "talk: a chat's numbers not known", "room", n.ID, "err", err)
		}
	}
	return nil
}

// sweptAtOnce is how many servers FarSweep sends to at once. One that takes
// the connection and never answers holds a place for 40 seconds.
const sweptAtOnce = 64

// bringAll sends the servers what they lack, several servers at once. One
// that does not answer is left alone until the next time.
func (s *Service) bringAll(ctx context.Context, q *store.Queries) error {
	behind, err := q.TalkFollowersBehind(ctx)
	if err != nil {
		return err
	}
	rooms := map[string][]int64{}
	for _, f := range behind {
		rooms[f.Server] = append(rooms[f.Server], f.RoomID)
	}
	var all sync.WaitGroup
	places := make(chan struct{}, sweptAtOnce)
	for server, ids := range rooms {
		places <- struct{}{}
		all.Go(func() {
			defer func() { <-places }()
			for _, room := range ids {
				err := s.bring(ctx, room, server)
				if err != nil {
					s.d.Log.WarnContext(ctx, "talk: a chat not brought to another server", "room", room, "err", err)
				}
				if errors.Is(err, ErrAway) {
					return
				}
			}
		})
	}
	all.Wait()
	return nil
}
