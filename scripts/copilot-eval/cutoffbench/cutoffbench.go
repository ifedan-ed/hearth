// Package cutoffbench calibrates the content index's meaning cutoff for
// one embedding model (docs/copilot-v2.md, "The meaning cutoff"): the
// least similarity a part must have to the query for the meaning finder
// to return it.
//
// An embedding has no "no match": without a cutoff, a query about
// nothing in the corpus ("penguin migration", "qwzx plorf") still gets
// the nearest documents back, and the Copilot is handed them as if they
// answered. The cutoff must still keep every answer the evaluation's
// questions find, so it is chosen on the evaluation itself:
//
//   - the corpus's files and notes, cut into parts exactly as the index
//     cuts them and embedded as the index embeds them (index.Cut,
//     index.EmbedText), through the model on LiteLLM;
//   - each question's search words embedded the same way, its documents
//     ranked by their best part's cosine similarity (exactly, every part:
//     what Qdrant's search approximates);
//   - recall at 10 at every cutoff from 0 to 0.90 in steps of 0.01, by
//     category, and how many of a set of off-corpus queries (made-up
//     words, and plain questions about things the corpus never mentions)
//     still get a part back.
//
// The safe cutoff is the highest at which recall at 10 over all the
// questions, by their search words and as asked in full, equals the
// recall with no cutoff; the one chosen sits a margin (Margin) below it,
// so a question phrased a little differently is not cut either. Table
// gives the figures for docs/performance.md.
package cutoffbench

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"

	"hearth/internal/embed"
	"hearth/internal/index"
	"hearth/scripts/copilot-eval/corpus"
	"hearth/scripts/copilot-eval/score"
)

// Margin is how far below the highest safe cutoff the one chosen sits:
// one step. The safe cutoff already holds for two phrasings of every
// question; a wider margin bought little (bge-m3: the lowest answer found
// scores 0.448, while 0.39 instead of 0.43 lets 17 of the 30 off-corpus
// queries through instead of 6).
const Margin = 0.01

// OffCorpus are queries the corpus has no answer to: made-up words, and
// plain questions on subjects it never touches (it is an instrument
// maker's office and a charity clinic). None may get a part back at the
// chosen cutoff.
var OffCorpus = []string{
	// Made-up words.
	"qwzx plorf vreem", "zanthor bliskvet", "mmmm kkkk jjjj", "florbish gattle snoop",
	"xkq-77 trembulon", "asdf ghjk lkjh", "vurbo nastic plim", "glemp zoravian quist",
	"ptarnic oolubay", "fiddleworth snazzle",
	// Real words, on subjects the corpus never mentions.
	"penguin migration across the antarctic ice", "sourdough starter feeding schedule",
	"Napoleon's retreat from Moscow in 1812", "how black holes evaporate by Hawking radiation",
	"offside rule in football", "best beaches in Thailand for snorkelling",
	"knitting a cable-pattern jumper", "Jupiter's moons and their orbits",
	"medieval castle siege engines", "how to tune a violin",
	"origami crane folding steps", "the plot of Moby Dick",
	"volcanic eruptions in Iceland", "pizza dough hydration percentage",
	"chess opening Sicilian defence", "life cycle of a monarch butterfly",
	"Roman emperor Hadrian's wall", "surfing big waves in Portugal",
	"how bees make honey", "the rules of cricket",
}

// Row is recall at one cutoff.
type Row struct {
	Cutoff float64
	// Recall10 by category of the questions' search words ("all" for
	// every question with a file or note to find), and "asked" for the
	// same questions as asked in full.
	Recall10 map[string]float64
	// OffHits: how many of the OffCorpus queries get any part back.
	OffHits int
}

// Result is a model's calibration.
type Result struct {
	Model     string
	Parts     int
	Questions int
	Rows      []Row
	// Safe is the highest cutoff whose recall at 10 over all questions
	// (both phrasings) equals the uncut recall; Chosen is Safe less
	// Margin.
	Safe, Chosen float64
	// GoldLow is the lowest best-part score of a question's document
	// found in its uncut first ten (what Safe cannot pass).
	GoldLow float64
	// OffTop is the highest score any OffCorpus query reaches.
	OffTop float64
	// Off is each OffCorpus query's best part's score and document.
	Off []Off
}

// Off is an off-corpus query's nearest document.
type Off struct {
	Query string
	Top   float64
	Doc   string
}

type part struct {
	doc string
	vec []float32
}

// Run embeds the corpus and the queries through LiteLLM and scores every
// cutoff.
func Run(ctx context.Context, litellmURL, key, model string, c *corpus.Corpus) (Result, error) {
	res := Result{Model: model}
	var texts []string
	var parts []part
	docs := map[string]bool{}
	for _, d := range c.Docs {
		if (d.Kind != "file" && d.Kind != "note") || strings.HasPrefix(d.Format, "scan") {
			continue
		}
		docs[d.ID] = true
		for _, p := range index.Cut(d.Text) {
			texts = append(texts, index.EmbedText(d.Title, p.Heading, p.Body))
			parts = append(parts, part{doc: d.ID})
		}
	}
	emb := embed.New(litellmURL, key, model, 2)
	vecs, err := emb.Embed(ctx, texts)
	if err != nil {
		return res, err
	}
	for i := range parts {
		parts[i].vec = vecs[i]
	}
	res.Parts = len(parts)

	var qs []corpus.Question
	for _, q := range c.Questions {
		if q.Category != "permission" && slices.ContainsFunc(q.Gold, func(g string) bool { return docs[g] }) {
			qs = append(qs, q)
		}
	}
	res.Questions = len(qs)
	// Each question twice: its search words (what the evaluation's
	// retrieval runs send) and the question as asked (what a model may
	// send instead); the cutoff must keep both.
	queries := make([]string, 0, 2*len(qs)+len(OffCorpus))
	for _, q := range qs {
		queries = append(queries, q.Query)
	}
	for _, q := range qs {
		queries = append(queries, q.Question)
	}
	queries = append(queries, OffCorpus...)
	qvecs, err := emb.Embed(ctx, queries)
	if err != nil {
		return res, err
	}

	// Each question's documents by their best part, with the score.
	type ranked struct {
		doc   string
		score float64
	}
	rank := func(v []float32) []ranked {
		best := map[string]float64{}
		for _, p := range parts {
			s := cosine(v, p.vec)
			if b, ok := best[p.doc]; !ok || s > b {
				best[p.doc] = s
			}
		}
		out := make([]ranked, 0, len(best))
		for d, s := range best {
			out = append(out, ranked{d, s})
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].score != out[j].score {
				return out[i].score > out[j].score
			}
			return out[i].doc < out[j].doc
		})
		return out
	}
	lists := make([][]ranked, 2*len(qs))
	res.GoldLow = 1
	for i := range lists {
		q := qs[i%len(qs)]
		lists[i] = rank(qvecs[i])
		for _, r := range lists[i][:min(10, len(lists[i]))] {
			if slices.Contains(q.Gold, r.doc) {
				res.GoldLow = math.Min(res.GoldLow, r.score)
			}
		}
	}
	offTop := make([]float64, len(OffCorpus))
	for i := range OffCorpus {
		r := rank(qvecs[2*len(qs)+i])
		offTop[i] = r[0].score
		res.Off = append(res.Off, Off{Query: OffCorpus[i], Top: r[0].score, Doc: r[0].doc})
		res.OffTop = math.Max(res.OffTop, r[0].score)
	}

	for step := 0; step <= 90; step++ {
		cut := float64(step) / 100
		row := Row{Cutoff: cut, Recall10: map[string]float64{}}
		n := map[string]int{}
		for i := range lists {
			q := qs[i%len(qs)]
			// The questions as asked count under their own name.
			cats := []string{"all", q.Category}
			if i >= len(qs) {
				cats = []string{"asked"}
			}
			var ids []string
			for _, r := range lists[i] {
				if r.score < cut {
					break
				}
				ids = append(ids, r.doc)
			}
			rec, _, _ := score.Retrieval(ids, q.Gold)
			for _, cat := range cats {
				row.Recall10[cat] += rec
				n[cat]++
			}
		}
		for cat := range row.Recall10 {
			row.Recall10[cat] /= float64(n[cat])
		}
		for _, top := range offTop {
			if top >= cut {
				row.OffHits++
			}
		}
		res.Rows = append(res.Rows, row)
	}
	uncut, asked := res.Rows[0].Recall10["all"], res.Rows[0].Recall10["asked"]
	for _, r := range res.Rows {
		if r.Recall10["all"] < uncut-1e-9 || r.Recall10["asked"] < asked-1e-9 {
			break
		}
		res.Safe = r.Cutoff
	}
	res.Chosen = math.Max(0, math.Round((res.Safe-Margin)*100)/100)
	return res, nil
}

// Table is the calibration as Markdown: recall at 10 by category and the
// off-corpus queries answered, at every cutoff from 0 to a little past the
// safe one, in steps of 0.05, with the safe and chosen ones marked.
func (r Result) Table() string {
	cats := []string{"all", "name", "exact", "meaning", "multi", "long", "asked"}
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %d parts, %d questions; lowest score of a found answer %.3f, highest of an off-corpus query %.3f; safe cutoff %.2f, chosen %.2f\n\n",
		r.Model, r.Parts, r.Questions, r.GoldLow, r.OffTop, r.Safe, r.Chosen)
	b.WriteString("| Cutoff | " + strings.Join(cats, " | ") + " | off-corpus queries answered |\n|" + strings.Repeat(" --- |", len(cats)+2) + "\n")
	for _, row := range r.Rows {
		step := int(math.Round(row.Cutoff * 100))
		near := row.Cutoff >= r.Safe-0.08 && row.Cutoff <= r.Safe+0.06
		if step%5 != 0 && !near {
			continue
		}
		if row.Cutoff > r.Safe+0.15 {
			break
		}
		mark := ""
		switch row.Cutoff {
		case r.Chosen:
			mark = " (chosen)"
		case r.Safe:
			mark = " (safe)"
		}
		fmt.Fprintf(&b, "| %.2f%s", row.Cutoff, mark)
		for _, c := range cats {
			fmt.Fprintf(&b, " | %.2f", row.Recall10[c])
		}
		fmt.Fprintf(&b, " | %d of %d |\n", row.OffHits, len(OffCorpus))
	}
	off := slices.Clone(r.Off)
	sort.Slice(off, func(i, j int) bool { return off[i].Top > off[j].Top })
	b.WriteString("\nOff-corpus queries, the highest first: ")
	for i, o := range off {
		if i > 0 {
			b.WriteString("; ")
		}
		fmt.Fprintf(&b, "%q %.3f (%s)", o.Query, o.Top, o.Doc)
	}
	b.WriteString("\n")
	return b.String()
}

func cosine(a, b []float32) float64 {
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / math.Sqrt(na*nb)
}
