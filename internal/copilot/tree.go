package copilot

import (
	"slices"

	"hearth/internal/db/store"
)

// A chat is a tree (migration 45): a question follows a run (the answer
// before it; none for the first question), a run answers a question.
// Editing a question and sending it again adds a second question after
// the same run (a version); regenerating adds a second run on the same
// question. Nothing is overwritten, so every answer ever given can be
// gone back to, and two models answering one question (compare) is two
// runs on one question.
//
// tree is that shape without any text, built from one small query
// (CopilotTree), so the branch shown, the versions of each question and
// the newest answer below any point are worked out here rather than by a
// query each.

// tree is a chat's runs and questions.
type tree struct {
	runs map[int64]store.CopilotTreeRow
	// prompts: each question, the run it follows (0: first) and the runs
	// answering it, oldest first.
	prompts map[int64]*prompt
	// after: the questions following each run (0: the first questions),
	// oldest first.
	after map[int64][]int64
}

type prompt struct {
	id, parent int64
	runs       []int64
}

// newTree builds the tree from a chat's runs (in id order).
func newTree(rows []store.CopilotTreeRow) *tree {
	t := &tree{runs: make(map[int64]store.CopilotTreeRow, len(rows)), prompts: map[int64]*prompt{}, after: map[int64][]int64{}}
	for _, r := range rows {
		t.runs[r.ID] = r
		p, ok := t.prompts[r.PromptID]
		if !ok {
			p = &prompt{id: r.PromptID}
			if r.ParentRun != nil {
				p.parent = *r.ParentRun
			}
			t.prompts[r.PromptID] = p
			t.after[p.parent] = append(t.after[p.parent], p.id)
		}
		p.runs = append(p.runs, r.ID)
	}
	// Rows come in run order; a question's place among its versions is
	// its own id's order.
	for k := range t.after {
		slices.Sort(t.after[k])
	}
	return t
}

// exchange is one question on a branch and the run shown for it.
type exchange struct {
	prompt, run int64
}

// branch is the turns from the first question down to run leaf, oldest
// first. An unknown leaf (0, or a run of another chat) gives the branch
// of the newest run, so a chat always opens.
func (t *tree) branch(leaf int64) []exchange {
	if _, ok := t.runs[leaf]; !ok {
		leaf = t.newest()
	}
	var out []exchange
	for run := leaf; run != 0; {
		r, ok := t.runs[run]
		if !ok {
			break
		}
		out = append(out, exchange{prompt: r.PromptID, run: run})
		run = t.prompts[r.PromptID].parent
		if len(out) > len(t.runs) { // a loop cannot be built, but never spin
			break
		}
	}
	slices.Reverse(out)
	return out
}

// newest is the chat's newest run (0: none).
func (t *tree) newest() int64 {
	var n int64
	for id := range t.runs {
		n = max(n, id)
	}
	return n
}

// below is the newest run at or under a question: where "show this
// version" lands (the version as it was last continued).
func (t *tree) belowPrompt(id int64) int64 {
	p, ok := t.prompts[id]
	if !ok {
		return 0
	}
	var best int64
	for _, r := range p.runs {
		best = max(best, t.belowRun(r))
	}
	return best
}

// belowRun is the newest run at or under a run.
func (t *tree) belowRun(id int64) int64 {
	if _, ok := t.runs[id]; !ok {
		return 0
	}
	best := id
	for _, q := range t.after[id] {
		best = max(best, t.belowPrompt(q))
	}
	return best
}

// versions are a question and the other versions of it (the questions
// after the same run), oldest first.
func (t *tree) versions(prompt int64) []int64 {
	p, ok := t.prompts[prompt]
	if !ok {
		return []int64{prompt}
	}
	return t.after[p.parent]
}

// leafAt is the run to show for "the branch through this message": the
// newest run under a question, or under the run an answer belongs to.
// runOf maps an answer's message to its run (0: a question).
func (t *tree) leafAt(message, runOf int64) int64 {
	if runOf != 0 {
		return t.belowRun(runOf)
	}
	return t.belowPrompt(message)
}
