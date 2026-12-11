package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/talk"
)

// Sticker packs from Telegram (internal/talk stickersets.go;
// decisions.md, "Talk: sticker packs from Telegram"). A person's own
// packs (list, add by link or name, take out, order), the stickers'
// pictures for any signed-in person, and the admins' list of every pack
// on the server with its size, adding one for everyone (and turning that
// off), and its removal. The web and the apps use
// the same routes (docs/talk-stickers.md).

type talkStickerSetsOutput struct{ Body talk.StickerSets }

type talkStickerSetAdd struct {
	Body struct {
		Link string `json:"link" minLength:"1" maxLength:"300" doc:"The pack's link (https://t.me/addstickers/<name>) or Telegram's name of it"`
	}
}

type talkStickerSetPath struct {
	Set int64 `path:"set"`
}

type talkStickerSetOrder struct {
	Body struct {
		Sets []int64 `json:"sets" maxItems:"1000" doc:"The person's packs in the order wanted; any left out follow in the order they had"`
	}
}

type talkStickerSetEveryone struct {
	Set  int64 `path:"set"`
	Body struct {
		Everyone bool `json:"everyone" doc:"In every person's picker (each can hide it), or only in the pickers of those who added it"`
	}
}

type talkSetStickerPath struct {
	Sticker int64 `path:"sticker"`
}

type talkAdminStickerSetsOutput struct {
	Body struct {
		CanImport bool                   `json:"canImport" doc:"A bot token is set and the picture engine runs"`
		Videos    bool                   `json:"videos" doc:"Video stickers can be converted (ffmpeg is set)"`
		Sets      []talk.AdminStickerSet `json:"sets"`
	}
}

// stickerCache: a sticker's picture never changes under its id, and ids
// are never used twice.
const stickerCache = "private, max-age=31536000, immutable"

func (s *Server) registerTalkStickerSets() {
	tags := []string{"Talk"}
	need := func() error {
		if s.talk == nil {
			return errTalkOff
		}
		return nil
	}

	register(s, huma.Operation{OperationID: "talk-sticker-sets", Method: http.MethodGet, Path: "/talk/sticker-sets", Tags: tags,
		Summary: "The person's sticker packs, in their order, each with its stickers"}, Browser,
		func(ctx context.Context, _ *empty) (*talkStickerSetsOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			sets, err := s.talk.StickerSets(ctx, principal(ctx).User.ID)
			return &talkStickerSetsOutput{Body: sets}, err
		})

	register(s, huma.Operation{OperationID: "talk-sticker-set-add", Method: http.MethodPost, Path: "/talk/sticker-sets", Tags: tags,
		Summary: "Add a pack from Telegram to the person's picker, by its link or name; the server brings it in first when it does not have it (state fetching)"}, Browser,
		func(ctx context.Context, in *talkStickerSetAdd) (*talkIDOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			id, err := s.talk.AddStickerSet(ctx, principal(ctx).User.ID, guestOf(ctx), in.Body.Link)
			out := &talkIDOutput{}
			out.Body.ID = id
			return out, err
		})

	register(s, huma.Operation{OperationID: "talk-sticker-set-order", Method: http.MethodPut, Path: "/talk/sticker-sets/order", Tags: tags,
		Summary: "Put the person's packs in an order", DefaultStatus: 204}, Browser,
		func(ctx context.Context, in *talkStickerSetOrder) (*empty, error) {
			if err := need(); err != nil {
				return nil, err
			}
			return nil, s.talk.OrderStickerSets(ctx, principal(ctx).User.ID, in.Body.Sets)
		})

	register(s, huma.Operation{OperationID: "talk-sticker-set-remove", Method: http.MethodDelete, Path: "/talk/sticker-sets/{set}", Tags: tags,
		Summary: "Take a pack out of the person's picker (it stays on the server)", DefaultStatus: 204}, Browser,
		func(ctx context.Context, in *talkStickerSetPath) (*empty, error) {
			if err := need(); err != nil {
				return nil, err
			}
			return nil, s.talk.RemoveStickerSet(ctx, principal(ctx).User.ID, in.Set)
		})

	for _, thumb := range []bool{false, true} {
		op := huma.Operation{OperationID: "talk-set-sticker", Method: http.MethodGet, Path: "/talk/sticker-sets/stickers/{sticker}", Tags: tags,
			Summary: "A pack's sticker as a chat shows it: a WebP, animated when the sticker moves"}
		if thumb {
			op.OperationID, op.Path = "talk-set-sticker-thumb", "/talk/sticker-sets/stickers/{sticker}/thumb"
			op.Summary = "A pack's sticker as the picker shows it: a small still WebP"
		}
		register(s, withBytes("The sticker", []string{"image/webp"}, op), Browser,
			func(ctx context.Context, in *talkSetStickerPath) (*huma.StreamResponse, error) {
				if err := need(); err != nil {
					return nil, err
				}
				data, err := s.talk.SetStickerPicture(ctx, in.Sticker, thumb)
				if err != nil {
					return nil, err
				}
				return picture("image/webp", data, stickerCache), nil
			})
	}

	register(s, huma.Operation{OperationID: "talk-admin-sticker-sets", Method: http.MethodGet, Path: "/admin/talk/sticker-sets", Tags: tags,
		Summary: "Every sticker pack brought in from Telegram, with its size and how many people have it"}, Admin,
		func(ctx context.Context, _ *empty) (*talkAdminStickerSetsOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			sets, err := s.talk.AdminStickerSets(ctx)
			out := &talkAdminStickerSetsOutput{}
			out.Body.CanImport, out.Body.Videos, out.Body.Sets = s.talk.CanImportStickers(), s.talk.StickerVideos(), sets
			return out, err
		})

	register(s, huma.Operation{OperationID: "talk-admin-sticker-set-add", Method: http.MethodPost, Path: "/admin/talk/sticker-sets", Tags: tags,
		Summary: "Add a pack from Telegram for everyone, by its link or name: brought in when the server does not have it, then in every person's picker"}, AdminFresh,
		func(ctx context.Context, in *talkStickerSetAdd) (*talkIDOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			id, err := s.talk.AddStickerSetForEveryone(ctx, principal(ctx).User.ID, in.Body.Link)
			out := &talkIDOutput{}
			out.Body.ID = id
			return out, err
		})

	register(s, huma.Operation{OperationID: "talk-admin-sticker-set-everyone", Method: http.MethodPut, Path: "/admin/talk/sticker-sets/{set}/everyone", Tags: tags,
		Summary: "Put a pack in every person's picker, or take it out of the pickers of those who did not add it", DefaultStatus: 204}, AdminFresh,
		func(ctx context.Context, in *talkStickerSetEveryone) (*empty, error) {
			if err := need(); err != nil {
				return nil, err
			}
			return nil, s.talk.SetStickerSetForEveryone(ctx, in.Set, in.Body.Everyone)
		})

	register(s, huma.Operation{OperationID: "talk-admin-sticker-set-delete", Method: http.MethodDelete, Path: "/admin/talk/sticker-sets/{set}", Tags: tags,
		Summary: "Remove a pack from the server: its pictures, and its place in every picker", DefaultStatus: 204}, AdminFresh,
		func(ctx context.Context, in *talkStickerSetPath) (*empty, error) {
			if err := need(); err != nil {
				return nil, err
			}
			return nil, s.talk.DeleteStickerSet(ctx, in.Set)
		})
}
