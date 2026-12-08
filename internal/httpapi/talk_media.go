package httpapi

import (
	"context"
	"io"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/fault"
	"hearth/internal/talk"
)

// Talk's GIFs, stickers, sealed attachments and xkcd (internal/talk
// media.go, xkcd.go; decisions.md, "Talk: GIFs, stickers and xkcd"). The
// picker's offer and the admins' switch and packs; a room's sealed
// attachments (TalkRoom: members of the room only); xkcd's search and a
// comic's picture for a device to seal.

type talkMediaOutput struct{ Body talk.Media }

type talkGifsInput struct {
	Body struct {
		On bool `json:"on"`
	}
}

type talkPackInput struct {
	Body struct {
		Name string `json:"name" maxLength:"400"`
	}
}

type talkIDOutput struct {
	Body struct {
		ID int64 `json:"id"`
	}
}

type talkPackPath struct {
	Pack int64 `path:"pack"`
}

type talkStickerUpload struct {
	Pack   int64  `path:"pack"`
	Name   string `query:"name" minLength:"1" maxLength:"400"`
	Width  int32  `query:"w" minimum:"1" maximum:"4096" doc:"The picture's width as the uploader's browser measured it"`
	Height int32  `query:"h" minimum:"1" maximum:"4096"`
	streamBody
}

type talkStickerPath struct {
	Sticker int64 `path:"sticker"`
}

type talkAttachmentUpload struct {
	Room int64 `path:"room"`
	streamBody
}

type talkAttachmentPath struct {
	Room       int64 `path:"room"`
	Attachment int64 `path:"attachment"`
}

type talkXkcdInput struct {
	Q string `query:"q" maxLength:"200" doc:"A comic's number, or words of its title, alt text or transcript"`
}

type talkXkcdOutput struct {
	Body struct {
		Comics []talk.Comic `json:"comics"`
	}
}

type talkXkcdPath struct {
	Num int32 `path:"num" minimum:"1"`
}

var errTalkTooLarge = fault.New(413, "too_large", "The file is too large")

// readAll reads an upload body up to max bytes, refusing a larger one.
func readAll(b streamBody, max int64) ([]byte, error) {
	if b.size > max {
		return nil, errTalkTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(b.body, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, errTalkTooLarge
	}
	return data, nil
}

// picture answers bytes of a fixed type, kept by the browser: a
// sticker's and a sealed attachment's bytes never change under their id.
func picture(mime string, data []byte, cache string) *huma.StreamResponse {
	return &huma.StreamResponse{Body: func(hctx huma.Context) {
		hctx.SetHeader("Content-Type", mime)
		hctx.SetHeader("Content-Length", strconv.Itoa(len(data)))
		hctx.SetHeader("Cache-Control", cache)
		hctx.SetStatus(http.StatusOK)
		_, _ = hctx.BodyWriter().Write(data)
	}}
}

func (s *Server) registerTalkMedia() {
	tags := []string{"Talk"}
	need := func() error {
		if s.talk == nil {
			return errTalkOff
		}
		return nil
	}

	register(s, huma.Operation{OperationID: "talk-media", Method: http.MethodGet, Path: "/talk/media", Tags: tags,
		Summary: "What Talk's picker offers: GIPHY (with its key, while the admins have GIFs on) and the sticker packs"}, Browser,
		func(ctx context.Context, _ *empty) (*talkMediaOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			m, err := s.talk.Media(ctx)
			return &talkMediaOutput{Body: m}, err
		})

	register(s, withBytes("The sticker", []string{"image/*"}, huma.Operation{OperationID: "talk-sticker", Method: http.MethodGet, Path: "/talk/stickers/{sticker}", Tags: tags,
		Summary: "A pack's sticker, to show in the picker and to seal into a chat"}), Browser,
		func(ctx context.Context, in *talkStickerPath) (*huma.StreamResponse, error) {
			if err := need(); err != nil {
				return nil, err
			}
			mime, data, err := s.talk.StickerBytes(ctx, in.Sticker)
			if err != nil {
				return nil, err
			}
			return picture(mime, data, "private, max-age=86400"), nil
		})

	register(s, huma.Operation{OperationID: "talk-admin-gifs", Method: http.MethodPut, Path: "/admin/talk/gifs", Tags: tags,
		Summary: "Turn GIPHY's GIFs and stickers in Talk's picker on or off (needs GIPHY_API_KEY)", DefaultStatus: 204}, AdminFresh,
		func(ctx context.Context, in *talkGifsInput) (*empty, error) {
			if err := need(); err != nil {
				return nil, err
			}
			return nil, s.talk.SetGifs(ctx, in.Body.On)
		})

	register(s, huma.Operation{OperationID: "talk-admin-add-pack", Method: http.MethodPost, Path: "/admin/talk/packs", Tags: tags,
		Summary: "Make a sticker pack"}, AdminFresh,
		func(ctx context.Context, in *talkPackInput) (*talkIDOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			id, err := s.talk.AddPack(ctx, principal(ctx).User.ID, in.Body.Name)
			out := &talkIDOutput{}
			out.Body.ID = id
			return out, err
		})

	register(s, huma.Operation{OperationID: "talk-admin-delete-pack", Method: http.MethodDelete, Path: "/admin/talk/packs/{pack}", Tags: tags,
		Summary: "Delete a sticker pack and its stickers (those sent stay in their chats)", DefaultStatus: 204}, AdminFresh,
		func(ctx context.Context, in *talkPackPath) (*empty, error) {
			if err := need(); err != nil {
				return nil, err
			}
			return nil, s.talk.DeletePack(ctx, in.Pack)
		})

	register(s, huma.Operation{OperationID: "talk-admin-add-sticker", Method: http.MethodPost, Path: "/admin/talk/packs/{pack}/stickers", Tags: tags,
		Summary: "Add a sticker (PNG, WebP, GIF or JPEG, at most 1 MB) to a pack"}, AdminFresh,
		func(ctx context.Context, in *talkStickerUpload) (*talkIDOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			data, err := readAll(in.streamBody, talk.MaxSticker)
			if err != nil {
				return nil, err
			}
			id, err := s.talk.AddSticker(ctx, in.Pack, in.Name, in.Width, in.Height, data)
			out := &talkIDOutput{}
			out.Body.ID = id
			return out, err
		})

	register(s, huma.Operation{OperationID: "talk-admin-delete-sticker", Method: http.MethodDelete, Path: "/admin/talk/stickers/{sticker}", Tags: tags,
		Summary: "Take a sticker out of its pack", DefaultStatus: 204}, AdminFresh,
		func(ctx context.Context, in *talkStickerPath) (*empty, error) {
			if err := need(); err != nil {
				return nil, err
			}
			return nil, s.talk.DeleteSticker(ctx, in.Sticker)
		})

	register(s, huma.Operation{OperationID: "talk-put-attachment", Method: http.MethodPost, Path: "/talk/rooms/{room}/attachments", Tags: tags,
		Summary: "Keep a sealed attachment for a chat (sealed on the device; its key travels in the message)"}, TalkRoom,
		func(ctx context.Context, in *talkAttachmentUpload) (*talkIDOutput, error) {
			data, err := readAll(in.streamBody, talk.MaxAttachment)
			if err != nil {
				return nil, err
			}
			id, err := s.talk.PutAttachment(ctx, talkPerson(principal(ctx)), in.Room, data)
			out := &talkIDOutput{}
			out.Body.ID = id
			return out, err
		})

	register(s, withBytes("The sealed bytes", []string{"application/octet-stream"}, huma.Operation{OperationID: "talk-attachment", Method: http.MethodGet, Path: "/talk/rooms/{room}/attachments/{attachment}", Tags: tags,
		Summary: "A chat's sealed attachment, as its sender's device sealed it"}), TalkRoom,
		func(ctx context.Context, in *talkAttachmentPath) (*huma.StreamResponse, error) {
			data, err := s.talk.Attachment(ctx, in.Room, in.Attachment)
			if err != nil {
				return nil, err
			}
			return picture("application/octet-stream", data, "private, max-age=31536000, immutable"), nil
		})

	register(s, huma.Operation{OperationID: "talk-xkcd", Method: http.MethodGet, Path: "/talk/xkcd", Tags: tags,
		Summary: "Find xkcd comics by number or words"}, Browser,
		func(ctx context.Context, in *talkXkcdInput) (*talkXkcdOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			c, err := s.talk.XkcdSearch(ctx, in.Q)
			out := &talkXkcdOutput{}
			out.Body.Comics = c
			return out, err
		})

	register(s, withBytes("The comic", []string{"image/*"}, huma.Operation{OperationID: "talk-xkcd-picture", Method: http.MethodGet, Path: "/talk/xkcd/{num}/picture", Tags: tags,
		Summary: "An xkcd comic's picture, fetched by the server from xkcd, for the device to seal into a chat"}), Browser,
		func(ctx context.Context, in *talkXkcdPath) (*huma.StreamResponse, error) {
			if err := need(); err != nil {
				return nil, err
			}
			mime, data, err := s.talk.XkcdPicture(ctx, in.Num)
			if err != nil {
				return nil, err
			}
			return picture(mime, data, "private, max-age=86400"), nil
		})
}

type talkFilePath struct {
	File int64 `path:"file" minimum:"1"`
}

var errTalkNoFile = fault.New(404, "talk_no_file", "That file is not there")

// registerTalkFiles: a file's own chat (internal/talk files.go). The
// person must be able to read the file now, through Files as them. The
// web offers it on files outside end-to-end folders only (a room's name
// is not sealed).
func (s *Server) registerTalkFiles() {
	register(s, huma.Operation{OperationID: "talk-file-room", Method: http.MethodPost, Path: "/talk/files/{file}/room", Tags: []string{"Talk"},
		Summary: "Open a file's own chat: made by the first who opens it, joined by anyone who can read the file"}, Browser,
		func(ctx context.Context, in *talkFilePath) (*talkIDOutput, error) {
			if s.talk == nil {
				return nil, errTalkOff
			}
			nodes, err := s.files.ByIDs(ctx, fuser(principal(ctx)), []int64{in.File})
			if err != nil {
				return nil, err
			}
			if len(nodes) != 1 || nodes[0].IsDir {
				return nil, errTalkNoFile
			}
			id, err := s.talk.FileRoom(ctx, talkPerson(principal(ctx)), in.File, nodes[0].Name)
			out := &talkIDOutput{}
			out.Body.ID = id
			return out, err
		})
}
