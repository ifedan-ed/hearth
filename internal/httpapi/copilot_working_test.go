package httpapi_test

import (
	"encoding/json"
	"strings"
	"testing"

	"hearth/internal/copilot"
	"hearth/internal/llm/llmtest"
)

// TestCopilotWorkingWords: words a model writes before or between its
// tool calls ("I'll look in your files first") are its working, never
// its answer (Maintainer, 2026-12-02: no workings in the chat): the chat read
// back has them in the reasoning the Summary shows, no answer carries
// them, and "that answer" for save_answer is the real one.
func TestCopilotWorkingWords(t *testing.T) {
	e := newCopilotEnv(t)
	al, _ := e.person("alice")
	tr := al.ask(0, "look first 'report'")
	chat := tr.chat()
	r := must(t, al.do("GET", "/api/v1/copilot/chats/"+itoa(chat), nil), 200)
	var c copilot.Chat
	if err := json.Unmarshal(r.raw, &c); err != nil {
		t.Fatal(err)
	}
	var answers []string
	working := false
	for _, it := range c.Items {
		if it.Kind != "answer" {
			continue
		}
		if it.Text != "" {
			answers = append(answers, it.Text)
		}
		if strings.Contains(it.Reasoning, llmtest.WorkingWords) {
			working = true
		}
	}
	if !working || len(answers) == 0 {
		t.Fatalf("working kept %v, answers %q", working, answers)
	}
	for _, a := range answers {
		if strings.Contains(a, llmtest.WorkingWords) {
			t.Fatalf("the working is in an answer: %q", a)
		}
	}
	// The answer save_answer saves is the last real one.
	al.ask(chat, "save that answer as markdown")
	if got := e.toolResults(chat); strings.Contains(got, llmtest.WorkingWords) {
		t.Fatalf("save_answer took the working: %s", got)
	}
}
