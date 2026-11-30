// Package run asks the evaluation's questions of a Hearth loaded with the
// corpus, as Ada, through the Copilot itself, and records what came
// back.
//
// Two kinds of run:
//
//   - Retrieval: for each question, each of the arm's tools is called
//     with the question's search words, by the stand-in model's
//     "/tool NAME {json}" rule (scripts/standin-llm), so the results are
//     exactly what the Copilot's tools give a model, in their order,
//     without a model's choices or cost. Free and repeatable: CI can run
//     it.
//   - Answers: each question is sent to the Copilot as Ada would ask it,
//     with the real model through LiteLLM; the answer, its sources and
//     what the tools did are kept, and the cost is counted by the
//     counting proxy (proxy.go) in front of LiteLLM.
//
// The five arms of the plan (C1, "The evaluation") are switches. Arm 1
// is the Copilot as it was before the content index. Arms 2 and 3 call
// the index's search tool (S2a); arms 4 and 5 (S2d: reranking and
// whole-document reading) fill in their Calls here and set Built, and the
// rest of the runner, the scorer and the results' format stay as they
// are.
package run

import "fmt"

// Call is one tool call of a retrieval run: the tool and its arguments,
// where "{query}" is replaced by the question's search words and
// "{question}" by the question itself.
type Call struct {
	Tool string
	Args map[string]any
}

// Arm is one way of finding things.
type Arm struct {
	N    int
	Name string
	// Calls are made for every question (retrieval runs); their results
	// are merged by rank, taking each call's first result, then each
	// one's second, and so on.
	Calls []Call
	// Built: the arm's tools exist in this Hearth. Missing says which
	// step builds it.
	Built   bool
	Missing string
}

// others are arm 1's tools for what the content index does not hold yet
// (mail, contacts, sites, the calendar and tasks: step S2c), kept in arms
// 2 and 3 so every category is asked the same way and only the finding
// of files and notes differs from arm 1.
var others = []Call{
	{Tool: "search_mail", Args: map[string]any{"query": "{query}"}},
	{Tool: "search_contacts", Args: map[string]any{"query": "{query}"}},
	{Tool: "search_spaces", Args: map[string]any{"query": "{query}"}},
	// The calendar and tasks have no search: their list tools take
	// words to filter titles (and places) by. list_events takes a
	// year at most, so the corpus's years are asked one by one.
	{Tool: "list_events", Args: map[string]any{"from": "2025-01-01", "to": "2025-12-31", "query": "{query}"}},
	{Tool: "list_events", Args: map[string]any{"from": "2026-01-01", "to": "2026-12-31", "query": "{query}"}},
	{Tool: "list_events", Args: map[string]any{"from": "2027-01-01", "to": "2027-12-31", "query": "{query}"}},
	{Tool: "list_tasks", Args: map[string]any{"query": "{query}"}},
}

// Arms are the plan's five arms.
var Arms = []Arm{
	{N: 1, Name: "name-only search, as today", Built: true,
		Calls: append([]Call{{Tool: "search_files", Args: map[string]any{"query": "{query}"}}}, others...)},
	// Arm 2: files and notes by meaning alone (the parts nearest the
	// question's embedding, grouped by document), the classic chunk
	// RAG; recall at 3 is its "top 3", recall at 10 its "top 10".
	{N: 2, Name: "chunks only: embeddings, top 3 and top 10", Built: true,
		Calls: append([]Call{{Tool: "search", Args: map[string]any{"query": "{query}", "match": "meaning", "limit": 10}}}, others...)},
	// Arm 3: the content index as built: words (Postgres full text),
	// titles and meaning fused by reciprocal rank.
	{N: 3, Name: "words and meaning fused", Built: true,
		Calls: append([]Call{{Tool: "search", Args: map[string]any{"query": "{query}", "limit": 10}}}, others...)},
	{N: 4, Name: "words and meaning fused, reranked", Missing: "built by step S2d (cv2-retrieval)"},
	{N: 5, Name: "the whole design: reranked, whole documents read", Missing: "built by step S2d (cv2-retrieval)"},
	// Arm 6: the one index alone (docs/plans/one-index.md): one search
	// tool over files, notes, mail, events, tasks, contacts and sites,
	// with none of arm 1's tools beside it. Against arm 3 it shows what
	// the one search finds by itself of what the others' tools found.
	{N: 6, Name: "the one index alone: one search over everything", Built: true,
		Calls: []Call{{Tool: "search", Args: map[string]any{"query": "{query}", "limit": 10}}}},
}

// ArmN is arm n, or an error for one that does not exist.
func ArmN(n int) (Arm, error) {
	for _, a := range Arms {
		if a.N == n {
			return a, nil
		}
	}
	return Arm{}, fmt.Errorf("there is no arm %d (1 to %d)", n, len(Arms))
}

// Reranker is one choice of the reranking switch (Maintainer, 2026-11-24:
// rerankers are chosen by test, "none" included; pick by the numbers,
// none if the gain does not justify the time).
type Reranker struct {
	// Model is LiteLLM's name for it (mode rerank in /model/info);
	// "none" is no reranking.
	Model string
	// Absent says why it cannot be run (not offered by LiteLLM).
	Absent string
}

// Rerankers are the switch's choices, as LiteLLM offered them on
// 2026-11-24 (each answered a two-document call: Jina 732 ms, Voyage
// 2.5 482 ms, Voyage 2.5 lite 316 ms, at server load about 60). Cohere's
// rerank is not configured in LiteLLM (its name is refused as an invalid
// model), so it is listed and left out until it is added there.
var Rerankers = []Reranker{
	{Model: "none"},
	{Model: "jina-reranker-v2-base-multilingual"},
	{Model: "voyage-rerank-2.5"},
	{Model: "voyage-rerank-2.5-lite"},
	{Model: "cohere-rerank-v3.5", Absent: "not configured in LiteLLM (400 invalid model name, 2026-11-24)"},
}

// RerankerOf is the switch's choice by name.
func RerankerOf(name string) (Reranker, error) {
	for _, r := range Rerankers {
		if r.Model == name {
			if r.Absent != "" {
				return r, fmt.Errorf("reranker %s cannot be run: %s", name, r.Absent)
			}
			return r, nil
		}
	}
	return Reranker{}, fmt.Errorf("no reranker %q (none, or a LiteLLM rerank model listed in run.Rerankers)", name)
}

// Reranks says whether an arm uses the reranking switch (arms 4 and 5);
// the others run only with "none".
func (a Arm) Reranks() bool { return a.N >= 4 }

// SetReranker sets the Hearth's reranking model before a run ("" for
// none). It is the index's admin setting, which step S2a/S2d builds;
// until then only "none" can run.
func SetReranker(model string) error {
	if model == "" {
		return nil
	}
	return fmt.Errorf("this Hearth has no reranking setting yet (built by step S2d)")
}
