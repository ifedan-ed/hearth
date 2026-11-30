// Package repeats finds a point said twice in what a model writes in
// parts side by side (a presentation's slides, a report's sections), by
// code rather than another model call (docs/decisions.md,
// "Presentations: repetition held by code").
//
// Two points repeat when they share at least three words of substance
// and those are most of the shorter one's. Paraphrase in other words is
// not caught; the prompts carry that part. Each check is microseconds.
package repeats

import (
	"slices"
	"strings"
	"unicode"
)

// stopWords are words that say nothing of a point's substance.
var stopWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`a an the and or but nor of to in on at by for with from into onto as is are was were be been
		being it its this that these those there their they them then than so such not no yes can may might must will would should could
		do does did done has have had having which who whom whose what when where why how all any each every more most less least
		other some own same very just also only over under about after before between through while per via up down out off again
		further once here both few many much one two three our your his her we you he she i me my us`) {
		stopWords[w] = true
	}
}

// Words are a text's words of substance, lower-cased, with a
// plural's or a verb's final s dropped so "transactions" meets
// "transaction".
func Words(text string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if len([]rune(w)) < 3 || stopWords[w] {
			continue
		}
		if len(w) > 4 && strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss") {
			w = w[:len(w)-1]
		}
		out[w] = true
	}
	return out
}

// Same reports whether two points say the same thing: at least three
// shared words of substance, which are at least three fifths of the
// shorter point's (a point of fewer than four such words is too short to
// judge, and never counts as a repeat).
func Same(a, b map[string]bool) bool {
	small, large := a, b
	if len(small) > len(large) {
		small, large = large, small
	}
	if len(small) < 4 {
		return false
	}
	shared := 0
	for w := range small {
		if large[w] {
			shared++
		}
	}
	return shared >= 3 && shared*5 >= len(small)*3
}

// Facts is an outline line's facts (phrases separated by semicolons)
// less those an earlier line (before) already lists, so no two slide calls are told the same fact. A line whose every
// fact is an earlier line's keeps its own words (it is the outline's
// choice to have that slide; its call is told the other lines' facts are
// theirs).
func Facts(says string, before []string) string {
	var earlier []map[string]bool
	for _, l := range before {
		for _, f := range strings.Split(l, ";") {
			earlier = append(earlier, Words(f))
		}
	}
	var kept []string
	for _, f := range strings.Split(says, ";") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		words := Words(f)
		if !slices.ContainsFunc(earlier, func(e map[string]bool) bool { return sameFact(words, e) }) {
			kept = append(kept, f)
		}
	}
	if len(kept) == 0 {
		return says
	}
	return strings.Join(kept, "; ")
}

// sameFact is same for an outline's facts, which are short phrases: three
// shared words of substance, at least four fifths of the shorter fact's.
func sameFact(a, b map[string]bool) bool {
	small, large := a, b
	if len(small) > len(large) {
		small, large = large, small
	}
	if len(small) < 3 {
		return false
	}
	shared := 0
	for w := range small {
		if large[w] {
			shared++
		}
	}
	return shared >= 3 && shared*5 >= len(small)*4
}
