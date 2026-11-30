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
package textdiff

import (
	"fmt"
	"strings"
)

// maxCells bounds the pairing table (lines removed times lines added):
// 4 million cells is about 16 MB and a few milliseconds.
const maxCells = 4_000_000

// op is one line of the difference.
type op struct {
	kind byte // ' ', '-' or '+'
	text string
}

// Unified is the difference from a to b with context lines around each
// change ("" when they are equal).
func Unified(a, b string, context int) string {
	if a == b {
		return ""
	}
	x, y := lines(a), lines(b)
	return format(ops(x, y), context)
}

// Counts are the lines removed and added from a to b.
func Counts(a, b string) (removed, added int) {
	for _, o := range ops(lines(a), lines(b)) {
		switch o.kind {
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

// ops pairs the lines of x and y: the common start and end as they are,
// the middle by its longest common subsequence.
func ops(x, y []string) []op {
	pre := 0
	for pre < len(x) && pre < len(y) && x[pre] == y[pre] {
		pre++
	}
	suf := 0
	for suf < len(x)-pre && suf < len(y)-pre && x[len(x)-1-suf] == y[len(y)-1-suf] {
		suf++
	}
	var out []op
	for _, l := range x[:pre] {
		out = append(out, op{' ', l})
	}
	out = append(out, middle(x[pre:len(x)-suf], y[pre:len(y)-suf])...)
	for _, l := range x[len(x)-suf:] {
		out = append(out, op{' ', l})
	}
	return out
}

// middle is the part that differs: paired by the longest common
// subsequence when small enough, else removed whole and added whole.
func middle(x, y []string) []op {
	var out []op
	if len(x)*len(y) > maxCells {
		for _, l := range x {
			out = append(out, op{'-', l})
		}
		for _, l := range y {
			out = append(out, op{'+', l})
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
			out = append(out, op{' ', x[i]})
			i++
			j++
		case lcs[(i+1)*w+j] >= lcs[i*w+j+1]:
			out = append(out, op{'-', x[i]})
			i++
		default:
			out = append(out, op{'+', y[j]})
			j++
		}
	}
	for ; i < len(x); i++ {
		out = append(out, op{'-', x[i]})
	}
	for ; j < len(y); j++ {
		out = append(out, op{'+', y[j]})
	}
	return out
}

// format writes the changes in hunks, each with up to context unchanged
// lines before and after; hunks closer than twice that are joined.
func format(all []op, context int) string {
	var b strings.Builder
	n := len(all)
	// Line numbers in a and b at each op.
	ai, bi := make([]int, n+1), make([]int, n+1)
	for k, o := range all {
		ai[k+1], bi[k+1] = ai[k], bi[k]
		if o.kind != '+' {
			ai[k+1]++
		}
		if o.kind != '-' {
			bi[k+1]++
		}
	}
	for k := 0; k < n; {
		if all[k].kind == ' ' {
			k++
			continue
		}
		start := max(k-context, 0)
		end := k
		for end < n {
			if all[end].kind != ' ' {
				end++
				continue
			}
			// A run of unchanged lines: does another change follow
			// within twice the context?
			run := end
			for run < n && all[run].kind == ' ' {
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
			b.WriteByte(o.kind)
			b.WriteString(o.text)
			b.WriteByte('\n')
		}
		k = end
	}
	return b.String()
}
