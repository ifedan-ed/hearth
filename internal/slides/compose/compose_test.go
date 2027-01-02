package compose

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/llm"
	"hearth/internal/llm/llmtest"
	"hearth/internal/slides/layout"
	"hearth/internal/slides/prompt"
	"hearth/internal/slides/spec"
)

// standin is the stand-in model behind a real llm.Client, with the most
// calls it saw at once.
type standin struct {
	server *llmtest.Server
	client *llm.Client
	now    atomic.Int32
	most   atomic.Int32
}

func newStandin(t *testing.T) *standin {
	t.Helper()
	s := &standin{server: llmtest.New()}
	s.server.Script = func(r llmtest.Request) llmtest.Reply {
		n := s.now.Add(1)
		defer s.now.Add(-1)
		for {
			m := s.most.Load()
			if n <= m || s.most.CompareAndSwap(m, n) {
				break
			}
		}
		return llmtest.Copilot(r)
	}
	ts := httptest.NewServer(s.server)
	t.Cleanup(ts.Close)
	s.client = llm.New(ts.URL, llmtest.Key)
	return s
}

// calls are the requests whose task matched.
func (s *standin) calls(match string) int {
	n := 0
	for _, r := range s.server.Requests() {
		if len(r.Messages) > 1 && strings.Contains(r.Messages[1].Text(), match) {
			n++
		}
	}
	return n
}

func job(subject string, slides int) Job {
	return Job{Model: "standin", Brief: prompt.Brief{Subject: subject, Slides: slides}, Theme: spec.DefaultTheme, Width: 3,
		Sources: []prompt.Source{{Number: 1, Title: "Leaves.txt", Text: "Leaves make sugar from light."}},
		Cited:   []spec.Source{{Number: 1, Title: "Leaves.txt", Link: "https://hearth.example/files/1"}}}
}

// saved records every state a run saves.
type saved struct {
	mu     sync.Mutex
	states []State
}

func (s *saved) save(st State) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.states = append(s.states, st)
	return nil
}

// A run writes the outline, then every slide by its own call, each slide
// checked and laid out; the presentation it holds lays out whole, cites
// the chat's sources, and the times say the outline came first.
func TestAPresentationIsOutlinedThenWrittenSlideBySlide(t *testing.T) {
	m := newStandin(t)
	var log saved
	st, err := Run(context.Background(), m.client, job("photosynthesis", 9), State{}, log.save)
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != StatusDone || st.Title != "Stand-in: photosynthesis" || len(st.Slides) != 9 {
		t.Fatalf("state %+v", st)
	}
	for i, s := range st.Slides {
		if s.Spec == nil || s.Calls != 1 || s.Trimmed || s.Failed {
			t.Errorf("slide %d: %+v", i+1, s)
		}
	}
	if !(st.FirstLineMS > 0 && st.FirstLineMS <= st.OutlineMS && st.FirstSlideMS > 0 && st.FirstSlideMS <= st.DoneMS) {
		t.Errorf("times: line %d, outline %d, slide %d, done %d", st.FirstLineMS, st.OutlineMS, st.FirstSlideMS, st.DoneMS)
	}
	deck := st.Deck(job("", 0))
	scenes, problems := layout.Layout(deck, layout.Look{})
	if len(problems) > 0 || len(scenes) != 10 {
		t.Errorf("%d scenes, problems %v", len(scenes), problems)
	}
	if m.calls("Write the presentation's outline") != 1 || m.calls("Write slide ") != 9 {
		t.Errorf("%d outline calls, %d slide calls", m.calls("Write the presentation's outline"), m.calls("Write slide "))
	}
	// Every call starts with the same system message: the shared prefix
	// the provider caches.
	first := m.server.Requests()[0].Messages[0].Text()
	for _, r := range m.server.Requests() {
		if r.Messages[0].Text() != first {
			t.Fatal("a call's system message differs")
		}
	}
	// The saves come in order: the outline grows before slides arrive.
	if len(log.states) < 10 || log.states[0].Status != StatusOutline || log.states[len(log.states)-1].Status != StatusDone {
		t.Errorf("%d saves, first %q, last %q", len(log.states), log.states[0].Status, log.states[len(log.states)-1].Status)
	}
}

// A slide too long for its place is sent back alone with what to cut;
// the others are written once.
func TestARefusedSlideAloneIsSentBack(t *testing.T) {
	m := newStandin(t)
	st, err := Run(context.Background(), m.client, job("too long leaves", 5), State{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i, s := range st.Slides {
		want := 1
		if i == 1 {
			want = 2
		}
		if s.Calls != want || s.Trimmed || s.Failed {
			t.Errorf("slide %d: %d calls, trimmed %v, failed %v", i+1, s.Calls, s.Trimmed, s.Failed)
		}
	}
	var fix string
	for _, r := range m.server.Requests() {
		if len(r.Messages) == 4 {
			fix = r.Messages[3].Text()
		}
	}
	if !strings.Contains(fix, "slide 2 (bullets)") || !strings.Contains(fix, "keep it to") && !strings.Contains(fix, "cut it by about") {
		t.Errorf("the problems sent back: %q", fix)
	}
}

// Refused three times, a slide is kept cut to fit and marked; a slide the model
// cannot write at all is made plain from its outline line; neither holds
// up the rest.
func TestASlideRefusedTwiceIsCutAndAFailedOneMadePlain(t *testing.T) {
	m := newStandin(t)
	st, err := Run(context.Background(), m.client, job("always too long and fails", 5), State{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if s := st.Slides[1]; !s.Trimmed || s.Calls != 3 || s.Spec == nil {
		t.Errorf("slide 2: %+v", s)
	}
	if s := st.Slides[2]; !s.Failed || s.Spec == nil || s.Spec.Kind != spec.KindSection || s.Spec.Title != "Slide 3 of the stand-in" {
		t.Errorf("slide 3: %+v", s)
	}
	if _, problems := layout.Layout(st.Deck(job("", 0)), layout.Look{}); len(problems) > 0 {
		t.Errorf("the presentation does not lay out: %v", problems)
	}
}

// An outline the model cannot write fails the run, in words.
func TestAFailedOutlineFailsTheRun(t *testing.T) {
	m := newStandin(t)
	st, err := Run(context.Background(), m.client, job("no outline", 5), State{}, nil)
	if err == nil || st.Status != StatusFailed || !strings.Contains(st.Error, "could not be made") {
		t.Errorf("err %v, state %+v", err, st)
	}
}

// At most Width slide calls run at once.
func TestTheWidthIsHeld(t *testing.T) {
	old := llmtest.SlowSlide
	llmtest.SlowSlide = 30 * time.Millisecond
	t.Cleanup(func() { llmtest.SlowSlide = old })
	m := newStandin(t)
	j := job("slowly", 10)
	j.Width = 2
	if _, err := Run(context.Background(), m.client, j, State{}, nil); err != nil {
		t.Fatal(err)
	}
	// The outline's own call may overlap the first slide calls.
	if most := m.most.Load(); most > 3 || most < 2 {
		t.Errorf("at most %d calls at once with a width of 2", most)
	}
}

// A run stopped midway carries on from its saved state: the outline and
// the slides already written are not asked for again.
func TestAStoppedRunCarriesOn(t *testing.T) {
	m := newStandin(t)
	first, err := Run(context.Background(), m.client, job("photosynthesis", 6), State{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	stopped := first
	stopped.Status, stopped.DoneMS = StatusSlides, 0
	stopped.Slides = append([]Slide(nil), first.Slides...)
	for i := 3; i < 6; i++ {
		stopped.Slides[i] = Slide{}
	}
	m2 := newStandin(t)
	st, err := Run(context.Background(), m2.client, job("photosynthesis", 6), stopped, nil)
	if err != nil {
		t.Fatal(err)
	}
	if m2.calls("Write the presentation's outline") != 0 || m2.calls("Write slide ") != 3 {
		t.Errorf("%d outline calls, %d slide calls after the stop", m2.calls("Write the presentation's outline"), m2.calls("Write slide "))
	}
	for i, s := range st.Slides {
		if s.Spec == nil {
			t.Errorf("slide %d not written", i+1)
		}
	}
}

// A run stopped while its outline was still coming asks for the outline
// again: what had come of it is not kept beside the new one.
func TestARunStoppedInItsOutlineStartsItAgain(t *testing.T) {
	m := newStandin(t)
	whole, err := Run(context.Background(), m.client, job("photosynthesis", 6), State{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	stopped := State{Status: StatusOutline, Title: "Half a title", Outline: whole.Outline[:3], Slides: []Slide{whole.Slides[0], {}, {}}}
	st, err := Run(context.Background(), m.client, job("photosynthesis", 6), stopped, nil)
	if err != nil {
		t.Fatal(err)
	}
	if st.Title != whole.Title || len(st.Outline) != len(whole.Outline) || len(st.Slides) != len(whole.Slides) {
		t.Fatalf("%q, %d lines, %d slides; want %q, %d, %d", st.Title, len(st.Outline), len(st.Slides), whole.Title, len(whole.Outline), len(whole.Slides))
	}
	for i := range whole.Outline {
		if st.Outline[i].Title != whole.Outline[i].Title {
			t.Errorf("slide %d is %q, want %q", i+1, st.Outline[i].Title, whole.Outline[i].Title)
		}
	}
}

// The prompt's start is what the stand-in recognises (llmtest cannot
// import prompt).
func TestTheStandinKnowsThePrompt(t *testing.T) {
	if !strings.HasPrefix(prompt.System("", nil), llmtest.PresentationSystem) {
		t.Error("llmtest.PresentationSystem is not how the prompt starts")
	}
}

// Trim cuts the longest text at a word until the slide fits, never a
// figure's value.
func TestTrimCutsAtWords(t *testing.T) {
	long := strings.Repeat("sunlight water sugar ", 12)
	s := spec.Slide{Kind: spec.KindStats, Title: long, Stats: []spec.Stat{{Value: "72%", Label: long}, {Value: "3x", Label: long}}}
	deck := spec.Deck{Theme: spec.DefaultTheme, Slides: make([]spec.Slide, 2)}
	cut, ok := Trim(s, deck, 2, nil, layout.Look{})
	if !ok || cut.Stats[0].Value != "72%" || !strings.HasSuffix(cut.Title, "…") || strings.Contains(cut.Title, "  ") {
		t.Errorf("ok %v, %+v", ok, cut)
	}
}

// A number of slides the person named is held: an outline that comes
// one short is topped up by one short call, after its last line; one
// that stays short says so; one too long is cut to the number. Without a
// named number, "about" stands.
func TestTheNamedNumberOfSlidesHolds(t *testing.T) {
	for _, c := range []struct {
		subject     string
		exact       bool
		slides      int
		more        int
		note        bool
		outlineWord string
	}{
		{"leaves, short outline", true, 6, 1, false, "exactly 6 slides"},
		{"leaves, short outline that stays short", true, 5, 1, true, "exactly 6 slides"},
		{"leaves, short outline", false, 5, 0, false, "about 6 slides"},
	} {
		m := newStandin(t)
		j := job(c.subject, 6)
		j.Brief.Exact = c.exact
		st, err := Run(context.Background(), m.client, j, State{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(st.Slides) != c.slides || m.calls("Write the outline's missing") != c.more || (st.Note != "") != c.note {
			t.Errorf("%q exact %v: %d slides, %d top-up calls, note %q", c.subject, c.exact, len(st.Slides), m.calls("Write the outline's missing"), st.Note)
		}
		if m.calls(c.outlineWord) != 1 {
			t.Errorf("%q: the outline was not asked for %s", c.subject, c.outlineWord)
		}
		for i, s := range st.Slides {
			if s.Spec == nil {
				t.Errorf("%q: slide %d not written", c.subject, i+1)
			}
		}
	}
	// Too many lines: cut to the number.
	m := newStandin(t)
	m.server.Script = func(r llmtest.Request) llmtest.Reply {
		if strings.Contains(r.Messages[1].Text(), "Write the presentation's outline") {
			// The stand-in writes the 7 lines its request names.
			r.Messages[1].Content, _ = json.Marshal(strings.Replace(r.Messages[1].Text(), "exactly 4 slides", "exactly 7 slides", 1))
		}
		return llmtest.Copilot(r)
	}
	j := job("leaves", 4)
	j.Brief.Exact = true
	st, err := Run(context.Background(), m.client, j, State{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Slides) != 4 {
		t.Errorf("%d slides for 4 asked", len(st.Slides))
	}
}

// A slide that repeats a point of a slide already written is sent back
// once with the point and that slide; a second answer is kept as it is.
func TestASlideRepeatingAnotherIsSentBackOnce(t *testing.T) {
	m := newStandin(t)
	point := "Chlorophyll in the leaves absorbs red and blue light"
	m.server.Script = func(r llmtest.Request) llmtest.Reply {
		task := r.Messages[1].Text()
		switch {
		case strings.Contains(task, "Write slide 2 (bullets)"):
			return llmtest.Reply{Text: `{"kind":"bullets","title":"Light","bullets":["` + point + `","Green light is reflected"],"cites":[1]}`}
		case strings.Contains(task, "Write slide 3 (stats)"):
			// Written after slide 2 is in.
			time.Sleep(300 * time.Millisecond)
			if len(r.Messages) == 2 {
				return llmtest.Reply{Text: `{"kind":"stats","title":"Numbers","stats":[{"value":"70%","label":"` + point + `"},{"value":"3x","label":"Sugar made at noon"}],"cites":[1]}`}
			}
			return llmtest.Reply{Text: `{"kind":"stats","title":"Numbers","stats":[{"value":"70%","label":"Of a leaf's light is used"},{"value":"3x","label":"Sugar made at noon"}],"cites":[1]}`}
		}
		return llmtest.Copilot(r)
	}
	st, err := Run(context.Background(), m.client, job("leaves", 4), State{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if s := st.Slides[2]; s.Calls != 2 || s.Spec.Stats[0].Label != "Of a leaf's light is used" {
		t.Errorf("slide 3: %d calls, %+v", s.Calls, s.Spec.Stats)
	}
	if st.Slides[1].Calls != 1 {
		t.Errorf("slide 2: %d calls", st.Slides[1].Calls)
	}
}

// Slides written at the same moment cannot see each other; when every
// slide is in, a slide repeating an earlier one is sent back once (the
// earlier keeps the point), and an answer that still repeats is not
// taken.
func TestRepeatsLeftAtTheEndAreSentBack(t *testing.T) {
	m := newStandin(t)
	point := "Chlorophyll in the leaves absorbs red and blue light"
	m.server.Script = func(r llmtest.Request) llmtest.Reply {
		task := r.Messages[1].Text()
		last := r.Messages[len(r.Messages)-1].Text()
		switch {
		case strings.Contains(task, "Write slide 2 (bullets)"):
			return llmtest.Reply{Text: `{"kind":"bullets","title":"Light","bullets":["` + point + `","Green light is reflected"],"cites":[1]}`}
		case strings.Contains(task, "Write slide 3 (stats)") && strings.Contains(last, "repeats slide 2"):
			return llmtest.Reply{Text: `{"kind":"stats","title":"Numbers","stats":[{"value":"70%","label":"Of a leaf's light is used"},{"value":"3x","label":"Sugar made at noon"}],"cites":[1]}`}
		case strings.Contains(task, "Write slide 3 (stats)"):
			return llmtest.Reply{Text: `{"kind":"stats","title":"Numbers","stats":[{"value":"70%","label":"` + point + `"},{"value":"3x","label":"Sugar made at noon"}],"cites":[1]}`}
		case strings.Contains(task, "Write slide 4 (diagram)"):
			// Repeats slide 2 every time: kept as it was.
			return llmtest.Reply{Text: `{"kind":"diagram","title":"Steps","style":"flow","steps":[{"label":"Absorb","text":"` + point + `"},{"label":"Split","text":"Water is split"},{"label":"Store","text":"Sugar is stored"}],"cites":[1]}`}
		}
		return llmtest.Copilot(r)
	}
	st, err := Run(context.Background(), m.client, job("leaves", 4), State{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if s := st.Slides[2]; s.Spec.Stats[0].Label != "Of a leaf's light is used" {
		t.Errorf("slide 3 still repeats slide 2: %+v", s.Spec.Stats)
	}
	if s := st.Slides[3]; s.Spec.Steps[0].Text != point {
		t.Errorf("slide 4 changed: %+v", s.Spec.Steps)
	}
	// Slide 2 may have been sent back while slide 3 was in (the stand-in
	// answers it the same); it keeps the point.
	if s := st.Slides[1]; s.Spec.Bullets[0] != point {
		t.Errorf("slide 2, which owns the point, changed: %+v", s)
	}
}

// A run stopped while its outline was being written asks for the whole
// outline again; the lines it had do not stand beside the new ones.
func TestAStoppedOutlineStartsAgain(t *testing.T) {
	m := newStandin(t)
	first, err := Run(context.Background(), m.client, job("photosynthesis", 6), State{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	stopped := State{Status: StatusOutline, Title: first.Title, Outline: first.Outline[:2], Slides: first.Slides[:2]}
	st, err := Run(context.Background(), m.client, job("photosynthesis", 6), stopped, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Outline) != len(first.Outline) || len(st.Slides) != len(first.Slides) {
		t.Errorf("%d slides after the stop, want %d", len(st.Slides), len(first.Slides))
	}
}
