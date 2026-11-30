package run

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"hearth/scripts/copilot-eval/corpus"
	"hearth/scripts/copilot-eval/load"
	"hearth/scripts/copilot-eval/score"
)

// Result is what one question got.
type Result struct {
	ID       string `json:"id"`
	Category string `json:"category"`
	// Ranked are the corpus documents found, best first (retrieval), or
	// every source the turn numbered (answers).
	Ranked []string `json:"ranked"`
	// Unmatched counts results that are no corpus document (folders).
	Unmatched int `json:"unmatched,omitempty"`
	// Answers only.
	Answer  string   `json:"answer,omitempty"`
	Sources []Source `json:"sources,omitempty"`
	// Cited are the documents the answer cites, by its [n] marks.
	Cited []string `json:"cited,omitempty"`
	// Steps are the tools the model used, in order.
	Steps []string `json:"steps,omitempty"`
	// Waiting: the turn ended proposing an action.
	Waiting bool   `json:"waiting,omitempty"`
	Error   string `json:"error,omitempty"`
	// Seconds from sending to the turn's end; FirstMs as the server
	// measured it (send to the first word).
	Seconds float64 `json:"seconds"`
	FirstMs int     `json:"firstMs,omitempty"`
	// Cost, from the counting proxy (answers only).
	ModelCalls       int     `json:"modelCalls,omitempty"`
	PromptTokens     int     `json:"promptTokens,omitempty"`
	CompletionTokens int     `json:"completionTokens,omitempty"`
	CostUSD          float64 `json:"costUsd,omitempty"`
	// Time spent in chat-model calls and in rerank calls (a reranker's
	// added time).
	ModelSeconds  float64 `json:"modelSeconds,omitempty"`
	RerankSeconds float64 `json:"rerankSeconds,omitempty"`
}

// event is one streamed turn event (internal/copilot TurnEvent).
type event struct {
	Type   string  `json:"type"`
	Text   string  `json:"text"`
	Source *Source `json:"source"`
	Step   *struct {
		Tool  string `json:"tool"`
		State string `json:"state"`
	} `json:"step"`
	FirstMs int    `json:"firstMs"`
	Waiting bool   `json:"waiting"`
	Error   string `json:"error"`
}

// turn is one streamed turn, read until its end or until stop says so.
type turn struct {
	text    strings.Builder
	sources []Source
	steps   []string
	firstMs int
	waiting bool
	err     string
}

func send(ctx context.Context, c *load.Client, text string, stop func(event) bool) (*turn, error) {
	res, err := c.Stream("/api/v1/copilot/send", map[string]any{"chat": 0, "text": text})
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	go func() { <-ctx.Done(); res.Body.Close() }()
	t := &turn{}
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 0, 1<<20), 16<<20)
	for sc.Scan() {
		line, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok {
			continue
		}
		var e event
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			return nil, err
		}
		switch e.Type {
		case "text":
			t.text.WriteString(e.Text)
		case "source":
			t.sources = append(t.sources, *e.Source)
		case "step":
			if e.Step.State != "running" {
				t.steps = append(t.steps, e.Step.Tool)
			}
		case "done":
			t.firstMs, t.waiting = e.FirstMs, e.Waiting
		case "error":
			t.err = e.Error
		}
		if stop != nil && stop(e) {
			return t, nil
		}
		if e.Type == "done" {
			return t, nil
		}
	}
	if err := sc.Err(); err != nil && ctx.Err() == nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return t, ctx.Err()
	}
	return t, nil
}

// fill puts a question's words into a call's arguments.
func fill(args map[string]any, q corpus.Question) map[string]any {
	out := map[string]any{}
	for k, v := range args {
		if s, ok := v.(string); ok {
			v = strings.NewReplacer("{query}", q.Query, "{question}", q.Question).Replace(s)
		}
		out[k] = v
	}
	return out
}

// Retrieval runs an arm's tool calls for every question through the
// stand-in model and returns the merged ranked results.
func Retrieval(ctx context.Context, ada *load.Client, c *corpus.Corpus, arm Arm, log func(string, ...any)) ([]Result, error) {
	if !arm.Built {
		return nil, fmt.Errorf("arm %d (%s) is not built yet: %s", arm.N, arm.Name, arm.Missing)
	}
	m := newMatcher(c)
	var out []Result
	for i, q := range c.Questions {
		start := time.Now()
		var lists [][]Source
		for _, call := range arm.Calls {
			raw, _ := json.Marshal(fill(call.Args, q))
			// The tool's sources all arrive before its step ends; the
			// turn is left there (the stand-in's answer is not needed).
			t, err := send(ctx, ada, "/tool "+call.Tool+" "+string(raw), func(e event) bool { return e.Type == "step" && e.Step.State != "running" })
			if err != nil {
				return nil, fmt.Errorf("%s %s: %w", q.ID, call.Tool, err)
			}
			lists = append(lists, t.sources)
		}
		r := Result{ID: q.ID, Category: q.Category, Ranked: []string{}}
		for k := 0; ; k++ {
			more := false
			for _, l := range lists {
				if k >= len(l) {
					continue
				}
				more = true
				if id := m.doc(l[k]); id != "" {
					r.Ranked = append(r.Ranked, id)
				} else {
					r.Unmatched++
				}
			}
			if !more {
				break
			}
		}
		r.Seconds = time.Since(start).Seconds()
		out = append(out, r)
		if (i+1)%10 == 0 {
			log("retrieval: %d of %d questions", i+1, len(c.Questions))
		}
	}
	return out, nil
}

// Answers sends every question to the Copilot (the real model) and keeps
// what came back; usage reads the counting proxy's figures for the time
// a question took.
func Answers(ctx context.Context, ada *load.Client, c *corpus.Corpus, usage func(from, to time.Time) Usage, log func(string, ...any)) ([]Result, error) {
	m := newMatcher(c)
	var out []Result
	for _, q := range c.Questions {
		start := time.Now()
		qctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
		t, err := send(qctx, ada, q.Question, nil)
		cancel()
		end := time.Now()
		r := Result{ID: q.ID, Category: q.Category, Ranked: []string{}, Seconds: end.Sub(start).Seconds()}
		if err != nil {
			var le *load.Error
			if !errors.Is(err, context.DeadlineExceeded) && !errors.As(err, &le) && !errors.Is(err, io.ErrUnexpectedEOF) {
				return nil, err
			}
			r.Error = err.Error()
		}
		if t != nil {
			r.Answer, r.Sources, r.Steps, r.FirstMs, r.Waiting = t.text.String(), t.sources, t.steps, t.firstMs, t.waiting
			if t.err != "" {
				r.Error = t.err
			}
			byN := map[int]string{}
			for _, s := range t.sources {
				id := m.doc(s)
				byN[s.N] = id
				if id != "" {
					r.Ranked = append(r.Ranked, id)
				} else {
					r.Unmatched++
				}
			}
			for _, n := range score.Cited(r.Answer) {
				if id := byN[n]; id != "" {
					r.Cited = append(r.Cited, id)
				}
			}
		}
		// The proxy logs a call when its stream ends; give it a moment.
		time.Sleep(300 * time.Millisecond)
		u := usage(start, time.Now())
		r.ModelCalls, r.PromptTokens, r.CompletionTokens, r.CostUSD = u.Calls, u.Prompt, u.Completion, u.CostUSD
		r.ModelSeconds, r.RerankSeconds = u.ByMode["chat"], u.ByMode["rerank"]
		out = append(out, r)
		log("answers: %s %s in %.1f s, %d model calls", q.ID, q.Category, r.Seconds, r.ModelCalls)
	}
	return out, nil
}
