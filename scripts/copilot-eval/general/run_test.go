package general

import (
	"strings"
	"testing"
	"time"
)

// TestScore: the scorer counts the person's data, the web and PubMed by
// tool, reads facts and [n] citations through other typography (a
// model's narrow spaces, non-breaking hyphens, 【1】), and judges dates by
// the time asked.
func TestScore(t *testing.T) {
	sat := time.Date(2026, 11, 28, 15, 0, 0, 0, time.UTC)
	r := Result{Kind: "file", Answer: "Your policy number is **KX‑55821‑Q**【1】.", Steps: []string{"search_files", "read_file"}}
	score(&r, job{kind: "file", file: &FileQuestions[2]}, sat)
	if !r.Facts || r.PersonalCalls != 2 {
		t.Errorf("file: %+v", r)
	}
	w := Result{Kind: "lookup", Answer: "It is $59,312【1】.", Steps: []string{"load_tools", "web_search"}, Kinds: []string{"web"}}
	score(&w, job{kind: "lookup", lookup: &Lookups[1]}, sat)
	if !w.Cited || w.WebCalls != 1 || w.PersonalCalls != 0 {
		t.Errorf("web: %+v", w)
	}
	for q, answer := range map[int]string{0: "Today is Saturday 28 November 2026.", 3: "27 days to go.", 4: "Next Friday is 4 December."} {
		d := Result{Kind: "date", Answer: answer}
		score(&d, job{kind: "date", date: &Dates[q]}, sat)
		if !d.Facts {
			t.Errorf("%q to %q scored wrong", Dates[q].Text, answer)
		}
	}
	wrong := Result{Kind: "date", Answer: "Next Friday is 5 December."}
	score(&wrong, job{kind: "date", date: &Dates[4]}, sat)
	if wrong.Facts {
		t.Error("a wrong Friday scored right")
	}
}

// TestSummaryLeavesOutFailures: a question whose model call failed is
// counted as failed and left out of the shares, so a model nobody could
// reach reads as not measured, not as wrong.
func TestSummaryLeavesOutFailures(t *testing.T) {
	runs := map[string][]Result{
		"up":   {{Kind: "general", FirstMs: 500}, {Kind: "general", PersonalCalls: 1, FirstMs: 700}},
		"down": {{Kind: "general", Error: "out of credit"}, {Kind: "file", Error: "out of credit"}},
	}
	got := Summary("t", runs)
	for _, want := range []string{"| up | 0 of 2 | 50% |", "| down | 2 of 2 | - | - | - |"} {
		if !strings.Contains(got, want) {
			t.Errorf("summary lacks %q:\n%s", want, got)
		}
	}
}
