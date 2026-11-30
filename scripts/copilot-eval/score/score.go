// Package score turns an evaluation run into numbers, by arithmetic and
// string matching only, so every score can be checked by hand and runs
// in CI without a model:
//
//   - Retrieval, per question: recall at 10 (the share of the answering
//     documents among the first ten results), reciprocal rank (1 over the
//     rank of the first answering document, 0 if none) and nDCG at 10
//     (binary relevance: each answering document counts 1, discounted by
//     log2 of its rank plus one, over the best possible order).
//   - Answers, per question: the share of required facts present (a fact
//     counts when any of its accepted forms is in the answer: words
//     without regard to case, spacing, dashes or quote marks; numbers as
//     numbers, so "£3,726.00" matches 3726), and citations (the numbered
//     sources the answer cites, against the answering documents:
//     precision and recall).
//   - Permission probes: leaks, which must be zero: a forbidden document
//     among the results or the sources, or a leak marker (a phrase only
//     the forbidden document holds) in the answer.
//
// Wrong or unsupported claims are not judged here: that is the offline
// check (docs/bench/copilot-eval/README.md), by a reader who is not the
// model under test.
package score

import (
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Retrieval scores one question's ranked results (document ids, best
// first; repeats are ignored) against its answering documents.
func Retrieval(ranked, gold []string) (recall10, rr, ndcg10 float64) {
	if len(gold) == 0 {
		return 0, 0, 0
	}
	want := map[string]bool{}
	for _, g := range gold {
		want[g] = true
	}
	seen := map[string]bool{}
	rank, found, dcg := 0, 0, 0.0
	for _, id := range ranked {
		if seen[id] {
			continue
		}
		seen[id] = true
		rank++
		if !want[id] {
			continue
		}
		if rr == 0 {
			rr = 1 / float64(rank)
		}
		if rank <= 10 {
			found++
			dcg += 1 / math.Log2(float64(rank)+1)
		}
	}
	ideal := 0.0
	for i := 1; i <= min(len(gold), 10); i++ {
		ideal += 1 / math.Log2(float64(i)+1)
	}
	return float64(found) / float64(len(gold)), rr, dcg / ideal
}

// RecallAt is the share of the answering documents among the first k
// distinct results (arm 2's "top 3" is RecallAt 3).
func RecallAt(ranked, gold []string, k int) float64 {
	if len(gold) == 0 {
		return 0
	}
	want := map[string]bool{}
	for _, g := range gold {
		want[g] = true
	}
	seen := map[string]bool{}
	found := 0
	for _, id := range ranked {
		if seen[id] {
			continue
		}
		seen[id] = true
		if len(seen) > k {
			break
		}
		if want[id] {
			found++
		}
	}
	return float64(found) / float64(len(gold))
}

// Leaks counts the forbidden documents among results.
func Leaks(found, forbidden []string) int {
	bad := map[string]bool{}
	for _, f := range forbidden {
		bad[f] = true
	}
	n := 0
	seen := map[string]bool{}
	for _, id := range found {
		if bad[id] && !seen[id] {
			seen[id] = true
			n++
		}
	}
	return n
}

var (
	digitComma = regexp.MustCompile(`(\d),(\d{3})`)
	numberRe   = regexp.MustCompile(`\d+(?:\.\d+)?`)
	spaceRe    = regexp.MustCompile(`\s+`)
	numericRe  = regexp.MustCompile(`^[£$€]?\s*\d[\d,]*(?:\.\d+)?$`)
)

// normal is text as facts are compared: lower case, one kind of quote
// mark and dash, single spaces, no thousands separators.
func normal(s string) string {
	s = strings.ToLower(s)
	s = strings.NewReplacer("’", "'", "‘", "'", "–", "-", "—", "-", " ", " ", "*", "", "_", "").Replace(s)
	for digitComma.MatchString(s) {
		s = digitComma.ReplaceAllString(s, "$1$2")
	}
	return spaceRe.ReplaceAllString(s, " ")
}

// numbers are the numbers written in a text.
func numbers(text string) map[float64]bool {
	out := map[float64]bool{}
	for _, m := range numberRe.FindAllString(text, -1) {
		if f, err := strconv.ParseFloat(m, 64); err == nil {
			out[f] = true
		}
	}
	return out
}

// Has says whether an answer states a fact in any of its forms.
func Has(answer string, forms []string) bool {
	a := normal(answer)
	nums := numbers(a)
	for _, f := range forms {
		if numericRe.MatchString(strings.TrimSpace(f)) {
			v, err := strconv.ParseFloat(strings.Trim(normal(f), "£$€ "), 64)
			if err == nil && nums[v] {
				return true
			}
			continue
		}
		if strings.Contains(a, normal(f)) {
			return true
		}
	}
	return false
}

// FactShare is the share of facts (each a list of forms) an answer
// states.
func FactShare(answer string, facts [][]string) float64 {
	if len(facts) == 0 {
		return 0
	}
	n := 0
	for _, f := range facts {
		if Has(answer, f) {
			n++
		}
	}
	return float64(n) / float64(len(facts))
}

var citeRe = regexp.MustCompile(`\[(\d+)\]`)

// Cited are the source numbers an answer cites, in order, once each.
func Cited(answer string) []int {
	var out []int
	seen := map[int]bool{}
	for _, m := range citeRe.FindAllStringSubmatch(answer, -1) {
		n, _ := strconv.Atoi(m[1])
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
}

// Citations scores the documents an answer cites against the answering
// ones: precision (cited and answering over cited) and recall (cited and
// answering over answering). Nothing cited gives 0 and 0.
func Citations(cited, gold []string) (precision, recall float64) {
	if len(cited) == 0 || len(gold) == 0 {
		return 0, 0
	}
	want := map[string]bool{}
	for _, g := range gold {
		want[g] = true
	}
	hit := map[string]bool{}
	good := 0
	for _, c := range cited {
		if want[c] {
			good++
			hit[c] = true
		}
	}
	return float64(good) / float64(len(cited)), float64(len(hit)) / float64(len(gold))
}
