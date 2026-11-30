package httpapi_test

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"hearth/internal/config"
	"hearth/internal/llm/llmtest"
)

// The Copilot on the web (docs/copilot-v2.md, S4a): web search only
// through the search tool an admin chose in LiteLLM (none: off, said so),
// pages read as their main text and cited with their links, and never a
// page on Hearth's own network.

// TestCopilotWeb: off until an admin chooses a search tool LiteLLM
// offers; then a search gives numbered web sources with links, and a
// page is read as its main content (not its navigation or footer).
func TestCopilotWeb(t *testing.T) {
	e := newCopilotEnv(t, func(c *config.Config) { c.LiteLLM.WebAllowPrivate = true })
	e.user("root", true, "user")
	ad := e.client()
	must(t, ad.signin("root", pw), 200)
	al, _ := e.person("alice")

	// Off: the search tool is not offered, and the model says it cannot.
	tr := al.ask(0, "search the web for 'kidney stones'")
	chat := tr.chat()
	if strings.Contains(e.llm.LastTools(), "web_search") || !strings.Contains(tr.text(), "cannot") {
		t.Fatalf("web search while off: %s / %s", e.llm.LastTools(), tr.raw)
	}

	// The admin's choice: only a tool the proxy offers.
	r := must(t, ad.do("GET", "/api/v1/admin/copilot", nil), 200)
	if fmt.Sprint(r.body["searchTools"]) != "["+llmtest.SearchTool+"]" || r.body["webSearch"] != "" {
		t.Fatalf("admin view: %v", r.body)
	}
	must(t, ad.do("PUT", "/api/v1/admin/copilot/web-search", map[string]string{"tool": "nonesuch"}), 422)
	must(t, ad.do("PUT", "/api/v1/admin/copilot/web-search", map[string]string{"tool": llmtest.SearchTool}), 200)
	must(t, al.do("PUT", "/api/v1/admin/copilot/web-search", map[string]string{"tool": ""}), 403)

	tr = al.ask(chat, "search the web for 'kidney stones'")
	src := tr.of("source")
	if len(src) != 2 || src[0].Source.Kind != "web" || !strings.HasSuffix(src[0].Source.Link, "/web/kidney-stones") ||
		src[0].Source.Title != "Kidney stones in children" || !strings.Contains(tr.text(), "[1]") {
		t.Fatalf("search: %s", tr.raw)
	}
	tr = al.ask(chat, "read "+src[0].Source.Link+" and "+src[1].Source.Link)
	got := e.toolResults(chat)
	if !strings.Contains(got, "WEB-MARKER-STONES") || !strings.Contains(got, "WEB-MARKER-WATER") || strings.Contains(got, "Copyright") {
		t.Fatalf("read:\n%s", got)
	}
	// The pages keep the numbers the search gave them.
	if n := len(tr.of("source")); n != 0 {
		t.Fatalf("the same pages numbered again: %s", tr.raw)
	}
	if st := tr.of("step"); st[len(st)-1].Step.Note != "2 pages read" {
		t.Fatalf("read step: %s", tr.raw)
	}
}

// TestCopilotWebRefusesPrivate: with the deployment's setting (private
// addresses not allowed), a page on this machine is refused, by its
// address or by a name, and nothing of it is read.
func TestCopilotWebRefusesPrivate(t *testing.T) {
	e := newCopilotEnv(t)
	al, _ := e.person("alice")
	local := httptest.NewServer(llmtest.New())
	defer local.Close()
	tr := al.ask(0, "read "+local.URL+"/web/kidney-stones")
	got := e.toolResults(tr.chat())
	if !strings.Contains(got, "that address is not on the open internet") || strings.Contains(got, "WEB-MARKER") {
		t.Fatalf("a local page was read:\n%s", got)
	}
	tr = al.ask(tr.chat(), "read http://localhost:"+local.URL[strings.LastIndex(local.URL, ":")+1:]+"/web/kidney-stones")
	if got := e.toolResults(tr.chat()); strings.Contains(got, "WEB-MARKER") {
		t.Fatalf("a local page was read by name:\n%s", got)
	}
}
