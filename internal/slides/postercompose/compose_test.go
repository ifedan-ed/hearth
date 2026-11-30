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
