package compose

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"hearth/internal/llm"
	"hearth/internal/slides/layout"
	"hearth/internal/slides/prompt"
	"hearth/internal/slides/spec"
)

// Changes asked for in the chat once a presentation is made (Maintainer,
// 2026-11-27: "edits a slide or a picture when asked in the chat"): one
// slide written again, one added, one taken out, or a slide's picture
// made anew or changed. Each is one slide call at most (or one picture),
// never the presentation again, and every other slide stays as it was,
// to the byte.

// The changes.
const (
	ChangeRedo    = "redo"
	ChangeAdd     = "add"
	ChangeRemove  = "remove"
	ChangePicture = "picture"
)

// Change is one change asked for.
type Change struct {
	Action string
	// Slide is the slide it is about, from 1; an added slide goes after
	// it (0: first).
	Slide int
	// Request is what the person asked, in their words.
	Request string
	// Picture is the picture a picture change puts on the slide: one to
	// be made (Prompt), or the slide's own changed (Prompt and From, its
	// Ref). Image is a picture already kept (one of the person's, read as
	// them), put on as it is.
	Picture *prompt.Wish
	Image   *spec.Image
}

// ErrNoSuchSlide is a change to a slide the presentation does not have.
var ErrNoSuchSlide = errors.New("no such slide")

// Revise makes one change to a made presentation's state and returns the
// new state. It fails, changing nothing, when the slide cannot be written
// or its picture made: a change in the chat is asked for again, never
// half done.
func Revise(ctx context.Context, model Model, job Job, st State, c Change) (State, error) {
	if job.PictureTimeout <= 0 {
		job.PictureTimeout = PictureTimeout
	}
	st.Outline = append([]prompt.Line(nil), st.Outline...)
	st.Slides = append([]Slide(nil), st.Slides...)
	n := c.Slide
	inRange := n >= 1 && n <= len(st.Slides)
	r := &run{job: job, model: model, start: time.Now(), state: st}
	switch c.Action {
	case ChangeRemove:
		if !inRange || len(st.Slides) == 1 {
			return st, ErrNoSuchSlide
		}
		st.Outline = slices.Delete(st.Outline, n-1, n)
		st.Slides = slices.Delete(st.Slides, n-1, n)
		return st, nil
	case ChangeRedo, ChangeAdd:
		at := n
		if c.Action == ChangeRedo {
			if !inRange {
				return st, ErrNoSuchSlide
			}
		} else {
			if n < 0 || n > len(st.Slides) || len(st.Slides) >= MaxSlides {
				return st, ErrNoSuchSlide
			}
			at = n + 1
			st.Outline = slices.Insert(st.Outline, n, prompt.Line{Says: c.Request})
			st.Slides = slices.Insert(st.Slides, n, Slide{})
			r.state = st
		}
		slide, calls, err := r.rewrite(ctx, at, c.Request)
		if err != nil {
			return r.state, err
		}
		old := st.Slides[at-1]
		line := st.Outline[at-1]
		line.Kind, line.Title = slide.Kind, slide.Title
		if slide.Kind == spec.KindFigure {
			line.Figure = figureType(slide.Figure)
		}
		if slide.Kind != spec.KindPicture {
			// A picture slide written again keeps its picture; any other
			// kind has none.
			line.Picture, old.Picture, old.Image = nil, "", nil
		}
		if at == 1 && slide.Kind == spec.KindTitle {
			// The title slide names the presentation.
			st.Title, st.Subtitle = slide.Title, slide.Subtitle
		}
		st.Outline[at-1] = line
		st.Slides[at-1] = Slide{Spec: &slide, Calls: calls, Picture: old.Picture, Image: old.Image}
		return st, nil
	case ChangePicture:
		if !inRange || st.Slides[n-1].Spec == nil {
			return st, ErrNoSuchSlide
		}
		s := *st.Slides[n-1].Spec
		switch {
		case s.Kind == spec.KindPicture:
		case s.Kind == spec.KindBullets && len(s.Bullets) <= 4:
			// A few bullets take a picture beside them.
			s.Kind = spec.KindPicture
			deck := r.layoutDeck(st.Outline, n)
			deck.Slides[n-1] = geometry(s)
			if _, fit := layout.Slide(deck, n-1, job.Look); len(fit) > 0 {
				return st, fmt.Errorf("there is no room for a picture beside the slide's text; write the slide again shorter first: %s", fit[0])
			}
		default:
			return st, fmt.Errorf("slide %d is a %s slide, which has no room for a picture; write it again as a picture slide first", n, s.Kind)
		}
		img := c.Image
		if img == nil {
			if c.Picture == nil || job.Art == nil {
				return st, errors.New("no picture was asked for")
			}
			pctx, cancel := context.WithTimeout(ctx, job.PictureTimeout)
			made, err := job.Art.Picture(pctx, n, *c.Picture)
			cancel()
			if err != nil {
				return st, err
			}
			img = &made
		}
		line := st.Outline[n-1]
		line.Kind = spec.KindPicture
		wish := prompt.Wish{Prompt: c.Request}
		if c.Picture != nil {
			wish = *c.Picture
		}
		line.Picture = &wish
		st.Outline[n-1] = line
		st.Slides[n-1] = Slide{Spec: &s, Calls: st.Slides[n-1].Calls, Trimmed: st.Slides[n-1].Trimmed, Picture: PictureReady, Image: img}
		return st, nil
	}
	return st, fmt.Errorf("change %q is not one of redo, add, remove, picture", c.Action)
}

// rewrite writes slide n (from 1) anew as the person asked, with the
// slide as it is and the rest of the outline before it: the slide call,
// and up to two more with its problems. A slide that still does not fit
// is an error, not a cut: the person asked for this slide, and is told.
func (r *run) rewrite(ctx context.Context, n int, request string) (spec.Slide, int, error) {
	system := prompt.System(r.job.Answer, r.job.Sources)
	outline := append([]prompt.Line(nil), r.state.Outline...)
	var current string
	if sl := r.state.Slides[n-1]; sl.Spec != nil {
		raw, _ := json.Marshal(sl.Spec)
		current = string(raw)
	}
	// The kind is the model's to choose, unless the slide shows a picture
	// it keeps or is the title slide.
	line := outline[n-1]
	if line.Kind != spec.KindPicture && line.Kind != spec.KindTitle {
		outline[n-1].Kind = ""
	}
	// The other written slides, which the new one may not repeat.
	others := map[int]spec.Slide{}
	for i, sl := range r.state.Slides {
		if i != n-1 && sl.Spec != nil {
			others[i+1] = *sl.Spec
		}
	}
	messages := []llm.Message{{Role: llm.RoleSystem, Content: system},
		{Role: llm.RoleUser, Content: prompt.Rewrite(r.job.Brief, r.job.Offer, r.state.Title, outline, n, current, request)}}
	var problems []string
	for attempt := range attempts {
		resp, err := r.model.Chat(ctx, llm.Request{Model: r.job.Model, Effort: llm.ReasoningOff, MaxTokens: 2500, Messages: messages}, llm.Stream{})
		if err != nil {
			if ctx.Err() != nil || attempt == attempts-1 {
				return spec.Slide{}, attempt + 1, err
			}
			continue
		}
		var slide spec.Slide
		slide, problems = r.judge(ctx, resp.Message.Content, n, outline)
		if line.Kind == spec.KindTitle && len(problems) == 0 && slide.Kind != line.Kind {
			problems = []string{fmt.Sprintf("slide %d is the title slide and must stay of kind %s; it is %s", n, line.Kind, slide.Kind)}
		}
		if len(problems) == 0 {
			// A slide that fits but says what another slide says is sent
			// back with the point and its slide (a timeline redone from
			// the chat took the next slide's points); on the last call it
			// is kept, as repetition is a fault of style, not of fit.
			problems = Repeats(n, slide, others)
			if len(problems) == 0 || attempt == attempts-1 {
				return slide, attempt + 1, nil
			}
		}
		messages = append(messages, llm.Message{Role: llm.RoleAssistant, Content: resp.Message.Content}, llm.Message{Role: llm.RoleUser, Content: prompt.Fix(problems)})
	}
	return spec.Slide{}, attempts, fmt.Errorf("the slide could not be written to fit: %v", problems)
}
