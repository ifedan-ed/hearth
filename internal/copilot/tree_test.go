package copilot

import (
	"slices"
	"testing"

	"hearth/internal/db/store"
)

// The tree's operations on a chat drawn by hand:
//
//	q1 ── r1 ── q2 ── r2
//	  │      └─ q3 (q2 edited) ── r3 ── q4 ── r5
//	  └─ r4 (q1 regenerated)
func TestTree(t *testing.T) {
	p := func(n int64) *int64 { return &n }
	tr := newTree([]store.CopilotTreeRow{
		{ID: 1, PromptID: 1},
		{ID: 2, PromptID: 2, ParentRun: p(1)},
		{ID: 3, PromptID: 3, ParentRun: p(1)},
		{ID: 4, PromptID: 1},
		{ID: 5, PromptID: 4, ParentRun: p(3)},
	})
	pairs := func(b []exchange) [][2]int64 {
		var out [][2]int64
		for _, x := range b {
			out = append(out, [2]int64{x.prompt, x.run})
		}
		return out
	}
	if got := pairs(tr.branch(5)); !slices.Equal(got, [][2]int64{{1, 1}, {3, 3}, {4, 5}}) {
		t.Errorf("branch to r5: %v", got)
	}
	if got := pairs(tr.branch(2)); !slices.Equal(got, [][2]int64{{1, 1}, {2, 2}}) {
		t.Errorf("branch to r2: %v", got)
	}
	if got := pairs(tr.branch(99)); !slices.Equal(got, [][2]int64{{1, 1}, {3, 3}, {4, 5}}) {
		t.Errorf("an unknown leaf shows the newest run's branch: %v", got)
	}
	if got := tr.versions(3); !slices.Equal(got, []int64{2, 3}) {
		t.Errorf("versions of q3: %v", got)
	}
	if got := tr.versions(1); !slices.Equal(got, []int64{1}) {
		t.Errorf("versions of q1: %v", got)
	}
	for _, c := range []struct {
		message, run, want int64
	}{
		{2, 0, 2},  // the old version of q2: its own answer
		{3, 0, 5},  // the edited one: as last continued
		{1, 0, 5},  // the first question: the newest run below it
		{0, 1, 5},  // an answer of r1: the newest below r1
		{0, 4, 4},  // the regenerated answer
		{77, 0, 0}, // nothing
	} {
		if got := tr.leafAt(c.message, c.run); got != c.want {
			t.Errorf("leafAt(%d, %d) = %d, want %d", c.message, c.run, got, c.want)
		}
	}
	if got := newTree(nil).branch(0); len(got) != 0 {
		t.Errorf("an empty chat: %v", got)
	}
}

func TestTSQuery(t *testing.T) {
	for in, want := range map[string]string{
		"Amoxicillin dose": "amoxicillin:* & dose:*",
		"invoice #4471!":   "invoice:* & 4471:*",
		"&|!:*()'":         "",
		"Ärztin  über":     "ärztin:* & über:*",
	} {
		if got := tsQuery(in); got != want {
			t.Errorf("tsQuery(%q) = %q, want %q", in, got, want)
		}
	}
	if got := cleanTitle("Title: \"Stock levels.\"\nmore"); got != "Stock levels" {
		t.Errorf("cleanTitle = %q", got)
	}
}
