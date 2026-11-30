package copilot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"hearth/internal/db/store"
	"hearth/internal/figures"
	"hearth/internal/imageops"
	"hearth/internal/llm"
	"hearth/internal/slides/layout"
	slideprompt "hearth/internal/slides/prompt"
	"hearth/internal/slides/spec"
	"hearth/internal/svgsafe"
)

// The pictures on a presentation's slides (docs/plans/copilot-decks.md,
// step P4), kept with the presentation in copilot_presentation_art:
//
//   - the person's pictures, read as them when they asked (Start) and
//     scaled by the picture engine to at most fullSide pixels a side;
//   - pictures the image model makes for slides the outline marked
//     (slideArt.Picture), side by side with the slides, each within
//     compose's limit;
//   - figures, drawn by figures-go in the presentation's theme, passed
//     through svgsafe, with a PNG copy drawn by the picture engine
//     (slideArt.Figure);
//   - the organisation's logo, on the title slide (Maintainer, 2026-11-27).
//
// Every picture is decoded only by the picture engine, never by the
// server, and kept twice: whole for the .pptx, and at most previewSide
// pixels for the slide's picture in the chat, which embeds it.

// The pictures' sizes, in pixels on the longer side.
const (
	fullSide    = 1920
	previewSide = 960
	logoSide    = 800
	// figureWidth is a figure's PNG copy: the slide's own 1 920 pixels.
	figureWidth = 1920
	// madePictures is how many pictures the image model makes for one
	// presentation at most: each costs money and up to a minute.
	madePictures = 3
	// madeSize is what the image model is asked for: landscape, the
	// shape of a slide's picture.
	madeSize = "1536x1024"
	// maxPictureBytes is the largest of the person's pictures read: a
	// camera's RAW-sized JPEG or HEIC is well under it.
	maxPictureBytes = 64 << 20
)

// madeStyle ends every made picture's prompt: a slide's picture has no
// words in it (the slide says them, editable) and fills its place.
const madeStyle = ". A landscape picture for a presentation slide; no text, letters, labels or watermarks in it."

// errNoEngine is a picture asked for on a server without the picture
// engine.
var errNoEngine = errors.New("this server has no picture engine")

// keepArt scales a picture (any format the picture engine reads) to at
// most side pixels and keeps it with presentation id, with its preview,
// and gives it as a slide's picture. A figure (svg set) is its PNG copy,
// kept as drawn and previewed as PNG: lines and type stay sharp, which a
// photograph's JPEG would blur.
func (s *Service) keepArt(ctx context.Context, id int64, kind string, src []byte, side int, svg []byte) (spec.Image, error) {
	if s.images == nil {
		return spec.Image{}, errNoEngine
	}
	full, mime := src, "image/png"
	var err error
	if svg == nil {
		if full, mime, err = s.images.Thumbnail(ctx, bytes.NewReader(src), side, side); err != nil {
			return spec.Image{}, err
		}
	}
	info, err := s.images.Info(ctx, bytes.NewReader(full))
	if err != nil {
		return spec.Image{}, err
	}
	preview := full
	if max(info.Width, info.Height) > previewSide {
		if svg != nil {
			preview, err = s.render(ctx, full, imageops.Recipe{Ops: []imageops.Op{{Op: imageops.OpResize, Width: previewSide, Height: previewSide, Fit: imageops.FitInside}},
				Output: imageops.Output{Format: imageops.PNG, Metadata: imageops.KeepNone}}, 0)
		} else {
			preview, _, err = s.images.Thumbnail(ctx, bytes.NewReader(full), previewSide, previewSide)
		}
		if err != nil {
			return spec.Image{}, err
		}
	}
	key := pictureKey()
	if err := s.q.AddCopilotPresentationArt(ctx, store.AddCopilotPresentationArtParams{PresentationID: id, Key: key, Kind: kind, Mime: mime,
		Width: int32(info.Width), Height: int32(info.Height), Data: full, Preview: preview, Svg: svg}); err != nil {
		return spec.Image{}, err
	}
	return spec.Image{Ref: key, Width: info.Width, Height: info.Height}, nil
}

// render runs a recipe on a picture (an SVG drawn width pixels wide)
// through the picture engine and reads the result.
func (s *Service) render(ctx context.Context, src []byte, rec imageops.Recipe, width int) ([]byte, error) {
	res, err := s.images.Render(ctx, bytes.NewReader(src), rec, nil, width)
	if err != nil {
		return nil, err
	}
	defer res.Close()
	return io.ReadAll(res)
}

// offeredPicture is one of the person's pictures as the request keeps it:
// what the outline is told, and the picture it stands for.
type offeredPicture struct {
	slideprompt.Picture
	Image spec.Image `json:"image"`
}

// keepPictures reads the person's pictures (Open reads as them) and keeps
// each scaled, four at a time; a picture the engine cannot read is left
// out and named in skipped.
func (s *Service) keepPictures(ctx context.Context, id int64, pics []pictureSource) (kept []offeredPicture, skipped []string) {
	type result struct {
		img spec.Image
		err error
	}
	results := make([]result, len(pics))
	slots := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, p := range pics {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			r, err := p.open(ctx)
			if err != nil {
				results[i].err = err
				return
			}
			data, err := io.ReadAll(io.LimitReader(r, maxPictureBytes+1))
			r.Close()
			if err == nil && len(data) > maxPictureBytes {
				err = fmt.Errorf("too large")
			}
			if err != nil {
				results[i].err = err
				return
			}
			results[i].img, results[i].err = s.keepArt(ctx, id, "file", data, fullSide, nil)
		}()
	}
	wg.Wait()
	for i, r := range results {
		if r.err != nil {
			skipped = append(skipped, pics[i].name)
			continue
		}
		kept = append(kept, offeredPicture{Picture: slideprompt.Picture{Number: len(kept) + 1, Name: pics[i].name, Folder: pics[i].folder,
			Width: r.img.Width, Height: r.img.Height}, Image: r.img})
	}
	return kept, skipped
}

// pictureSource is one of the person's pictures to read.
type pictureSource struct {
	name, folder string
	open         func(ctx context.Context) (io.ReadCloser, error)
}

// keepLogo keeps the organisation's logo with presentation id, for its
// title slide; nil when none is set (or no engine draws it). The logo
// scaled is kept in memory by its version (logoCache): drawn once, each
// presentation after that costs a row, not the picture engine's time on
// the way to its outline.
func (s *Service) keepLogo(ctx context.Context, id int64) *spec.Image {
	if s.logoOf == nil || s.images == nil {
		return nil
	}
	mime, data, etag, err := s.logoOf(ctx)
	if err != nil || len(data) == 0 {
		return nil
	}
	s.logoMu.Lock()
	cached := s.logo
	s.logoMu.Unlock()
	if cached.etag != etag || cached.row.Data == nil {
		if cached, err = s.scaleLogo(ctx, mime, data); err != nil {
			if s.log != nil {
				s.log.Warn("copilot: presentation logo", "err", err)
			}
			return nil
		}
		cached.etag = etag
		s.logoMu.Lock()
		s.logo = cached
		s.logoMu.Unlock()
	}
	row := cached.row
	row.PresentationID, row.Key = id, pictureKey()
	if err := s.q.AddCopilotPresentationArt(ctx, row); err != nil {
		return nil
	}
	return &spec.Image{Ref: row.Key, Width: int(row.Width), Height: int(row.Height)}
}

// logoCache is the logo as last scaled, by its version.
type logoCache struct {
	etag string
	row  store.AddCopilotPresentationArtParams
}

// scaleLogo draws the logo (an SVG cleaned and drawn as PNG first) at
// most logoSide pixels, with its preview, as a row to keep.
func (s *Service) scaleLogo(ctx context.Context, mime string, data []byte) (logoCache, error) {
	if mime == "image/svg+xml" {
		clean, _, err := svgsafe.Clean(data)
		if err != nil {
			return logoCache{}, err
		}
		if data, err = s.rasterSVG(ctx, clean, logoSide); err != nil {
			return logoCache{}, err
		}
	}
	full, outMime, err := s.images.Thumbnail(ctx, bytes.NewReader(data), logoSide, logoSide)
	if err != nil {
		return logoCache{}, err
	}
	info, err := s.images.Info(ctx, bytes.NewReader(full))
	if err != nil {
		return logoCache{}, err
	}
	// A logo is at most logoSide: small enough to be its own preview.
	return logoCache{row: store.AddCopilotPresentationArtParams{Kind: "logo", Mime: outMime, Width: int32(info.Width), Height: int32(info.Height),
		Data: full, Preview: full}}, nil
}

// rasterSVG draws a cleaned SVG as a PNG width pixels wide, through the
// picture engine (resvg inside it, within its limits).
func (s *Service) rasterSVG(ctx context.Context, svg []byte, width int) ([]byte, error) {
	return s.render(ctx, svg, imageops.Recipe{Output: imageops.Output{Format: imageops.PNG, Metadata: imageops.KeepNone}}, width)
}

// slideArt is compose.Art for one presentation: the person's pictures it
// was offered, pictures from the image model, figures in its theme.
type slideArt struct {
	s     *Service
	id    int64
	req   presentationRequest
	theme string
}

func (a slideArt) Picture(ctx context.Context, _ int, wish slideprompt.Wish) (spec.Image, error) {
	if wish.File != 0 {
		for _, p := range a.req.Pictures {
			if p.Number == wish.File {
				return p.Image, nil
			}
		}
		return spec.Image{}, fmt.Errorf("no picture %d", wish.File)
	}
	if a.req.ImageModel == "" {
		return spec.Image{}, errors.New("no image model")
	}
	ask := llm.ImageRequest{Model: a.req.ImageModel, Prompt: strings.TrimRight(wish.Prompt, ". ") + madeStyle, Size: madeSize}
	var made llm.Image
	var err error
	if wish.From != "" {
		// The slide's own picture, changed as the person asked.
		var rows []store.CopilotPresentationArtFullRow
		if rows, err = a.s.q.CopilotPresentationArtFull(ctx, store.CopilotPresentationArtFullParams{PresentationID: a.id, Keys: []string{wish.From}}); err != nil {
			return spec.Image{}, err
		}
		if len(rows) == 0 {
			return spec.Image{}, errors.New("the slide's picture is gone")
		}
		ask.Prompt, ask.Source, ask.SourceType = wish.Prompt, rows[0].Data, rows[0].Mime
		made, err = a.s.llm.Edit(ctx, ask)
	} else {
		made, err = a.s.llm.Generate(ctx, ask)
	}
	if err != nil {
		if a.s.log != nil {
			a.s.log.Warn("copilot: presentation picture", "err", err)
		}
		return spec.Image{}, err
	}
	return a.s.keepArt(ctx, a.id, "generated", made.Data, fullSide, nil)
}

func (a slideArt) Figure(ctx context.Context, _ int, raw []byte, _ string) (spec.Image, error) {
	return a.s.drawFigure(ctx, a.id, raw, a.theme, a.req.look())
}

// drawFigure draws a figure in theme's colours and keeps its SVG with a
// PNG copy: the SVG through svgsafe, the PNG drawn from that.
func (s *Service) drawFigure(ctx context.Context, id int64, raw []byte, theme string, look layout.Look) (spec.Image, error) {
	if s.images == nil {
		return spec.Image{}, errNoEngine
	}
	c, ok := layout.ColoursOf(theme, look)
	if !ok {
		return spec.Image{}, fmt.Errorf("theme %q", theme)
	}
	hex := func(v string) string { return "#" + v }
	d, err := figures.Draw(raw, figures.Palette{Background: hex(c.Paper), Text: hex(c.Ink), Muted: hex(c.Muted), Accent: hex(c.Accent),
		Series: []string{hex(c.AccentAlt)}, Surface: hex(c.Tint), SurfaceAlt: hex(c.TintAlt)})
	if err != nil {
		return spec.Image{}, err
	}
	clean, _, err := svgsafe.Clean([]byte(d.SVG))
	if err != nil {
		return spec.Image{}, err
	}
	png, err := s.rasterSVG(ctx, clean, figureWidth)
	if err != nil {
		return spec.Image{}, err
	}
	return s.keepArt(ctx, id, "figure", png, figureWidth, clean)
}

// artKeys are the pictures placed on scenes.
func artKeys(scenes ...layout.Scene) []string {
	var keys []string
	seen := map[string]bool{}
	for _, sc := range scenes {
		for _, e := range sc.Elements {
			if img, ok := e.(*layout.Image); ok && !seen[img.Ref] {
				seen[img.Ref] = true
				keys = append(keys, img.Ref)
			}
		}
	}
	return keys
}

// previewMedia gives the previews of the pictures on scenes, for a
// slide's picture in the chat.
func (s *Service) previewMedia(ctx context.Context, id int64, scenes ...layout.Scene) (layout.MediaFunc, error) {
	keys := artKeys(scenes...)
	if len(keys) == 0 {
		return nil, nil
	}
	rows, err := s.q.CopilotPresentationArtPreviews(ctx, store.CopilotPresentationArtPreviewsParams{PresentationID: id, Keys: keys})
	if err != nil {
		return nil, err
	}
	media := map[string]layout.Media{}
	for _, r := range rows {
		media[r.Key] = layout.Media{Mime: r.Mime, Data: r.Preview}
	}
	return func(ref string) (layout.Media, bool) { m, ok := media[ref]; return m, ok }, nil
}

// fullMedia gives the pictures on scenes whole, with figures' SVGs, for
// the .pptx.
func (s *Service) fullMedia(ctx context.Context, id int64, scenes ...layout.Scene) (layout.MediaFunc, error) {
	return s.mediaOf(ctx, id, artKeys(scenes...))
}

// mediaOf gives the pictures keys whole, with figures' SVGs (a report's
// pictures, by the refs its blocks carry); nil when there are none.
func (s *Service) mediaOf(ctx context.Context, id int64, keys []string) (layout.MediaFunc, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	rows, err := s.q.CopilotPresentationArtFull(ctx, store.CopilotPresentationArtFullParams{PresentationID: id, Keys: keys})
	if err != nil {
		return nil, err
	}
	media := map[string]layout.Media{}
	for _, r := range rows {
		media[r.Key] = layout.Media{Mime: r.Mime, Data: r.Data, SVG: r.Svg}
	}
	return func(ref string) (layout.Media, bool) { m, ok := media[ref]; return m, ok }, nil
}
