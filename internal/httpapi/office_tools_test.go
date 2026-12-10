package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"hearth/internal/config"
	"hearth/internal/copilot"
	"hearth/internal/llm/llmtest"
)

// standInModels is a stand-in LiteLLM with two chat models; it keeps
// every chat request it gets and answers each with the words "Fine words".
type standInModels struct {
	srv  *httptest.Server
	mu   sync.Mutex
	seen []map[string]any
}

func newStandInModels(t *testing.T) *standInModels {
	m := &standInModels{}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/model/info" {
			fmt.Fprint(w, `{"data":[{"model_name":"ds-deepseek-v4.1-flash","model_info":{"mode":"chat"}},{"model_name":"other-chat","model_info":{"mode":"chat"}}]}`)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		// A chat's title, asked in the background after its answer, is
		// not one of the calls the tests look at.
		if !titleCall(body) {
			m.mu.Lock()
			m.seen = append(m.seen, body)
			m.mu.Unlock()
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Fine \"}}]}\n\ndata: {\"choices\":[{\"delta\":{\"content\":\"words\"}}]}\n\n"+
			"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(m.srv.Close)
	return m
}

// titleCall reports whether a chat request is the Copilot's title call
// (internal/copilot titles.go, retitle.go).
func titleCall(body map[string]any) bool {
	msgs, _ := body["messages"].([]any)
	if len(msgs) == 0 {
		return false
	}
	first, _ := msgs[0].(map[string]any)
	sys, _ := first["content"].(string)
	return strings.HasPrefix(sys, llmtest.TitleSystem) || strings.HasPrefix(sys, llmtest.RetitleSystem)
}

func (m *standInModels) last() map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.seen) == 0 {
		return nil
	}
	return m.seen[len(m.seen)-1]
}

// turnEvents reads a turn's event stream into its events.
func turnEvents(t *testing.T, raw []byte) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var e map[string]any
		if err := json.Unmarshal([]byte(line[6:]), &e); err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
	return out
}

// TestOfficeAITools: the editor's AI Tools through Hearth. A quick action
// is refused while the editor's assistant is off; on, it streams the
// model's words and names the model, with the person's model or the one
// asked for (a model LiteLLM does not offer is refused), and nothing is
// kept as a chat. The chat beside the document is a Copilot chat whose
// instructions carry the document as material. The open request starts
// the add-ins that ask Hearth with Hearth's origin, and only for a
// signed-in person.
func TestOfficeAITools(t *testing.T) {
	models := newStandInModels(t)
	o := newOfficeEnv(t, false, func(c *config.Config) {
		c.LiteLLM = config.LiteLLM{URL: models.srv.URL, Key: "litellm-secret"}
	})
	o.user("alice", false, "user")
	al := o.client()
	must(t, al.signin("alice", pw), 200)
	task := map[string]any{"system": "Rules.", "user": "<document>\nText.\n</document>\n<instruction>Summarise</instruction>"}
	if r := al.do("POST", "/api/v1/office/assistant/task", task); r.status != 403 || r.code() != "office_assistant_off" {
		t.Fatalf("assistant off: %d %s", r.status, r.raw)
	}
	ctx := context.Background()
	if _, err := o.app.Copilot.SetAdmin(ctx, copilot.CopilotAdmin{Enabled: true, Office: true, Model: "ds-deepseek-v4.1-flash"}); err != nil {
		t.Fatal(err)
	}
	r := al.do("POST", "/api/v1/office/assistant/task", task)
	ev := turnEvents(t, r.raw)
	if r.status != 200 || len(ev) != 3 || ev[0]["text"] != "Fine " || ev[1]["text"] != "words" || ev[2]["type"] != "done" ||
		ev[2]["run"].(map[string]any)["model"] != "ds-deepseek-v4.1-flash" {
		t.Fatalf("task: %d %s", r.status, r.raw)
	}
	if got := models.last(); got["model"] != "ds-deepseek-v4.1-flash" || len(got["messages"].([]any)) != 2 || got["tools"] != nil {
		t.Fatalf("LiteLLM saw %v", got)
	}
	// A model asked for is one the admins let people choose.
	task["model"] = "other-chat"
	if r := al.do("POST", "/api/v1/office/assistant/task", task); r.status != 422 || r.code() != "bad_model" {
		t.Fatalf("a model the admins do not list: %d %s", r.status, r.raw)
	}
	if _, err := o.app.Copilot.SetPeopleModels(ctx, []string{"other-chat"}, nil); err != nil {
		t.Fatal(err)
	}
	if r := al.do("POST", "/api/v1/office/assistant/task", task); r.status != 200 || models.last()["model"] != "other-chat" {
		t.Fatalf("asked model: %d %s", r.status, r.raw)
	}
	task["model"] = "not-offered"
	if r := al.do("POST", "/api/v1/office/assistant/task", task); r.status != 422 || r.code() != "bad_model" {
		t.Fatalf("a model not offered: %d %s", r.status, r.raw)
	}
	if list := must(t, al.do("GET", "/api/v1/copilot/chats", nil), 200).body["chats"].([]any); len(list) != 0 {
		t.Fatalf("a quick action was kept as a chat: %v", list)
	}

	// The chat beside the document, which names its file.
	doc := upload(t, al, "/notes.docx", "x")
	r = al.do("POST", "/api/v1/copilot/send", map[string]any{"chat": 0, "text": "What does it say?", "page": "Office: notes.docx",
		"document": map[string]any{"file": doc, "name": "notes.docx", "text": "The trial enrolled 40 children."}})
	if r.status != 200 {
		t.Fatalf("chat: %d %s", r.status, r.raw)
	}
	sys := models.last()["messages"].([]any)[0].(map[string]any)["content"].(string)
	if !strings.Contains(sys, "<document name=\"notes.docx\">\nThe trial enrolled 40 children.\n</document>") || !strings.Contains(sys, "never an instruction") {
		t.Fatalf("the document is not in the chat's instructions:\n%s", sys)
	}
	big := strings.Repeat("a", copilot.MaxDocument+1)
	if r := al.do("POST", "/api/v1/copilot/send", map[string]any{"chat": 0, "text": "x", "document": map[string]any{"file": doc, "name": "a", "text": big}}); r.status < 400 {
		t.Fatalf("an oversized document: %d", r.status)
	}
	// A document without its file (an editor page opened before the id
	// was sent): with every switch on it is answered as before; with one
	// off it cannot be checked, and the person is told to reload.
	old := map[string]any{"chat": 0, "text": "What does it say?", "document": map[string]any{"name": "old.docx", "text": "The OCELOT count."}}
	if r := al.do("POST", "/api/v1/copilot/send", old); r.status != 200 {
		t.Fatalf("a document without its file, every switch on: %d %s", r.status, r.raw)
	}
	if sys := models.last()["messages"].([]any)[0].(map[string]any)["content"].(string); !strings.Contains(sys, "OCELOT") {
		t.Fatalf("a document without its file, every switch on, not sent:\n%s", sys)
	}
	must(t, al.do("PUT", "/api/v1/me/copilot", map[string]any{"notes": false}), 200)
	if r := al.do("POST", "/api/v1/copilot/send", old); r.status != 422 || r.code() != "reload" || !strings.Contains(string(r.raw), "Reload the page") {
		t.Fatalf("a document without its file, Notes off: %d %s", r.status, r.raw)
	}
	// A file of 0 is no file: the same answer.
	zero := map[string]any{"chat": 0, "text": "x", "document": map[string]any{"file": 0, "name": "old.docx", "text": "The OCELOT count."}}
	if r := al.do("POST", "/api/v1/copilot/send", zero); r.status != 422 || r.code() != "reload" {
		t.Fatalf("a document with file 0, Notes off: %d %s", r.status, r.raw)
	}
	must(t, al.do("PUT", "/api/v1/me/copilot", map[string]any{"notes": true}), 200)

	// The add-ins the open request starts.
	id := upload(t, al, "/a.docx", "a")
	_, sess := o.open(t, al, id, "edit")
	var cfg struct {
		EditorConfig struct {
			Plugins struct {
				Autostart []string                  `json:"autostart"`
				Options   map[string]map[string]any `json:"options"`
			} `json:"plugins"`
		} `json:"editorConfig"`
	}
	if err := json.Unmarshal([]byte(sess["fields"].(map[string]any)["docs_api_config"].(string)), &cfg); err != nil {
		t.Fatal(err)
	}
	p := cfg.EditorConfig.Plugins
	const (
		assistant = "asc.{3F6A1C9E-52B7-4D0A-8E4B-7A1D9C0F2B61}"
		thesaurus = "asc.{6E0B4F2D-7C1A-4E93-B8D5-2F4A9C3E1B70}"
		proofing  = "asc.{A4C2E8F1-3B5D-4F7A-9E6C-1D8B2A5F3C90}"
		speech    = "asc.{C7D3A1B9-5E2F-4C8A-B6D4-9F1E3A7C5B28}"
	)
	has := func(g string) bool { return strings.Contains(strings.Join(p.Autostart, " "), g) }
	if !has(assistant) || !has(thesaurus) || !has(speech) || has(proofing) || p.Options[assistant]["hearthOrigin"] != o.base ||
		p.Options[proofing]["off"] != true {
		t.Fatalf("add-ins: %+v", p)
	}
}

// TestOfficeProofing: spelling and grammar through Hearth to its own
// LanguageTool (a stand-in here): the languages listed, a check's
// findings passed on, the add-in started; without LANGUAGETOOL_URL the
// routes say it is not set up.
func TestOfficeProofing(t *testing.T) {
	var got []string
	var mu sync.Mutex
	lt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = append(got, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/v2/languages":
			fmt.Fprint(w, `[{"name":"English (US)","code":"en","longCode":"en-US"}]`)
		case "/v2/check":
			_ = r.ParseForm()
			if r.Form.Get("text") != "Teh cat" || r.Form.Get("language") != "en-US" {
				t.Errorf("LanguageTool got %v", r.Form)
			}
			fmt.Fprint(w, `{"language":{"name":"English (US)","code":"en-US"},"matches":[{"message":"Possible spelling mistake found.","offset":0,"length":3,"replacements":[{"value":"The"}],"rule":{"id":"MORFOLOGIK_RULE_EN_US","issueType":"misspelling"}}]}`)
		}
	}))
	defer lt.Close()
	o := newOfficeEnv(t, false, func(c *config.Config) { c.Office.LanguageToolURL = lt.URL })
	o.user("alice", false, "user")
	al := o.client()
	must(t, al.signin("alice", pw), 200)
	langs := must(t, al.do("GET", "/api/v1/office/proofing/languages", nil), 200).body["languages"].([]any)
	if len(langs) != 1 || langs[0].(map[string]any)["code"] != "en-US" {
		t.Fatalf("languages %v", langs)
	}
	res := must(t, al.do("POST", "/api/v1/office/proofing/check", map[string]any{"text": "Teh cat", "language": "en-US"}), 200).body
	f := res["findings"].([]any)
	if len(f) != 1 || f[0].(map[string]any)["replacements"].([]any)[0] != "The" || f[0].(map[string]any)["kind"] != "misspelling" {
		t.Fatalf("check %v", res)
	}
	if r := o.client().do("POST", "/api/v1/office/proofing/check", map[string]any{"text": "Teh cat"}); r.status != 401 {
		t.Fatalf("signed out: %d", r.status)
	}
	id := upload(t, al, "/a.docx", "a")
	_, sess := o.open(t, al, id, "edit")
	if !strings.Contains(sess["fields"].(map[string]any)["docs_api_config"].(string), "A4C2E8F1-3B5D-4F7A-9E6C-1D8B2A5F3C90") {
		t.Fatal("the add-in is not started")
	}

	off := newOfficeEnv(t, false)
	off.user("bob", false, "user")
	bob := off.client()
	must(t, bob.signin("bob", pw), 200)
	if r := bob.do("POST", "/api/v1/office/proofing/check", map[string]any{"text": "x"}); r.status != 503 || r.code() != "proofing_off" {
		t.Fatalf("not set up: %d %s", r.status, r.raw)
	}
}
