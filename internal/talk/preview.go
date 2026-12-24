package talk

import (
	"context"
	"strconv"
	"time"

	"hearth/internal/fault"
	"hearth/internal/linkfetch"
	"hearth/internal/publink"
)

// A link's preview for the web's composer (docs/talk-format.md, "A link's
// preview"). A browser cannot read another site's page, so the server
// reads it, in Standard chats only: those it can read anyway. In an
// Encrypted chat the browser never asks, and a request for one is refused,
// so that Hearth is not told a link written there. Nothing is kept: the
// answer goes to the writer's browser, which sends the card in the message
// and the picture as the room's sealed attachment. No line is logged with
// the address, nor why a page gave nothing.

// previewsAMinute bounds one person's previews: a person writes links far
// more slowly, and Hearth must not become a way to knock on others' doors.
const previewsAMinute = 20

var errPreviewBusy = fault.New(429, "talk_preview_busy", "Too many links at once")

// LinkPreview is a page in a few words; all empty when it has nothing to
// show or could not be read.
type LinkPreview struct {
	Title   string `json:"title,omitempty"`
	Text    string `json:"text,omitempty"`
	Site    string `json:"site,omitempty"`
	Mime    string `json:"mime,omitempty" doc:"The picture's type: PNG, JPEG, GIF or WebP"`
	Picture []byte `json:"picture,omitempty" doc:"The page's picture, at most 1 MB"`
}

// PreviewLink reads the page at raw for a member of a Standard room (the
// access step has checked the membership).
func (s *Service) PreviewLink(ctx context.Context, p Person, room int64, raw string) (LinkPreview, error) {
	standard, err := s.IsStandard(ctx, room)
	if err != nil {
		return LinkPreview{}, err
	}
	if !standard {
		return LinkPreview{}, ErrNotStandard
	}
	if s.d.Links == nil {
		return LinkPreview{}, nil
	}
	ok, err := publink.NewLimiterOf(s.d.KV, "talkpreview", previewsAMinute, time.Minute).Allow(ctx, strconv.FormatInt(p.ID, 10))
	if err != nil {
		s.d.Log.WarnContext(ctx, "talk: preview limit not counted", "err", err)
	}
	if !ok {
		return LinkPreview{}, errPreviewBusy
	}
	v, err := s.d.Links.PreviewOf(ctx, raw)
	if err != nil {
		// Why is nobody's business but the site's: a preview is a help, not
		// an answer about what an address holds.
		return LinkPreview{}, nil
	}
	return LinkPreview{Title: v.Title, Text: v.Text, Site: v.Site, Mime: v.Mime, Picture: v.Picture}, nil
}

// Links reads pages for link previews (internal/linkfetch).
type Links interface {
	PreviewOf(ctx context.Context, raw string) (linkfetch.Preview, error)
}
