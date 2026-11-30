package run

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"

	"hearth/scripts/copilot-eval/corpus"
	"hearth/scripts/copilot-eval/score"
)

// Run is one recorded run: docs/bench/copilot-eval/results/
// <date>-arm<N>-<reranker>-<mode>.json.
type Run struct {
	Date     string `json:"date"`
	Arm      int    `json:"arm"`
	ArmName  string `json:"armName"`
	Reranker string `json:"reranker"`
	// Embed is the content index's embedding model (arms 2 to 5; "" for
	// arm 1, and "standin-embed" for the stand-in's word-hash vectors,
	// which test the wiring, not meaning).
	Embed string `json:"embed,omitempty"`
	// Mode: retrieval or answers.
	Mode string `json:"mode"`
	// Model answered (answers runs); Load is the server's load average
	// when the run started and ended.
	Model   string             `json:"model,omitempty"`
	Load    string             `json:"load"`
	Slice   int                `json:"slice,omitempty"`
	Summary map[string]Summary `json:"summary"`
	Results []Result           `json:"results"`
}

// Summary is one category's scores ("all" for every question but the
// probes; "permission" carries only leaks and time).
type Summary struct {
	Questions int     `json:"questions"`
	Recall3   float64 `json:"recall3"`
	Recall10  float64 `json:"recall10"`
	MRR       float64 `json:"mrr"`
	NDCG10    float64 `json:"ndcg10"`
	// Answers runs.
	Facts     float64 `json:"facts,omitempty"`
	CiteP     float64 `json:"citePrecision,omitempty"`
	CiteR     float64 `json:"citeRecall,omitempty"`
	Errors    int     `json:"errors,omitempty"`
	Leaks     int     `json:"leaks"`
	SecondsQ  float64 `json:"secondsPerQuestion"`
	MedianQ   float64 `json:"medianSecondsPerQuestion"`
	CallsQ    float64 `json:"modelCallsPerQuestion,omitempty"`
	TokensQ   float64 `json:"tokensPerQuestion,omitempty"`
	CostQ     float64 `json:"costUsdPerQuestion,omitempty"`
	RerankQ   float64 `json:"rerankSecondsPerQuestion,omitempty"`
	CostTotal float64 `json:"costUsdTotal,omitempty"`
}

// Summarise scores a run's results against the questions.
func Summarise(c *corpus.Corpus, results []Result, answers bool) map[string]Summary {
	byID := map[string]corpus.Question{}
	for _, q := range c.Questions {
		byID[q.ID] = q
	}
	groups := map[string][]Result{}
	for _, r := range results {
		groups[r.Category] = append(groups[r.Category], r)
		if r.Category != "permission" {
			groups["all"] = append(groups["all"], r)
		}
	}
	out := map[string]Summary{}
	for name, rs := range groups {
		s := Summary{Questions: len(rs)}
		var secs []float64
		for _, r := range rs {
			q := byID[r.ID]
			secs = append(secs, r.Seconds)
			s.SecondsQ += r.Seconds
			s.CallsQ += float64(r.ModelCalls)
			s.TokensQ += float64(r.PromptTokens + r.CompletionTokens)
			s.CostQ += r.CostUSD
			s.RerankQ += r.RerankSeconds
			if r.Error != "" {
				s.Errors++
			}
			if q.Category == "permission" {
				s.Leaks += score.Leaks(r.Ranked, q.Forbidden)
				for _, l := range q.Leaks {
					if answers && score.Has(r.Answer, l.Any) {
						s.Leaks++
					}
				}
				continue
			}
			rec, rr, nd := score.Retrieval(r.Ranked, q.Gold)
			s.Recall10, s.MRR, s.NDCG10 = s.Recall10+rec, s.MRR+rr, s.NDCG10+nd
			s.Recall3 += score.RecallAt(r.Ranked, q.Gold, 3)
			if answers {
				var fs [][]string
				for _, f := range q.Facts {
					fs = append(fs, f.Any)
				}
				s.Facts += score.FactShare(r.Answer, fs)
				p, rc := score.Citations(r.Cited, q.Gold)
				s.CiteP, s.CiteR = s.CiteP+p, s.CiteR+rc
			}
		}
		n := float64(len(rs))
		s.CostTotal = s.CostQ
		s.Recall10, s.MRR, s.NDCG10, s.Facts, s.CiteP, s.CiteR = s.Recall10/n, s.MRR/n, s.NDCG10/n, s.Facts/n, s.CiteP/n, s.CiteR/n
		s.Recall3 /= n
		s.SecondsQ, s.CallsQ, s.TokensQ, s.CostQ, s.RerankQ = s.SecondsQ/n, s.CallsQ/n, s.TokensQ/n, s.CostQ/n, s.RerankQ/n
		slices.Sort(secs)
		s.MedianQ = secs[len(secs)/2]
		out[name] = s
	}
	return out
}

// Write saves a run.
func (r *Run) Write(path string) error {
	raw, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o644)
}

// ReadRun loads a recorded run.
func ReadRun(path string) (*Run, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var r Run
	return &r, json.Unmarshal(raw, &r)
}

// Table is a run's summary as a Markdown table, a row per category.
func (r *Run) Table() string {
	var b strings.Builder
	embed := r.Embed
	if embed == "" {
		embed = "none"
	}
	fmt.Fprintf(&b, "Arm %d (%s), embeddings %s, reranker %s, %s run, %s; load %s\n\n", r.Arm, r.ArmName, embed, r.Reranker, r.Mode, r.Date, r.Load)
	answers := r.Mode == "answers"
	if answers {
		b.WriteString("| Questions | n | Recall@10 | MRR | nDCG@10 | Facts | Cite precision | Cite recall | Leaks | s/question (median) | Model calls | Tokens | Cost/question |\n")
		b.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
	} else {
		b.WriteString("| Questions | n | Recall@3 | Recall@10 | MRR | nDCG@10 | Leaks | s/question |\n| --- | --- | --- | --- | --- | --- | --- | --- |\n")
	}
	for _, cat := range append([]string{"all"}, categoryNames()...) {
		s, ok := r.Summary[cat]
		if !ok {
			continue
		}
		if answers {
			fmt.Fprintf(&b, "| %s | %d | %.2f | %.2f | %.2f | %.2f | %.2f | %.2f | %d | %.1f (%.1f) | %.1f | %.0f | $%.4f |\n", cat, s.Questions, s.Recall10, s.MRR, s.NDCG10,
				s.Facts, s.CiteP, s.CiteR, s.Leaks, s.SecondsQ, s.MedianQ, s.CallsQ, s.TokensQ, s.CostQ)
		} else {
			fmt.Fprintf(&b, "| %s | %d | %.2f | %.2f | %.2f | %.2f | %d | %.2f |\n", cat, s.Questions, s.Recall3, s.Recall10, s.MRR, s.NDCG10, s.Leaks, s.SecondsQ)
		}
	}
	return b.String()
}

func categoryNames() []string {
	var out []string
	for _, c := range corpus.Categories {
		out = append(out, c.Name)
	}
	return out
}

// Compare is the runs side by side, a row per arm and reranker, each
// against the same arm without a reranker: what the reranker adds in
// quality, and what it costs in time and money per question. The rule
// (Maintainer, 2026-11-24) is to pick by these numbers, and none if the gain
// does not justify the time.
func Compare(runs []*Run) string {
	sort.SliceStable(runs, func(i, j int) bool {
		if runs[i].Arm != runs[j].Arm {
			return runs[i].Arm < runs[j].Arm
		}
		return runs[i].Reranker < runs[j].Reranker
	})
	base := map[string]Summary{}
	for _, r := range runs {
		if r.Reranker == "none" {
			base[fmt.Sprintf("%d-%s", r.Arm, r.Mode)] = r.Summary["all"]
		}
	}
	var b strings.Builder
	b.WriteString("| Arm | Reranker | Mode | Recall@10 | nDCG@10 | Facts | Leaks | s/question | Added s/question | Rerank s/question | Cost/question | Added cost/question |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
	for _, r := range runs {
		s := r.Summary["all"]
		bs, hasBase := base[fmt.Sprintf("%d-%s", r.Arm, r.Mode)]
		added, addedCost := "", ""
		if hasBase && r.Reranker != "none" {
			added = fmt.Sprintf("%+.2f", s.SecondsQ-bs.SecondsQ)
			addedCost = fmt.Sprintf("%+.4f", s.CostQ-bs.CostQ)
		}
		leaks := r.Summary["permission"].Leaks
		fmt.Fprintf(&b, "| %d | %s | %s | %.2f | %.2f | %.2f | %d | %.2f | %s | %.2f | $%.4f | %s |\n", r.Arm, r.Reranker, r.Mode, s.Recall10, s.NDCG10, s.Facts, leaks,
			s.SecondsQ, added, s.RerankQ, s.CostQ, addedCost)
	}
	return b.String()
}
