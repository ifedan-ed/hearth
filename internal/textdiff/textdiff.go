// Package textdiff writes the difference between two texts as a person
// reads it: the lines removed and added, with a little of the text
// around them, in the unified format ("@@ -3,4 +3,5 @@", then lines
// starting with " ", "-" or "+"). The Copilot shows it on the card
// where the person confirms an edit of a file (internal/copilot/tools/
// files), so what will change is visible line by line before anything
// is written.
//
// Why its own small package: Go's standard diff is internal to the
// toolchain, and the edits shown here are a few places in one file, so
// a plain longest-common-subsequence over the lines that differ (after
// the common start and end are set aside) is exact and fast; only a
// rewrite of most of a very long file, where a line-by-line pairing
// would cost too much, is shown as the old block removed and the new one
// added, which is still true, just coarser.
//
// Diff is the same pairing over any items, not only lines: a version
// compared with the current file (internal/versiondiff) pairs a
// document's paragraphs with it, then the words of a changed paragraph.
package textdiff

import (
	"fmt"
	"strings"
)

// maxCells bounds the pairing table (lines removed times lines added):
// 4 million cells is about 16 MB and a few milliseconds.
const maxCells = 4_000_000

// Op is one item of the difference: Kind ' ' (in both), '-' (only in
// the first) or '+' (only in the second).
type Op struct {
	Kind byte
	Text string
}

// Unified is the difference from a to b with context lines around each
// change ("" when they are equal).
func Unified(a, b string, context int) string {
	if a == b {
		return ""
	}
	return format(Diff(lines(a), lines(b)), context)
}

// Counts are the lines removed and added from a to b.
func Counts(a, b string) (removed, added int) {
	for _, o := range Diff(lines(a), lines(b)) {
		switch o.Kind {
		case '-':
			removed++
		case '+':
			added++
		}
	}
	return removed, added
}

// lines splits a text into lines without their ends; a final newline
// does not make an empty last line.
func lines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

// Diff pairs the items of x and y in order: the common start and end as
// they are, the middle by its longest common subsequence (or, past
// maxCells pairs, removed whole and added whole). Removals come before
// the additions they sit beside.
func Diff(x, y []string) []Op {
	pre := 0
	for pre < len(x) && pre < len(y) && x[pre] == y[pre] {
		pre++
	}
	suf := 0
	for suf < len(x)-pre && suf < len(y)-pre && x[len(x)-1-suf] == y[len(y)-1-suf] {
		suf++
	}
	var out []Op
	for _, l := range x[:pre] {
		out = append(out, Op{' ', l})
	}
	out = append(out, middle(x[pre:len(x)-suf], y[pre:len(y)-suf])...)
	for _, l := range x[len(x)-suf:] {
		out = append(out, Op{' ', l})
	}
	return out
}

// middle is the part that differs: paired by the longest common
// subsequence when small enough, else removed whole and added whole.
func middle(x, y []string) []Op {
	var out []Op
	if len(x)*len(y) > maxCells {
		for _, l := range x {
			out = append(out, Op{'-', l})
		}
		for _, l := range y {
			out = append(out, Op{'+', l})
		}
		return out
	}
	// lcs[i][j]: the longest common subsequence of x[i:] and y[j:], in
	// one flat slice.
	w := len(y) + 1
	lcs := make([]int32, (len(x)+1)*w)
	for i := len(x) - 1; i >= 0; i-- {
		for j := len(y) - 1; j >= 0; j-- {
			if x[i] == y[j] {
				lcs[i*w+j] = lcs[(i+1)*w+j+1] + 1
			} else {
				lcs[i*w+j] = max(lcs[(i+1)*w+j], lcs[i*w+j+1])
			}
		}
	}
	i, j := 0, 0
	for i < len(x) && j < len(y) {
		switch {
		case x[i] == y[j]:
			out = append(out, Op{' ', x[i]})
			i++
			j++
		case lcs[(i+1)*w+j] >= lcs[i*w+j+1]:
			out = append(out, Op{'-', x[i]})
			i++
		default:
			out = append(out, Op{'+', y[j]})
			j++
		}
	}
	for ; i < len(x); i++ {
		out = append(out, Op{'-', x[i]})
	}
	for ; j < len(y); j++ {
		out = append(out, Op{'+', y[j]})
	}
	return out
}

// format writes the changes in hunks, each with up to context unchanged
// lines before and after; hunks closer than twice that are joined.
func format(all []Op, context int) string {
	var b strings.Builder
	n := len(all)
	// Line numbers in a and b at each op.
	ai, bi := make([]int, n+1), make([]int, n+1)
	for k, o := range all {
		ai[k+1], bi[k+1] = ai[k], bi[k]
		if o.Kind != '+' {
			ai[k+1]++
		}
		if o.Kind != '-' {
			bi[k+1]++
		}
	}
	for k := 0; k < n; {
		if all[k].Kind == ' ' {
			k++
			continue
		}
		start := max(k-context, 0)
		end := k
		for end < n {
			if all[end].Kind != ' ' {
				end++
				continue
			}
			// A run of unchanged lines: does another change follow
			// within twice the context?
			run := end
			for run < n && all[run].Kind == ' ' {
				run++
			}
			if run < n && run-end <= 2*context {
				end = run
				continue
			}
			end = min(end+context, n)
			break
		}
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", ai[start]+1, ai[end]-ai[start], bi[start]+1, bi[end]-bi[start])
		for _, o := range all[start:end] {
			b.WriteByte(o.Kind)
			b.WriteString(o.Text)
			b.WriteByte('\n')
		}
		k = end
	}
	return b.String()
}
