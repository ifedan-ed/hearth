// Command slides-quality is the blind quality check of presentations
// (docs/plans/copilot-decks.md, section 5, step P2): ten public topics,
// each made three ways with the same model and material, and judged
// side by side by a model of another family that does not know which is
// which.
//
// The three ways:
//
//   - fast: an outline, then every slide by its own call, reasoning off
//     everywhere (internal/slides/compose as it runs in the Copilot);
//   - outline-thinks: the same, with reasoning on for the outline only;
//   - one-call: the whole presentation in one call with reasoning on,
//     refused and written whole again when a slide does not fit (the way
//     another app makes a deck), through the same checks and layout.
//
// What is measured, per presentation: the time to the first slide and to
// the last, model calls, slides refused, cut to fit or failed, the kinds
// used; the judge's scores (1 to 5) for accuracy against the material,
// coverage, no repetition, citations and formatting. Formatting in Maintainer's
// sense (text fits its box, nothing overlaps, readable sizes) is held by
// the renderer for all three; the counts of refused and cut slides are
// what can differ.
//
// The material is public: README files of open-source Go modules in the
// module cache. Nothing of anyone's.
//
//	go run ./scripts/slides-quality -model M -judge J -out .work/slides-quality
//
// LITELLM_URL and LITELLM_KEY_FILE name the model proxy.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"hearth/internal/llm"
	"hearth/internal/slides/compose"
	"hearth/internal/slides/layout"
	"hearth/internal/slides/prompt"
	"hearth/internal/slides/spec"
)

// topics are the public material: a module's README and the subject.
var topics = []struct{ module, subject string }{
	{"go.etcd.io/bbolt@v1.3.6", "bbolt, an embedded key/value database for Go"},
	{"github.com/danielgtaylor/huma", "Huma, a framework for HTTP APIs in Go"},
	{"github.com/klauspost/compress", "klauspost/compress, fast compression in Go"},
	{"github.com/valkey-io/valkey-go", "valkey-go, a client for Valkey"},
	{"github.com/yuin/goldmark", "goldmark, a Markdown parser"},
	{"github.com/pdfcpu/pdfcpu", "pdfcpu, a PDF processor"},
	{"github.com/sirupsen/logrus", "logrus, structured logging for Go"},
	{"github.com/tidwall/gjson", "GJSON, fast JSON paths"},
	{"github.com/go-webauthn/webauthn", "WebAuthn for Go servers"},
	{"github.com/cockroachdb/errors", "cockroachdb/errors, error handling with context"},
}

// result is one presentation made one way.
type result struct {
	Topic, Way           string
	FirstSlideMS, DoneMS int64
	Calls                int
	Slides               int
	Refused, Cut, Failed int
	Kinds                int
	Problems             int
	Markdown             string
	Error                string
	Scores               map[string]float64
}

func main() {
	model := flag.String("model", "", "the writing model (the Copilot's chat model)")
	judge := flag.String("judge", "", "the judging model, of another family")
	out := flag.String("out", ".work/slides-quality", "where the results go")
	only := flag.Int("topics", len(topics), "how many topics")
	flag.Parse()
	if *model == "" || *judge == "" {
		log.Fatal("-model and -judge are required")
	}
	key, err := os.ReadFile(os.Getenv("LITELLM_KEY_FILE"))
	if err != nil {
		log.Fatal("LITELLM_KEY_FILE: ", err)
	}
	client := llm.New(os.Getenv("LITELLM_URL"), strings.TrimSpace(string(key)))
	_ = os.MkdirAll(*out, 0o755)
	cache, _ := os.UserHomeDir()
	ctx := context.Background()
	var all []*result
	for _, tp := range topics[:*only] {
		matches, _ := filepath.Glob(filepath.Join(cache, "go/pkg/mod", tp.module+"*", "README.md"))
		if len(matches) == 0 {
			log.Fatalf("no README for %s", tp.module)
		}
		sort.Strings(matches)
		raw, err := os.ReadFile(matches[len(matches)-1])
		if err != nil {
			log.Fatal(err)
		}
		text := string(raw)
		if len(text) > 30000 {
			text = text[:30000]
		}
		job := compose.Job{Model: *model, Brief: prompt.Brief{Subject: "An introduction to " + tp.subject, Slides: 10},
			Sources: []prompt.Source{{Number: 1, Title: "README of " + tp.module, Text: text}},
			Cited:   []spec.Source{{Number: 1, Title: "README of " + tp.module}}, Theme: spec.DefaultTheme, Width: 8}
		var wg sync.WaitGroup
		rs := make([]*result, 3)
		for i, way := range []string{"fast", "outline-thinks", "one-call"} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				rs[i] = make1(ctx, client, job, tp.subject, way)
				log.Printf("%s %s: %d slides, first %d ms, done %d ms, %d refused, %d cut, %d failed %s", tp.subject, way, rs[i].Slides,
					rs[i].FirstSlideMS, rs[i].DoneMS, rs[i].Refused, rs[i].Cut, rs[i].Failed, rs[i].Error)
			}()
		}
		wg.Wait()
		judgeAll(ctx, client, *judge, text, rs)
		all = append(all, rs...)
	}
	data, _ := json.MarshalIndent(all, "", " ")
	_ = os.WriteFile(filepath.Join(*out, "results.json"), data, 0o644)
	summary(all)
}

// make1 makes one presentation one way.
func make1(ctx context.Context, client *llm.Client, job compose.Job, topic, way string) *result {
	r := &result{Topic: topic, Way: way}
	if way == "one-call" {
		return oneCall(ctx, client, job, r)
	}
	job.OutlineReasoning = way == "outline-thinks"
	st, err := compose.Run(ctx, client, job, compose.State{}, nil)
	if err != nil {
		r.Error = err.Error()
		return r
	}
	r.FirstSlideMS, r.DoneMS = st.FirstSlideMS, st.DoneMS
	r.Calls = 1
	for _, s := range st.Slides {
		r.Calls += s.Calls
		if s.Calls > 1 {
			r.Refused++
		}
		if s.Trimmed {
			r.Cut++
		}
		if s.Failed {
			r.Failed++
		}
	}
	return finish(r, st.Deck(job))
}

// oneCall writes the whole presentation in one call with reasoning on,
// and writes it whole again (twice at most) when it is refused.
func oneCall(ctx context.Context, client *llm.Client, job compose.Job, r *result) *result {
	start := time.Now()
	messages := []llm.Message{{Role: llm.RoleSystem, Content: prompt.System("", job.Sources)},
		{Role: llm.RoleUser, Content: "The person asked for a presentation on: " + job.Brief.Subject + "\nWrite the whole presentation, about 10 slides, the first of kind title, as one JSON object only: " +
			`{"title": ..., "subtitle": ..., "theme": "hearth", "sources": [{"number": 1, "title": ...}], "slides": [ ...each slide as its kind has it... ]}`}}
	var deck spec.Deck
	for attempt := 0; attempt < 3; attempt++ {
		r.Calls++
		resp, err := client.Chat(ctx, llm.Request{Model: job.Model, MaxTokens: 32000, Messages: messages}, llm.Stream{})
		if err != nil {
			r.Error = err.Error()
			return r
		}
		raw := resp.Message.Content
		if i, j := strings.IndexByte(raw, '{'), strings.LastIndexByte(raw, '}'); i >= 0 && j > i {
			raw = raw[i : j+1]
		}
		var problems []string
		d, err := spec.Decode([]byte(raw))
		if err == nil {
			d.Theme, d.Sources = job.Theme, job.Cited
			d, err = spec.Check(d, spec.Options{MinSlides: 3, MaxSlides: 30})
		}
		if err != nil {
			problems = []string{err.Error()}
		} else {
			deck = d
			_, fit := layout.Layout(d, layout.Look{})
			for _, f := range fit {
				problems = append(problems, f.String())
			}
		}
		if len(problems) == 0 {
			r.FirstSlideMS = time.Since(start).Milliseconds()
			r.DoneMS = r.FirstSlideMS
			return finish(r, deck)
		}
		r.Refused++
		messages = append(messages, llm.Message{Role: llm.RoleAssistant, Content: resp.Message.Content}, llm.Message{Role: llm.RoleUser, Content: prompt.Fix(problems)})
	}
	r.DoneMS = time.Since(start).Milliseconds()
	r.Error = "still refused after two repairs"
	return finish(r, deck)
}

// finish counts what the presentation has.
func finish(r *result, deck spec.Deck) *result {
	r.Slides = len(deck.Slides)
	kinds := map[spec.Kind]bool{}
	for _, s := range deck.Slides {
		kinds[s.Kind] = true
	}
	r.Kinds = len(kinds)
	_, fit := layout.Layout(deck, layout.Look{})
	r.Problems = len(fit)
	r.Markdown = spec.Markdown(deck)
	return r
}

// rubric are the judge's questions.
var rubric = []string{"accuracy", "coverage", "no_repetition", "citations", "formatting"}

// judgeAll scores one topic's presentations, shown in a shuffled order
// under letters, so the judge cannot tell which way made which.
func judgeAll(ctx context.Context, client *llm.Client, judge, material string, rs []*result) {
	order := rand.Perm(len(rs))
	var b strings.Builder
	b.WriteString("You judge presentations made from the material below, blind. Score each from 1 (poor) to 5 (excellent) on:\n" +
		"- accuracy: every statement is supported by the material, nothing invented;\n- coverage: the material's main points are there;\n" +
		"- no_repetition: no slide repeats another;\n- citations: slides cite the material where they use it;\n" +
		"- formatting: short phrases fit for slides, a kind that suits each idea, one idea a slide.\n" +
		`Answer with JSON only: {"A": {"accuracy": n, ...}, "B": {...}, "C": {...}}` + "\n\nMaterial [1]:\n" + material + "\n")
	for i, k := range order {
		fmt.Fprintf(&b, "\n=== Presentation %c ===\n%s\n", 'A'+i, rs[k].Markdown)
	}
	resp, err := client.Chat(ctx, llm.Request{Model: judge, MaxTokens: 16000, Messages: []llm.Message{{Role: llm.RoleUser, Content: b.String()}}}, llm.Stream{})
	if err != nil {
		log.Printf("judge: %v", err)
		return
	}
	raw := resp.Message.Content
	if i, j := strings.IndexByte(raw, '{'), strings.LastIndexByte(raw, '}'); i >= 0 && j > i {
		raw = raw[i : j+1]
	}
	var scores map[string]map[string]float64
	if err := json.Unmarshal([]byte(raw), &scores); err != nil {
		log.Printf("judge's answer: %v: %.300s", err, raw)
		return
	}
	for i, k := range order {
		rs[k].Scores = scores[string(rune('A'+i))]
	}
}

// summary prints each way's medians and means.
func summary(all []*result) {
	fmt.Printf("%-15s %8s %8s %6s %7s %4s %6s %5s", "way", "first", "done", "calls", "refused", "cut", "failed", "kinds")
	for _, q := range rubric {
		fmt.Printf(" %8s", q[:min(8, len(q))])
	}
	fmt.Println()
	for _, way := range []string{"fast", "outline-thinks", "one-call"} {
		var first, done []int64
		var calls, refused, cut, failed, kinds, n int
		sums := map[string]float64{}
		scored := 0
		for _, r := range all {
			if r.Way != way {
				continue
			}
			n++
			if r.Error == "" { // a failed one has no times
				first, done = append(first, r.FirstSlideMS), append(done, r.DoneMS)
			}
			calls, refused, cut, failed, kinds = calls+r.Calls, refused+r.Refused, cut+r.Cut, failed+r.Failed, kinds+r.Kinds
			if r.Scores != nil {
				scored++
				for _, q := range rubric {
					sums[q] += r.Scores[q]
				}
			}
		}
		fmt.Printf("%-15s %7.1fs %7.1fs %6.1f %7d %4d %6d %5.1f", way, median(first)/1000, median(done)/1000, float64(calls)/float64(n), refused, cut, failed, float64(kinds)/float64(n))
		for _, q := range rubric {
			fmt.Printf(" %8.2f", sums[q]/float64(max(scored, 1)))
		}
		fmt.Println()
	}
}

func median(v []int64) float64 {
	if len(v) == 0 {
		return math.NaN() // no time, not a fast one
	}
	sort.Slice(v, func(i, j int) bool { return v[i] < v[j] })
	return float64(v[len(v)/2])
}
