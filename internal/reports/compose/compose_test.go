package compose

import (
	"context"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"hearth/internal/figures"
	"hearth/internal/llm"
	"hearth/internal/llm/llmtest"
	"hearth/internal/reports/docx"
	"hearth/internal/reports/prompt"
	"hearth/internal/reports/spec"
	"hearth/internal/slides/layout"
)

// standin is the stand-in model behind a real llm.Client.
func standin(t *testing.T) (*llmtest.Server, *llm.Client) {
	t.Helper()
	s := llmtest.New()
	s.Script = llmtest.Copilot
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	return s, llm.New(ts.URL, llmtest.Key)
}

func calls(s *llmtest.Server, match string) int {
	n := 0
	for _, r := range s.Requests() {
		if len(r.Messages) > 1 && strings.Contains(r.Messages[1].Text(), match) {
			n++
		}
	}
	return n
}

func job(subject string, sections int) Job {
	return Job{Model: "standin", Brief: prompt.Brief{Subject: subject, Slides: sections}, Width: 3,
		Sources: []prompt.Source{{Number: 1, Title: "Bees.txt", Text: "Bees make honey."}},
		Cited:   []spec.Source{{Number: 1, Title: "Bees.txt", Link: "https://hearth.example/files/1"}}}
}

// fakeArt makes pictures at once and draws figures with Hearth's figures
// package.
type fakeArt struct {
	mu    sync.Mutex
	drawn int
	made  int
}

func (a *fakeArt) Picture(_ context.Context, n int, wish prompt.Wish) (spec.Image, error) {
	a.mu.Lock()
	a.made++
	a.mu.Unlock()
	return spec.Image{Ref: "made", Width: 1536, Height: 1024}, nil
}

func (a *fakeArt) Figure(_ context.Context, n int, raw []byte, _ string) (spec.Image, error) {
	d, err := figures.Draw(raw, figures.Palette{Background: "#ffffff", Text: "#1e293b"})
	if err != nil {
		return spec.Image{}, err
	}
	a.mu.Lock()
	a.drawn++
	a.mu.Unlock()
	return spec.Image{Ref: "figure", Width: int(d.Width), Height: int(d.Height)}, nil
}

// A report is outlined, then each section written by its own call and
// checked; with art offered, section 2 has its figure drawn and section 3
// its picture made; the whole is written as a .docx with both.
func TestAReportIsOutlinedThenWrittenSectionBySection(t *testing.T) {
	s, client := standin(t)
	art := &fakeArt{}
	j := job("honeybees", 4)
	j.Art, j.Offer = art, prompt.Art{Generate: 1, Figures: figures.Types}
	var saves atomic.Int32
	st, err := Run(context.Background(), client, j, State{}, func(State) error { saves.Add(1); return nil })
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != StatusDone || st.Title != "Stand-in: honeybees" || len(st.Sections) != 4 || saves.Load() < 6 {
		t.Fatalf("state %+v, %d saves", st, saves.Load())
	}
	for i, sec := range st.Sections {
		if sec.Spec == nil || sec.Failed || sec.Calls != 1 {
			t.Errorf("section %d: %+v", i+1, sec)
			for _, r := range s.Requests() {
				if len(r.Messages) > 3 && strings.Contains(r.Messages[1].Text(), "in full") {
					t.Log(r.Messages[3].Text())
				}
			}
		}
	}
	if calls(s, "Write the report's outline") != 1 || calls(s, "in full") != 4 || art.drawn != 1 || art.made != 1 {
		t.Errorf("%d outline calls, %d section calls, %d figures, %d pictures", calls(s, "Write the report's outline"), calls(s, "in full"), art.drawn, art.made)
	}
	r := st.Report(j)
	var figure, picture bool
	for _, sec := range r.Sections {
		for _, b := range sec.Blocks {
			figure = figure || b.Kind == spec.KindFigure && b.Image != nil
			picture = picture || b.Kind == spec.KindPicture && b.Image != nil
		}
	}
	if !figure || !picture {
		t.Errorf("figure placed %v, picture placed %v", figure, picture)
	}
	png := layout.Media{Mime: "image/png", Data: []byte("\x89PNG")}
	if _, err := docx.Write(r, docx.Look{}, func(string) (layout.Media, bool) { return png, true }); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(spec.Markdown(r), "## 4. Section 4 of the stand-in") {
		t.Error(spec.Markdown(r))
	}
}

// A section whose table is wider than the page is sent back alone with
// the column and the word; one whose calls fail is made plain from its
// outline line and marked.
func TestRefusedAndFailedSections(t *testing.T) {
	s, client := standin(t)
	st, err := Run(context.Background(), client, job("bees, too wide, fails", 4), State{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if sec := st.Sections[1]; sec.Calls != 2 || sec.Failed {
		t.Errorf("section 2: %+v", sec)
	}
	var fix string
	for _, r := range s.Requests() {
		if len(r.Messages) > 3 && strings.Contains(r.Messages[1].Text(), "Write section 2 in full") {
			fix = r.Messages[3].Text()
		}
	}
	if !strings.Contains(fix, "is wider than the page") {
		t.Errorf("the problem sent back: %q", fix)
	}
	if sec := st.Sections[2]; !sec.Failed || sec.Spec == nil || sec.Spec.Blocks[0].Text != "What section 3 covers." {
		t.Errorf("section 3: %+v", sec)
	}
}

// A number of sections the person named holds: an outline one short is
// topped up by one call.
func TestTheNamedNumberOfSectionsHolds(t *testing.T) {
	s, client := standin(t)
	j := job("bees, short outline", 5)
	j.Brief.Exact = true
	st, err := Run(context.Background(), client, j, State{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Sections) != 5 || calls(s, "Write the outline's missing") != 1 || st.Note != "" {
		t.Errorf("%d sections, note %q", len(st.Sections), st.Note)
	}
}

// A stopped run carries on from its state: the outline and the sections
// already written are not asked for again.
func TestAStoppedRunCarriesOn(t *testing.T) {
	s, client := standin(t)
	first, err := Run(context.Background(), client, job("bees", 3), State{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	half := first
	half.Status = StatusSections
	half.Sections = append([]Section(nil), first.Sections...)
	half.Sections[2] = Section{}
	before := len(s.Requests())
	st, err := Run(context.Background(), client, job("bees", 3), half, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(s.Requests()) - before; got != 1 || st.Sections[2].Spec == nil {
		t.Errorf("%d calls to carry on", got)
	}
}

// A figure the model answers with null, or with no object, is a problem
// sent back to it like any other.
func TestAFigureThatIsNoObjectIsRefused(t *testing.T) {
	r := &run{job: Job{Art: &fakeArt{}}}
	for _, raw := range []string{"null", " null ", `"bar"`, "[]"} {
		if _, err := r.figure(context.Background(), 1, []byte(raw), "Honey by year"); err == nil || !strings.Contains(err.Error(), "must be an object") {
			t.Errorf("figure %s: %v", raw, err)
		}
	}
	_, problems := r.judge(context.Background(), `{"heading":"Honey","blocks":[{"kind":"figure","caption":"Honey by year","figure":null}]}`, 1, prompt.Line{Figure: "bar"})
	if len(problems) == 0 {
		t.Error("a section whose figure is null passed")
	}
}

// A run stopped while its outline was being written asks for the whole
// outline again; the lines it had do not stand beside the new ones.
func TestAStoppedOutlineStartsAgain(t *testing.T) {
	_, client := standin(t)
	first, err := Run(context.Background(), client, job("bees", 3), State{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	stopped := State{Status: StatusOutline, Title: first.Title, Outline: first.Outline[:1], Sections: first.Sections[:1]}
	st, err := Run(context.Background(), client, job("bees", 3), stopped, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Outline) != len(first.Outline) || len(st.Sections) != len(first.Sections) {
		t.Errorf("%d sections after the stop, want %d", len(st.Sections), len(first.Sections))
	}
}
