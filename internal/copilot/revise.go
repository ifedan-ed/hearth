package copilot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"hearth/internal/copilot/tool"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/slides/compose"
	"hearth/internal/slides/layout"
	slideprompt "hearth/internal/slides/prompt"
	"hearth/internal/slides/spec"
)

// Changes to a made presentation (docs/plans/copilot-decks.md, step P5):
// from the chat (revise_presentation: a slide written again, added or
// taken out, a slide's picture made anew, changed or taken from Files)
// and from the card (another theme: a redraw, no model call). Each writes
// the .pptx again from the kept state, changing only what was asked: the
// other slides are the same content, drawn the same.

var (
	errNotMade = fault.Conflict("not_ready", "The presentation is still being made; change it once it is done")
	errChanged = fault.Conflict("changed", "The presentation was changed meanwhile; ask again")
)

// madePresentation is a made presentation of the person's, with its
// request and state, for a change.
type madePresentation struct {
	row store.CopilotPresentationByKeyRow
	req presentationRequest
	st  compose.State
}

// made reads presentation key as person for a change: theirs, made.
func (s *Service) made(ctx context.Context, person int64, key string) (madePresentation, error) {
	row, st, err := s.presentationRow(ctx, person, key)
	if err != nil {
		return madePresentation{}, err
	}
	if !row.Mine {
		return madePresentation{}, errNoPresentation
	}
	if row.Status != "done" {
		return madePresentation{}, errNotMade
	}
	var req presentationRequest
	if err := json.Unmarshal(row.Request, &req); err != nil {
		return madePresentation{}, err
	}
	return madePresentation{row: row, req: req, st: st}, nil
}

// keep writes a changed presentation (its state in theme) as its .pptx
// and keeps both, if nobody changed it since it was read; it lets go of
// the pictures no slide shows any more, and tells the person's tabs.
func (s *Service) keep(ctx context.Context, m madePresentation, st compose.State, theme string) (PresentationView, error) {
	row := asRow(m.row)
	row.Theme = theme
	data, err := s.writePresentation(ctx, row, m.req, st)
	if err != nil {
		return PresentationView{}, err
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return PresentationView{}, err
	}
	n, err := s.q.ReviseCopilotPresentation(ctx, store.ReviseCopilotPresentationParams{ID: row.ID, State: raw, File: data, Title: st.Title, Theme: theme, ReadAt: row.UpdatedAt})
	if err != nil {
		return PresentationView{}, err
	}
	if n == 0 {
		return PresentationView{}, errChanged
	}
	deck := st.Deck(m.req.job(theme))
	scenes, _ := layout.Layout(deck, m.req.look())
	if err := s.q.DeleteUnusedCopilotPresentationArt(ctx, store.DeleteUnusedCopilotPresentationArtParams{PresentationID: row.ID, Keep: append(artKeys(scenes...), "")}); err != nil && s.log != nil {
		s.log.Warn("copilot: presentation pictures", "err", err)
	}
	row.State, row.SavedFile = raw, nil
	s.tell(ctx, row, st)
	v := presentationView(row, st)
	v.Mine = true
	return v, nil
}

// SetPresentationTheme draws a made presentation in another theme: no
// model call; its figures are drawn again in the theme's colours, the
// .pptx written again.
func (s *Service) SetPresentationTheme(ctx context.Context, p Person, key, theme string) (PresentationView, error) {
	if !spec.KnownTheme(theme) {
		return PresentationView{}, fault.Invalid("bad_theme", "theme is one of "+strings.Join(spec.ThemeIDs(), ", "))
	}
	m, err := s.made(ctx, p.ID, key)
	if err != nil {
		return PresentationView{}, err
	}
	st := m.st
	st.Slides = append([]compose.Slide(nil), st.Slides...)
	for i, sl := range st.Slides {
		if sl.Spec == nil || sl.Spec.Kind != spec.KindFigure || theme == m.row.Theme {
			continue
		}
		args, err := withTitle(sl.Spec.Figure, sl.Spec.Title)
		if err != nil {
			return PresentationView{}, err
		}
		img, err := s.drawFigure(ctx, m.row.ID, args, theme, m.req.look())
		if err != nil {
			return PresentationView{}, err
		}
		redrawn := *sl.Spec
		redrawn.Image = &img
		st.Slides[i].Spec = &redrawn
	}
	// A theme with wider letters may have no room for a text that fits now,
	// and the slide would lose it.
	_, now := layout.Layout(m.st.Deck(m.req.job(m.row.Theme)), m.req.look())
	if _, then := layout.Layout(st.Deck(m.req.job(theme)), m.req.look()); len(then) > len(now) {
		return PresentationView{}, fault.Invalid("does_not_fit", fmt.Sprintf("Slide %d has no room for its text in this theme", then[0].Slide))
	}
	return s.keep(ctx, m, st, theme)
}

// withTitle is a figure's arguments with the slide's title, as figures-go
// takes them.
func withTitle(figure []byte, title string) ([]byte, error) {
	var args map[string]json.RawMessage
	if err := json.Unmarshal(figure, &args); err != nil {
		return nil, err
	}
	t, _ := json.Marshal(title)
	args["title"] = t
	return json.Marshal(args)
}

// Revise makes one change asked for in the chat to a presentation of
// this chat (key, or the chat's latest when ""), and says what the
// presentation now is, slide by slide, for the model's answer.
func (c chatPresentations) Revise(ctx context.Context, r tool.PresentationChange) (tool.PresentationRevised, error) {
	key := r.Key
	if key == "" {
		k, err := c.s.q.LatestCopilotPresentation(ctx, store.LatestCopilotPresentationParams{ChatID: c.chat, UserID: c.user})
		if errors.Is(err, pgx.ErrNoRows) {
			return tool.PresentationRevised{}, tool.Refuse("this chat has no presentation; make one with make_presentation")
		}
		if err != nil {
			return tool.PresentationRevised{}, err
		}
		key = k
	}
	m, err := c.s.made(ctx, c.user, key)
	if err != nil {
		return tool.PresentationRevised{}, err
	}
	if m.row.ChatID != c.chat {
		return tool.PresentationRevised{}, errNoPresentation
	}
	st := m.st
	// Pictures are made only with the image model of this turn's settings
	// (the person may have switched pictures off since the presentation
	// was made), never the one kept with the request.
	m.req.ImageModel = c.imageModel
	if r.Action != "outline" {
		change := compose.Change{Action: r.Action, Slide: r.Slide, Request: r.Request}
		if r.Action == compose.ChangePicture {
			if change, err = c.picture(ctx, m, change, r); err != nil {
				return tool.PresentationRevised{}, err
			}
		}
		st, err = compose.Revise(ctx, c.s.llm, c.s.composeJob(m.row.ID, m.req, m.row.Theme), m.st, change)
		if errors.Is(err, compose.ErrNoSuchSlide) {
			return tool.PresentationRevised{}, tool.Refuse(fmt.Sprintf("the presentation has slides 1 to %d", len(m.st.Slides)))
		}
		if err != nil {
			return tool.PresentationRevised{}, tool.Refuse("the change could not be made: " + reasonOf(err))
		}
		if _, err := c.s.keep(ctx, m, st, m.row.Theme); err != nil {
			return tool.PresentationRevised{}, err
		}
	}
	return tool.PresentationRevised{Key: key, Outline: outlineText(st)}, nil
}

// picture is a picture change with what it puts on the slide: one of the
// person's (read as them, kept with the presentation), the slide's own
// picture changed, or one to be made.
func (c chatPresentations) picture(ctx context.Context, m madePresentation, change compose.Change, r tool.PresentationChange) (compose.Change, error) {
	switch {
	case r.File != nil:
		kept, skipped := c.s.keepPictures(ctx, m.row.ID, []pictureSource{{name: r.File.Name, folder: r.File.Folder, open: r.File.Open}})
		if len(skipped) > 0 || len(kept) == 0 {
			return change, tool.Refuse(r.File.Name + " could not be read as a picture")
		}
		change.Image = &kept[0].Image
	case r.Prompt == "":
		return change, tool.Refuse("say what the picture should show (picture_prompt), or give a picture of the person's (picture_path)")
	case c.s.images == nil || c.imageModel == "":
		return change, tool.Refuse("no image model is set up, so pictures cannot be made; a picture from the person's files can be used (picture_path)")
	default:
		change.Picture = &slideprompt.Wish{Prompt: r.Prompt}
		if r.Modify {
			n := r.Slide
			if n < 1 || n > len(m.st.Slides) || m.st.Slides[n-1].Image == nil {
				return change, tool.Refuse(fmt.Sprintf("slide %d has no picture to change; make a new one", n))
			}
			change.Picture.From = m.st.Slides[n-1].Image.Ref
		}
	}
	return change, nil
}

// outlineText is the presentation slide by slide, as the model is told.
func outlineText(st compose.State) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%q, %d slides:\n", st.Title, len(st.Slides))
	for i, l := range st.Outline {
		fmt.Fprintf(&b, "%d. %s: %s", i+1, l.Kind, l.Title)
		if st.Slides[i].Image != nil {
			b.WriteString(" (with a picture)")
		}
		b.WriteString("\n")
	}
	return b.String()
}

// reasonOf is an error in words for the model.
func reasonOf(err error) string {
	var e *fault.Error
	if errors.As(err, &e) {
		return e.Message
	}
	return err.Error()
}
