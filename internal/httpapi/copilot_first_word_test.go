package httpapi_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/testenv/budget"
)

// TestCopilotFirstWord logs the time to the first word (the turn's
// FirstMs, Hearth's share with the stand-in model) of a plain question
// and of a question about a file, over several turns each, and the
// tools the first request declared: a change that offers more tools on
// such turns, or slows the turn, shows here. It is measured on main and
// on a branch the same way, so the two can be set side by side; nothing
// is held to a budget here (TestTurnOverheadBudget holds the overhead).
func TestCopilotFirstWord(t *testing.T) {
	e := newCopilotEnv(t)
	al, _ := e.person("alice")
	upload(t, al, "/Budget 2027.txt", "Budget 2027\nTravel: 3,400 EUR\nEquipment: 12,750 EUR\n")
	for _, q := range []struct{ name, text string }{
		{"plain question", "Hello there, how are you?"},
		{"file question", "Find my budget file"},
	} {
		var firsts []time.Duration
		var tools []string
		for i := range 12 {
			before := len(e.llm.Requests())
			tr := al.ask(0, q.text)
			done := tr.of("done")
			if len(done) == 0 {
				t.Fatalf("%s: no answer: %s", q.name, tr.raw)
			}
			if i >= 2 { // two to warm up
				firsts = append(firsts, time.Duration(done[0].FirstMs)*time.Millisecond)
			}
			if reqs := e.llm.Requests(); len(reqs) > before {
				tools = tools[:0]
				for _, tl := range reqs[before].Tools {
					tools = append(tools, tl.Function.Name)
				}
			}
		}
		slices.Sort(tools)
		t.Logf("%s: first word median %v, p90 %v over %d turns; %d tools declared: %s", q.name, budget.Median(firsts), budget.P90(firsts), len(firsts),
			len(tools), strings.Join(tools, " "))
	}
}
