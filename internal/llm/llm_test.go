package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/llm/llmtest"
)

func TestModelsByModeAreAskedOnce(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_, _ = io.WriteString(w, `{"data":[{"model_name":"b","model_info":{"mode":"chat"}},{"model_name":"a","model_info":{"mode":"chat"}},
			{"model_name":"a","model_info":{"mode":"chat"}},{"model_name":"w","model_info":{"mode":"audio_transcription"}}]}`)
	}))
	defer srv.Close()
	c := New(srv.URL+"/", "k")
	for _, mode := range []string{ModeChat, ModeTranscription, ModeChat, "embedding"} {
		if _, err := c.Models(context.Background(), mode); err != nil {
			t.Fatal(err)
		}
	}
	if m, _ := c.Models(context.Background(), ModeChat); strings.Join(m, ",") != "a,b" {
		t.Fatalf("chat models %v", m)
	}
	if m, _ := c.Models(context.Background(), "embedding"); m == nil || len(m) != 0 {
		t.Fatalf("a mode with no models: %#v", m)
	}
	if calls != 1 {
		t.Fatalf("asked %d times, want once while fresh", calls)
	}
	// Stale: asked again.
	c.fetched = time.Now().Add(-modelsFor - time.Second)
	if _, err := c.Models(context.Background(), ModeChat); err != nil || calls != 2 {
		t.Fatalf("stale list not refreshed: %v, %d", err, calls)
	}
	if (*Client)(nil).Enabled() || New("", "k") != nil {
		t.Fatal("no URL must be no client")
	}
}

// TestUpstreamAndKept: the model a route really calls is kept from
// litellm_params (and dropped when two deployments of a name differ),
// and Kept answers from the kept list however old, asking only when
// nothing was ever fetched.
func TestUpstreamAndKept(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_, _ = io.WriteString(w, `{"data":[{"model_name":"k","litellm_params":{"model":"openai/hexgrad/kokoro-82m"},"model_info":{"mode":"audio_speech"}},
			{"model_name":"two","litellm_params":{"model":"openai/tts-1"},"model_info":{"mode":"audio_speech"}},
			{"model_name":"two","litellm_params":{"model":"azure/tts-1"},"model_info":{"mode":"audio_speech"}}]}`)
	}))
	defer srv.Close()
	c := New(srv.URL, "k")
	m, ok, err := c.Kept(context.Background(), "k")
	if err != nil || !ok || m.Upstream != "openai/hexgrad/kokoro-82m" || calls != 1 {
		t.Fatalf("kept k: %+v %v %v, %d calls", m, ok, err, calls)
	}
	if m, _, _ := c.Kept(context.Background(), "two"); m.Upstream != "" {
		t.Fatalf("differing deployments: %q", m.Upstream)
	}
	c.fetched = time.Now().Add(-modelsFor - time.Second)
	if _, _, err := c.Kept(context.Background(), "k"); err != nil || calls != 1 {
		t.Fatalf("Kept asked again: %v, %d calls", err, calls)
	}
}

// TestSlowProxyHoldsNobody: while LiteLLM takes long over /model/info,
// all who ask share the one request, one who leaves waits no longer, and
// what reads the kept list goes on.
func TestSlowProxyHoldsNobody(t *testing.T) {
	var calls atomic.Int32
	answer := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) > 1 {
			<-answer
		}
		_, _ = io.WriteString(w, `{"data":[{"model_name":"a","model_info":{"mode":"chat"}}]}`)
	}))
	defer srv.Close()
	c := New(srv.URL, "k")
	ctx := context.Background()
	if _, err := c.Models(ctx, ModeChat); err != nil {
		t.Fatal(err)
	}
	c.fetched = time.Now().Add(-modelsFor - time.Second)
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if m, err := c.Models(ctx, ModeChat); err != nil || len(m) != 1 {
				t.Errorf("waited: %v, %v", m, err)
			}
		})
	}
	for calls.Load() < 2 {
		time.Sleep(time.Millisecond)
	}
	gone, leave := context.WithTimeout(ctx, 50*time.Millisecond)
	defer leave()
	if _, err := c.Infos(gone, ModeChat); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("one who left: %v", err)
	}
	if _, ok, err := c.Kept(ctx, "a"); !ok || err != nil {
		t.Errorf("kept: %v, %v", ok, err)
	}
	close(answer)
	wg.Wait()
	if n := calls.Load(); n > 3 {
		t.Errorf("asked %d times", n)
	}
}

func TestReason(t *testing.T) {
	cases := map[string]string{
		`{"error":{"message":"a` + strings.Repeat("é", 150) + `"}}`:                                                 "a" + strings.Repeat("é", 99) + "...",
		`{"error":{"message":"litellm.BadRequestError: OpenAIException - bad language\n\nLiteLLM: model group x"}}`: "bad language",
		`not json at all`: "not json at all",
		`{"error":{"message":"` + strings.Repeat("a", 300) + `"}}`:                                                       strings.Repeat("a", 200) + "...",
		`{"error":{"message":"litellm.X: DeepgramException - {\"err_msg\":\"Project does not have enough credits.\"}"}}`: "Project does not have enough credits.",
	}
	for in, want := range cases {
		if got := Reason([]byte(in)); got != want {
			t.Errorf("Reason(%.40q) = %q, want %q", in, got, want)
		}
	}
}

// TestChatStreamsAndAssemblesToolCalls: pieces arrive in order, tool
// calls are put together from fragments, and the reasoning of a call goes
// back with it on the next request.
func TestChatStreamsAndAssemblesToolCalls(t *testing.T) {
	stand := llmtest.New()
	stand.Script = func(r llmtest.Request) llmtest.Reply {
		return llmtest.Reply{Reasoning: "Let me look.", Text: "One moment.", Calls: []llmtest.Call{
			{Name: "search_files", Args: map[string]any{"query": "budget"}}, {Name: "list_tasks", Args: map[string]any{}}}}
	}
	srv := httptest.NewServer(stand)
	defer srv.Close()
	c := New(srv.URL, llmtest.Key)
	var text, reasoning strings.Builder
	var started []string
	resp, err := c.Chat(context.Background(), Request{Model: "standin", Messages: []Message{{Role: RoleUser, Content: "hi"}},
		Tools: []Tool{{Name: "search_files", Parameters: json.RawMessage(`{"type":"object"}`)}}}, Stream{
		Reasoning: func(s string) { reasoning.WriteString(s) },
		Text:      func(s string) { text.WriteString(s) },
		ToolStart: func(_ int, name string) { started = append(started, name) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if text.String() != "One moment." || reasoning.String() != "Let me look." || resp.Message.Content != "One moment." || resp.FinishReason != "tool_calls" {
		t.Fatalf("stream: %q %q %+v", text.String(), reasoning.String(), resp)
	}
	tc := resp.Message.ToolCalls
	if len(tc) != 2 || tc[0].Name != "search_files" || tc[0].Args != `{"query":"budget"}` || tc[1].Name != "list_tasks" || tc[0].ID == "" || strings.Join(started, ",") != "search_files,list_tasks" {
		t.Fatalf("tool calls %+v, started %v", tc, started)
	}
	if resp.Usage.CompletionTokens != 20 {
		t.Fatalf("usage %+v", resp.Usage)
	}
	// The call goes back with its reasoning; a plain answer without.
	_, err = c.Chat(context.Background(), Request{Model: "standin", Messages: []Message{
		{Role: RoleUser, Content: "hi"}, resp.Message, {Role: RoleTool, ToolCallID: tc[0].ID, Content: "[1] a"},
		{Role: RoleAssistant, Content: "plain", Reasoning: "not sent"}}}, Stream{})
	if err != nil {
		t.Fatal(err)
	}
	sent := stand.Requests()[1].Messages
	if sent[1].ReasoningContent != "Let me look." || len(sent[1].ToolCalls) != 2 || sent[2].ToolCallID != tc[0].ID || sent[3].ReasoningContent != "" {
		t.Fatalf("sent back %+v", sent)
	}
}

func TestChatErrors(t *testing.T) {
	stand := llmtest.New()
	stand.Script = func(llmtest.Request) llmtest.Reply {
		return llmtest.Reply{Status: 429, ErrorMessage: "litellm.RateLimitError: OpenAIException - slow down\n\nLiteLLM: x"}
	}
	srv := httptest.NewServer(stand)
	defer srv.Close()
	_, err := New(srv.URL, llmtest.Key).Chat(context.Background(), Request{Model: "m"}, Stream{})
	var e *Error
	if !errors.As(err, &e) || e.Status != 429 || e.Reason != "slow down" {
		t.Fatalf("error %#v", err)
	}
	// A stream that ends before the model finished is an error, not
	// half an answer.
	cut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"half\"}}]}\n\n")
	}))
	defer cut.Close()
	if _, err := New(cut.URL, "k").Chat(context.Background(), Request{Model: "m"}, Stream{}); !errors.As(err, &e) || !strings.Contains(e.Reason, "ended") {
		t.Fatalf("cut stream: %v", err)
	}
	// An error inside the stream.
	mid := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "data: {\"error\":{\"message\":\"overloaded\"}}\n\n")
	}))
	defer mid.Close()
	if _, err := New(mid.URL, "k").Chat(context.Background(), Request{Model: "m"}, Stream{}); !errors.As(err, &e) || e.Reason != "overloaded" {
		t.Fatalf("mid-stream error: %v", err)
	}
}

// TestPictureParts: a message with pictures goes as the API's list of
// parts, in order; a tool-only assistant message still leaves its
// content out; parts and text together, a picture that is not a data:
// address, or an unknown kind are refused before anything is sent.
func TestPictureParts(t *testing.T) {
	stand := llmtest.New()
	stand.Script = func(llmtest.Request) llmtest.Reply { return llmtest.Reply{Text: "A cat."} }
	srv := httptest.NewServer(stand)
	defer srv.Close()
	c := New(srv.URL, llmtest.Key)
	pic := "data:image/png;base64,iVBORw0KGgo="
	_, err := c.Chat(context.Background(), Request{Model: "standin-large", Messages: []Message{
		{Role: RoleUser, Parts: []Part{{Kind: PartText, Text: "What is "}, {Kind: PartImage, URL: pic}, {Kind: PartText, Text: "this?"}}},
		{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "c1", Name: "x", Args: "{}"}}},
		{Role: RoleTool, ToolCallID: "c1", Content: "ok"},
	}}, Stream{})
	if err != nil {
		t.Fatal(err)
	}
	sent := stand.Requests()[0].Messages
	if sent[0].Text() != "What is this?" || len(sent[0].Pictures()) != 1 || sent[0].Pictures()[0] != pic {
		t.Fatalf("parts sent as %s", sent[0].Content)
	}
	if sent[1].HasContent() || sent[2].Text() != "ok" {
		t.Fatalf("tool messages: %s / %s", sent[1].Content, sent[2].Content)
	}
	for name, m := range map[string]Message{
		"both":         {Role: RoleUser, Content: "x", Parts: []Part{{Kind: PartText, Text: "y"}}},
		"not data":     {Role: RoleUser, Parts: []Part{{Kind: PartImage, URL: "https://example.com/a.png"}}},
		"no such kind": {Role: RoleUser, Parts: []Part{{Kind: "audio"}}},
	} {
		if _, err := c.Chat(context.Background(), Request{Model: "m", Messages: []Message{m}}, Stream{}); err == nil {
			t.Errorf("%s: sent", name)
		}
	}
	if len(stand.Requests()) != 1 {
		t.Fatalf("a refused request reached the model: %d", len(stand.Requests()))
	}
}

// TestVision: which models see pictures comes from the same /model/info
// answer as the model lists (one request); a model listed twice sees
// pictures only when every deployment does.
func TestVision(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_, _ = io.WriteString(w, `{"data":[{"model_name":"eye","model_info":{"mode":"chat","supports_vision":true}},
			{"model_name":"blind","model_info":{"mode":"chat"}},
			{"model_name":"mixed","model_info":{"mode":"chat","supports_vision":true}},
			{"model_name":"mixed","model_info":{"mode":"chat","supports_vision":false}}]}`)
	}))
	defer srv.Close()
	c := New(srv.URL, "k")
	if _, err := c.Models(context.Background(), ModeChat); err != nil {
		t.Fatal(err)
	}
	for model, want := range map[string]bool{"eye": true, "blind": false, "mixed": false, "unknown": false} {
		if got, err := c.Vision(context.Background(), model); err != nil || got != want {
			t.Errorf("%s: %v %v, want %v", model, got, err, want)
		}
	}
	if calls != 1 {
		t.Fatalf("/model/info asked %d times", calls)
	}
}
