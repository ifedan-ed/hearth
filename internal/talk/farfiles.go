package talk

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/ocm"
)

// What a message carries besides words, in a chat with people of other
// servers.
//
// Files, pictures and voice messages are attachments sealed into the chat
// (media.go). The chat's host keeps them all: one from somebody of another
// server goes to the host as it is uploaded, and the other servers fetch
// one when it is first opened there, and keep it. In a message each server
// has its own number for it (talk_attachments.host_id is the host's).
//
// A file of Files is shared with each member, with those of other servers
// as Open Cloud Mesh shares a file, and shown as a card. The card names
// the share of each (shares, by address) and whose file it is (home); the
// server of each accepts that share for them when the card arrives.

// object reads a JSON object; nil when it is none.
func object(raw []byte) map[string]json.RawMessage {
	var o map[string]json.RawMessage
	if json.Unmarshal(raw, &o) != nil {
		return nil
	}
	return o
}

func raw(v any) json.RawMessage { b, _ := json.Marshal(v); return b }

// mapFiles gives a payload with each attachment's number as to says; the
// payload itself when none changes. An attachment is named in file, pic,
// voice, and in the pic of a link's preview.
func mapFiles(payload []byte, to func(int64) (int64, error)) ([]byte, error) {
	swap := func(in map[string]json.RawMessage, name string) (bool, error) {
		o := object(in[name])
		var id int64
		if json.Unmarshal(o["id"], &id) != nil || id <= 0 {
			return false, nil
		}
		n, err := to(id)
		if err != nil || n == id {
			return false, err
		}
		o["id"] = raw(n)
		in[name] = raw(o)
		return true, nil
	}
	top := object(payload)
	page := object(top["preview"])
	changed, err := swap(page, "pic")
	if changed {
		top["preview"] = raw(page)
	}
	for _, name := range []string{"file", "pic", "voice"} {
		if err != nil {
			break
		}
		var one bool
		one, err = swap(top, name)
		changed = changed || one
	}
	if err != nil || !changed {
		return payload, err
	}
	return raw(top), nil
}

// farHome is whose file a card shows: their address, and the file's number
// on their server.
type farHome struct {
	By   string `json:"by"`
	File int64  `json:"file"`
}

// farCard is a card as servers give it to each other, and as one keeps the
// card of another.
type farCard struct {
	Kind   string            `json:"kind"`
	Title  string            `json:"title"`
	Sub    string            `json:"sub,omitempty"`
	Mime   string            `json:"mime,omitempty"`
	URL    string            `json:"url"`
	File   int64             `json:"file,omitempty"`
	Shares map[string]string `json:"shares,omitempty"`
	Home   *farHome          `json:"home,omitempty"`
}

// sharedFiles is where a card opens for a device that knows no better.
const sharedFiles = "/files/shared"

// onlyHere says whether a message holds something of this server alone,
// which nobody elsewhere could open: a card of something in Hearth but a
// file shared with everybody in the chat, a poll, a sticker of this
// server's packs, a notice farNotice does not name.
func onlyHere(kind int16, payload []byte) bool {
	if kind == KindNotice {
		return !farNotice(payload)
	}
	top := object(payload)
	var c farCard
	if top["card"] != nil && (json.Unmarshal(top["card"], &c) != nil || len(c.Shares) == 0) {
		return true
	}
	return top["poll"] != nil || object(top["sticker"]) != nil
}

// farNotice says whether a notice goes to other servers: a call's, or how
// long messages stay.
func farNotice(payload []byte) bool { return callNotice(payload) || noticeOf(payload) == "expiry" }

// callNotice says whether a notice is a call's: its first, or a new key.
func callNotice(payload []byte) bool {
	n := noticeOf(payload)
	return n == "call" || n == "callkey"
}

func noticeOf(payload []byte) string {
	var n struct {
		Notice string `json:"notice"`
	}
	_ = json.Unmarshal(payload, &n)
	return n.Notice
}

// farOut is a payload written by from (an address; "" for a guest, a bot)
// as the other servers get it: what only this server has is its name in
// words.
func farOut(payload []byte, from string) []byte {
	top := object(payload)
	if top["card"] == nil && top["poll"] == nil && object(top["sticker"]) == nil {
		return payload
	}
	b := ReadBody(payload)
	words := func(s string) {
		if b.Text == "" {
			top["text"] = raw(s)
		}
	}
	if b.Poll != nil {
		delete(top, "poll")
		words(b.Poll.Question)
	}
	if object(top["sticker"]) != nil && b.Pic != nil {
		delete(top, "sticker")
		delete(top, "pic")
		words(b.Pic.Name)
	}
	var c farCard
	if top["card"] != nil && json.Unmarshal(top["card"], &c) == nil && len(c.Shares) > 0 && from != "" {
		if c.Home == nil {
			c.Home = &farHome{By: from, File: c.File}
		}
		c.File, c.URL = 0, sharedFiles
		top["card"] = raw(c)
	} else if top["card"] != nil {
		delete(top, "card")
		words(c.Title)
	}
	return raw(top)
}

// farIn is a payload from another server as this one keeps it, written by
// from. A card of a file from here opens it as for anybody here.
func (s *Service) farIn(payload []byte, from string) []byte {
	top := object(payload)
	if top["card"] == nil {
		return payload
	}
	var c farCard
	if json.Unmarshal(top["card"], &c) != nil || c.Home == nil || !strings.EqualFold(c.Home.By, from) || len(c.Shares) == 0 {
		delete(top, "card")
		if ReadBody(payload).Text == "" {
			top["text"] = raw(c.Title)
		}
		return raw(top)
	}
	c.File, c.URL = 0, sharedFiles
	if id, err := ocm.ParseCloudID(from); err == nil && ocm.SameServer(id.Server, s.d.Servers.Host()) {
		c.File, c.URL = c.Home.File, "/files/id/"+itoa(c.Home.File)
	}
	top["card"] = raw(c)
	return raw(top)
}

// takeShares accepts, for the people here, the file a card shares with
// them. One that cannot be accepted waits with their other shares.
func (s *Service) takeShares(ctx context.Context, payload []byte, who farPeople) {
	var b struct {
		Card *farCard `json:"card"`
	}
	if s.d.AcceptShare == nil || json.Unmarshal(payload, &b) != nil || b.Card == nil || b.Card.Home == nil {
		return
	}
	for address, id := range b.Card.Shares {
		if m, ok := who.find(address); ok && m.Kind != "remote" {
			if err := s.d.AcceptShare(ctx, m.UserID, b.Card.Home.By, id); err != nil {
				s.d.Log.WarnContext(ctx, "talk: a file shared in a chat not accepted", "user", m.UserID, "err", err)
			}
		}
	}
}

// mediaOf is the details' section a message of another server is listed
// in, "" for none: as its sender's device says of one written here
// (MarkMedia).
func mediaOf(payload []byte) string {
	var b struct {
		Voice, Pic json.RawMessage
		Sticker    bool
		Xkcd       json.RawMessage
		File       *struct {
			Mime string
		}
		Card *farCard
	}
	_ = json.Unmarshal(payload, &b)
	switch {
	case b.Voice != nil:
		return "voice"
	case b.Pic != nil && !b.Sticker && b.Xkcd == nil:
		return "media"
	case b.File != nil && (strings.HasPrefix(b.File.Mime, "image/") || strings.HasPrefix(b.File.Mime, "video/")):
		return "media"
	case b.File != nil, b.Card != nil:
		return "file"
	}
	return ""
}

// farPart lists a message from another server in the details.
func (s *Service) farPart(ctx context.Context, h Head, seq int64, payload []byte) error {
	kind := mediaOf(payload)
	if kind == "" || h.Kind != KindMessage {
		return nil
	}
	return store.New(s.d.Pool).TalkMarkMedia(ctx, store.TalkMarkMediaParams{Kind: kind, RoomID: h.Room, Seq: seq, SenderID: h.Sender})
}

// farFetch asks a chat's host for an attachment.
type farFetch struct {
	// Server is who asks.
	Server string `json:"server"`
	Room   int64  `json:"room"`
	File   int64  `json:"file"`
}

// PutFar is PutAttachment for a chat another server numbers: the
// attachment goes there, and is kept here with its number there.
func (s *Service) PutFar(ctx context.Context, p Person, room int64, data []byte) (int64, error) {
	if err := s.canFar(ctx, p.ID); err != nil {
		return 0, err
	}
	if err := checkAttachment(data); err != nil {
		return 0, err
	}
	q := store.New(s.d.Pool)
	f, err := q.TalkFarChat(ctx, store.TalkFarChatParams{UserID: p.ID, RoomID: room})
	if err != nil {
		return 0, orNoRoomIfMissing(err)
	}
	if f.State != "accepted" {
		return 0, ErrDeclined
	}
	if err := s.toldFar(ctx, p.ID, f); err != nil {
		return 0, err
	}
	there, err := s.putThere(ctx, p.ID, room, f, data)
	if err != nil {
		return 0, err
	}
	id, err := q.TalkPutAttachment(ctx, store.TalkPutAttachmentParams{RoomID: room, UploaderID: &p.ID, Data: data, HostID: there})
	if !f.Standard {
		// A sealed message names it by the host's number on every server.
		id = there
	}
	return id, err
}

// putThere brings an attachment to the chat's host, and gives its number
// there.
func (s *Service) putThere(ctx context.Context, user, room int64, f store.TalkFarChatRow, data []byte) (int64, error) {
	u, err := store.New(s.d.Pool).GetUser(ctx, user)
	if err != nil {
		return 0, err
	}
	path := "/talk/attach?" + url.Values{"room": {itoa(f.HostRoom)}, "from": {s.addressHere(u.Username)}}.Encode()
	status, answer, err := s.d.Servers.PostBytes(ctx, ocm.CloudID{Server: f.Host}.BaseURL(), path, "application/octet-stream", data, 1<<10)
	var there struct {
		ID int64 `json:"id"`
	}
	if err != nil || status != http.StatusOK || json.Unmarshal(answer, &there) != nil || there.ID <= 0 {
		s.d.Log.WarnContext(ctx, "talk: an attachment not brought to the chat's server", "room", room, "status", status, "err", err)
		return 0, ErrAway
	}
	return there.ID, nil
}

// FileOf is Attachment for a member: in an Encrypted chat another server
// numbers, id is that server's.
func (s *Service) FileOf(ctx context.Context, room, id int64) ([]byte, error) {
	q := store.New(s.d.Pool)
	r, err := q.TalkRoom(ctx, room)
	if err != nil {
		return nil, orNoRoomIfMissing(err)
	}
	if !between(r) || r.Host == "" {
		return s.Attachment(ctx, room, id)
	}
	a, err := q.TalkAttachmentThere(ctx, store.TalkAttachmentThereParams{RoomID: room, HostID: id})
	if err == nil && len(a.Data) > 0 || err != nil && !db.NotFound(err) {
		return a.Data, err
	}
	data, err := s.fetchFar(ctx, room, 0, id)
	if err != nil {
		return nil, err
	}
	here, err := q.TalkFarAttachment(ctx, store.TalkFarAttachmentParams{RoomID: room, HostID: id})
	if err != nil {
		return nil, err
	}
	return data, q.TalkFillAttachment(ctx, store.TalkFillAttachmentParams{ID: here, Data: data})
}

// fetchFar brings an attachment here from the chat's host and keeps it.
func (s *Service) fetchFar(ctx context.Context, room, id, there int64) ([]byte, error) {
	q := store.New(s.d.Pool)
	r, err := q.TalkRoom(ctx, room)
	if err != nil {
		return nil, orNoRoomIfMissing(err)
	}
	if s.d.Servers == nil || !s.d.Servers.Enabled() {
		return nil, ErrFarOff
	}
	status, data, err := s.d.Servers.PostBytes(ctx, ocm.CloudID{Server: r.Host}.BaseURL(), "/talk/file", "application/json",
		raw(farFetch{Server: s.d.Servers.Host(), Room: r.HostRoom, File: there}), MaxAttachment+1)
	switch {
	case err == nil && status == http.StatusNotFound:
		return nil, ErrNoUpload
	case err != nil || status != http.StatusOK || checkAttachment(data) != nil:
		s.d.Log.WarnContext(ctx, "talk: an attachment not fetched from the chat's server", "room", room, "status", status, "err", err)
		return nil, ErrAway
	}
	return data, q.TalkFillAttachment(ctx, store.TalkFillAttachmentParams{ID: id, Data: data})
}

// Fetched gives another server an attachment of a chat numbered here that
// it has a copy of.
func (s *Service) Fetched(ctx context.Context, from ocm.Request) ([]byte, error) {
	if s.d.Servers == nil || !s.d.Servers.Enabled() {
		return nil, ErrFarOff
	}
	var in farFetch
	if err := json.Unmarshal(from.Body, &in); err != nil {
		return nil, ErrBadMessage
	}
	who, err := ocm.ParseCloudID("chat@" + in.Server)
	if err != nil {
		return nil, ErrBadMessage
	}
	if signed, err := s.d.Servers.Proven(ctx, from, who.BaseURL()); err != nil || !signed {
		return nil, ocm.ErrNotProven
	}
	q, server := store.New(s.d.Pool), serverName(who.Server)
	if _, err := q.TalkFollower(ctx, store.TalkFollowerParams{RoomID: in.Room, Server: server}); err != nil {
		return nil, orNoRoomIfMissing(err)
	}
	// Somebody of theirs is in it still: the last may just have been taken out.
	if there, err := q.TalkFarMembersOf(ctx, store.TalkFarMembersOfParams{RoomID: in.Room, Server: server}); err != nil || len(there) == 0 {
		return nil, orNoRoom(err)
	}
	return s.Attachment(ctx, in.Room, in.File)
}

// Attach keeps an attachment of somebody of another server for a chat
// numbered here. read gives the request's body, which is not read for
// somebody who is not in the chat.
func (s *Service) Attach(ctx context.Context, query url.Values, read func(limit int64) (ocm.Request, error)) (int64, error) {
	if s.d.Servers == nil || !s.d.Servers.Enabled() {
		return 0, ErrFarOff
	}
	room, err := strconv.ParseInt(query.Get("room"), 10, 64)
	id, ierr := ocm.ParseCloudID(query.Get("from"))
	if err != nil || ierr != nil {
		return 0, ErrBadMessage
	}
	q := store.New(s.d.Pool)
	far, _, locals, err := s.hosted(ctx, q, room, id)
	if err == nil {
		_, err = q.TalkFollower(ctx, store.TalkFollowerParams{RoomID: room, Server: far.Server})
	}
	if err != nil {
		return 0, orNoRoomIfMissing(err)
	}
	if err := s.mayAny(ctx, locals); err != nil {
		return 0, err
	}
	from, err := read(MaxAttachment + 1)
	if err != nil {
		return 0, ErrBadUpload
	}
	if signed, err := s.d.Servers.Proven(ctx, from, id.BaseURL()); err != nil || !signed {
		return 0, ocm.ErrNotProven
	}
	return s.PutAttachment(ctx, Person{ID: far.ID}, room, from.Body)
}

// hostFiles gives a payload with the host's numbers for its attachments.
// They were brought there as they were uploaded, but for those from a chat
// that went (joinFar), which are brought now.
func (s *Service) hostFiles(ctx context.Context, q *store.Queries, user, room int64, f store.TalkFarChatRow, payload []byte) ([]byte, error) {
	return mapFiles(payload, func(id int64) (int64, error) {
		there, err := q.TalkAttachmentHost(ctx, store.TalkAttachmentHostParams{ID: id, RoomID: room})
		if db.NotFound(err) {
			return 0, ErrNoUpload
		}
		if err != nil || there != 0 {
			return there, err
		}
		data, err := s.Attachment(ctx, room, id)
		if err != nil {
			return 0, err
		}
		if there, err = s.putThere(ctx, user, room, f, data); err != nil {
			return 0, err
		}
		return there, q.TalkAttachmentSent(ctx, store.TalkAttachmentSentParams{HostID: there, ID: id, RoomID: room})
	})
}

// localFiles gives a payload with this server's numbers for them, made for
// those it has not seen.
func localFiles(ctx context.Context, q *store.Queries, room int64, payload []byte) ([]byte, error) {
	return mapFiles(payload, func(there int64) (int64, error) {
		return q.TalkFarAttachment(ctx, store.TalkFarAttachmentParams{RoomID: room, HostID: there})
	})
}
