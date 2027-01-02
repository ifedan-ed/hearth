package talk

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/auth/password"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/notifications"
	"hearth/internal/ocm"
)

// Chats with people of other servers (docs/decisions.md, "Talk between
// Hearth servers"): who asked whom. What the servers say about the
// messages of such a chat is servers.go.
//
// Somebody here starts a chat with an address (name@server). This server
// makes the chat, which it numbers, and offers it to the other as Open
// Cloud Mesh offers a share, with a resource type of its own (OfferType).
// The person there accepts or declines, and their server says so with the
// protocol's notifications. From then on they are contacts, and a chat
// between them needs no asking.
//
// A person of another server is a row in users of kind 'remote'
// (migration 00297), named by their address with an @ before it.

// OfferType is what a chat is called in Open Cloud Mesh: a resource type,
// and the name of its protocol.
const OfferType = ocm.TalkType

var (
	// ErrFarOff: this server talks to no others.
	ErrFarOff = fault.New(403, "talk_servers_off", "Connections to other servers are off here")
	// ErrHere: the address is of this server.
	ErrHere = fault.Invalid("talk_address_here", "That is somebody on this server: choose them by name")
	// ErrNoTalkThere: the other server is no Hearth with Talk.
	ErrNoTalkThere = fault.New(409, "talk_not_there", "That server has no Hearth Talk")
	// ErrAway: the other server cannot be reached now. A 4xx, not a 5xx:
	// Hearth Talk holds all its messages back after a 5xx, taking this
	// server for the one that is away.
	ErrAway = fault.New(409, "talk_server_away", "The other server could not be reached")
	// ErrOnlyHere: it works between people of one server only.
	ErrOnlyHere = fault.New(409, "talk_only_here", "That does not work in a chat with another server")
	// ErrStandardOnly: what an Encrypted group's messages name is this
	// server's, so it takes people of others only while it has none.
	ErrStandardOnly = fault.New(409, "talk_standard_only", "People of other servers can be added to Standard groups, and to an Encrypted one before its first message")
	// ErrDeclined: the other person said no, or is there no more.
	ErrDeclined = fault.New(403, "talk_declined", "They do not take messages from you")
)

// canFar refuses who may not chat with other servers now: the server
// talks to none, or their organisation's policy does not let them.
func (s *Service) canFar(ctx context.Context, user int64) error {
	if s.d.Servers == nil || !s.d.Servers.Enabled() {
		return ErrFarOff
	}
	if s.d.MayFederate == nil {
		return nil
	}
	return s.d.MayFederate(ctx, user)
}

// Asking is somebody of another server who asked to chat, and waits.
type Asking struct {
	ID          int64     `json:"id"`
	Address     string    `json:"address"`
	DisplayName string    `json:"displayName"`
	At          time.Time `json:"at"`
	// Encrypted: the chat they ask for is.
	Encrypted bool `json:"encrypted,omitempty"`
}

// Asked lists who waits for the person's answer.
func (s *Service) Asked(ctx context.Context, user int64) ([]Asking, error) {
	out := []Asking{}
	if s.d.Servers == nil || !s.d.Servers.Enabled() {
		return out, nil
	}
	rows, err := store.New(s.d.Pool).TalkAsking(ctx, user)
	for _, r := range rows {
		out = append(out, Asking{ID: r.FarID, Address: addressIn(r.Username), DisplayName: r.DisplayName, At: r.CreatedAt, Encrypted: r.Sealed})
	}
	return out, err
}

// farName is the username of a person of another server; addressIn is
// the address in one ("" in any other username). In lower case, however it
// was typed: a Hearth's names do not go by case.
func farName(id ocm.CloudID) string {
	return "@" + strings.ToLower(id.User) + "@" + serverName(id.Server)
}

func addressIn(username string) string {
	a, ok := strings.CutPrefix(username, "@")
	if !ok {
		return ""
	}
	return a
}

// serverName is a server as this one writes it down: lower case, with its
// scheme only where that is not https (tests).
func serverName(server string) string {
	return strings.TrimPrefix(strings.TrimRight(strings.ToLower(server), "/"), "https://")
}

// addressHere is the address of somebody here.
func (s *Service) addressHere(username string) string { return username + "@" + s.d.Servers.Host() }

// account is what this server calls somebody's account to others: it
// stays while the account does, and nobody has it after them.
func account(u store.User) string {
	sum := sha256.Sum256(append([]byte("hearth talk account\x00"), u.WebauthnHandle...))
	return hex.EncodeToString(sum[:16])
}

// farPerson is the row of a person of another server, made when there is
// none. acct and name are what their server says of them ("" when it has
// not said): when the account is another than before, the address was given
// to somebody else, who gets a row of their own.
func (s *Service) farPerson(ctx context.Context, id ocm.CloudID, acct, name string) (store.TalkFarPersonRow, error) {
	q := store.New(s.d.Pool)
	username := farName(id)
	for try := 0; ; try++ {
		p, err := q.TalkFarPerson(ctx, username)
		switch {
		case err == nil && acct != "" && p.Account != "" && p.Account != acct:
			if err := q.TalkRetireFarPerson(ctx, p.ID); err != nil {
				return p, err
			}
			continue
		case err == nil:
			if acct != "" {
				err = q.TalkKnowFarPerson(ctx, store.TalkKnowFarPersonParams{ID: p.ID, Account: acct, DisplayName: name})
				p.DisplayName = name
			}
			return p, err
		case !db.NotFound(err) || try > 2:
			return p, err
		}
		handle := make([]byte, 32)
		_, _ = rand.Read(handle)
		if _, err := q.TalkAddFarPerson(ctx, store.TalkAddFarPersonParams{Username: username, Server: serverName(id.Server),
			PasswordHash: password.None, Handle: handle}); err != nil && !db.IsUniqueViolation(err) {
			return p, err
		}
	}
}

// offer is a chat as Open Cloud Mesh carries it, in the body of a POST to
// a server's /shares.
type offer struct {
	ShareWith         string        `json:"shareWith"`
	Name              string        `json:"name"`
	ProviderID        string        `json:"providerId"`
	Owner             string        `json:"owner"`
	OwnerDisplayName  string        `json:"ownerDisplayName"`
	Sender            string        `json:"sender"`
	SenderDisplayName string        `json:"senderDisplayName"`
	ShareType         string        `json:"shareType"`
	ResourceType      string        `json:"resourceType"`
	Protocol          offerProtocol `json:"protocol"`
}

type offerProtocol struct {
	Name string `json:"name"`
	Talk struct {
		Account string `json:"account"`
		// Group: the chat is a group and Name its name; Rev is its last
		// change (groups.go).
		Group bool  `json:"group,omitempty"`
		Rev   int64 `json:"rev,omitempty"`
		// Encrypted: the chat is (farkeys.go).
		Encrypted bool `json:"encrypted,omitempty"`
	} `json:"hearth-talk"`
}

// answer is a notification about a chat offered: SHARE_ACCEPTED or
// SHARE_DECLINED, from the person it was offered to (who leaves a group with
// the second); or SHARE_UNSHARED, from the server SenderDomain, on which it
// was deleted.
type answer struct {
	NotificationType string `json:"notificationType"`
	SenderDomain     string `json:"senderDomain,omitempty"`
	ResourceType     string `json:"resourceType"`
	ProviderID       string `json:"providerId"`
	Notification     struct {
		Message string `json:"message"`
		File    struct {
			ProviderID string `json:"providerId"`
		} `json:"file"`
		User        string `json:"user"`
		DisplayName string `json:"displayName"`
		Account     string `json:"account"`
	} `json:"notification"`
}

// talkThere is what a server says its Hearth Talk can do; it refuses one
// that has none.
func (s *Service) talkThere(ctx context.Context, server string) (map[string]any, error) {
	doc, err := s.d.Servers.Discover(ctx, server)
	if err != nil {
		return nil, ErrAway
	}
	i := slices.IndexFunc(doc.ResourceTypes, func(t ocm.ResourceType) bool { return t.Name == OfferType })
	if !doc.Enabled || !doc.Signs() || i < 0 {
		return nil, ErrNoTalkThere
	}
	return doc.ResourceTypes[i].Protocols, nil
}

// takesTalk refuses a server that has no Hearth Talk, or for an Encrypted
// chat one that does not take those of others.
func (s *Service) takesTalk(ctx context.Context, server string, sealed bool) error {
	protocols, err := s.talkThere(ctx, server)
	if err == nil && sealed && protocols[sealedType] == nil {
		return ErrNoSealedThere
	}
	return err
}

// StartFar starts a chat with somebody of another server, and gives it:
// an Encrypted one if sealed, else a Standard one; two people have at most
// one of each, as here. One they already have is given back; one the other
// person asked for first is accepted. When the other server cannot be
// asked, nothing is started.
func (s *Service) StartFar(ctx context.Context, p Person, address string, sealed bool) (int64, error) {
	if err := s.canFar(ctx, p.ID); err != nil {
		return 0, err
	}
	id, err := ocm.ParseCloudID(strings.TrimPrefix(strings.TrimSpace(address), "@"))
	if err != nil {
		return 0, err
	}
	if ocm.SameServer(id.Server, s.d.Servers.Host()) {
		return 0, ErrHere
	}
	if err := s.takesTalk(ctx, id.BaseURL(), sealed); err != nil {
		return 0, err
	}
	far, err := s.farPerson(ctx, id, "", "")
	if err != nil {
		return 0, err
	}
	var room int64
	var made, offered bool
	var c store.TalkContact
	var before string // how the two stood
	err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		made = false
		if _, err := q.TalkAddContact(ctx, store.TalkAddContactParams{UserID: p.ID, FarID: far.ID, State: "asked"}); err != nil {
			return err
		}
		if c, err = q.TalkContactForUpdate(ctx, store.TalkContactForUpdateParams{UserID: p.ID, FarID: far.ID}); err != nil {
			return err
		}
		if c.State == "waiting" || c.State == "declined" {
			return nil // they asked: accepted below
		}
		before = c.State
		if c.State == "refused" || c.State == "known" {
			c.State = "asked"
			if err := q.TalkSetContact(ctx, store.TalkSetContactParams{UserID: p.ID, FarID: far.ID, State: "asked", Told: true}); err != nil {
				return err
			}
		}
		r, err := farDirect(ctx, q, p.ID, far.ID, sealed)
		if err != nil {
			return err
		}
		if room = r.ID; room != 0 {
			// Offered already, or theirs.
			if offered = r.Host != "" && c.State == "accepted"; !offered {
				_, err := q.TalkFollower(ctx, store.TalkFollowerParams{RoomID: room, Server: far.Server})
				if offered = err == nil; err != nil && !db.NotFound(err) {
					return err
				}
			}
			return nil
		}
		made = true
		room, err = makeFarDirect(ctx, q, p.ID, far.ID, sealed, "", 0)
		return err
	})
	if err != nil {
		return 0, err
	}
	if c.State == "waiting" || c.State == "declined" {
		if room, err = s.joinFar(ctx, p.ID, far.ID); err != nil || c.Sealed == sealed {
			return room, err
		}
		return s.StartFar(ctx, p, address, sealed) // they asked for the other kind
	}
	if !made {
		if err := s.unhide(ctx, p, room); err != nil {
			return 0, err
		}
	}
	if !offered {
		if err := s.offerChat(ctx, p.ID, id, room, "Chat", 0, sealed); err != nil {
			if made {
				if derr := s.dropAsked(ctx, p.ID, far.ID, room, c.State, before == "known"); derr != nil {
					s.d.Log.WarnContext(ctx, "talk: a chat not offered is still there", "room", room, "err", derr)
				}
			}
			return 0, err
		}
	}
	if !offered && c.State == "accepted" {
		// They chat already: the other server has put the person in it.
		if room, err = s.followed(ctx, p.ID, far, room, sealed); err != nil {
			return 0, err
		}
	}
	s.publish(ctx, []int64{p.ID}, event{T: "room", Room: room})
	return room, nil
}

// followed notes that another server has a direct chat made here, and gives
// the chat the two have: the other person's, if both started one at once
// and theirs stayed (joinKnown).
func (s *Service) followed(ctx context.Context, user int64, far store.TalkFarPersonRow, room int64, sealed bool) (int64, error) {
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		r, err := farDirect(ctx, q, user, far.ID, sealed)
		if err != nil {
			return err
		}
		if r.ID == 0 {
			return ErrNoRoom
		}
		if room = r.ID; r.Host != "" {
			return nil
		}
		return q.TalkAddFollower(ctx, store.TalkAddFollowerParams{RoomID: room, Server: far.Server})
	})
	if err == nil && sealed {
		s.background(ctx, "people's keys", func(ctx context.Context) error { return s.learnRoom(ctx, room) })
	}
	return room, err
}

// dropAsked takes back a chat that could not be offered, unless the other
// person's own offer came in meanwhile and settled it. known: the two know
// each other by an invitation, and go on doing so. state is how the two
// stood; those who chat already go on doing so too.
func (s *Service) dropAsked(ctx context.Context, user, far, room int64, state string, known bool) error {
	return db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		c, err := q.TalkContactForUpdate(ctx, store.TalkContactForUpdateParams{UserID: user, FarID: far})
		if err != nil || c.State != state {
			return err
		}
		if err := q.TalkDropDirect(ctx, room); err != nil || state == "accepted" {
			return err
		}
		if known {
			return q.TalkSetContact(ctx, store.TalkSetContactParams{UserID: user, FarID: far, State: "known", Told: true})
		}
		return q.TalkDeleteContact(ctx, store.TalkDeleteContactParams{UserID: user, FarID: far})
	})
}

// farDirect is the chat of a person here and one of another server, of one
// kind; its id is 0 when there is none.
func farDirect(ctx context.Context, q *store.Queries, user, far int64, sealed bool) (store.TalkRoom, error) {
	low, high := pair(user, far)
	rooms, err := q.TalkDirectRooms(ctx, store.TalkDirectRoomsParams{Low: low, High: high})
	for _, r := range rooms {
		if r.Standard != sealed {
			return q.TalkRoom(ctx, r.ID)
		}
	}
	return store.TalkRoom{}, err
}

// makeFarDirect makes it: numbered here, or on the server host where it is
// hostRoom.
func makeFarDirect(ctx context.Context, q *store.Queries, user, far int64, sealed bool, host string, hostRoom int64) (int64, error) {
	key := directKey(user, far)
	if other, err := farDirect(ctx, q, user, far, !sealed); err != nil {
		return 0, err
	} else if other.ID != 0 {
		key = secondKey(user, far, !sealed)
	}
	starter, other := user, far
	if host != "" {
		starter, other = far, user
	}
	room, err := q.TalkCreateFarDirect(ctx, store.TalkCreateFarDirectParams{DirectKey: &key, CreatedBy: &starter, Standard: !sealed, Host: host, HostRoom: hostRoom})
	if err != nil {
		return 0, err
	}
	if err := q.TalkAddMember(ctx, store.TalkAddMemberParams{RoomID: room, UserID: starter, Role: "owner"}); err != nil {
		return 0, err
	}
	return room, q.TalkAddMember(ctx, store.TalkAddMemberParams{RoomID: room, UserID: other, Role: "member"})
}

// offerChat offers a chat of somebody here to a person of another server;
// rev is not 0 for a group.
func (s *Service) offerChat(ctx context.Context, user int64, to ocm.CloudID, room int64, title string, rev int64, sealed bool) error {
	u, err := store.New(s.d.Pool).GetUser(ctx, user)
	if err != nil {
		return err
	}
	me, name := s.addressHere(u.Username), displayName(u.DisplayName, u.Username)
	o := offer{ShareWith: to.String(), Name: title, ProviderID: itoa(room), Owner: me, OwnerDisplayName: name, Sender: me, SenderDisplayName: name,
		ShareType: "user", ResourceType: OfferType}
	o.Protocol.Name, o.Protocol.Talk.Account = OfferType, account(u)
	o.Protocol.Talk.Group, o.Protocol.Talk.Rev, o.Protocol.Talk.Encrypted = rev > 0, rev, sealed
	status, _, err := s.d.Servers.Post(ctx, to.BaseURL(), "/shares", o)
	if err != nil || status >= 300 {
		s.d.Log.WarnContext(ctx, "talk: a chat not offered", "room", room, "status", status, "err", err)
		if status == http.StatusTooManyRequests {
			return ocm.ErrTooMany
		}
		return ErrAway
	}
	return nil
}

// errOffer is how a chat offered that makes no sense is refused.
var errOffer = fault.New(http.StatusBadRequest, "ocm", "The chat offered is not valid")

// OfferedTo is the name of whom a chat offered is for, as sent (the
// route's limit counts it).
func OfferedTo(from ocm.Request) string {
	var o offer
	_ = json.Unmarshal(from.Body, &o)
	id, _ := ocm.ParseCloudID(o.ShareWith)
	return id.User
}

// Offered hears of a chat another server offers to somebody here. As for
// a file (shares.Receive), the answer never says whether there is such a
// person, or whether they want it.
func (s *Service) Offered(ctx context.Context, from ocm.Request) error {
	if s.d.Servers == nil || !s.d.Servers.Enabled() {
		return ErrFarOff
	}
	var o offer
	if err := json.Unmarshal(from.Body, &o); err != nil {
		return errOffer
	}
	to, err := ocm.ParseCloudID(o.ShareWith)
	if err != nil || !ocm.SameServer(to.Server, s.d.Servers.Host()) {
		return errOffer
	}
	owner, err := ocm.ParseCloudID(o.Owner)
	room, rerr := strconv.ParseInt(o.ProviderID, 10, 64)
	acct := o.Protocol.Talk.Account
	if err != nil || rerr != nil || room <= 0 || o.ShareType != "user" || acct == "" || len(acct) > 128 || ocm.SameServer(owner.Server, s.d.Servers.Host()) {
		return errOffer
	}
	if signed, err := s.d.Servers.Proven(ctx, from, owner.BaseURL()); err != nil || !signed {
		return ocm.ErrNotProven
	}
	q := store.New(s.d.Pool)
	u, err := q.GetUserByUsername(ctx, to.User)
	if err != nil && !db.NotFound(err) {
		return err
	}
	if err != nil || u.DisabledAt != nil || u.Kind != "user" || s.canFar(ctx, u.ID) != nil {
		s.d.Log.InfoContext(ctx, "talk: a chat offered dropped: no such person, or their policy refuses it")
		return nil
	}
	far, err := s.farPerson(ctx, owner, acct, o.OwnerDisplayName)
	if err != nil {
		return err
	}
	if o.Protocol.Talk.Group {
		return s.invited(ctx, u.ID, far, room, o)
	}
	fresh, both, joined := false, false, int64(0)
	var kept int64 // the chat the two had, offered back
	sealed := o.Protocol.Talk.Encrypted
	mineFirst := strings.ToLower(s.addressHere(u.Username)) < strings.ToLower(owner.User)+"@"+serverName(owner.Server)
	err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		n, err := q.TalkAddContact(ctx, store.TalkAddContactParams{UserID: u.ID, FarID: far.ID, State: "waiting", Room: room, Sealed: sealed})
		if err != nil || n == 1 {
			fresh = err == nil
			return err
		}
		c, err := q.TalkContactForUpdate(ctx, store.TalkContactForUpdateParams{UserID: u.ID, FarID: far.ID})
		if err != nil {
			return err
		}
		own, err := farDirect(ctx, q, u.ID, far.ID, sealed)
		if err != nil {
			return err
		}
		if c.State == "accepted" && own.Host == "" {
			joined, err = joinKnown(ctx, q, u.ID, far, own, room, sealed, mineFirst)
			return err
		}
		// Both asked at once: that is a yes from both, and of two chats of
		// one kind one stays, that of the address that sorts first. The
		// other server comes to the same end.
		if c.State == "asked" && own.ID != 0 && own.Host == "" && mineFirst {
			return nil
		}
		if own.ID != 0 && own.Host == "" && (c.State == "asked" || c.State == "refused") {
			// Their server lost a chat the two had (it was put back from
			// an old backup, say): what they wrote is here alone, so that
			// chat stays and theirs, a new one, goes.
			wrote, err := q.TalkWroteIn(ctx, store.TalkWroteInParams{RoomID: own.ID, SenderID: far.ID})
			if err != nil {
				return err
			}
			if wrote {
				kept = own.ID
				return nil
			}
		}
		// Accepted, with a copy of a chat of theirs: their server does not
		// know that this one has it, or it lost the chat and made another.
		both = c.State == "asked" || c.State == "refused" || c.State == "known" || c.State == "accepted"
		return q.TalkSetContact(ctx, store.TalkSetContactParams{UserID: u.ID, FarID: far.ID, State: c.State, Room: room, Sealed: sealed, Told: c.State != "accepted"})
	})
	switch {
	case err != nil:
		return err
	case joined != 0:
		s.publish(ctx, []int64{u.ID}, event{T: "room", Room: joined})
		s.background(ctx, "a chat with somebody known", func(ctx context.Context) error {
			if err := s.hear(ctx, u.ID, joined, true); err != nil || !sealed {
				return err
			}
			return s.learnRoom(ctx, joined)
		})
		return nil
	case kept != 0:
		// The no first: of two chats that both stand, their server may keep
		// its own.
		s.background(ctx, "a chat the two had", func(ctx context.Context) error {
			if _, _, err := s.answerOffer(ctx, u.ID, far.ID, room, "SHARE_DECLINED"); err != nil {
				return err
			}
			return s.offerChat(ctx, u.ID, owner, kept, "Chat", 0, sealed)
		})
		return nil
	case both:
		_, err = s.joinFar(ctx, u.ID, far.ID)
		return err
	case !fresh:
		return nil // asked before, or declined: said again to nobody
	}
	s.publish(ctx, []int64{u.ID}, event{T: "room"})
	if s.d.Notify != nil {
		announce, err := s.d.Notify.Notify(ctx, nil, u.ID, notifications.KindTalk,
			displayName(o.OwnerDisplayName, owner.User)+" ("+addressIn(farName(owner))+") wants to chat", "/talk")
		if err != nil {
			return err
		}
		announce()
	}
	return nil
}

// joinKnown makes this server's copy of a chat offered by somebody the
// person already chats with, which needs no asking. own is the chat of that
// kind the two have: when both started one at once, the one of the address
// that sorts first stays, and nothing was written in the other yet.
func joinKnown(ctx context.Context, q *store.Queries, user int64, far store.TalkFarPersonRow, own store.TalkRoom, room int64, sealed, mineFirst bool) (int64, error) {
	if own.ID != 0 {
		if own.Host != "" || own.LastSeq > 0 || mineFirst {
			return 0, nil
		}
		if err := q.TalkDropDirect(ctx, own.ID); err != nil {
			return 0, err
		}
	}
	return makeFarDirect(ctx, q, user, far.ID, sealed, far.Server, room)
}

// AcceptFar accepts the chat somebody of another server asked for, and
// gives it.
func (s *Service) AcceptFar(ctx context.Context, p Person, far int64) (int64, error) {
	if err := s.canFar(ctx, p.ID); err != nil {
		return 0, err
	}
	return s.joinFar(ctx, p.ID, far)
}

// joinFar makes this server's copy of a chat offered, and tells the other
// server that it is accepted; when that one is away, it hears later
// (FarSweep). A chat the person had asked for themselves goes, and what
// they wrote in it is sent in this one, as last edited and with its files:
// a thread's replies as messages of their own. The copy of a chat that
// server has lost stays to be read.
func (s *Service) joinFar(ctx context.Context, user, far int64) (int64, error) {
	var room int64
	var later []store.TalkScheduleRow
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		later = nil
		c, err := q.TalkContactForUpdate(ctx, store.TalkContactForUpdateParams{UserID: user, FarID: far})
		if db.NotFound(err) {
			return ErrNoRoom
		}
		if err != nil {
			return err
		}
		old, err := farDirect(ctx, q, user, far, c.Sealed)
		if err != nil {
			return err
		}
		lost := old.Host != "" && c.Room != 0 && old.HostRoom != c.Room
		if c.State == "accepted" && old.ID != 0 && !lost {
			room = old.ID
			return nil
		}
		if c.Room == 0 {
			return ErrNoRoom
		}
		if old.Host != "" && !lost {
			room = old.ID // the copy is here already
			return q.TalkSetContact(ctx, store.TalkSetContactParams{UserID: user, FarID: far, State: "accepted", Room: c.Room, Sealed: c.Sealed, Told: false})
		}
		them, err := q.TalkFarPersonByID(ctx, far)
		if err != nil {
			return err
		}
		var written []store.TalkOwnWrittenRow
		if old.ID != 0 {
			// Nothing is written in an Encrypted one before the answer.
			if !lost {
				if written, err = q.TalkOwnWritten(ctx, store.TalkOwnWrittenParams{RoomID: old.ID, SenderID: user}); err != nil {
					return err
				}
			}
			if err := q.TalkGiveUpDirect(ctx, old.ID); err != nil {
				return err
			}
		}
		if room, err = makeFarDirect(ctx, q, user, far, c.Sealed, them.Server, c.Room); err != nil {
			return err
		}
		if old.ID != 0 && (!lost || old.LastSeq == 0) {
			if err := q.TalkMoveAttachments(ctx, store.TalkMoveAttachmentsParams{ToRoom: room, FromRoom: old.ID}); err != nil {
				return err
			}
			if err := q.TalkDropDirect(ctx, old.ID); err != nil {
				return err
			}
		}
		for _, w := range written {
			pl, ok := ParsePlain(w.Body)
			if !ok {
				continue
			}
			if e, ok := ParsePlain(w.Edited); ok {
				// An edit is new words; the rest stays.
				top := object(pl.Payload)
				top["text"] = raw(ReadBody(e.Payload).Text)
				pl.Payload = raw(top)
			}
			pl.Head.Room, pl.Head.Ref = room, 0
			l, err := q.TalkSchedule(ctx, store.TalkScheduleParams{RoomID: room, SenderID: user, ClientID: w.ClientID,
				Body: PlainMessage(pl.Head, pl.Payload), SendAt: time.Now()})
			if err != nil {
				return err
			}
			later = append(later, l)
		}
		return q.TalkSetContact(ctx, store.TalkSetContactParams{UserID: user, FarID: far, State: "accepted", Room: c.Room, Sealed: c.Sealed, Told: false})
	})
	if err != nil {
		return 0, err
	}
	s.publish(ctx, []int64{user}, event{T: "room", Room: room})
	s.background(ctx, "an accepted chat", func(ctx context.Context) error {
		if err := s.tellAccepted(ctx, user, far); err != nil {
			return err
		}
		for _, l := range later { // in the order they were written
			if _, err := s.Release(ctx, l.ID); err != nil {
				return err // the sweep sends them (ReleaseDue)
			}
		}
		return nil
	})
	return room, nil
}

// tellAccepted tells the other server that somebody here accepted its
// chat, then takes what was written in it so far.
func (s *Service) tellAccepted(ctx context.Context, user, far int64) error {
	q := store.New(s.d.Pool)
	key := store.TalkContactParams{UserID: user, FarID: far}
	c, err := q.TalkContact(ctx, key)
	if err != nil || c.Told || c.State != "accepted" {
		return err
	}
	status, data, err := s.answerOffer(ctx, user, far, c.Room, "SHARE_ACCEPTED")
	if err != nil {
		return err
	}
	if noChat(status, data) {
		return q.TalkSetContact(ctx, store.TalkSetContactParams{UserID: user, FarID: far, State: "refused", Room: c.Room, Sealed: c.Sealed, Told: true})
	}
	if status >= 300 {
		return ErrAway
	}
	if err := q.TalkContactTold(ctx, store.TalkContactToldParams(key)); err != nil {
		return err
	}
	them, err := q.TalkFarPersonByID(ctx, far)
	if err != nil {
		return err
	}
	r, err := q.TalkRoomByHost(ctx, store.TalkRoomByHostParams{Host: them.Server, HostRoom: c.Room})
	if db.NotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := s.hear(ctx, user, r.ID, true); err != nil || r.Standard {
		return err
	}
	return s.learnRoom(ctx, r.ID)
}

// answerOffer sends a notification about a chat offered.
func (s *Service) answerOffer(ctx context.Context, user, far, room int64, kind string) (int, []byte, error) {
	q := store.New(s.d.Pool)
	u, err := q.GetUser(ctx, user)
	if err != nil {
		return 0, nil, err
	}
	them, err := q.TalkFarPersonByID(ctx, far)
	if err != nil {
		return 0, nil, err
	}
	a := answer{NotificationType: kind, ResourceType: OfferType, ProviderID: itoa(room)}
	n := &a.Notification
	n.Message, n.File.ProviderID, n.User = kind, a.ProviderID, s.addressHere(u.Username)
	if kind == "SHARE_ACCEPTED" {
		n.DisplayName, n.Account = displayName(u.DisplayName, u.Username), account(u)
	}
	status, data, err := s.d.Servers.Post(ctx, ocm.CloudID{Server: them.Server}.BaseURL(), "/notifications", a)
	if err != nil {
		return 0, nil, ErrAway
	}
	return status, data, nil
}

// DeclineFar declines the chat somebody of another server asked for: they
// are told, and asking again brings nothing up here. Starting a chat with
// them later accepts it after all.
func (s *Service) DeclineFar(ctx context.Context, p Person, far int64) error {
	var room int64
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		c, err := q.TalkContactForUpdate(ctx, store.TalkContactForUpdateParams{UserID: p.ID, FarID: far})
		if db.NotFound(err) || err == nil && c.State != "waiting" {
			return ErrNoRoom
		}
		if err != nil {
			return err
		}
		room = c.Room
		return q.TalkSetContact(ctx, store.TalkSetContactParams{UserID: p.ID, FarID: far, State: "declined", Room: c.Room, Sealed: c.Sealed, Told: true})
	})
	if err != nil {
		return err
	}
	s.publish(ctx, []int64{p.ID}, event{T: "room"})
	s.background(ctx, "a declined chat", func(ctx context.Context) error {
		_, _, err := s.answerOffer(ctx, p.ID, far, room, "SHARE_DECLINED")
		return err
	})
	return nil
}

// Answered hears whether somebody of another server accepted a chat
// offered from here. What does not fit, whatever it is, gets one answer.
func (s *Service) Answered(ctx context.Context, from ocm.Request) error {
	if s.d.Servers == nil || !s.d.Servers.Enabled() {
		return ErrFarOff
	}
	var a answer
	if err := json.Unmarshal(from.Body, &a); err != nil {
		return errOffer
	}
	if a.NotificationType == "SHARE_UNSHARED" {
		return s.goneFar(ctx, from, a)
	}
	n := a.Notification
	id, err := ocm.ParseCloudID(n.User)
	room, rerr := strconv.ParseInt(a.ProviderID, 10, 64)
	if err != nil || rerr != nil {
		return ErrNoRoom
	}
	if signed, err := s.d.Servers.Proven(ctx, from, id.BaseURL()); err != nil || !signed {
		return ocm.ErrNotProven
	}
	q := store.New(s.d.Pool)
	far, r, locals, err := s.hosted(ctx, q, room, id)
	if err != nil {
		return err
	}
	if r.Kind == "group" {
		if a.NotificationType == "SHARE_DECLINED" {
			return s.RemoveMember(ctx, Person{ID: far.ID}, "member", room, far.ID)
		}
		return nil // whoever was added is in it already
	}
	local := locals[0]
	switch a.NotificationType {
	case "SHARE_ACCEPTED":
		if n.Account == "" || len(n.Account) > 128 || far.Account != "" && far.Account != n.Account {
			return ErrNoRoom
		}
		if err := q.TalkKnowFarPerson(ctx, store.TalkKnowFarPersonParams{ID: far.ID, Account: n.Account, DisplayName: n.DisplayName}); err != nil {
			return err
		}
		err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
			if err := q.TalkSetContact(ctx, store.TalkSetContactParams{UserID: local, FarID: far.ID, State: "accepted", Told: true}); err != nil {
				return err
			}
			return q.TalkAddFollower(ctx, store.TalkAddFollowerParams{RoomID: room, Server: far.Server})
		})
	case "SHARE_DECLINED":
		c, cerr := q.TalkContact(ctx, store.TalkContactParams{UserID: local, FarID: far.ID})
		if cerr != nil || c.State != "asked" {
			return cerr
		}
		err = q.TalkSetContact(ctx, store.TalkSetContactParams{UserID: local, FarID: far.ID, State: "refused", Told: true})
	default:
		return errOffer
	}
	if err != nil {
		return err
	}
	s.publish(ctx, []int64{local}, event{T: "room", Room: room})
	if a.NotificationType == "SHARE_ACCEPTED" {
		s.background(ctx, "an accepted chat", func(ctx context.Context) error {
			var err error
			if !r.Standard {
				err = s.learnRoom(ctx, room)
			}
			return errors.Join(err, s.offerOther(ctx, local, far, !r.Standard))
		})
	}
	return nil
}

// offerOther offers the chat of the other kind than sealed that somebody
// here asked for as well, while the first was not answered.
func (s *Service) offerOther(ctx context.Context, user int64, far store.TalkFarPersonRow, sealed bool) error {
	q := store.New(s.d.Pool)
	r, err := farDirect(ctx, q, user, far.ID, !sealed)
	if err != nil || r.ID == 0 || r.Host != "" {
		return err
	}
	if _, err := q.TalkFollower(ctx, store.TalkFollowerParams{RoomID: r.ID, Server: far.Server}); !db.NotFound(err) {
		return err
	}
	to, err := ocm.ParseCloudID(addressIn(far.Username))
	if err != nil {
		return err
	}
	if err := s.offerChat(ctx, user, to, r.ID, "Chat", 0, !sealed); err != nil {
		return err
	}
	_, err = s.followed(ctx, user, far, r.ID, !sealed)
	if err == nil {
		s.reach(r.ID)
	}
	return err
}

// hosted is a chat numbered here that id, somebody of another server, is
// in: who they are, and the people here who are in it.
func (s *Service) hosted(ctx context.Context, q *store.Queries, room int64, id ocm.CloudID) (far store.TalkFarPersonRow, r store.TalkRoom, locals []int64, err error) {
	if far, err = q.TalkFarPerson(ctx, farName(id)); err != nil {
		return far, r, nil, orNoRoomIfMissing(err)
	}
	if r, err = q.TalkRoom(ctx, room); err != nil {
		return far, r, nil, orNoRoomIfMissing(err)
	}
	members, err := q.TalkFarMembers(ctx, room)
	in := false
	for _, m := range members {
		if m.Kind != "remote" {
			locals = append(locals, m.UserID)
		}
		in = in || m.UserID == far.ID
	}
	if err == nil && (!r.Far || r.Host != "" || !in || len(locals) == 0) {
		err = ErrNoRoom
	}
	return far, r, locals, err
}

// mayAny refuses a chat none of whose people here may chat with other
// servers now.
func (s *Service) mayAny(ctx context.Context, locals []int64) error {
	err := error(ErrNoRoom)
	for _, u := range locals {
		if err = s.canFar(ctx, u); err == nil {
			return nil
		}
	}
	return err
}

// background does what nobody waits for: a word to another server.
func (s *Service) background(ctx context.Context, what string, f func(context.Context) error) {
	if s.d.Servers == nil || !s.d.Servers.Enabled() {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	go func() {
		defer cancel()
		if err := f(ctx); err != nil {
			s.d.Log.WarnContext(ctx, "talk: another server not told", "what", what, "err", err)
		}
	}()
}
