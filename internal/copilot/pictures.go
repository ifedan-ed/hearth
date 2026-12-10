package copilot

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"path"
	"strconv"

	"github.com/jackc/pgx/v5"

	"hearth/internal/copilot/tool"
	"hearth/internal/copilot/tools/pictures"
	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/imageops"
	"hearth/internal/fault"
)

// Pictures the Copilot makes in a chat (figures, and pictures from the
// image model) are kept with the chat in copilot_pictures, not in Files:
// nothing reaches the person's files before they confirm a save
// (save_figure, save_image). The chat's views show one by its key, an
// unguessable name, through Picture below.
//
// A chat's tools reach them through chatPictures, which the loop hands
// every call (tool.Call.Pictures), bound to the chat and its person, so
// a tool can neither store into nor read from another chat.

// pictureKey is a new picture's key: 16 random bytes, URL-safe.
func pictureKey() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// chatPictures is tool.Pictures for one chat of one person.
type chatPictures struct {
	s          *Service
	chat, user int64
}

var errNoPicture = fault.New(404, "not_found", "There is no such picture in this chat")

// Keep stores a picture made in the chat.
func (c chatPictures) Keep(ctx context.Context, p tool.Picture) (tool.Picture, error) {
	arg := store.AddCopilotPictureParams{ChatID: c.chat, UserID: c.user, Key: pictureKey(), Kind: p.Kind, Mime: p.Mime,
		Width: int32(p.Width), Height: int32(p.Height), Data: p.Data, DataDark: p.Dark, Title: p.Title, FileEtag: p.FileETag}
	if p.File != 0 {
		arg.FileID = &p.File
	}
	r, err := c.s.q.AddCopilotPicture(ctx, arg)
	if err != nil {
		return tool.Picture{}, err
	}
	return tool.Picture{ID: r.ID, Key: r.Key, Kind: r.Kind, Mime: r.Mime, Width: int(r.Width), Height: int(r.Height), Title: r.Title,
		File: p.File, FileETag: r.FileEtag}, nil
}

// Get is one of the chat's pictures by id; another chat's is "no such
// picture", never someone else's.
func (c chatPictures) Get(ctx context.Context, id int64) (tool.Picture, error) {
	r, err := c.s.q.GetCopilotPicture(ctx, store.GetCopilotPictureParams{ID: id, ChatID: c.chat, UserID: c.user})
	if errors.Is(err, pgx.ErrNoRows) {
		return tool.Picture{}, fault.New(404, "not_found", "there is no picture "+strconv.FormatInt(id, 10)+" in this chat")
	}
	if err != nil {
		return tool.Picture{}, err
	}
	p := tool.Picture{ID: r.ID, Key: r.Key, Kind: r.Kind, Mime: r.Mime, Width: int(r.Width), Height: int(r.Height),
		Data: r.Data, Dark: r.DataDark, Title: r.Title, FileETag: r.FileEtag}
	if r.FileID != nil {
		p.File = *r.FileID
	}
	return p, nil
}

// Picture is a picture the Copilot made, by its key, for the chat's owner
// or, while the chat is shared by link, for anyone signed in: its bytes
// and type, and the name it is downloaded as (its title, with the
// type's extension). dark asks for a figure's dark version (a generated
// picture has one only).
func (s *Service) Picture(ctx context.Context, viewer int64, key string, dark bool) ([]byte, string, string, error) {
	r, err := s.q.CopilotPictureByKey(ctx, store.CopilotPictureByKeyParams{Key: key, Viewer: viewer})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", "", errNoPicture
	}
	if err != nil {
		return nil, "", "", err
	}
	name := pictureName(r.Title, r.Mime)
	if dark && len(r.DataDark) > 0 {
		return r.DataDark, r.Mime, name, nil
	}
	return r.Data, r.Mime, name, nil
}

// pictureName is a picture's file name: its title and its type's
// extension (a figure is SVG).
func pictureName(title, mime string) string {
	if mime == "image/svg+xml" {
		return pictures.TitleName(title, "Figure") + ".svg"
	}
	return pictures.TitleName(title, "Picture") + imageops.Extension(imageops.FormatOf(mime))
}

// SavePicture writes a picture of the person's own chats in their
// Copilot folder (saveFolder), under its title and a name no file there has (the
// picture viewer's Save to Files; the press is the person's yes, as
// "Save as" under an answer). A figure is saved as drawn for a light
// page.
func (s *Service) SavePicture(ctx context.Context, p Person, key string) (files.Node, error) {
	r, err := s.q.CopilotOwnPicture(ctx, store.CopilotOwnPictureParams{Key: key, UserID: p.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return files.Node{}, errNoPicture
	}
	if err != nil {
		return files.Node{}, err
	}
	dir, err := s.saveFolder(ctx, p, "")
	if err != nil {
		return files.Node{}, err
	}
	free, err := s.files.FreeName(ctx, p.Files, dir, pictureName(r.Title, r.Mime))
	if err != nil {
		return files.Node{}, err
	}
	n, _, err := s.files.Write(ctx, p.Files, path.Join(dir, free), bytes.NewReader(r.Data), int64(len(r.Data)), files.WriteOptions{IfNoneMatch: "*"})
	return n, err
}
