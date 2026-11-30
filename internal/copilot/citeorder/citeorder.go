// Package citeorder numbers an answer's citations in the order a reader
// meets them, as Perplexity and ChatGPT do: the first source cited is
// [1], the next new one [2], and so on, and marks side by side read
// upwards ("[1] [2]", never "[2] [1]").
//
// Why it is a view and not what is stored: a chat numbers its sources
// once (internal/copilot, citations.go) as the tools find them, and the
// model writes those numbers. They must keep meaning the same source
// for the rest of the chat, because the model reads its earlier answers
// and the tool results again on every turn. So the answer is stored as
// the model wrote it, and every place a person reads it renumbers it the
// same way: the web's chat (web/src/screens/copilot/citeorder.ts, the
// same rules in TypeScript) and the documents made from an answer (Save
// as, save_answer, write_document: tools/documents, Compose). Both are
// tested on one set of cases, web/src/screens/copilot/citeorder.cases.json (kept
// there because the web build sees only web/), so they cannot drift.
//
// What counts as a citation mark is what the web's Markdown draws as one
// (web/src/ui/markdown/lex.ts): "[3]" outside code, not a link "[3](..)"
// and not a reference "[3]" whose definition "[3]: ..." the text holds.
// "[1, 4]" is renumbered too, as text, so it never disagrees with the
// chips beside it.
package citeorder

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// mark is one citation mark found in the text: where it is and the
// numbers it holds, as written.
type mark struct {
	start, end int
	nums       []int
}

// markRe is a mark's text: [3] or [1, 4] (at most three digits each, as
// the web's lexer reads them).
var markRe = regexp.MustCompile(`\[(\d{1,3}(?:[ \t]*,[ \t]*\d{1,3})*)\]`)

// defRe is a reference definition's start: "[3]: https://...".
var defRe = regexp.MustCompile(`(?m)^ {0,3}\[(\d{1,3})\]:`)

// fenceRe is a fenced code block's opening or closing line.
var fenceRe = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})")

// Renumber gives text with its citations numbered in reading order, and
// order: the number as written of each source shown, so order[0] is
// the source now shown as [1]. Only numbers known says are sources are
// renumbered; any other bracketed number is left as it is and takes no
// place in the order.
func Renumber(text string, known func(int) bool) (string, []int) {
	marks := find(text, known)
	if len(marks) == 0 {
		return text, nil
	}
	shown := map[int]int{}
	var order []int
	for _, m := range marks {
		for _, n := range m.nums {
			if _, ok := shown[n]; !ok && known(n) {
				order = append(order, n)
				shown[n] = len(order)
			}
		}
	}
	// Each mark's new numbers, upwards and once each.
	label := make([][]int, len(marks))
	for i, m := range marks {
		var out []int
		for _, n := range m.nums {
			if s, ok := shown[n]; ok {
				n = s
			}
			if !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
		slices.Sort(out)
		label[i] = out
	}
	// Marks side by side (only spaces or tabs between) are one run, put
	// in order by their first number; the spaces between stay where they
	// were.
	var b strings.Builder
	at := 0
	for i := 0; i < len(marks); {
		j := i + 1
		for j < len(marks) && strings.Trim(text[marks[j-1].end:marks[j].start], " \t") == "" {
			j++
		}
		run := slices.Clone(label[i:j])
		slices.SortStableFunc(run, func(a, b []int) int { return a[0] - b[0] })
		for k := i; k < j; k++ {
			b.WriteString(text[at:marks[k].start])
			b.WriteString(write(run[k-i]))
			at = marks[k].end
		}
		i = j
	}
	b.WriteString(text[at:])
	return b.String(), order
}

// write is a mark's text for its numbers.
func write(nums []int) string {
	parts := make([]string, len(nums))
	for i, n := range nums {
		parts[i] = strconv.Itoa(n)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// find lists the citation marks of text, in order: those outside code,
// not a link and not a defined reference, with at least one known number.
func find(text string, known func(int) bool) []mark {
	defined := map[int]bool{}
	for _, m := range defRe.FindAllStringSubmatch(text, -1) {
		n, _ := strconv.Atoi(m[1])
		defined[n] = true
	}
	var out []mark
	for _, span := range prose(text) {
		for _, loc := range markRe.FindAllStringSubmatchIndex(text[span[0]:span[1]], -1) {
			s, e := span[0]+loc[0], span[0]+loc[1]
			// A link "[3](...)"; a definition "[3]: ..." (only where a line
			// starts: "page 2 [1]: ..." in a sentence is a citation); escaped.
			if e < len(text) && (text[e] == '(' || text[e] == ':' && lineStart(text, s)) || s > 0 && text[s-1] == '\\' {
				continue
			}
			var nums []int
			cites := false
			for _, f := range strings.Split(text[span[0]+loc[2]:span[0]+loc[3]], ",") {
				n, _ := strconv.Atoi(strings.TrimSpace(f))
				nums = append(nums, n)
				cites = cites || known(n)
			}
			if !cites || len(nums) == 1 && defined[nums[0]] {
				continue
			}
			out = append(out, mark{start: s, end: e, nums: nums})
		}
	}
	return out
}

// prose is the text's stretches outside code: fenced blocks (to their
// closing fence, or the end) and inline code spans are left out, since
// "a[1]" in code is code.
func prose(text string) [][2]int {
	var out [][2]int
	from := 0 // where the current stretch of prose began
	fence := ""
	pos := 0
	for pos <= len(text) {
		end := strings.IndexByte(text[pos:], '\n')
		if end < 0 {
			end = len(text)
		} else {
			end += pos
		}
		line := text[pos:end]
		if m := fenceRe.FindStringSubmatch(line); m != nil {
			switch {
			case fence == "":
				out = append(out, inline(text, from, pos)...)
				fence = m[1]
			case m[1][0] == fence[0] && len(m[1]) >= len(fence) && strings.TrimSpace(line[len(m[0]):]) == "":
				fence = ""
				from = end
			}
		}
		pos = end + 1
	}
	if fence == "" {
		out = append(out, inline(text, from, len(text))...)
	}
	return out
}

// inline splits text[from:to] around its inline code spans: a run of
// backticks to the next run of the same length.
func inline(text string, from, to int) [][2]int {
	var out [][2]int
	start := from
	for i := from; i < to; {
		if text[i] != '`' {
			i++
			continue
		}
		n := run(text, i, to)
		closeAt := -1
		for j := i + n; j < to; {
			if text[j] != '`' {
				j++
				continue
			}
			m := run(text, j, to)
			if m == n {
				closeAt = j + m
				break
			}
			j += m
		}
		if closeAt < 0 {
			i += n
			continue
		}
		out = append(out, [2]int{start, i})
		start, i = closeAt, closeAt
	}
	return append(out, [2]int{start, to})
}

// run is how many backticks start at i.
func run(text string, i, to int) int {
	n := 0
	for i+n < to && text[i+n] == '`' {
		n++
	}
	return n
}

// lineStart says whether position s begins a line, after at most three
// spaces: where Markdown reads "[3]: ..." as a reference's definition.
func lineStart(text string, s int) bool {
	ls := strings.LastIndexByte(text[:s], '\n') + 1
	return len(text[ls:s]) <= 3 && strings.Trim(text[ls:s], " ") == ""
}
