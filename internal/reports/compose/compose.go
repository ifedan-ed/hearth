// Package compose makes a report with a model, in the presentations'
// shape (internal/slides/compose): an outline streamed first, then every
// section written by its own call side by side, each checked (spec's
// checks, docx's fit to the page, figures drawn, repetition) the moment
// it arrives and sent back alone with exactly what to change. A section
// refused three times is kept as a plain paragraph of its outline's facts
// and marked, so one section never holds up the rest.
//
// Every call is made with the model's reasoning off, as the presentations'
// blind check chose (docs/decisions.md, "Presentations: reasoning off").
//
// The package knows nothing of jobs, chats or storage: it works on a
// State and calls save after every change, and a stopped run carries on
// from the State it saved.
package compose

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"hearth/internal/llm"
	"hearth/internal/repeats"
	"hearth/internal/reports/docx"
	"hearth/internal/reports/prompt"
	"hearth/internal/reports/spec"
	slidecompose "hearth/internal/slides/compose"
)

// Art makes a report's pictures and draws its figures: the presentations'
// (the Copilot keeps both with the document).
type Art = slidecompose.Art

// Model is what writes: *llm.Client.
type Model = slidecompose.Model

// Job is one report to make.
type Job struct {
	Model   string
	Brief   prompt.Brief
	Answer  string
	Sources []prompt.Source
	Cited   []spec.Source
	// Width is how many section calls run at once.
	Width          int
	Art            Art
	Offer          prompt.Art
	PictureTimeout time.Duration
}

// The states of a run.
const (
	StatusOutline  = "outline"
	StatusSections = "sections"
	StatusDone     = "done"
	StatusFailed   = "failed"
)

// State is a run as it stands: what the card shows, and what a stopped
// run carries on from.
type State struct {
	Status   string        `json:"status"`
	Title    string        `json:"title,omitempty"`
	Subtitle string        `json:"subtitle,omitempty"`
	Outline  []prompt.Line `json:"outline"`
	Outlined bool          `json:"outlined,omitempty"`
	Sections []Section     `json:"sections"`
	Error    string        `json:"error,omitempty"`
	Note     string        `json:"note,omitempty"`
	// Times since the run started, in milliseconds (0: not yet).
	QueuedMS       int64 `json:"queued_ms,omitempty"`
	FirstLineMS    int64 `json:"first_line_ms,omitempty"`
	OutlineMS      int64 `json:"outline_ms,omitempty"`
	FirstSectionMS int64 `json:"first_section_ms,omitempty"`
	DoneMS         int64 `json:"done_ms,omitempty"`
}

// Section is one section's outcome.
type Section struct {
	Spec *spec.Section `json:"spec,omitempty"`
	// Failed: the model could not write it to pass; Spec is its outline's
	// facts as a paragraph.
	Failed bool `json:"failed,omitempty"`
	Calls  int  `json:"calls,omitempty"`
	// Picture is how a wished picture stands (slidecompose's Picture*
	// values) and Image the picture once made.
	Picture string      `json:"picture,omitempty"`
	Image   *spec.Image `json:"image,omitempty"`
}

// MaxSections is the most sections a report has.
const MaxSections = 20

// Report is the report the state holds: its written sections in order,
// a made picture put on its section's picture block (a section whose
// picture failed loses that block), the sources.
func (s *State) Report(job Job) spec.Report {
	r := spec.Report{Title: s.Title, Subtitle: s.Subtitle, Sources: job.Cited}
	for _, sec := range s.Sections {
		if sec.Spec == nil {
			continue
		}
		out := *sec.Spec
		out.Blocks = nil
		for _, b := range sec.Spec.Blocks {
			if b.Kind == spec.KindPicture {
				if sec.Picture != slidecompose.PictureReady || sec.Image == nil {
					continue
				}
				b.Image = sec.Image
			}
			out.Blocks = append(out.Blocks, b)
		}
		r.Sections = append(r.Sections, out)
	}
	return r
}

type run struct {
	job   Job
	model Model
	start time.Time
	save  func(State) error
	mu    sync.Mutex
	state State
}

// Run makes the report from state (empty, or what a stopped run saved),
// calling save after every change. It returns the finished state; an
// error only when the run could not go on.
func Run(ctx context.Context, model Model, job Job, state State, save func(State) error) (State, error) {
	if job.Width < 1 {
		job.Width = 1
	}
	if job.PictureTimeout <= 0 {
		job.PictureTimeout = slidecompose.PictureTimeout
	}
	if !state.Outlined {
		// Stopped while its outline was written: that is asked for whole
		// again, so the lines had are not kept beside it.
		state.Title, state.Subtitle, state.Outline, state.Sections = "", "", nil, nil
	}
	r := &run{job: job, model: model, start: time.Now(), save: save, state: state}
	system := prompt.System(job.Answer, job.Sources)
	slots := make(chan struct{}, job.Width)
	var wg sync.WaitGroup
	started := map[int]bool{}
	begin := func(n int) {
		r.mu.Lock()
		done := r.state.Sections[n-1].Spec != nil
		wish := r.state.Outline[n-1].Picture
		pic := r.state.Sections[n-1].Picture
		r.mu.Unlock()
		if started[n] {
			return
		}
		started[n] = true
		if wish != nil && job.Art != nil && pic == slidecompose.PicturePending {
			wg.Add(1)
			go func() { defer wg.Done(); r.paint(ctx, n, *wish) }()
		}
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
			r.write(ctx, system, n)
		}()
	}
	r.mu.Lock()
	outlined, known := r.state.Outlined, len(r.state.Outline)
	r.mu.Unlock()
	for n := 1; n <= known; n++ {
		begin(n)
	}
	if !outlined {
		r.update(func(s *State) { s.Status = StatusOutline })
		err := r.outline(ctx, system, begin)
		if err == nil && r.snapshot().Outline == nil {
			err = errors.New("the outline had no sections")
		}
		if err != nil {
			wg.Wait()
			if ctx.Err() != nil {
				return r.snapshot(), ctx.Err()
			}
			r.update(func(s *State) { s.Status, s.Error = StatusFailed, "The report could not be made: "+err.Error() })
			return r.snapshot(), err
		}
	}
	r.update(func(s *State) { s.Status = StatusSections })
	wg.Wait()
	if ctx.Err() != nil {
		return r.snapshot(), ctx.Err()
	}
	r.update(func(s *State) { s.Status, s.DoneMS = StatusDone, r.since() })
	return r.snapshot(), nil
}

// outline streams the outline (and, when a number the person named came
// short, one call for the missing lines), starting each section's call
// as its line completes.
func (r *run) outline(ctx context.Context, system string, begin func(int)) error {
	take := func(text string) {
		text = strings.TrimSpace(strings.Trim(strings.TrimSpace(text), "`"))
		if !strings.HasPrefix(text, "{") {
			return
		}
		var l prompt.Line
		if json.Unmarshal([]byte(text), &l) != nil {
			return
		}
		n := 0
		r.update(func(s *State) {
			if l.Heading == "" {
				if l.Title != "" && s.Title == "" {
					s.Title, s.Subtitle = clip(l.Title, 120), clip(l.Subtitle, 200)
				}
				return
			}
			if len(s.Outline) >= MaxSections || r.job.Brief.Exact && len(s.Outline) >= r.job.Brief.Slides {
				return
			}
			l = r.offered(l, s.Outline)
			l.Says = repeats.Facts(l.Says, says(s.Outline))
			s.Outline = append(s.Outline, l)
			sec := Section{}
			if l.Picture != nil {
				sec.Picture = slidecompose.PicturePending
			}
			s.Sections = append(s.Sections, sec)
			n = len(s.Outline)
			if s.FirstLineMS == 0 {
				s.FirstLineMS = r.since()
			}
		})
		if n > 0 {
			begin(n)
		}
	}
	stream := func(task string, most int) error {
		var pending strings.Builder
		_, err := r.model.Chat(ctx, llm.Request{Model: r.job.Model, Effort: llm.ReasoningOff, MaxTokens: most,
			Messages: []llm.Message{{Role: llm.RoleSystem, Content: system}, {Role: llm.RoleUser, Content: task}}},
			llm.Stream{Text: func(text string) {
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
	if err := stream(prompt.Outline(r.job.Brief, r.job.Offer), 3000); err != nil {
		return err
	}
	have := len(r.snapshot().Outline)
	if want := r.job.Brief.Slides; r.job.Brief.Exact && have > 0 && have < want {
		if err := stream(prompt.More(r.job.Brief, r.snapshot().Outline), 1500); err != nil && ctx.Err() != nil {
			return err
		}
		if have = len(r.snapshot().Outline); have < want {
			r.update(func(s *State) {
				s.Note = fmt.Sprintf("%d written of the %d sections asked; the outline gave no more", have, want)
			})
		}
	}
	r.update(func(s *State) {
		s.Outlined, s.OutlineMS = true, r.since()
		if s.Title == "" {
			s.Title = clip(r.job.Brief.Subject, 120)
		}
	})
	return nil
}

// offered is a line as the run can make it: a figure type not drawn, a
// picture not offered or past the number allowed, is left out (the
// section says it in words).
func (r *run) offered(l prompt.Line, before []prompt.Line) prompt.Line {
	if l.Figure != "" && (r.job.Art == nil || !contains(r.job.Offer.Figures, l.Figure)) {
		l.Figure = ""
	}
	if l.Figure != "" {
		l.Picture = nil
	}
	if p := l.Picture; p != nil {
		ok := r.job.Art != nil
		if p.File != 0 {
			p.Prompt = ""
			ok = ok && containsPicture(r.job.Offer.Pictures, p.File)
			for _, b := range before {
				ok = ok && (b.Picture == nil || b.Picture.File != p.File)
			}
		} else {
			made := 0
			for _, b := range before {
				if b.Picture != nil && b.Picture.Prompt != "" {
					made++
				}
			}
			ok = ok && strings.TrimSpace(p.Prompt) != "" && made < r.job.Offer.Generate
		}
		if !ok {
			l.Picture = nil
		}
	}
	return l
}

// attempts is how many calls a section gets: its first and two repairs.
const attempts = 3

// write writes section n: a call, up to two more with its problems, a
// plain section of its facts if it is still refused.
func (r *run) write(ctx context.Context, system string, n int) {
	r.mu.Lock()
	outline := append([]prompt.Line(nil), r.state.Outline...)
	title := r.state.Title
	r.mu.Unlock()
	messages := []llm.Message{{Role: llm.RoleSystem, Content: system}, {Role: llm.RoleUser, Content: prompt.Section(r.job.Brief, r.job.Offer, title, outline, n)}}
	repeatSent := false
	for attempt := range attempts {
		resp, err := r.model.Chat(ctx, llm.Request{Model: r.job.Model, Effort: llm.ReasoningOff, MaxTokens: 6000, Messages: messages}, llm.Stream{})
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			continue
		}
		sec, problems := r.judge(ctx, resp.Message.Content, n, outline[n-1])
		if len(problems) == 0 && !repeatSent && attempt < attempts-1 {
			if problems = r.repeats(n, sec); len(problems) > 0 {
				repeatSent = true
			}
		}
		if len(problems) == 0 {
			r.done(n, Section{Spec: &sec, Calls: attempt + 1})
			return
		}
		messages = append(messages, llm.Message{Role: llm.RoleAssistant, Content: resp.Message.Content}, llm.Message{Role: llm.RoleUser, Content: prompt.Fix(problems)})
	}
	if ctx.Err() != nil {
		return
	}
	line := outline[n-1]
	r.done(n, Section{Spec: &spec.Section{Heading: clip(line.Heading, 90), Blocks: []spec.Block{{Kind: spec.KindParagraph, Text: clip(line.Says, 1500) + "."}}}, Failed: true, Calls: attempts})
}

// judge reads a section's answer and returns it with every problem: the
// schema's, the checks', the figure's and the page's.
func (r *run) judge(ctx context.Context, raw string, n int, line prompt.Line) (spec.Section, []string) {
	sec, err := spec.DecodeSection([]byte(jsonObject(raw)))
	if err != nil {
		return sec, []string{err.Error()}
	}
	sec, problems := spec.CheckSection(sec, n, r.job.Cited)
	if len(problems) > 0 {
		return sec, problems
	}
	var out []string
	figures, pictures := 0, 0
	for i := range sec.Blocks {
		b := &sec.Blocks[i]
		switch b.Kind {
		case spec.KindFigure:
			figures++
			if line.Figure == "" || r.job.Art == nil {
				out = append(out, fmt.Sprintf("section %d block %d (figure): this section has no figure; say it in words", n, i+1))
				continue
			}
			img, err := r.figure(ctx, n, b.Figure, b.Caption)
			if err != nil {
				out = append(out, fmt.Sprintf("section %d block %d (figure) figure: %v", n, i+1, err))
				continue
			}
			b.Image = &img
		case spec.KindPicture:
			pictures++
			if line.Picture == nil {
				out = append(out, fmt.Sprintf("section %d block %d (picture): this section has no picture", n, i+1))
			}
		}
	}
	if line.Figure != "" && figures != 1 {
		out = append(out, fmt.Sprintf("section %d needs exactly one figure block, a %s; it has %d", n, line.Figure, figures))
	}
	if pictures > 1 {
		out = append(out, fmt.Sprintf("section %d has %d picture blocks; it has one picture", n, pictures))
	}
	for _, p := range docx.Fit(sec, n) {
		out = append(out, p.String())
	}
	return sec, out
}

// repeats are section n's texts that say what a section already written
// says, worded for the model.
func (r *run) repeats(n int, sec spec.Section) []string {
	r.mu.Lock()
	var theirs []struct {
		n     int
		words map[string]bool
	}
	for i, s := range r.state.Sections {
		if i == n-1 || s.Spec == nil || s.Failed {
			continue
		}
		for _, b := range s.Spec.Blocks {
			for _, t := range sentences(b) {
				theirs = append(theirs, struct {
					n     int
					words map[string]bool
				}{i + 1, repeats.Words(t)})
			}
		}
	}
	r.mu.Unlock()
	var out []string
	for _, b := range sec.Blocks {
		for _, t := range sentences(b) {
			mine := repeats.Words(t)
			for _, o := range theirs {
				if repeats.Same(mine, o.words) {
					out = append(out, fmt.Sprintf("section %d repeats section %d: %q is said there; leave it to section %d", n, o.n, t, o.n))
					break
				}
			}
		}
	}
	return out
}

// sentences are a block's statements, a paragraph's split at its
// sentences: a repeat is a sentence, not a whole paragraph.
func sentences(b spec.Block) []string {
	var out []string
	for _, t := range b.Texts() {
		if b.Kind != spec.KindParagraph {
			out = append(out, t)
			continue
		}
		for _, s := range strings.SplitAfter(t, ". ") {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

// figure draws a figure block's arguments with its caption as the
// figure's title (figures-go asks for one; the drawing leaves it out,
// as on a slide, and the report prints the caption under it).
func (r *run) figure(ctx context.Context, n int, raw json.RawMessage, caption string) (spec.Image, error) {
	var args map[string]json.RawMessage
	// A null reads without an error, as no object at all.
	if err := json.Unmarshal(raw, &args); err != nil || args == nil {
		return spec.Image{}, fmt.Errorf("figure must be an object with type, alt and spec")
	}
	title, _ := json.Marshal(caption)
	args["title"] = title
	out, _ := json.Marshal(args)
	return r.job.Art.Figure(ctx, n, out, caption)
}

// paint makes section n's picture within the time limit; a late or failed
// one leaves the section without its picture block.
func (r *run) paint(ctx context.Context, n int, wish prompt.Wish) {
	pctx, cancel := context.WithTimeout(ctx, r.job.PictureTimeout)
	defer cancel()
	img, err := r.job.Art.Picture(pctx, n, wish)
	if ctx.Err() != nil {
		return
	}
	r.update(func(s *State) {
		if err != nil || img.Ref == "" {
			s.Sections[n-1].Picture = slidecompose.PictureFailed
			return
		}
		s.Sections[n-1].Picture, s.Sections[n-1].Image = slidecompose.PictureReady, &img
	})
}

func (r *run) done(n int, sec Section) {
	r.update(func(s *State) {
		sec.Picture, sec.Image = s.Sections[n-1].Picture, s.Sections[n-1].Image
		s.Sections[n-1] = sec
		if s.FirstSectionMS == 0 {
			s.FirstSectionMS = r.since()
		}
	})
}

func (r *run) update(change func(*State)) {
	r.mu.Lock()
	change(&r.state)
	c := r.copyLocked()
	r.mu.Unlock()
	if r.save != nil {
		_ = r.save(c)
	}
}

func (r *run) snapshot() State {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.copyLocked()
}

func (r *run) copyLocked() State {
	c := r.state
	c.Outline = append([]prompt.Line(nil), r.state.Outline...)
	c.Sections = append([]Section(nil), r.state.Sections...)
	return c
}

func (r *run) since() int64 { return max(time.Since(r.start).Milliseconds(), 1) }

func says(lines []prompt.Line) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = l.Says
	}
	return out
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func containsPicture(list []prompt.Picture, n int) bool {
	for _, p := range list {
		if p.Number == n {
			return true
		}
	}
	return false
}

// jsonObject is the JSON object in a model's answer.
func jsonObject(raw string) string {
	i, j := strings.IndexByte(raw, '{'), strings.LastIndexByte(raw, '}')
	if i < 0 || j < i {
		return raw
	}
	return raw[i : j+1]
}

// clip is a line of the model's folded and cut at a word to limit
// characters.
func clip(s string, limit int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len([]rune(s)) <= limit {
		return s
	}
	cut := string([]rune(s)[:limit])
	if i := strings.LastIndexByte(cut, ' '); i > limit/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,;:")
}
