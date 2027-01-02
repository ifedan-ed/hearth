// Package compose makes a presentation with a model: an outline streamed
// first, then every slide written by its own call, side by side, each
// checked and laid out the moment it arrives.
//
// Why this shape (docs/plans/copilot-decks.md, sections 2 and 5): one call
// writing a whole deck took 89 s before anything could be shown, and a
// slide too long for its place made the model write the whole deck again.
// Here the person sees the outline's first line in about two seconds, a
// slide call starts as soon as its outline line is complete, and a
// refused slide alone is sent back, with exactly what to cut. A slide
// refused twice is kept with its text cut at a word (Trim) and marked, so
// one slide never holds up the rest.
//
// Every call is made with the model's reasoning off (llm.ReasoningOff),
// decided by the blind quality check of step P2 (docs/decisions.md,
// "Presentations: reasoning off").
//
// The package knows nothing of jobs, chats or storage: it works on a
// State and calls Save after every change, so the caller keeps it where
// it likes (Valkey, for the Copilot) and a run that was stopped carries on
// from the State it saved (the outline and the slides already written are
// not asked for again).
package compose

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"hearth/internal/llm"
	"hearth/internal/repeats"
	"hearth/internal/slides/layout"
	"hearth/internal/slides/prompt"
	"hearth/internal/slides/spec"
)

// Art makes a presentation's pictures: the caller's, since it keeps them
// (the Copilot stores them with the presentation and draws through its
// picture engine). A nil Art: words only.
type Art interface {
	// Picture is slide n's picture as its outline line wished it: one of
	// the person's (already read as them) or one the image model makes.
	// It is called side by side with the slide calls, within
	// Job.PictureTimeout.
	Picture(ctx context.Context, n int, wish prompt.Wish) (spec.Image, error)
	// Figure draws slide n's figure (its arguments, the slide's title) in
	// the presentation's look. A *figures.Refusal is the model's mistake,
	// sent back to it as the slide's problem.
	Figure(ctx context.Context, n int, figure []byte, title string) (spec.Image, error)
}

// Model is what writes: *llm.Client.
type Model interface {
	Chat(ctx context.Context, r llm.Request, s llm.Stream) (llm.Response, error)
}

// Job is one presentation to make.
type Job struct {
	// Model is the chat model that writes it (the chat's own).
	Model string
	Brief prompt.Brief
	// Answer is the chat's answer the presentation is made from, if any.
	Answer string
	// Sources is the material, numbered as the chat numbers it; Cited is
	// each one as the closing sources slide lists it (title, detail,
	// link), by number.
	Sources []prompt.Source
	Cited   []spec.Source
	Theme   string
	Look    layout.Look
	// Width is how many slide calls run at once.
	Width int
	// OutlineReasoning lets the model reason before the outline (every
	// slide call is made without): the variant the quality check
	// compares (docs/decisions.md, "Presentations: reasoning off").
	OutlineReasoning bool
	// Art makes the pictures and figures (nil: none); Offer is what the
	// outline is told it may have. PictureTimeout bounds each picture
	// (the plan's 60 s): a later one leaves its slide in its text layout.
	Art            Art
	Offer          prompt.Art
	PictureTimeout time.Duration
}

// The states of a run.
const (
	StatusOutline = "outline"
	StatusSlides  = "slides"
	StatusDone    = "done"
	StatusFailed  = "failed"
)

// State is a run as it stands: what the person's card shows, and what a
// run that was stopped carries on from.
type State struct {
	Status   string `json:"status"`
	Title    string `json:"title,omitempty"`
	Subtitle string `json:"subtitle,omitempty"`
	// Outline is every slide's outline line, as each arrived; Outlined
	// says the outline is complete.
	Outline  []prompt.Line `json:"outline"`
	Outlined bool          `json:"outlined,omitempty"`
	// Slides are the written slides, one per outline line (nil Spec: not
	// yet written).
	Slides []Slide `json:"slides"`
	// Error is why the run failed, in words for the person; Note is what
	// the person should know of a run that did not fail (fewer slides
	// than they asked for, and why).
	Error string `json:"error,omitempty"`
	Note  string `json:"note,omitempty"`
	// Times since the run started, in milliseconds (0: not yet): the
	// budgets the tests and the live check hold.
	// QueuedMS is the caller's: how long from the request being kept to
	// the run's start (the Copilot's pictures and logo, and the job's
	// lane); FirstByteMS when the outline's first text came.
	QueuedMS     int64 `json:"queued_ms,omitempty"`
	FirstByteMS  int64 `json:"first_byte_ms,omitempty"`
	FirstLineMS  int64 `json:"first_line_ms,omitempty"`
	OutlineMS    int64 `json:"outline_ms,omitempty"`
	FirstSlideMS int64 `json:"first_slide_ms,omitempty"`
	DoneMS       int64 `json:"done_ms,omitempty"`
}

// Slide is one slide's outcome.
type Slide struct {
	Spec *spec.Slide `json:"spec,omitempty"`
	// Trimmed: refused twice, kept with its text cut to fit. Failed: the
	// model could not write it; Spec is a plain slide made from its
	// outline line. Either is said on the card.
	Trimmed bool `json:"trimmed,omitempty"`
	Failed  bool `json:"failed,omitempty"`
	// Calls is how many model calls the slide took.
	Calls int `json:"calls,omitempty"`
	// Picture is how a picture slide's picture stands: PicturePending,
	// PictureReady (Image is it) or PictureFailed (the slide is drawn in
	// its text layout); "" for a slide with none.
	Picture string      `json:"picture,omitempty"`
	Image   *spec.Image `json:"image,omitempty"`
}

// How a slide's picture stands.
const (
	PicturePending = "pending"
	PictureReady   = "ready"
	PictureFailed  = "failed"
)

// withPicture is a written slide's spec with its picture as it stands:
// a placeholder while it is made, the picture once it is, none after it
// failed. A figure carries its own (drawn with the slide).
func (sl Slide) withPicture() spec.Slide {
	s := *sl.Spec
	if s.Kind != spec.KindPicture {
		return s
	}
	switch sl.Picture {
	case PicturePending:
		s.Image = &spec.Image{}
	case PictureReady:
		s.Image = sl.Image
	default:
		s.Image = nil
	}
	return s
}

// Most slides an outline may have; lines past it are left out.
const MaxSlides = 32

// Deck is the presentation the state holds: its slides in order (those
// not yet written left out), the sources and the theme of job.
func (s *State) Deck(job Job) spec.Deck {
	d := spec.Deck{Title: s.Title, Subtitle: s.Subtitle, Theme: job.Theme, Sources: job.Cited}
	for _, sl := range s.Slides {
		if sl.Spec != nil {
			d.Slides = append(d.Slides, sl.withPicture())
		}
	}
	return d
}

// Drawable is the presentation with every outlined slide in its place:
// those not yet written stand in by their outline kind (a section
// slide's number counts the sections before it), so slide n is laid out
// as it will be in the end. written says which are real.
func (s *State) Drawable(job Job) (deck spec.Deck, written []bool) {
	deck = spec.Deck{Title: s.Title, Subtitle: s.Subtitle, Theme: job.Theme, Sources: job.Cited}
	for i, sl := range s.Slides {
		if sl.Spec == nil {
			deck.Slides = append(deck.Slides, spec.Slide{Kind: s.Outline[i].Kind})
			written = append(written, false)
			continue
		}
		deck.Slides = append(deck.Slides, sl.withPicture())
		written = append(written, true)
	}
	return deck, written
}

// run is one Run's shared state.
type run struct {
	job   Job
	model Model
	start time.Time
	save  func(State) error

	mu    sync.Mutex
	state State
}

// Run makes the presentation, from state (empty for a new run, or what a
// stopped run saved), calling save after every change with a copy of the
// state. It returns the finished state; an error only when the run could
// not go on (the outline failed, or ctx ended), with the state saved as
// failed unless ctx ended (a stopped run is carried on later).
func Run(ctx context.Context, model Model, job Job, state State, save func(State) error) (State, error) {
	if job.Width < 1 {
		job.Width = 1
	}
	if job.PictureTimeout <= 0 {
		job.PictureTimeout = PictureTimeout
	}
	if !state.Outlined {
		// Stopped while its outline was written: that is asked for whole
		// again, so the lines had are not kept beside it.
		state.Title, state.Subtitle, state.Outline, state.Slides = "", "", nil, nil
	}
	r := &run{job: job, model: model, start: time.Now(), save: save, state: state}
	system := prompt.System(job.Answer, job.Sources)

	slots := make(chan struct{}, job.Width)
	var wg sync.WaitGroup
	started := map[int]bool{}
	// begin starts slide n's call once its line is known (each at most
	// once; a slide a stopped run already wrote is not asked again). It
	// is called from one goroutine at a time (this one, then the
	// outline's stream), never with r.mu held.
	begin := func(n int) {
		if started[n] {
			return
		}
		started[n] = true
		r.mu.Lock()
		done := n <= len(r.state.Slides) && r.state.Slides[n-1].Spec != nil
		r.mu.Unlock()
		if done {
			return
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-slots }()
			r.writeSlide(ctx, system, n)
		}()
	}

	// paint makes slide n's picture once, side by side with the slides
	// (a picture a stopped run did not finish is asked for again).
	painted := map[int]bool{}
	paint := func(n int) {
		r.mu.Lock()
		sl := r.state.Slides[n-1]
		wish := r.state.Outline[n-1].Picture
		r.mu.Unlock()
		if painted[n] || wish == nil || job.Art == nil || sl.Picture == PictureReady || sl.Picture == PictureFailed {
			return
		}
		painted[n] = true
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.paint(ctx, n, *wish)
		}()
	}
	r.mu.Lock()
	outlined, known := r.state.Outlined, len(r.state.Outline)
	r.mu.Unlock()
	for n := 1; n <= known; n++ {
		begin(n)
		paint(n)
	}
	if !outlined {
		r.update(func(s *State) { s.Status = StatusOutline })
		err := r.outline(ctx, system, func(n int) { begin(n); paint(n) })
		if err == nil {
			r.mu.Lock()
			if len(r.state.Outline) == 0 {
				err = errors.New("the outline had no slides")
			}
			r.mu.Unlock()
		}
		if err != nil {
			wg.Wait()
			return r.fail(ctx, err)
		}
	}
	r.update(func(s *State) { s.Status = StatusSlides })
	wg.Wait()
	if ctx.Err() != nil {
		return r.snapshot(), ctx.Err()
	}
	r.unrepeat(ctx, system)
	if ctx.Err() != nil {
		return r.snapshot(), ctx.Err()
	}
	r.update(func(s *State) {
		s.Status = StatusDone
		s.DoneMS = r.since()
	})
	return r.snapshot(), nil
}

// outline streams the outline, starting each slide's call as its line
// completes.
func (r *run) outline(ctx context.Context, system string, begin func(int)) error {
	var pending strings.Builder
	byteSeen := false
	take := func(line string) {
		line = strings.TrimSpace(strings.Trim(strings.TrimSpace(line), "`"))
		if line == "" || !strings.HasPrefix(line, "{") {
			return
		}
		var l prompt.Line
		if err := json.Unmarshal([]byte(line), &l); err != nil {
			return
		}
		if l.Kind == "" {
			// Not a slide's line.
			return
		}
		n := 0
		r.update(func(s *State) {
			if len(s.Outline) >= MaxSlides || r.job.Brief.Exact && len(s.Outline) >= r.job.Brief.Slides {
				// A number the person named is held: lines past it are
				// left out.
				return
			}
			if len(s.Outline) == 0 && l.Kind == spec.KindTitle && s.Title == "" {
				// The title slide's line names the presentation (the
				// outline has no line of its own for it: one less line
				// before the first slide's).
				s.Title, s.Subtitle = clean(l.Title, 90), clean(l.Says, 140)
			}
			l = r.offered(l, s.Outline)
			// A fact an earlier line lists is that slide's; told twice, two
			// slides would both say it.
			l.Says = repeats.Facts(l.Says, says(s.Outline))
			s.Outline = append(s.Outline, l)
			slide := Slide{}
			if l.Picture != nil {
				slide.Picture = PicturePending
			}
			s.Slides = append(s.Slides, slide)
			n = len(s.Outline)
			if s.FirstLineMS == 0 {
				s.FirstLineMS = r.since()
			}
		})
		if n > 0 {
			begin(n)
		}
	}
	// The outline is short (a line a slide); a model that reasons first
	// spends most of its tokens before the first line.
	effort, most := llm.ReasoningOff, 3000
	if r.job.OutlineReasoning {
		effort, most = "", 12000
	}
	// lines streams one call's JSON lines into take.
	lines := func(effort string, most int, task string) error {
		pending.Reset()
		_, err := r.model.Chat(ctx, llm.Request{Model: r.job.Model, Effort: effort, MaxTokens: most,
			Messages: []llm.Message{{Role: llm.RoleSystem, Content: system}, {Role: llm.RoleUser, Content: task}}},
			llm.Stream{Text: func(text string) {
				if !byteSeen {
					byteSeen = true
					r.update(func(s *State) { s.FirstByteMS = r.since() })
				}
				pending.WriteString(text)
				for {
					all := pending.String()
					i := strings.IndexByte(all, '\n')
					if i < 0 {
						return
					}
					pending.Reset()
					pending.WriteString(all[i+1:])
					take(all[:i])
				}
			}})
		if err == nil {
			take(pending.String())
		}
		return err
	}
	if err := lines(effort, most, prompt.Outline(r.job.Brief, r.job.Offer)); err != nil {
		return err
	}
	// A number the person named: an outline that came short (live, 5
	// lines for 6 asked) is topped up by one short call for the missing
	// lines, after its last; its slides start as their lines come, as
	// the others did. Still short (the call failed, or the material had
	// no more), the card says so.
	r.mu.Lock()
	have := len(r.state.Outline)
	r.mu.Unlock()
	if want := r.job.Brief.Slides; r.job.Brief.Exact && have > 0 && have < want {
		r.mu.Lock()
		outline := append([]prompt.Line(nil), r.state.Outline...)
		r.mu.Unlock()
		if err := lines(llm.ReasoningOff, 1500, prompt.More(r.job.Brief, outline)); err != nil && ctx.Err() != nil {
			return err
		}
		r.mu.Lock()
		have = len(r.state.Outline)
		r.mu.Unlock()
		if have < want {
			r.update(func(s *State) {
				s.Note = fmt.Sprintf("%d written of the %d asked; the outline gave no more", have, want)
			})
		}
	}
	r.update(func(s *State) {
		s.Outlined = true
		s.OutlineMS = r.since()
		if s.Title == "" {
			s.Title = clean(r.job.Brief.Subject, 90)
		}
	})
	return nil
}

// attempts is how many calls a slide gets: its first, and two more with
// the problems when it is refused. The quality check found a second
// repair saves most slides that would be cut (a few seconds for that
// slide alone, never the presentation).
const attempts = 3

// writeSlide writes slide n: one call, up to two more with the problems
// if it is refused, then the slide cut to fit if it is still refused.
func (r *run) writeSlide(ctx context.Context, system string, n int) {
	r.mu.Lock()
	outline := append([]prompt.Line(nil), r.state.Outline...)
	title := r.state.Title
	r.mu.Unlock()
	line := outline[n-1]
	messages := []llm.Message{{Role: llm.RoleSystem, Content: system}, {Role: llm.RoleUser, Content: prompt.Slide(r.job.Brief, r.job.Offer, title, outline, n)}}
	var last spec.Slide
	var lastOK, repeatSent bool
	calls := 0
	for attempt := 0; attempt < attempts; attempt++ {
		calls++
		resp, err := r.model.Chat(ctx, llm.Request{Model: r.job.Model, Effort: llm.ReasoningOff, MaxTokens: 2500, Messages: messages}, llm.Stream{})
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			continue
		}
		raw := resp.Message.Content
		slide, problems := r.judge(ctx, raw, n, outline)
		if len(problems) == 0 && !repeatSent && attempt < attempts-1 {
			// A slide that says what a slide already written says is sent
			// back once with the point and its slide (the blind check's
			// weakest score was repetition); the slides written later are
			// checked against it in turn.
			if problems = Repeats(n, slide, r.written(n)); len(problems) > 0 {
				repeatSent = true
			}
		}
		if len(problems) == 0 {
			r.done(n, Slide{Spec: &slide, Calls: calls})
			return
		}
		if slide.Kind != "" {
			last, lastOK = slide, true
		}
		messages = append(messages, llm.Message{Role: llm.RoleAssistant, Content: raw}, llm.Message{Role: llm.RoleUser, Content: prompt.Fix(problems)})
	}
	if ctx.Err() != nil {
		return
	}
	if lastOK && last.Kind == line.Kind && (last.Kind != spec.KindFigure || last.Image != nil) {
		if cut, ok := Trim(geometry(last), r.layoutDeck(outline, n), n, r.job.Cited, r.job.Look); ok {
			if cut.Kind == spec.KindPicture {
				cut.Image = nil
			}
			r.done(n, Slide{Spec: &cut, Trimmed: true, Calls: calls})
			return
		}
	}
	plain := Plain(line, n, r.job.Cited)
	r.done(n, Slide{Spec: &plain, Failed: true, Calls: calls})
}

// written are the slides written so far but n, by number.
func (r *run) written(n int) map[int]spec.Slide {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[int]spec.Slide{}
	for i, sl := range r.state.Slides {
		if i != n-1 && sl.Spec != nil && !sl.Failed {
			out[i+1] = *sl.Spec
		}
	}
	return out
}

// judge reads a slide's answer and returns it in its canonical form with
// every problem: the schema's, the checks' and the layout's.
func (r *run) judge(ctx context.Context, raw string, n int, outline []prompt.Line) (spec.Slide, []string) {
	slide, err := spec.DecodeSlide([]byte(jsonObject(raw)))
	if err != nil {
		return spec.Slide{}, []string{err.Error()}
	}
	slide, problems := spec.CheckSlide(slide, n, r.job.Cited)
	if len(problems) > 0 {
		return slide, problems
	}
	if want := outline[n-1].Kind; want == "" && slide.Kind == spec.KindPicture && outline[n-1].Picture == nil {
		// A slide written anew (a change asked for in the chat) chooses
		// its own kind, but a picture slide needs a picture to show.
		return slide, []string{fmt.Sprintf("slide %d has no picture to show; write it as another kind", n)}
	} else if want != "" && slide.Kind != want && (pictured(want) || pictured(slide.Kind)) {
		return slide, []string{fmt.Sprintf("slide %d must be of kind %s, as its outline line says; it is %s", n, want, slide.Kind)}
	}
	if slide.Kind == spec.KindFigure && (r.job.Art == nil || !slices.Contains(r.job.Offer.Figures, figureType(slide.Figure))) {
		return slide, []string{fmt.Sprintf("slide %d (figure) figure: its type must be one of %s", n, strings.Join(r.job.Offer.Figures, ", "))}
	}
	if slide.Kind == spec.KindFigure {
		img, err := r.figure(ctx, n, slide)
		if err != nil {
			return slide, []string{fmt.Sprintf("slide %d (figure) figure: %v", n, err)}
		}
		slide.Image = &img
	}
	deck := r.layoutDeck(outline, n)
	deck.Slides[n-1] = geometry(slide)
	if _, fit := layout.Slide(deck, n-1, r.job.Look); len(fit) > 0 {
		out := make([]string, len(fit))
		for i, f := range fit {
			out[i] = f.String()
		}
		return slide, out
	}
	return slide, nil
}

// layoutDeck is a presentation to lay slide n out in: the slides before
// it stand in by their outline kinds (a section slide's number counts
// the sections before it; nothing else looks back).
func (r *run) layoutDeck(outline []prompt.Line, n int) spec.Deck {
	d := spec.Deck{Theme: r.job.Theme, Sources: r.job.Cited, Slides: make([]spec.Slide, n)}
	for i := 0; i < n-1; i++ {
		d.Slides[i].Kind = outline[i].Kind
	}
	return d
}

// done records slide n's words (its picture, made apart, stays).
func (r *run) done(n int, s Slide) {
	r.update(func(st *State) {
		s.Picture, s.Image = st.Slides[n-1].Picture, st.Slides[n-1].Image
		st.Slides[n-1] = s
		if st.FirstSlideMS == 0 {
			st.FirstSlideMS = r.since()
		}
	})
}

// fail ends the run as failed, saying why (unless ctx ended: a stopped
// run is not a failed one).
func (r *run) fail(ctx context.Context, err error) (State, error) {
	if ctx.Err() != nil {
		return r.snapshot(), ctx.Err()
	}
	r.update(func(s *State) {
		s.Status = StatusFailed
		s.Error = "The presentation could not be made: " + reason(err)
	})
	return r.snapshot(), err
}

// reason is a model error in words for the person.
func reason(err error) string {
	var e *llm.Error
	if errors.As(err, &e) {
		return "the model answered " + e.Reason
	}
	return err.Error()
}

// update changes the state under the lock and saves a copy.
func (r *run) update(change func(*State)) {
	r.mu.Lock()
	change(&r.state)
	copied := r.copyLocked()
	r.mu.Unlock()
	if r.save != nil {
		// A save that fails (Valkey away for a moment) loses only the
		// person's live view of this step; the run goes on and the next
		// save carries everything.
		_ = r.save(copied)
	}
}

func (r *run) snapshot() State {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.copyLocked()
}

// copyLocked copies the state so a saved copy never changes under its
// reader.
func (r *run) copyLocked() State {
	c := r.state
	c.Outline = append([]prompt.Line(nil), r.state.Outline...)
	c.Slides = append([]Slide(nil), r.state.Slides...)
	return c
}

func (r *run) since() int64 { return max(time.Since(r.start).Milliseconds(), 1) }

// PictureTimeout is how long a slide's picture may take (the plan's 60
// s; an image model takes 10 to 40): a later one leaves the slide in its
// text layout, and the presentation is not held for it.
const PictureTimeout = 60 * time.Second

// pictured reports whether a kind carries a picture its outline chose.
func pictured(k spec.Kind) bool { return k == spec.KindPicture || k == spec.KindFigure }

// offered is an outline line as the run can make it, given the lines
// before it: a picture the person did not offer, a second use of one, a
// made picture past the number allowed, or a figure type not drawn, turns
// the slide into bullets, which say the same in words; a wish on a slide
// of another kind is dropped.
func (r *run) offered(l prompt.Line, before []prompt.Line) prompt.Line {
	art := r.job.Offer
	switch l.Kind {
	case spec.KindPicture:
		ok := r.job.Art != nil && l.Picture != nil
		if ok && l.Picture.File != 0 {
			l.Picture.Prompt = ""
			ok = slices.ContainsFunc(art.Pictures, func(p prompt.Picture) bool { return p.Number == l.Picture.File })
			for _, b := range before {
				ok = ok && (b.Picture == nil || b.Picture.File != l.Picture.File)
			}
		} else if ok {
			l.Picture.Prompt = strings.TrimSpace(l.Picture.Prompt)
			made := 0
			for _, b := range before {
				if b.Picture != nil && b.Picture.Prompt != "" {
					made++
				}
			}
			ok = l.Picture.Prompt != "" && made < art.Generate
		}
		if !ok {
			l.Kind, l.Picture = spec.KindBullets, nil
		}
	case spec.KindFigure:
		l.Picture = nil
		if r.job.Art == nil || !slices.Contains(art.Figures, l.Figure) {
			l.Kind, l.Figure = spec.KindBullets, ""
		}
	default:
		l.Picture, l.Figure = nil, ""
	}
	return l
}

// paint makes slide n's picture within the picture time limit and puts
// it on the slide, or marks it failed (the slide keeps its words in its
// text layout). The presentation waits for it no longer than the limit.
func (r *run) paint(ctx context.Context, n int, wish prompt.Wish) {
	pctx, cancel := context.WithTimeout(ctx, r.job.PictureTimeout)
	defer cancel()
	img, err := r.job.Art.Picture(pctx, n, wish)
	if ctx.Err() != nil {
		// Stopped: the picture is asked for again when the run carries on.
		return
	}
	r.update(func(s *State) {
		if err != nil || img.Ref == "" {
			s.Slides[n-1].Picture = PictureFailed
			return
		}
		s.Slides[n-1].Picture, s.Slides[n-1].Image = PictureReady, &img
	})
}

// figure draws slide n's figure, its arguments with the slide's title.
func (r *run) figure(ctx context.Context, n int, s spec.Slide) (spec.Image, error) {
	var args map[string]json.RawMessage
	if err := json.Unmarshal(s.Figure, &args); err != nil {
		return spec.Image{}, fmt.Errorf("figure must be an object with type, alt and spec")
	}
	title, _ := json.Marshal(s.Title)
	args["title"] = title
	raw, _ := json.Marshal(args)
	return r.job.Art.Figure(ctx, n, raw, s.Title)
}

// figureType is the type a figure slide's figure names.
func figureType(raw []byte) string {
	var f struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(raw, &f)
	return f.Type
}

// says are the outline's lines' facts.
func says(lines []prompt.Line) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = l.Says
	}
	return out
}

// geometry is a slide as it is checked for fit: a picture slide with a
// placeholder for its picture, so its words are laid out in the boxes
// they keep whether the picture comes or not.
func geometry(s spec.Slide) spec.Slide {
	if s.Kind == spec.KindPicture {
		s.Image = &spec.Image{}
	}
	return s
}

// jsonObject is the JSON object in a model's answer: from its first "{"
// to its last "}", so code fences or a stray sentence around it do not
// matter.
func jsonObject(raw string) string {
	i, j := strings.IndexByte(raw, '{'), strings.LastIndexByte(raw, '}')
	if i < 0 || j < i {
		return raw
	}
	return raw[i : j+1]
}

// clean is a line of the model's folded and cut to limit characters.
func clean(s string, limit int) string {
	s = strings.Join(strings.Fields(s), " ")
	return cutWords(s, limit)
}
