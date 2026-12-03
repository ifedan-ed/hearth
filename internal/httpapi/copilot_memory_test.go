package httpapi_test

import (
	"strings"
	"testing"
)

// The Copilot's memory, a person's instructions and projects
// (docs/plans/copilot-parity.md, section 7): what each turn's instructions
// tell the model, update_memory writing at once (no card) and only while
// memory is on, and a folder's project reaching every chat in it.

// systemOf is the instructions the model read in the last request.
func systemOf(t *testing.T, e *copilotEnv) string {
	t.Helper()
	reqs := e.llm.Requests()
	if len(reqs) == 0 || len(reqs[len(reqs)-1].Messages) == 0 {
		t.Fatal("no request")
	}
	return reqs[len(reqs)-1].Messages[0].Text()
}

// TestCopilotMemoryAndInstructions: a person's instructions and memory
// are told every turn; update_memory rewrites the memory at once, with
// no confirmation card; switched off, the memory is neither told nor kept.
func TestCopilotMemoryAndInstructions(t *testing.T) {
	e := newCopilotEnv(t)
	al, _ := e.person("alice")
	r := must(t, al.do("PUT", "/api/v1/me/copilot", map[string]any{"instructions": "Answer in French.", "memory": "Likes tea."}), 200)
	if r.body["instructions"] != "Answer in French." || r.body["memory"] != "Likes tea." || r.body["memoryOn"] != true {
		t.Fatalf("settings: %s", r.raw)
	}
	al.ask(0, "hello")
	if sys := systemOf(t, e); !strings.Contains(sys, "Answer in French.") || !strings.Contains(sys, "Likes tea.") ||
		strings.Index(sys, "Likes tea.") > strings.Index(sys, "\nNow: ") {
		t.Fatalf("not told, or after the time:\n%s", sys)
	}
	tr := al.ask(0, call("update_memory", map[string]any{"memory": "Likes coffee."}))
	if len(tr.of("action")) != 0 {
		t.Fatal("memory proposed on a card")
	}
	if got := must(t, al.do("GET", "/api/v1/me/copilot", nil), 200).body["memory"]; got != "Likes coffee." {
		t.Fatalf("memory %v", got)
	}
	// Too long: refused in words the model corrects from, nothing kept.
	tr = al.ask(tr.chat(), call("update_memory", map[string]any{"memory": strings.Repeat("x", 4001)}))
	if got := e.toolResults(tr.chat()); !strings.Contains(got, "4,000 characters") {
		t.Fatalf("long memory: %s", got)
	}
	// Off: not told, not offered, not written.
	must(t, al.do("PUT", "/api/v1/me/copilot", map[string]any{"memoryOn": false}), 200)
	al.ask(0, "please remember that I like cocoa")
	if sys := systemOf(t, e); strings.Contains(sys, "Likes coffee.") || strings.Contains(sys, "What you remember") {
		t.Fatalf("memory told while off:\n%s", sys)
	}
	for _, tl := range e.llm.Requests()[len(e.llm.Requests())-1].Tools {
		if tl.Function.Name == "update_memory" {
			t.Fatal("update_memory offered while off")
		}
	}
	al.ask(0, call("update_memory", map[string]any{"memory": "Likes cocoa."}))
	if got := must(t, al.do("GET", "/api/v1/me/copilot", nil), 200).body["memory"]; got != "Likes coffee." {
		t.Fatalf("memory written while off: %v", got)
	}
}

// TestCopilotProjects: a folder's instructions and files are told in
// every chat in it and in folders inside it, not elsewhere; files are
// looked up as the person (another's refused).
func TestCopilotProjects(t *testing.T) {
	e := newCopilotEnv(t)
	al, _ := e.person("alice")
	bo, _ := e.person("bob")
	al.put("/Plan.md", "# Plan\n")
	bo.put("/Secret.md", "x")
	plan := fileID(t, al, "/Plan.md")
	secret := fileID(t, bo, "/Secret.md")
	top := must(t, al.do("POST", "/api/v1/copilot/folders", map[string]any{"name": "Garden"}), 201).body["id"].(float64)
	sub := must(t, al.do("POST", "/api/v1/copilot/folders", map[string]any{"name": "Beds", "parent": top}), 201).body["id"].(float64)
	f := must(t, al.do("PUT", "/api/v1/copilot/folders/"+itoa(int64(top))+"/project", map[string]any{"instructions": "Use metric units.", "files": []int64{plan}}), 200)
	if f.body["instructions"] != "Use metric units." || !strings.Contains(string(f.raw), `"path":"/Plan.md"`) {
		t.Fatalf("project: %s", f.raw)
	}
	must(t, al.do("PUT", "/api/v1/copilot/folders/"+itoa(int64(top))+"/project", map[string]any{"instructions": "", "files": []int64{secret}}), 404)

	// A new chat made in the folder inside: told the project.
	if tr := al.stream("/api/v1/copilot/send", map[string]any{"chat": 0, "folder": int64(sub), "text": "hello"}); len(e.llm.Requests()) == 0 {
		t.Fatalf("send in a folder: %s", tr.raw)
	}
	sys := systemOf(t, e)
	if !strings.Contains(sys, "project Garden › Beds") || !strings.Contains(sys, "Use metric units.") || !strings.Contains(sys, "Plan.md (/Plan.md)") {
		t.Fatalf("project not told:\n%s", sys)
	}
	// A chat in no folder: not told.
	al.ask(0, "hello")
	if sys := systemOf(t, e); strings.Contains(sys, "project") {
		t.Fatalf("project told outside it:\n%s", sys)
	}
}
