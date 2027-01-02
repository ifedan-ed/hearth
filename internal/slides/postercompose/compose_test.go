package postercompose

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/llm"
	"hearth/internal/llm/llmtest"
	"hearth/internal/slides/poster"
)

func standin(t *testing.T) (*llmtest.Server, *llm.Client) {
	t.Helper()
	s := llmtest.New()
	s.Script = llmtest.Copilot
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	return s, llm.New(ts.URL, llmtest.Key)
}

func job(subject string, n int) Job {
	return Job{Model: "standin", Subject: subject, Sections: n, Style: "organisation", Orientation: "landscape", Accent: "0082C9", Width: 4,
		Sources: []Source{{Number: 1, Title: "Bees.txt", Text: "Bees make honey."}}}
}

// An infographic is outlined (its head and a line per section), each
// section written by its own call and checked, then laid out whole and
// drawn; its sources line is the material's titles.
func TestAnInfographicIsOutlinedThenWritten(t *testing.T) {
	s, client := standin(t)
	var saves atomic.Int32
	st, err := Run(context.Background(), client, job("honeybees", 4), State{}, func(State) error { saves.Add(1); return nil })
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != StatusDone || st.Poster == nil || len(st.Poster.Sections) != 4 || len(st.Poster.Numbers) != 2 || st.Poster.Sources != "Bees.txt" || saves.Load() < 6 {
		t.Fatalf("state %+v", st)
	}
	if st.FirstLineMS == 0 || st.FirstSectionMS < st.FirstLineMS || st.DoneMS < st.FirstSectionMS {
		t.Errorf("times %+v", st)
	}
	calls := 0
	for _, r := range s.Requests() {
		if strings.Contains(r.Messages[1].Text(), "Answer with one JSON object") {
			calls++
		}
	}
	if calls != 4 {
		t.Errorf("%d section calls", calls)
	}
	d, err := poster.DrawIn(*st.Poster, "organisation", "landscape", "0082C9")
	if err != nil || !strings.Contains(d.SVG, "<title>Stand-in: honeybees</title>") {
		t.Fatalf("drawn: %v", err)
	}
}

// A poster still too full for its page after its sections were sent back
// loses points until it fits, each counted.
func TestAFullPosterIsTrimmedToFit(t *testing.T) {
	_, client := standin(t)
	st, err := Run(context.Background(), client, job("honeybees", 4), State{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := *st.Poster
	long := strings.TrimSpace(strings.Repeat("honeybees forage across the meadow ", 4))
	p.Sections = append([]poster.Section(nil), p.Sections...)
	for i := range p.Sections {
		p.Sections[i].Points = []string{long, long, long, long, long}
	}
	_, refused := poster.DrawIn(p, "organisation", "square", "")
	var first *poster.Refusal
	if !errors.As(refused, &first) {
		t.Fatalf("the full poster was not refused: %v", refused)
	}
	j := job("honeybees", 4)
	j.Orientation = "square"
	r := &run{job: j, start: time.Now(), state: st}
	if err := r.cut(p, first); err != nil {
		t.Fatal(err)
	}
	got := r.snapshot()
	if got.Trimmed == 0 || got.Poster == nil {
		t.Fatalf("trimmed %d", got.Trimmed)
	}
	if _, err := poster.DrawIn(*got.Poster, "organisation", "square", ""); err != nil {
		t.Errorf("the trimmed poster does not fit: %v", err)
	}
}

// A run stopped while its outline was still coming asks for it again:
// what had come of it is not kept beside the new one.
func TestARunStoppedInItsOutlineStartsItAgain(t *testing.T) {
	_, client := standin(t)
	whole, err := Run(context.Background(), client, job("honeybees", 4), State{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	stopped := State{Status: StatusOutline, Head: Head{Title: "Half"}, Outline: whole.Outline[:2], Sections: []*poster.Section{whole.Sections[0], nil}}
	st, err := Run(context.Background(), client, job("honeybees", 4), stopped, nil)
	if err != nil {
		t.Fatal(err)
	}
	if st.Head.Title != whole.Head.Title || len(st.Outline) != 4 || len(st.Poster.Sections) != 4 {
		t.Fatalf("%q, %d lines, %d sections", st.Head.Title, len(st.Outline), len(st.Poster.Sections))
	}
}

// A key number too wide for its tile goes alone; no section loses a point
// for it.
func TestAWideKeyNumberGoesAlone(t *testing.T) {
	_, client := standin(t)
	st, err := Run(context.Background(), client, job("honeybees", 4), State{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := *st.Poster
	p.Numbers = []poster.KeyNumber{{Value: "72%", Label: "of hives"}, {Value: "11.2 per 100,000", Label: "stings"}, {Value: "3x", Label: "faster"}, {Value: "5", Label: "eyes"}}
	_, refused := poster.DrawIn(p, "organisation", "portrait", "")
	var first *poster.Refusal
	if !errors.As(refused, &first) || !strings.HasPrefix(first.Problems[0], "key_numbers[1]") {
		t.Fatalf("the wide number was not refused: %v", refused)
	}
	j := job("honeybees", 4)
	j.Orientation = "portrait"
	r := &run{job: j, start: time.Now(), state: st}
	r.state.Poster = nil
	if err := r.cut(p, first); err != nil {
		t.Fatal(err)
	}
	got := r.snapshot()
	if got.Trimmed != 1 || len(got.Poster.Numbers) != 3 || got.Poster.Numbers[1].Value != "3x" {
		t.Fatalf("trimmed %d, numbers %+v", got.Trimmed, got.Poster.Numbers)
	}
	for i, s := range got.Poster.Sections {
		if len(s.Points) != len(st.Poster.Sections[i].Points) {
			t.Errorf("section %d has %d points of %d", i+1, len(s.Points), len(st.Poster.Sections[i].Points))
		}
	}
}

// Markup in the head's texts is taken out, and a key number without a
// label left out: neither fails the infographic once it is written.
func TestTheHeadsMarkupIsTakenOut(t *testing.T) {
	_, client := standin(t)
	whole, err := Run(context.Background(), client, job("honeybees", 4), State{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	marked := whole
	marked.Status, marked.Poster = StatusSections, nil
	marked.Head = Head{Title: "**Bees** and [honey](https://example.org)", Subtitle: "A </b> line", Takeaway: "Keep **hives** dry",
		Numbers: []poster.KeyNumber{{Value: "3x", Label: " "}, {Value: "**72%**", Label: "of [hives](x)"}}}
	st, err := Run(context.Background(), client, job("honeybees", 4), marked, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := st.Poster
	if p.Title != "Bees and honey" || p.Takeaway != "Keep hives dry" || len(p.Numbers) != 1 || p.Numbers[0] != (poster.KeyNumber{Value: "72%", Label: "of hives"}) {
		t.Fatalf("poster %+v", p)
	}
}

// A line that cannot be set, here the sources with one endless name, goes
// alone.
func TestALineTooWideGoesAlone(t *testing.T) {
	_, client := standin(t)
	st, err := Run(context.Background(), client, job("honeybees", 4), State{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := *st.Poster
	p.Sources = "Sources: " + strings.Repeat("unbroken", 60)
	j := job("honeybees", 4)
	_, refused := poster.DrawIn(p, j.Style, j.Orientation, j.Accent)
	var first *poster.Refusal
	if !errors.As(refused, &first) {
		t.Fatalf("not refused: %v", refused)
	}
	r := &run{job: j, start: time.Now(), state: st}
	r.state.Poster = nil
	if err := r.cut(p, first); err != nil {
		t.Fatal(err)
	}
	got := r.snapshot()
	if got.Trimmed != 1 || got.Poster.Sources != "" || len(got.Poster.Numbers) != len(p.Numbers) {
		t.Errorf("trimmed %d, sources %q, numbers %+v", got.Trimmed, got.Poster.Sources, got.Poster.Numbers)
	}
}
