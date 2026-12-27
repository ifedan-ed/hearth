package talk

import (
	"bytes"
	"context"
	"strings"
	"unicode/utf8"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/sealstream"
)

// What a chat can carry beside words (decisions.md, "Talk: GIFs, stickers
// and xkcd"):
//
//   - GIFs and stickers from GIPHY, which GIPHY's rules have the browser
//     search and load from GIPHY itself: the server keeps only the
//     admins' switch and hands the browser the key (GIPHY_API_KEY). A
//     message names the GIF by GIPHY's own URLs, inside the sealed text.
//   - Sticker packs an admin uploads, kept here to pick from.
//   - Sealed attachments: pictures a member's device sealed under a key
//     that travels only inside the sealed message (a sticker from a pack,
//     an xkcd comic). The server stores the bytes for the room and never
//     opens them.

// Limits: a sticker as uploaded, a sealed attachment.
const (
	MaxSticker    = 1 << 20
	MaxAttachment = 26 << 20
)

var (
	ErrGifsOff     = fault.New(409, "talk_gifs_off", "GIFs need GIPHY_API_KEY on this server")
	ErrBadSticker  = fault.Invalid("talk_bad_sticker", "A sticker is a PNG, WebP, GIF or JPEG picture of at most 1 MB")
	ErrBadPackName = fault.Invalid("talk_bad_pack", "Name the pack (at most 100 characters)")
	ErrNoSticker   = fault.New(404, "talk_no_sticker", "That sticker is not there")
	ErrBadUpload   = fault.Invalid("talk_bad_attachment", "An attachment is sealed bytes of at most 8 MB")
	ErrNoUpload    = fault.New(404, "talk_no_attachment", "That attachment is not there")
)

// Sticker is one sticker of a pack, without its bytes.
type Sticker struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Mime   string `json:"mime"`
	Width  int32  `json:"width"`
	Height int32  `json:"height"`
}

// Pack is a sticker pack with its stickers.
type Pack struct {
	ID       int64     `json:"id"`
	Name     string    `json:"name"`
	Stickers []Sticker `json:"stickers"`
}

// Media is what the picker offers: GIPHY (its key, when the admins have
// GIFs on and the server has a key) and the sticker packs.
type Media struct {
	Gifs     bool   `json:"gifs"`
	GiphyKey string `json:"giphyKey,omitempty"`
	CanGifs  bool   `json:"canGifs" doc:"The server has a GIPHY key, so the admins may turn GIFs on"`
	Packs    []Pack `json:"packs"`
}

// Media gives the picker's offer in two statements.
func (s *Service) Media(ctx context.Context) (Media, error) {
	q := store.New(s.d.Pool)
	gifs, err := q.TalkSettings(ctx)
	if err != nil {
		return Media{}, err
	}
	out := Media{CanGifs: s.d.GiphyKey != "", Packs: []Pack{}}
	if gifs && s.d.GiphyKey != "" {
		out.Gifs, out.GiphyKey = true, s.d.GiphyKey
	}
	packs, err := q.TalkStickerPacks(ctx)
	if err != nil {
		return Media{}, err
	}
	at := map[int64]int{}
	for i, p := range packs {
		out.Packs = append(out.Packs, Pack{ID: p.ID, Name: p.Name, Stickers: []Sticker{}})
		at[p.ID] = i
	}
	list, err := q.TalkStickerList(ctx)
	if err != nil {
		return Media{}, err
	}
	for _, st := range list {
		if i, ok := at[st.PackID]; ok {
			out.Packs[i].Stickers = append(out.Packs[i].Stickers, Sticker{ID: st.ID, Name: st.Name, Mime: st.Mime, Width: st.Width, Height: st.Height})
		}
	}
	return out, nil
}

// SetGifs is the admins' switch for GIPHY in the picker; on needs the key.
func (s *Service) SetGifs(ctx context.Context, on bool) error {
	if on && s.d.GiphyKey == "" {
		return ErrGifsOff
	}
	return store.New(s.d.Pool).TalkSetGifs(ctx, on)
}

// AddPack makes an empty sticker pack.
func (s *Service) AddPack(ctx context.Context, by int64, name string) (int64, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 100 {
		return 0, ErrBadPackName
	}
	return store.New(s.d.Pool).TalkAddPack(ctx, store.TalkAddPackParams{Name: name, CreatedBy: &by})
}

// DeletePack deletes a pack and its stickers (stickers already sent stay
// in the chats: they were sealed copies).
func (s *Service) DeletePack(ctx context.Context, id int64) error {
	n, err := store.New(s.d.Pool).TalkDeletePack(ctx, id)
	if err == nil && n == 0 {
		return ErrNoSticker
	}
	return err
}

// stickerMime is a sticker's type from its first bytes. The picture is
// never decoded here (the picture engine is for that, and the browser
// draws it as an image of that type); its size is the uploader's
// measure, a layout hint only.
func stickerMime(b []byte) string {
	switch {
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case len(b) > 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return "image/webp"
	case bytes.HasPrefix(b, []byte("GIF87a")) || bytes.HasPrefix(b, []byte("GIF89a")):
		return "image/gif"
	case bytes.HasPrefix(b, []byte{0xff, 0xd8, 0xff}):
		return "image/jpeg"
	}
	return ""
}

// AddSticker keeps a sticker in a pack.
func (s *Service) AddSticker(ctx context.Context, pack int64, name string, w, h int32, data []byte) (int64, error) {
	name = strings.TrimSpace(name)
	mime := stickerMime(data)
	if mime == "" || len(data) > MaxSticker || name == "" || utf8.RuneCountInString(name) > 100 || w < 1 || h < 1 || w > 4096 || h > 4096 {
		return 0, ErrBadSticker
	}
	id, err := store.New(s.d.Pool).TalkAddSticker(ctx, store.TalkAddStickerParams{PackID: pack, Name: name, Mime: mime, Width: w, Height: h, Data: data})
	if db.IsForeignKeyViolation(err) {
		return 0, ErrNoSticker
	}
	return id, err
}

// DeleteSticker takes one sticker out of its pack.
func (s *Service) DeleteSticker(ctx context.Context, id int64) error {
	n, err := store.New(s.d.Pool).TalkDeleteSticker(ctx, id)
	if err == nil && n == 0 {
		return ErrNoSticker
	}
	return err
}

// StickerBytes gives a sticker's picture and type.
func (s *Service) StickerBytes(ctx context.Context, id int64) (string, []byte, error) {
	r, err := store.New(s.d.Pool).TalkSticker(ctx, id)
	if db.NotFound(err) {
		return "", nil, ErrNoSticker
	}
	return r.Mime, r.Data, err
}

// checkAttachment checks only an attachment's first bytes: a sealed
// stream's header with no key block (the key is in the message); the rest
// is sealed.
func checkAttachment(data []byte) error {
	if len(data) > MaxAttachment || len(data) < sealstream.HeaderLen+sealstream.TagLen {
		return ErrBadUpload
	}
	if _, keyed, err := sealstream.ParseFixed(data); err != nil || keyed {
		return ErrBadUpload
	}
	return nil
}

// PutAttachment keeps a sealed attachment for a room (the access step has
// checked the person is a member).
func (s *Service) PutAttachment(ctx context.Context, p Person, room int64, data []byte) (int64, error) {
	if err := checkAttachment(data); err != nil {
		return 0, err
	}
	return store.New(s.d.Pool).TalkPutAttachment(ctx, store.TalkPutAttachmentParams{RoomID: room, UploaderID: &p.ID, Data: data})
}

// Attachment gives a room's sealed attachment. One of a chat another
// server numbers is fetched from there the first time (farfiles.go).
func (s *Service) Attachment(ctx context.Context, room, id int64) ([]byte, error) {
	a, err := store.New(s.d.Pool).TalkAttachment(ctx, store.TalkAttachmentParams{ID: id, RoomID: room})
	if db.NotFound(err) {
		return nil, ErrNoUpload
	}
	if err == nil && len(a.Data) == 0 {
		return s.fetchFar(ctx, room, id, a.HostID)
	}
	return a.Data, err
}

// MediaKinds are the chat details' sections a message can be listed in
// (talk_media): pictures and videos, files, voice messages.
var MediaKinds = map[string]bool{"media": true, "file": true, "voice": true}

// MarkMedia lists the sender's own message just sent in one of the
// details' sections, as their device says it carries something of that
// kind; the server cannot see what.
func (s *Service) MarkMedia(ctx context.Context, p Person, room, seq int64, kind string) error {
	if !MediaKinds[kind] {
		return ErrBadMessage
	}
	return store.New(s.d.Pool).TalkMarkMedia(ctx, store.TalkMarkMediaParams{Kind: kind, RoomID: room, Seq: seq, SenderID: p.ID})
}

// MediaPage gives the messages of one of the details' sections before a
// sequence number, newest first, with their senders' keys.
func (s *Service) MediaPage(ctx context.Context, user, room int64, kind string, before int64, limit int) (Page, error) {
	if !MediaKinds[kind] {
		return Page{}, ErrBadMessage
	}
	rows, err := store.New(s.d.Pool).TalkMediaMessages(ctx, store.TalkMediaMessagesParams{RoomID: room, UserID: user, Kind: kind, Before: before, Lim: int32(limit + 1)})
	if err != nil {
		return Page{}, err
	}
	out := Page{Messages: []Message{}}
	want := map[[2]int64]bool{}
	for i, r := range rows {
		if i == limit {
			out.More = true
			break
		}
		out.Messages = append(out.Messages, Message{Room: room, Seq: r.Seq, Sender: r.SenderID, Kind: r.Kind, Ref: r.Ref, Gen: r.Gen, At: r.CreatedAt, Body: r.Body})
		h := HeadOf(r.Body)
		want[[2]int64{h.Sender, int64(h.SenderPgen)}] = true
	}
	out.Signers, err = s.signers(ctx, want)
	return out, err
}
