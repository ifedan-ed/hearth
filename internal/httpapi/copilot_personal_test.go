package httpapi_test

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"hearth/internal/llm/llmtest"
)

// A person's own Copilot settings, within what the admins allow: the
// chat model and an image model from the admins' lists (or off), web
// search off, and the Copilot kept out of mail, files, calendar and
// notes, each applied to the next turn's tools; a model the admins do not
// list is refused, as one asked for a single question, and a choice the
// admins take off their list falls back to the default.
func TestCopilotPersonalSettings(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, _ := e.person("alice")
	if _, err := e.app.Copilot.SetImageModel(ctx, llmtest.ImageModel); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Copilot.SetWebSearch(ctx, llmtest.SearchTool); err != nil {
		t.Fatal(err)
	}

	r := must(t, al.do("GET", "/api/v1/me/copilot", nil), 200)
	b := r.body
	if b["model"] != "instance" || b["makePictures"] != false || b["imageModel"] != "instance" || b["defaultImageModel"] != llmtest.ImageModel || b["webSearch"] != true ||
		b["webSearchPossible"] != true || b["voiceModel"] != "reader" || b["mail"] != true || b["files"] != true || b["calendar"] != true ||
		b["notes"] != true || b["steps"] != "collapsed" || !strings.Contains(string(r.raw), `"models":["standin-large"]`) {
		t.Fatalf("defaults: %s", r.raw)
	}

	tools := func() []string {
		reqs := e.llm.Requests()
		var out []string
		for _, tl := range reqs[len(reqs)-1].Tools {
			out = append(out, tl.Function.Name)
		}
		return out
	}
	// Made pictures are off by default, even with the admins' image model.
	al.ask(0, "search the web for the latest news and generate an image of a lighthouse")
	if slices.Contains(tools(), "generate_image") {
		t.Fatalf("pictures offered by default: %v", tools())
	}
	// With everything on: files, mail, the calendar and the index are
	// offered, web search and pictures when the question asks for them.
	must(t, al.do("PUT", "/api/v1/me/copilot", map[string]any{"makePictures": true}), 200)
	al.ask(0, "search the web for the latest news and generate an image of a lighthouse")
	on := tools()
	wants := []string{"search_files", "search_mail", "list_events", "search", "web_search"}
	// The image model's tools need the picture engine as well (they keep
	// what they make as previews): without it they are never offered.
	pictures := os.Getenv("TEST_IMAGE_ENGINE") != ""
	if pictures {
		wants = append(wants, "generate_image")
	}
	for _, want := range wants {
		if !slices.Contains(on, want) {
			t.Fatalf("on: %s missing from %v", want, on)
		}
	}

	// Off, one by one in a single change; the model is the large one.
	must(t, al.do("PUT", "/api/v1/me/copilot", map[string]any{"model": "standin-large", "makePictures": false, "webSearch": false,
		"mail": false, "files": false, "calendar": false, "notes": false}), 200)
	al.ask(0, "search the web for the latest news and generate an image of a lighthouse")
	reqs := e.llm.Requests()
	if m := reqs[len(reqs)-1].Model; m != "standin-large" {
		t.Fatalf("model %s", m)
	}
	off := tools()
	for _, gone := range []string{"search_files", "read_file", "search_mail", "send_mail", "list_events", "create_event", "search", "web_search", "generate_image"} {
		if slices.Contains(off, gone) {
			t.Fatalf("off: %s still offered in %v", gone, off)
		}
	}
	// Files back on: the content index searches files only.
	must(t, al.do("PUT", "/api/v1/me/copilot", map[string]any{"files": true}), 200)
	al.ask(0, "find my documents about budgets")
	if got := tools(); !slices.Contains(got, "search") || !slices.Contains(got, "search_files") {
		t.Fatalf("files back on: %v", got)
	}

	// How chats show steps: one of three, kept.
	if r := must(t, al.do("PUT", "/api/v1/me/copilot", map[string]any{"steps": "hidden"}), 200); r.body["steps"] != "hidden" {
		t.Fatalf("steps: %s", r.raw)
	}
	if r := must(t, al.do("GET", "/api/v1/me/copilot", nil), 200); r.body["steps"] != "hidden" || r.body["mail"] != false {
		t.Fatalf("steps kept: %s", r.raw)
	}

	// Refused: a model the admins do not list, an image model that is
	// not one, half a voice, a model asked for one question, a way of
	// showing steps that is none of the three.
	for _, body := range []map[string]any{{"model": "no-such"}, {"imageModel": "standin"}, {"imageModel": ""}, {"voiceModel": "tts-1"}, {"steps": "folded"}} {
		if r := al.do("PUT", "/api/v1/me/copilot", body); r.status != 422 {
			t.Fatalf("%v accepted: %d %s", body, r.status, r.raw)
		}
	}
	must(t, al.do("PUT", "/api/v1/me/copilot", map[string]any{"model": "instance"}), 200)
	if tr := al.question(map[string]any{"chat": 0, "text": "hello", "model": "no-such"}); tr.status == 200 && !strings.Contains(tr.raw, "bad_model") {
		t.Fatalf("a model not allowed answered: %d %s", tr.status, tr.raw)
	}

	// The admins take the large model off their list: the person's
	// choice is the default again, and listing it no longer works.
	must(t, al.do("PUT", "/api/v1/me/copilot", map[string]any{"model": "standin-large"}), 200)
	if _, err := e.app.Copilot.SetPeopleModels(ctx, nil, nil); err != nil {
		t.Fatal(err)
	}
	al.ask(0, "hello again")
	reqs = e.llm.Requests()
	if m := reqs[len(reqs)-1].Model; m != "standin" {
		t.Fatalf("after the list changed: %s", m)
	}
	ml := must(t, al.do("GET", "/api/v1/copilot/models", nil), 200)
	if !strings.Contains(string(ml.raw), `"models":["standin"]`) {
		t.Fatalf("models a person may ask for: %s", ml.raw)
	}
	// The admins' list takes only models the proxy offers.
	if _, err := e.app.Copilot.SetPeopleModels(ctx, []string{"no-such"}, nil); err == nil {
		t.Fatal("a model the proxy does not offer was listed")
	}
	if _, err := e.app.Copilot.SetPeopleModels(ctx, nil, []string{"standin"}); err == nil {
		t.Fatal("a chat model was listed as an image model")
	}
}
