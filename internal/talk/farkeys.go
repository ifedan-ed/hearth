package talk

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/ocm"
)

// Encrypted chats between servers (docs/talk-servers.md, "Encrypted
// chats"). The format of messages and keys is that of any Encrypted chat
// (docs/talk-format.md). What they name differs, since every server has
// numbers of its own for a chat and its people:
//
//   - the chat is named by its sealing number (SealingNumber), which every
//     device works out for itself from the host and its number there;
//   - a person is named by the number the host has for them (talk_numbers).
//
// The bytes are the same on every server; the columns have this server's
// numbers. The host sends each generation with its people's wraps before
// the messages sealed under it. People's public identities come from their
// own server and nobody else (learn), so no host can put its own key in
// somebody else's place.

var (
	// ErrNotYet: an Encrypted chat is written in once the other person's
	// keys can be had.
	ErrNotYet = fault.New(409, "talk_not_answered", "They have not accepted the chat yet")
	// ErrNoSealedThere: the other server's Hearth is of before Encrypted
	// chats between servers.
	ErrNoSealedThere = fault.New(409, "talk_not_encrypted_there", "The other server's Hearth is too old for Encrypted chats with it")
)

// sealedType is the protocol a server names beside OfferType when it takes
// Encrypted chats of other servers.
const sealedType = ocm.TalkSealedType

// farKeys bounds the wraps, generations or people of one call.
const farKeys = 200

// sealingLabel begins what a sealing number is the hash of.
const sealingLabel = "hearth talk chat between servers v1\x00"

// SealingNumber is what the messages and keys of an Encrypted chat between
// servers name as their room: 2^52 and the first 52 bits of a SHA-256 over
// the host's name, in lower case, and the chat's number there. No server's
// own chats have such numbers, and devices, which work it out themselves,
// take no other.
func SealingNumber(host string, room int64) int64 {
	b := []byte(sealingLabel)
	b = binary.BigEndian.AppendUint32(b, uint32(len(host)))
	b = append(b, strings.ToLower(host)...)
	b = binary.BigEndian.AppendUint64(b, uint64(room))
	h := sha256.Sum256(b)
	return 1<<52 | int64(binary.BigEndian.Uint64(h[:8])>>12)
}

// seat is what a person's sealed messages in a chat name: the chat and
// them. In a chat of this server alone, their ids.
type seat struct{ room, me int64 }

// between says whether the room's messages are sealed for a chat between
// servers.
func between(r store.TalkRoom) bool { return r.Far && !r.Standard }

// sealing is the sealing number of a chat between servers: host is empty for
// one numbered here, by room.
func (s *Service) sealing(host string, hostRoom, room int64) int64 {
	if host == "" {
		return SealingNumber(s.hostName(host), room)
	}
	return SealingNumber(host, hostRoom)
}

// hostName is the name of a chat's host.
func (s *Service) hostName(host string) string {
	if host == "" && s.d.Servers != nil {
		return serverName(s.d.Servers.Host())
	}
	return host
}

// seatOf is a member's in a room.
func (s *Service) seatOf(ctx context.Context, room, user int64) (seat, error) {
	r, err := store.New(s.d.Pool).TalkSeat(ctx, store.TalkSeatParams{UserID: user, RoomID: room})
	if err != nil {
		return seat{}, orNoRoomIfMissing(err)
	}
	if !r.Far || r.Standard {
		return seat{room, user}, nil
	}
	return seat{s.sealing(r.Host, r.HostRoom, room), r.Number}, nil
}

// Sealing is what a device needs to seal and open in an Encrypted chat
// between servers: the host and the chat's number there, which give the
// sealing number, and the person's own number (0: not known yet).
type Sealing struct {
	Host string `json:"host"`
	Room int64  `json:"room"`
	Me   int64  `json:"me"`
}

// farGeneration is a generation of a chat's key as servers give it to each
// other: who made it, by address and number.
type farGeneration struct {
	Gen        int32  `json:"gen"`
	From       string `json:"from,omitempty"`
	Number     int64  `json:"number"`
	Pgen       int32  `json:"pgen"`
	Commitment []byte `json:"commitment"`
	Signature  []byte `json:"signature"`
	// Wraps go to the host with a new one: for everybody in the chat.
	Wraps []farWrap `json:"wraps,omitempty"`
}

// farWrap is a generation wrapped for somebody.
type farWrap struct {
	Gen  int32  `json:"gen,omitempty"`
	To   string `json:"to"`
	Wrap []byte `json:"wrap"`
}

// sendFarSealed is SendFar for an Encrypted chat.
func (s *Service) sendFarSealed(ctx context.Context, p Person, room int64, f store.TalkFarChatRow, body []byte, gen *NewGeneration, media string) (Sent, error) {
	h, ok := ParseMessage(body)
	switch {
	case !ok || media != "" && !MediaKinds[media]:
		return Sent{}, ErrBadMessage
	case f.State == "asked":
		return Sent{}, ErrNotYet
	}
	if h.Kind == KindNotice && h.Ref == 0 {
		if err := s.mayCall(ctx, room, f); err != nil {
			return Sent{}, err
		}
	}
	at, err := s.seatOf(ctx, room, p.ID)
	if err != nil {
		return Sent{}, err
	}
	if f.Host == "" {
		return s.sendSealed(ctx, p, room, at, body, gen, media)
	}
	if err := s.notHeld(ctx, p.ID, h.Kind); err != nil {
		return Sent{}, err
	}
	if err := s.toldFar(ctx, p.ID, f); err != nil {
		return Sent{}, err
	}
	h, key, err := s.checkSealed(ctx, p, at, body)
	if err != nil {
		return Sent{}, err
	}
	say := farSay{Message: &farMessage{Kind: h.Kind, Ref: h.Ref, Client: h.Client, Body: body, Media: media}}
	if gen != nil {
		if say.Generation, err = s.generationOut(ctx, p, room, at, key, gen, h.Generation); err != nil {
			return Sent{}, err
		}
	}
	said, err := s.sayKeyed(ctx, p.ID, room, f, say)
	if err != nil {
		return Sent{}, err
	}
	if said.Sent == nil {
		return Sent{}, ErrAway
	}
	return *said.Sent, nil
}

// sayKeyed is say for what goes under the chat's keys. When they moved on
// there, this server hears how before the device tries again.
func (s *Service) sayKeyed(ctx context.Context, user, room int64, f store.TalkFarChatRow, in farSay) (farSaid, error) {
	said, err := s.say(ctx, user, room, f, in, false)
	if errors.Is(err, ErrStale) {
		if _, nerr := s.say(ctx, user, room, f, farSay{}, false); nerr != nil {
			s.d.Log.WarnContext(ctx, "talk: a chat's keys not brought up to date", "room", room, "err", nerr)
		}
		if lerr := s.learnRoom(ctx, room); lerr != nil {
			s.d.Log.WarnContext(ctx, "talk: people's keys not learned", "room", room, "err", lerr)
		}
	}
	return said, err
}

// generationOut checks a generation made by a device here for a chat
// another server numbers, as that server will, and writes it down for it.
func (s *Service) generationOut(ctx context.Context, p Person, room int64, at seat, key store.TalkSenderKeyRow, g *NewGeneration, used int32) (*farGeneration, error) {
	q := store.New(s.d.Pool)
	r, err := q.TalkRoom(ctx, room)
	if err != nil {
		return nil, orNoRoomIfMissing(err)
	}
	if err := checkGeneration(ctx, q, r, at, key, g, used); err != nil {
		return nil, err
	}
	members, err := q.TalkFarMembers(ctx, room)
	if err != nil {
		return nil, err
	}
	address := make(map[int64]string, len(members))
	for _, m := range members {
		address[m.UserID] = s.address(m.Username)
	}
	out := &farGeneration{Gen: g.Gen, From: address[p.ID], Number: at.me, Pgen: key.Pgen, Commitment: g.Commitment, Signature: g.Signature}
	for _, w := range g.Wraps {
		out.Wraps = append(out.Wraps, farWrap{To: address[w.User], Wrap: w.Wrap})
	}
	return out, nil
}

// generationIn is a generation from a device of another server with this
// server's ids; ErrStale when it is for others than are in the chat.
func (s *Service) generationIn(ctx context.Context, room int64, g *farGeneration) (*NewGeneration, error) {
	who, err := s.people(ctx, room)
	if err != nil {
		return nil, err
	}
	out := &NewGeneration{Gen: g.Gen, Commitment: g.Commitment, Signature: g.Signature}
	for _, w := range g.Wraps {
		m, ok := who.find(w.To)
		if !ok {
			return nil, ErrStale
		}
		out.Wraps = append(out.Wraps, UserWrap{User: m.UserID, Wrap: w.Wrap})
	}
	return out, nil
}

// saidSealed does here what somebody of another server says in an Encrypted
// chat numbered here: a message, a new generation, or both.
func (s *Service) saidSealed(ctx context.Context, far store.TalkFarPersonRow, in farSay) (*Sent, error) {
	var gen *NewGeneration
	var err error
	if in.Generation != nil {
		if gen, err = s.generationIn(ctx, in.Room, in.Generation); err != nil {
			return nil, err
		}
	}
	p, at := Person{ID: far.ID}, seat{s.sealing("", 0, in.Room), far.ID}
	if in.Message == nil {
		if gen == nil {
			return nil, nil
		}
		key, err := s.farSenderKey(ctx, far, in.Generation.Pgen)
		if err != nil {
			return nil, err
		}
		if err := s.newGeneration(ctx, p, in.Room, at, key, gen); err != nil {
			return nil, err
		}
		s.reach(in.Room)
		return nil, nil
	}
	h, ok := ParseMessage(in.Message.Body)
	switch {
	case !ok || in.Message.Media != "" && !MediaKinds[in.Message.Media]:
		return nil, ErrBadMessage
	case h.Kind == KindNotice && s.d.LiveKit == nil:
		return nil, ErrCallsOff
	}
	if _, err := s.farSenderKey(ctx, far, h.SenderPgen); err != nil {
		return nil, err
	}
	sent, err := s.sendSealed(ctx, p, in.Room, at, in.Message.Body, gen, in.Message.Media)
	if errors.Is(err, ErrStale) {
		// Perhaps because somebody's keys are not known here yet.
		s.background(ctx, "people's keys", func(ctx context.Context) error { return s.learnRoom(ctx, in.Room) })
	}
	if err != nil {
		return nil, err
	}
	return &sent, nil
}

// newGeneration keeps a generation that comes without a message (one made
// for a message to send later).
func (s *Service) newGeneration(ctx context.Context, p Person, room int64, at seat, key store.TalkSenderKeyRow, gen *NewGeneration) error {
	return db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		return s.keepGeneration(ctx, q, at, p, key, gen, gen.Gen, room)
	})
}

// farSenderKey is the identity somebody of another server signs with now,
// asked of their server when it is not the one known.
func (s *Service) farSenderKey(ctx context.Context, far store.TalkFarPersonRow, pgen int32) (store.TalkSenderKeyRow, error) {
	q := store.New(s.d.Pool)
	key, err := q.TalkSenderKey(ctx, far.ID)
	if err == nil && key.Pgen >= pgen || err != nil && !db.NotFound(err) {
		return key, err
	}
	if err := s.learn(ctx, far.Server, []string{addressIn(far.Username)}); err != nil {
		return key, err
	}
	key, err = q.TalkSenderKey(ctx, far.ID)
	if db.NotFound(err) {
		return key, ErrNoKeys
	}
	return key, err
}

// keysAhead is the most keys another server may be ahead of a chat's host.
const keysAhead = 100

// keysThere hears which key of a chat numbered here another server has last.
// It is later than this server's own only when this one was put back from a
// backup: a key with a number that was given before would be another on each
// side, so the next one follows theirs. Only in chats of two: in a group
// the servers may have come differently far.
func (s *Service) keysThere(ctx context.Context, r store.TalkRoom, gen int32) error {
	if !between(r) || r.Host != "" || r.Kind != "direct" || gen <= r.Gen {
		return nil
	}
	n, err := store.New(s.d.Pool).TalkKeysMovedOn(ctx, store.TalkKeysMovedOnParams{ID: r.ID, Theirs: gen, Most: keysAhead})
	if err == nil && n > 0 {
		s.d.Log.InfoContext(ctx, "talk: a chat's keys go on from the other server's", "room", r.ID, "from", r.Gen, "to", gen)
	}
	return err
}

// asksKeys says whether another server is asked for the last key it has,
// with an update that holds nothing: this server's numbers have moved on
// since, as they do when it is put back from a backup (MoveTalkNumbers).
func asksKeys(r store.TalkRoom, sent int64) bool {
	return between(r) && r.Kind == "direct" && r.LastSeq-sent >= 1_000_000
}

// keysFor puts in an update what a server lacks of a chat's keys: the
// generations, then its own people's wraps. It says whether that is all of
// them, so that messages can follow.
func (s *Service) keysFor(ctx context.Context, q *store.Queries, r store.TalkRoom, server string, has farHas, out *farUpdate) (bool, error) {
	out.Gen, out.Rotate = r.Gen, r.Rotate
	gens, err := q.TalkGenerationsAfter(ctx, store.TalkGenerationsAfterParams{RoomID: r.ID, Gen: has.Gen, Limit: farKeys})
	if err != nil {
		return false, err
	}
	var ids []int64
	for _, g := range gens {
		ids = append(ids, g.CreatorID)
	}
	makers, err := s.addresses(ctx, q, r.ID, ids)
	if err != nil {
		return false, err
	}
	for _, g := range gens {
		out.Generations = append(out.Generations, farGeneration{Gen: g.Gen, From: makers[g.CreatorID], Number: g.CreatorID, Pgen: g.CreatorPgen,
			Commitment: g.Commitment, Signature: g.Signature})
	}
	if len(gens) == farKeys {
		return false, nil
	}
	wraps, err := q.TalkRoomKeysFor(ctx, store.TalkRoomKeysForParams{Server: server, RoomID: r.ID, N: has.Keys, Lim: farKeys})
	for _, w := range wraps {
		out.Wraps = append(out.Wraps, farWrap{Gen: w.Gen, To: addressIn(w.Username), Wrap: w.Wrap})
		out.Keys = w.N
	}
	return len(wraps) < farKeys, err
}

// addresses are those of people who are or were in a chat; without who is
// gone, and who had an address that is another's now.
func (s *Service) addresses(ctx context.Context, q *store.Queries, room int64, ids []int64) (map[int64]string, error) {
	rows, err := q.TalkFarWriters(ctx, store.TalkFarWritersParams{RoomID: room, Ids: ids})
	out := make(map[int64]string, len(rows))
	for _, w := range rows {
		if a := s.address(w.Username); validAddress(a) {
			out[w.UserID] = a
		}
	}
	return out, err
}

// isHere says whether an address is of this server.
func (s *Service) isHere(address string) bool {
	id, err := ocm.ParseCloudID(address)
	return err == nil && ocm.SameServer(id.Server, s.d.Servers.Host())
}

func validAddress(a string) bool { _, err := ocm.ParseCloudID(a); return err == nil }

// identity names one generation of a person's identity.
type identity struct {
	user int64
	pgen int32
}

// sealedNews is what an update of an Encrypted chat needs looked up before
// it is taken: whose each address is, and the public identities of who
// signed.
type sealedNews struct {
	who    farPeople
	ids    map[string]int64
	public map[identity][]byte
}

// lookUp reads what is known of the people an update names.
func (s *Service) lookUp(ctx context.Context, r store.TalkRoom, u farUpdate) (sealedNews, error) {
	q := store.New(s.d.Pool)
	n := sealedNews{ids: map[string]int64{}, public: map[identity][]byte{}}
	var err error
	if n.who, err = s.people(ctx, r.ID); err != nil {
		return n, err
	}
	find := func(address string) (int64, error) {
		if id, ok := n.ids[address]; ok {
			return id, nil
		}
		var id int64
		if m, ok := n.who.find(address); ok {
			id = m.UserID
		} else if at, err := ocm.ParseCloudID(address); err == nil && r.Kind == "group" {
			// Somebody who was in the group.
			if ocm.SameServer(at.Server, s.d.Servers.Host()) {
				was, err := q.GetUserByUsername(ctx, at.User)
				if err != nil && !db.NotFound(err) {
					return 0, err
				}
				id = was.ID
			} else if far, err := s.farPerson(ctx, at, "", ""); err != nil {
				return 0, err
			} else {
				id = far.ID
			}
		}
		n.ids[address] = id
		return id, nil
	}
	params := store.TalkSignersParams{}
	want := func(address string, pgen int32) error {
		id, err := find(address)
		if id > 0 {
			params.Users, params.Pgens = append(params.Users, id), append(params.Pgens, pgen)
		}
		return err
	}
	for _, g := range u.Generations {
		if err := want(g.From, g.Pgen); err != nil {
			return n, err
		}
	}
	for _, m := range u.Messages {
		if err := want(m.From, HeadOf(m.Body).SenderPgen); err != nil {
			return n, err
		}
	}
	for _, m := range u.Members {
		if _, err := find(m.Address); err != nil {
			return n, err
		}
	}
	if len(params.Users) == 0 {
		return n, nil
	}
	rows, err := q.TalkSigners(ctx, params)
	for _, k := range rows {
		n.public[identity{k.UserID, k.Pgen}] = k.PublicBundle
	}
	return n, err
}

// lacking are the people of other servers whose identities an update needs
// and lookUp did not find, by server.
func (s *Service) lacking(u farUpdate, n sealedNews) map[string][]string {
	out := map[string][]string{}
	check := func(address string, pgen int32) {
		id, err := ocm.ParseCloudID(address)
		if err != nil || pgen <= 0 || n.public[identity{n.ids[address], pgen}] != nil || ocm.SameServer(id.Server, s.d.Servers.Host()) {
			return
		}
		if server := serverName(id.Server); !slices.Contains(out[server], address) {
			out[server] = append(out[server], address)
		}
	}
	for _, g := range u.Generations {
		check(g.From, g.Pgen)
	}
	for _, m := range u.Messages {
		check(m.From, HeadOf(m.Body).SenderPgen)
	}
	return out
}

// errNoMaker: a generation whose maker's identity cannot be had now. The
// host sends it again.
var errNoMaker = errors.New("a generation's maker is not known")

// takeSealed is take for an Encrypted chat: numbers, generations, wraps and
// messages, in that order. What this server checks is what it checks of a
// device here, as far as it knows the people; the devices check all again.
func (s *Service) takeSealed(ctx context.Context, r store.TalkRoom, u farUpdate) (farHas, []farNews, error) {
	n, err := s.lookUp(ctx, r, u)
	if err != nil {
		return farHas{}, nil, err
	}
	if lack := s.lacking(u, n); len(lack) > 0 {
		for server, people := range lack {
			if err := s.learn(ctx, server, people); err != nil {
				s.d.Log.WarnContext(ctx, "talk: people's keys not learned", "room", r.ID, "err", err)
			}
		}
		if n, err = s.lookUp(ctx, r, u); err != nil {
			return farHas{}, nil, err
		}
	}
	number := s.sealing(r.Host, r.HostRoom, r.ID)
	var news []farNews
	var has farHas
	err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		news = nil
		now, err := q.TalkRoomForUpdate(ctx, r.ID)
		if err != nil {
			return orNoRoomIfMissing(err)
		}
		if has = (farHas{Seq: now.LastSeq, Rev: now.Rev, Gen: now.Gen}); now.Host == "" || u.After > now.LastSeq {
			return nil
		}
		for _, m := range u.Members {
			if ok, err := keepNumber(ctx, q, r.ID, m.Number, n.ids[m.Address]); err != nil {
				return err
			} else if !ok && m.Number != 0 && n.ids[m.Address] != 0 {
				s.d.Log.WarnContext(ctx, "talk: a chat's server gave somebody another number", "room", r.ID, "user", n.ids[m.Address])
			}
		}
		for _, g := range u.Generations {
			if err := s.takeGeneration(ctx, q, r.ID, number, g, n, &has.Gen); err != nil {
				return err
			}
		}
		if err := s.takeWraps(ctx, q, r.ID, u.Wraps, n.who); err != nil {
			return err
		}
		has.Keys = u.Keys
		if u.Rotate && u.Gen == has.Gen {
			if err := q.TalkMarkRotate(ctx, r.ID); err != nil {
				return err
			}
		}
		last, err := q.TalkLastGen(ctx, r.ID)
		if err != nil && !db.NotFound(err) {
			return err
		}
		for _, m := range u.Messages {
			if m.Seq <= has.Seq {
				continue
			}
			if m.gone() {
				has.Seq = m.Seq
				if err := takeGone(ctx, q, r.ID, m); err != nil {
					return err
				}
				continue
			}
			got, err := s.takeSealedMessage(ctx, q, r, number, m, n, last)
			if err != nil {
				return err
			}
			has.Seq = m.Seq
			if got == nil {
				s.d.Log.WarnContext(ctx, "talk: a message of another server not kept", "room", r.ID, "seq", m.Seq)
				if err := q.TalkPassOver(ctx, store.TalkPassOverParams{ID: r.ID, Seq: m.Seq}); err != nil {
					return err
				}
				continue
			}
			last = got.head.Generation
			news = append(news, *got)
		}
		return nil
	})
	return has, news, err
}

// keepNumber keeps the number a chat's host has for somebody, and says
// whether it is theirs: a number once seen stays that person's, and a
// person's stays theirs.
func keepNumber(ctx context.Context, q *store.Queries, room, number, user int64) (bool, error) {
	if number <= 0 || user <= 0 {
		return false, nil
	}
	if err := q.TalkKeepNumber(ctx, store.TalkKeepNumberParams{RoomID: room, Number: number, UserID: user}); err != nil {
		return false, err
	}
	whose, err := q.TalkNumbered(ctx, store.TalkNumberedParams{RoomID: room, Number: number})
	if db.NotFound(err) {
		return false, nil // they have another
	}
	return whose == user, err
}

// takeGeneration keeps the next generation of a chat another server
// numbers. One that is here already must be the same.
func (s *Service) takeGeneration(ctx context.Context, q *store.Queries, room, number int64, g farGeneration, n sealedNews, gen *int32) error {
	if g.Gen <= *gen {
		have, err := q.TalkGenerationAt(ctx, store.TalkGenerationAtParams{RoomID: room, Gen: g.Gen})
		if err == nil && (!slices.Equal(have.Commitment, g.Commitment) || !slices.Equal(have.Signature, g.Signature)) || db.NotFound(err) {
			return fmt.Errorf("%w: generation %d is another than before", ErrBadKeys, g.Gen)
		}
		return err
	}
	if g.Gen != *gen+1 {
		return fmt.Errorf("%w: generation %d after %d", ErrBadKeys, g.Gen, *gen)
	}
	// Whose account is gone has no identity to check it with, here as on
	// the host; the devices then do not use it.
	maker := n.ids[g.From]
	if g.From == "" {
		whose, err := q.TalkNumbered(ctx, store.TalkNumberedParams{RoomID: room, Number: g.Number})
		if err != nil && !db.NotFound(err) {
			return err
		}
		maker = whose
	} else {
		public := n.public[identity{maker, g.Pgen}]
		if public == nil {
			return errNoMaker
		}
		if !VerifyGeneration(public, number, g.Gen, g.Number, g.Pgen, g.Commitment, g.Signature) {
			return fmt.Errorf("%w: generation %d is not signed by its maker", ErrBadKeys, g.Gen)
		}
		if ok, err := keepNumber(ctx, q, room, g.Number, maker); err != nil {
			return err
		} else if !ok {
			return fmt.Errorf("%w: generation %d is by a number of somebody else", ErrBadKeys, g.Gen)
		}
	}
	if len(g.Commitment) != 32 || len(g.Signature) != sigLen || g.Pgen <= 0 {
		return ErrBadKeys
	}
	if err := q.TalkInsertGeneration(ctx, store.TalkInsertGenerationParams{RoomID: room, Gen: g.Gen, CreatorID: maker,
		CreatorPgen: g.Pgen, Commitment: g.Commitment, Signature: g.Signature}); err != nil {
		return err
	}
	*gen = g.Gen
	return q.TalkSetGeneration(ctx, store.TalkSetGenerationParams{ID: room, Gen: g.Gen})
}

// takeWraps keeps the wraps for the people here, each for the identity they
// have.
func (s *Service) takeWraps(ctx context.Context, q *store.Queries, room int64, wraps []farWrap, who farPeople) error {
	if len(wraps) == 0 {
		return nil
	}
	members, err := q.TalkMemberKeys(ctx, room)
	if err != nil {
		return err
	}
	fp := make(map[int64]string, len(members))
	for _, m := range members {
		fp[m.UserID] = m.Fingerprint
	}
	for _, w := range wraps {
		m, ok := who.find(w.To)
		if !ok || m.Kind == "remote" || !WrapFor(w.Wrap, fp[m.UserID]) {
			s.d.Log.WarnContext(ctx, "talk: a key from another server is for nobody here", "room", room, "gen", w.Gen)
			continue
		}
		if err := q.TalkInsertRoomKey(ctx, store.TalkInsertRoomKeyParams{RoomID: room, Gen: w.Gen, UserID: m.UserID, Wrap: w.Wrap}); err != nil {
			return err
		}
		if err := q.TalkDeleteRequest(ctx, store.TalkDeleteRequestParams{RoomID: room, UserID: m.UserID}); err != nil {
			return err
		}
	}
	return nil
}

// takeSealedMessage keeps a sealed message of a chat another server
// numbers; nil when it is none of the chat, is signed by somebody else, is
// there already or goes back to an earlier generation than the message
// before it (last).
func (s *Service) takeSealedMessage(ctx context.Context, q *store.Queries, r store.TalkRoom, number int64, m farMessage, n sealedNews, last int32) (*farNews, error) {
	h, ok := ParseMessage(m.Body)
	if !ok || h.Room != number || h.Generation < last || m.Media != "" && !MediaKinds[m.Media] {
		return nil, nil
	}
	from := n.ids[m.From]
	public := n.public[identity{from, h.SenderPgen}]
	switch {
	case m.From == "":
		// Their account is gone from the host.
		whose, err := q.TalkNumbered(ctx, store.TalkNumberedParams{RoomID: r.ID, Number: h.Sender})
		if err != nil && !db.NotFound(err) {
			return nil, err
		}
		from = whose
	case from == 0 || public == nil && s.isHere(m.From) || public != nil && !VerifyMessage(public, m.Body):
		return nil, nil
	default:
		if ok, err := keepNumber(ctx, q, r.ID, h.Sender, from); err != nil || !ok {
			return nil, err
		}
	}
	if _, err := q.TalkMessageByClient(ctx, store.TalkMessageByClientParams{RoomID: r.ID, SenderID: from, ClientID: h.Client}); err == nil {
		return nil, nil
	} else if !db.NotFound(err) {
		return nil, err
	}
	at := m.At
	row, err := q.TalkSend(ctx, store.TalkSendParams{RoomID: r.ID, Gen: h.Generation, SenderID: from, ClientID: h.Client, Kind: h.Kind, Ref: h.Ref,
		Body: m.Body, System: true, AtSeq: m.Seq, AtNum: m.Num, At: &at, Expires: m.Expires})
	if db.NotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	got := farNews{body: m.Body, row: row, media: m.Media}
	if public != nil {
		fp, _ := Fingerprint(public)
		got.signer = &Signer{User: from, Pgen: h.SenderPgen, Key: SignerKey(public), Fingerprint: fp, Room: r.ID, Number: h.Sender}
	}
	h.Room, h.Sender = r.ID, from
	got.head = h
	return &got, nil
}

// farAsk asks a server for the public identities of its people.
type farAsk struct {
	// Server is who asks.
	Server string   `json:"server"`
	People []string `json:"people"`
}

type farIdentity struct {
	Pgen   int32  `json:"pgen"`
	Public []byte `json:"public"`
}

// farKnown is somebody's public identities, from their own server.
type farKnown struct {
	Address     string        `json:"address"`
	Account     string        `json:"account"`
	DisplayName string        `json:"displayName"`
	Keys        []farIdentity `json:"keys"`
}

type farKnowns struct {
	People []farKnown `json:"people"`
}

// learn asks a server for the public identities of people of its own, and
// keeps them. An identity once seen stays: another in its place is not
// taken.
func (s *Service) learn(ctx context.Context, server string, people []string) error {
	if s.d.Servers == nil || !s.d.Servers.Enabled() {
		return ErrFarOff
	}
	q := store.New(s.d.Pool)
	for some := range slices.Chunk(people, farKeys) {
		status, data, err := s.d.Servers.Post(ctx, ocm.CloudID{Server: server}.BaseURL(), "/talk/keys", farAsk{Server: s.d.Servers.Host(), People: some})
		if err != nil || status != http.StatusOK {
			return errors.Join(ErrAway, err)
		}
		var got farKnowns
		if err := json.Unmarshal(data, &got); err != nil {
			return errors.Join(ErrAway, err)
		}
		for _, k := range got.People {
			id, err := ocm.ParseCloudID(k.Address)
			if err != nil || serverName(id.Server) != serverName(server) || k.Account == "" || len(k.Account) > 128 ||
				!slices.ContainsFunc(some, func(a string) bool { return strings.EqualFold(a, k.Address) }) {
				continue
			}
			far, err := s.farPerson(ctx, id, k.Account, k.DisplayName)
			if err != nil {
				return err
			}
			for _, i := range k.Keys {
				fp, ok := Fingerprint(i.Public)
				if !ok || i.Pgen <= 0 {
					continue
				}
				if err := q.TalkKnowIdentity(ctx, store.TalkKnowIdentityParams{UserID: far.ID, Pgen: i.Pgen, PublicBundle: i.Public, Fingerprint: fp}); err != nil {
					return err
				}
				if err := q.TalkKnowAccount(ctx, store.TalkKnowAccountParams{UserID: far.ID, Pgen: i.Pgen}); err != nil {
					return err
				}
			}
			rooms, err := q.TalkRequestFarKeys(ctx, far.ID)
			if err != nil {
				return err
			}
			s.askForKeys(ctx, far.ID, rooms)
		}
	}
	return nil
}

// learnRoom learns the keys of those in an Encrypted chat of whom none are
// known (room 0: in all such chats).
func (s *Service) learnRoom(ctx context.Context, room int64) error {
	rows, err := store.New(s.d.Pool).TalkKeylessIn(ctx, room)
	if err != nil {
		return err
	}
	by := map[string][]string{}
	for _, r := range rows {
		by[r.Server] = append(by[r.Server], addressIn(r.Username))
	}
	for server, people := range by {
		err = errors.Join(err, s.learn(ctx, server, people))
	}
	return err
}

// KeysAsked gives another server the public identities of
// the people here it has somebody in a chat with. Of others it says
// nothing, whether they exist or not.
func (s *Service) KeysAsked(ctx context.Context, from ocm.Request) (any, error) {
	if s.d.Servers == nil || !s.d.Servers.Enabled() {
		return nil, ErrFarOff
	}
	var in farAsk
	if err := json.Unmarshal(from.Body, &in); err != nil || len(in.People) > farKeys {
		return nil, ErrBadMessage
	}
	who, err := ocm.ParseCloudID("chat@" + in.Server)
	if err != nil {
		return nil, ErrBadMessage
	}
	if signed, err := s.d.Servers.Proven(ctx, from, who.BaseURL()); err != nil || !signed {
		return nil, ocm.ErrNotProven
	}
	names := []string{}
	for _, a := range in.People {
		if id, err := ocm.ParseCloudID(a); err == nil && ocm.SameServer(id.Server, s.d.Servers.Host()) {
			names = append(names, strings.ToLower(id.User))
		}
	}
	rows, err := store.New(s.d.Pool).TalkKeysFor(ctx, store.TalkKeysForParams{Names: names, Server: serverName(who.Server)})
	if err != nil {
		return nil, err
	}
	out := farKnowns{People: []farKnown{}}
	for i, r := range rows {
		if i == 0 || rows[i-1].ID != r.ID {
			out.People = append(out.People, farKnown{Address: s.addressHere(r.Username), DisplayName: displayName(r.DisplayName, r.Username),
				Account: account(store.User{WebauthnHandle: r.WebauthnHandle})})
		}
		k := &out.People[len(out.People)-1]
		k.Keys = append(k.Keys, farIdentity{Pgen: r.Pgen, Public: r.PublicBundle})
	}
	return out, nil
}

// Between are the person's Encrypted chats between servers: what an app
// that cannot read them is not told of.
func (s *Service) Between(ctx context.Context, user int64) (map[int64]bool, error) {
	ids, err := store.New(s.d.Pool).TalkBetween(ctx, user)
	out := make(map[int64]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out, err
}
