package compose

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"

	"hearth/internal/llm"
	"hearth/internal/slides/prompt"

	"hearth/internal/repeats"
	"hearth/internal/slides/spec"
)

// Repetition between slides, found by code rather than another model
// call (docs/decisions.md, "Presentations: repetition held by code").
//
// The blind check scored "no repetition" lowest of its five questions, and
// a slide written again from the chat took points from the slides after
// it (a timeline needs three to six events and took the next slide's).
// Two cheap guards, each a few microseconds and no model call of its
// own:
//
//   - an outline line's facts that repeat an earlier line's are dropped
//     as the line arrives (repeats.Facts), so two slide calls are never
//     both told the same fact;
//   - a slide is checked against the slides already written (Repeats):
//     one written again from the chat against every other, one in a run
//     against those in before it, and sent back with the point and the
//     slide it belongs to, as a slide too long is (once in a run, so a
//     presentation is never held up for it).
//
// Slides written at the same moment never see each other, so when every
// slide is in, a last pass (unrepeat) sends each slide that repeats one
// before it back once more, side by side: the earlier slide keeps the
// point. A slide sent back that does not then pass is kept as it was.
//
// What counts as a repeat is package repeats'.

// points are a slide's statements, each as a reader takes it in: a
// bullet, an event, a step, a figure with its label, a comparison's row,
// the quote, a caption. Titles and notes are left out: a title names the
// slide, and the notes are the speaker's.
func points(s spec.Slide) []string {
	var out []string
	add := func(parts ...string) {
		if t := strings.TrimSpace(strings.Join(parts, " ")); t != "" {
			out = append(out, t)
		}
	}
	out = append(out, s.Bullets...)
	for _, c := range []*spec.Column{s.Left, s.Right} {
		if c != nil {
			out = append(out, c.Bullets...)
		}
	}
	for _, r := range s.Rows {
		add(append([]string{r.Aspect}, r.Cells...)...)
	}
	for _, e := range s.Events {
		add(e.Label, e.Text)
	}
	for _, st := range s.Stats {
		add(st.Value, st.Label)
	}
	for _, st := range s.Steps {
		add(st.Label, st.Text)
	}
	add(s.Quote)
	add(s.Caption)
	if s.Kind == spec.KindSection {
		add(s.Subtitle)
	}
	return out
}

// Repeats are slide n's points that say what another slide says, worded
// for the model that wrote slide n: the point, and the slide it belongs
// to. others are the presentation's other written slides by number.
func Repeats(n int, s spec.Slide, others map[int]spec.Slide) []string {
	var problems []string
	numbers := make([]int, 0, len(others))
	for m := range others {
		numbers = append(numbers, m)
	}
	slices.Sort(numbers)
	theirs := map[int][]map[string]bool{}
	for _, m := range numbers {
		for _, p := range points(others[m]) {
			theirs[m] = append(theirs[m], repeats.Words(p))
		}
	}
	for _, p := range points(s) {
		mine := repeats.Words(p)
	found:
		for _, m := range numbers {
			if m == n {
				continue
			}
			for _, t := range theirs[m] {
				if repeats.Same(mine, t) {
					problems = append(problems, fmt.Sprintf("slide %d (%s) repeats slide %d: %q is said there; leave it to slide %d and use this slide's own facts", n, s.Kind, m, p, m))
					break found
				}
			}
		}
	}
	return problems
}

// unrepeat sends back, side by side, every written slide that repeats a
// slide before it, with the points and the slides they belong to; an
// answer that passes every check and repeats no earlier slide replaces
// it, anything else leaves the slide as it was. One call a slide, at most
// the run's width at once: about one slide call's time, and none when
// nothing repeats.
func (r *run) unrepeat(ctx context.Context, system string) {
	st := r.snapshot()
	earlier := map[int]spec.Slide{}
	type redo struct {
		n        int
		problems []string
		slide    spec.Slide
	}
	var redos []redo
	for i, sl := range st.Slides {
		if sl.Spec == nil || sl.Failed {
			continue
		}
		if p := Repeats(i+1, *sl.Spec, earlier); len(p) > 0 && !pictured(sl.Spec.Kind) {
			redos = append(redos, redo{i + 1, p, *sl.Spec})
		}
		earlier[i+1] = *sl.Spec
	}
	slots := make(chan struct{}, max(r.job.Width, 1))
	var wg sync.WaitGroup
	for _, d := range redos {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			current, _ := json.Marshal(d.slide)
			messages := []llm.Message{{Role: llm.RoleSystem, Content: system},
				{Role: llm.RoleUser, Content: prompt.Slide(r.job.Brief, r.job.Offer, st.Title, st.Outline, d.n)},
				{Role: llm.RoleAssistant, Content: string(current)}, {Role: llm.RoleUser, Content: prompt.Fix(d.problems)}}
			resp, err := r.model.Chat(ctx, llm.Request{Model: r.job.Model, Effort: llm.ReasoningOff, MaxTokens: 2500, Messages: messages}, llm.Stream{})
			if err != nil {
				return
			}
			slide, problems := r.judge(ctx, resp.Message.Content, d.n, st.Outline)
			before := map[int]spec.Slide{}
			for m, s := range earlier {
				if m < d.n {
					before[m] = s
				}
			}
			if len(problems) > 0 || slide.Kind != d.slide.Kind || len(Repeats(d.n, slide, before)) > 0 {
				return
			}
			r.update(func(s *State) {
				sl := s.Slides[d.n-1]
				sl.Spec, sl.Calls, sl.Trimmed = &slide, sl.Calls+1, false // whole again
				s.Slides[d.n-1] = sl
			})
		}()
	}
	wg.Wait()
}
