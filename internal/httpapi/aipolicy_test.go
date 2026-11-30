package httpapi_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"hearth/internal/audit"
	"hearth/internal/llm/llmtest"
)

// TestAIPolicy: a group's AI policy narrows its members' Copilot on the
// server: only the models it allows (the person's own choice falls back to
// an allowed one), no web search, an area kept out, and the strictest of
// everyone's and the group's wins; switched off, a turn is refused, the
// app leaves the launcher and Settings says it is not available; people
// outside the group are untouched. The turn's statements stay as many.
func TestAIPolicy(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	if _, err := e.app.Copilot.SetWebSearch(ctx, llmtest.SearchTool); err != nil {
		t.Fatal(err)
	}
	e.user("boss", true, "")
	al, alID := e.person("alice")
	bo, _ := e.person("bob")
	ward := groupID(t, e.env, "Ward 4")
	if err := e.app.Users.SetGroups(ctx, audit.Actor{Name: "test"}, alID, []int64{ward}); err != nil {
		t.Fatal(err)
	}
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	if m := must(t, admin.do("GET", "/api/v1/admin/security", nil), 200).body["models"].([]any); len(m) != 2 || m[0] != "standin" {
		t.Fatalf("offered models: %v", m)
	}
	last := func() (string, []string) {
		reqs := e.llm.Requests()
		r := reqs[len(reqs)-1]
		var tools []string
		for _, tl := range r.Tools {
			tools = append(tools, tl.Function.Name)
		}
		return r.Model, tools
	}
	q := "search the web for the latest news and find my files about the rota"

	// Alice chose the large model; the policy allows only the default,
	// no web search, and keeps files out.
	must(t, al.do("PUT", "/api/v1/me/copilot", map[string]any{"model": "standin-large"}), 200)
	setPolicy(t, admin, ward, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0,
		"aiModels": []string{"standin"}, "noWebSearch": true, "aiOffAreas": []string{"files"}})
	if tr := al.ask(0, q); tr.status != 200 {
		t.Fatalf("turn: %d %s", tr.status, tr.raw)
	}
	model, tools := last()
	if model != "standin" || slices.Contains(tools, "web_search") || slices.Contains(tools, "search_files") {
		t.Fatalf("under the policy: %s %v", model, tools)
	}
	if s := must(t, al.do("GET", "/api/v1/me/copilot", nil), 200); s.body["webSearchPossible"] != false || strings.Contains(string(s.raw), "standin-large") {
		t.Fatalf("settings under the policy: %s", s.raw)
	}
	// Bob is not covered.
	must(t, bo.do("PUT", "/api/v1/me/copilot", map[string]any{"model": "standin-large"}), 200)
	bo.ask(0, q)
	if model, tools := last(); model != "standin-large" || !slices.Contains(tools, "web_search") {
		t.Fatalf("bob: %s %v", model, tools)
	}

	// Everyone's list and the group's have nothing in common: no model
	// is left, so no Copilot for alice; bob's is everyone's list.
	setPolicy(t, admin, 0, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "aiModels": []string{"standin-large"}})
	if tr := al.ask(0, q); tr.status != 403 {
		t.Fatalf("no model left: %d %s", tr.status, tr.raw)
	}
	bo.ask(0, q)
	if model, _ := last(); model != "standin-large" {
		t.Fatalf("bob under everyone's: %s", model)
	}
	must(t, admin.do("DELETE", "/api/v1/admin/security/policies/0", nil), 204)

	// Off: refused, out of the launcher, not available in Settings.
	setPolicy(t, admin, ward, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "copilotOff": true})
	if tr := al.ask(0, "hello"); tr.status != 403 {
		t.Fatalf("off: %d %s", tr.status, tr.raw)
	}
	me := must(t, al.do("GET", "/api/v1/auth/me", nil), 200)
	if strings.Contains(string(me.raw), `"id":"copilot"`) || me.body["copilot"] == true {
		t.Fatalf("the app under off: %s", me.raw)
	}
	if s := must(t, al.do("GET", "/api/v1/me/copilot", nil), 200); s.body["available"] != false {
		t.Fatalf("settings under off: %s", s.raw)
	}
	must(t, admin.do("PUT", "/api/v1/admin/security/policies/"+itoa(ward), map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0,
		"aiOffAreas": []string{"photos"}}), 422)

	// No policy: as before.
	must(t, admin.do("DELETE", "/api/v1/admin/security/policies/"+itoa(ward), nil), 204)
	al.ask(0, q)
	if model, tools := last(); model != "standin-large" || !slices.Contains(tools, "web_search") {
		t.Fatalf("after: %s %v", model, tools)
	}
}
