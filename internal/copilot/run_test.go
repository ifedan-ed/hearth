package copilot

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"hearth/internal/copilot/tool"
	"hearth/internal/fault"
	"hearth/internal/llm"
	"hearth/internal/llm/llmtest"
	"hearth/internal/testenv"
)

// The loop with the runner, on the test database and the stand-in model,
// with tools of the test's own (the real modules are tested through the
// API in internal/httpapi): a step's reads side by side, a slow one left
// out without holding the answer, a tool's view data streamed, stored and
// read back, a refusal told to the model.

// testTool is a complete read tool for these tests.
func testTool(name string, run func(ctx context.Context, c *tool.Call) (tool.Result, error)) *tool.Tool {
	return &tool.Tool{Name: name, Title: name, Description: "Test.", Params: `{"type":"object"}`,
		Access: tool.Access{Area: "test", Check: "none: test data"}, Cites: []string{"file"}, Parallel: true,
		Timeout: 2 * time.Second, MaxResult: 1000,
		Label: func(tool.Args) string { return "Running " + name }, Run: run}
}

func TestStepRunsToolsSideBySide(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := context.Background()
	stand := llmtest.New()
	// The model asks for four tools at once, then answers.
	stand.Script = func(r llmtest.Request) llmtest.Reply {
		if last := r.Messages[len(r.Messages)-1]; last.Role == "tool" {
			return llmtest.Reply{Text: "Answered."}
		}
		return llmtest.Reply{Calls: []llmtest.Call{{Name: "slow_a"}, {Name: "slow_b"}, {Name: "hang"}, {Name: "figure"}, {Name: "nope"}}}
	}
	srv := httptest.NewServer(stand)
	t.Cleanup(srv.Close)
	s := New(Deps{Pool: pool, LLM: llm.New(srv.URL, llmtest.Key), Log: slog.New(slog.DiscardHandler)})
	if _, err := s.SetAdmin(ctx, CopilotAdmin{Enabled: true, Model: "standin"}); err != nil {
		t.Fatal(err)
	}
	slow := func(ctx context.Context, c *tool.Call) (tool.Result, error) {
		time.Sleep(300 * time.Millisecond)
		n, err := c.Sources.Number(ctx, "file", "1", "a.txt", "/files/all/a.txt", "")
		return tool.Result{Text: "[" + strconv.Itoa(n) + "] a.txt", Note: "read"}, err
	}
	hang := testTool("hang", func(ctx context.Context, _ *tool.Call) (tool.Result, error) {
		<-ctx.Done()
		return tool.Result{}, ctx.Err()
	})
	hang.Timeout = 500 * time.Millisecond
	figure := testTool("figure", func(context.Context, *tool.Call) (tool.Result, error) {
		return tool.Result{Text: "A bar chart of 3 values.", Note: "drawn", View: map[string]any{"kind": "bar", "values": []int{1, 2, 3}}}, nil
	})
	nope := testTool("nope", func(context.Context, *tool.Call) (tool.Result, error) { return tool.Result{}, fault.Forbidden })
	reg, err := tool.NewRegistry(tool.Module{Name: "test", Tools: []*tool.Tool{testTool("slow_a", slow), testTool("slow_b", slow), hang, figure, nope}})
	if err != nil {
		t.Fatal(err)
	}
	s.tools = reg
	var id int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, webauthn_handle) VALUES ('tess', 'x', decode(repeat('cd', 32), 'hex')) RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}

	var events []TurnEvent
	start := time.Now()
	if err := s.Send(ctx, Person{ID: id, Username: "tess"}, SendRequest{Text: "Do it all"}, func(e TurnEvent) { events = append(events, e) }); err != nil {
		t.Fatal(err)
	}
	took := time.Since(start)
	// The step is as long as its slowest call (the hung one, cut at its
	// 500 ms), not the sum (over a second).
	if took > 1100*time.Millisecond {
		t.Fatalf("the turn took %v: the reads did not run side by side", took)
	}
	ends := map[string]ToolStep{}
	var text string
	var chat int64
	for _, e := range events {
		switch e.Type {
		case "step":
			if e.Step.State != "running" {
				ends[e.Step.Tool] = *e.Step
			}
		case "text":
			text += e.Text
		case "chat":
			chat = e.Chat.ID
		}
	}
	if text != "Answered." || ends["slow_a"].State != "done" || ends["slow_b"].State != "done" || ends["hang"].Note != "took too long" ||
		ends["nope"].State != "failed" || string(ends["figure"].View) != `{"kind":"bar","values":[1,2,3]}` {
		t.Fatalf("steps %+v, text %q", ends, text)
	}
	// Both slow reads cite the same file: one number.
	c, err := s.Chat(ctx, id, chat, View{})
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Sources) != 1 {
		t.Fatalf("sources %+v", c.Sources)
	}
	// Read back, the view is there for the web app to draw again.
	var view json.RawMessage
	for _, it := range c.Items {
		if it.Kind == "step" && it.Step.Tool == "figure" {
			view = it.Step.View
		}
	}
	// (Postgres keeps it as jsonb, so its spacing is its own.)
	var drawn struct {
		Kind   string `json:"kind"`
		Values []int  `json:"values"`
	}
	if err := json.Unmarshal(view, &drawn); err != nil || drawn.Kind != "bar" || len(drawn.Values) != 3 {
		t.Fatalf("stored view %s", view)
	}
	// The model read every outcome, in its calls' order.
	last := stand.Requests()[len(stand.Requests())-1].Messages
	var results []string
	for _, m := range last {
		if m.Role == "tool" {
			results = append(results, m.Text())
		}
	}
	if len(results) != 5 || !strings.Contains(results[2], "took longer than 500ms") || results[4] != "Could not: Not allowed" {
		t.Fatalf("results %q", results)
	}
}
