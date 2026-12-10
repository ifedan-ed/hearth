package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"hearth/internal/copilot"
)

// make_infographic keeps an infographic with the chat and makes it in the
// slides' lane: its picture an SVG drawn from it (glyph outlines, the
// sandboxed policy), its file a PNG (an SVG where no picture engine
// runs); another person sees nothing of it, nothing reaches Files before
// Save, and the presentations' and reports' routes do not answer for it.
func TestCopilotInfographics(t *testing.T) {
	e := newCopilotEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = e.app.Jobs.Run(ctx) }()
	al, _ := e.person("alice")
	bo, _ := e.person("bob")

	tr := al.ask(0, "Make an infographic 'honeybees'")
	key, _ := stepView(t, tr, "make_infographic")["infographic"].(string)
	if key == "" {
		t.Fatalf("results %s", e.toolResults(tr.chat()))
	}
	var v copilot.InfographicView
	for range 300 {
		r := must(t, al.do("GET", "/api/v1/copilot/infographics/"+key, nil), 200)
		if err := json.Unmarshal(r.raw, &v); err != nil {
			t.Fatal(err)
		}
		if v.Status != "building" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if v.Status != "done" || v.Title != "Stand-in: honeybees" || len(v.Sections) != 4 || v.Written != 4 || v.Width != 1536 || !v.Mine {
		t.Fatalf("view %+v", v)
	}
	pic := must(t, al.do("GET", "/api/v1/copilot/infographics/"+key+"/picture", nil), 200)
	// The title is drawn (it is not in the kept poster's JSON).
	if pic.header.Get("Content-Type") != "image/svg+xml" || !bytes.Contains(pic.raw, []byte("<title>Stand-in: honeybees</title>")) || !bytes.Contains(pic.raw, []byte("<use ")) || !strings.Contains(pic.header.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("picture: %s", pic.header)
	}
	file := must(t, al.do("GET", "/api/v1/copilot/infographics/"+key+"/file", nil), 200)
	if ct := file.header.Get("Content-Type"); ct != "image/png" && ct != "image/svg+xml" {
		t.Errorf("file type %s", ct)
	}
	for _, path := range []string{"", "/picture", "/file"} {
		must(t, bo.do("GET", "/api/v1/copilot/infographics/"+key+path, nil), 404)
	}
	must(t, al.do("GET", "/api/v1/copilot/presentations/"+key, nil), 404)
	must(t, al.do("GET", "/api/v1/copilot/reports/"+key, nil), 404)
	if r := al.do("GET", "/api/v1/files/list?path=/", nil); strings.Contains(string(r.raw), "honeybees") {
		t.Errorf("in Files before Save: %s", r.raw)
	}
	s1 := must(t, al.do("POST", "/api/v1/copilot/infographics/"+key+"/save", map[string]string{}), 200)
	if p, _ := s1.body["path"].(string); !strings.HasPrefix(p, "/Copilot/Stand-in- honeybees.") {
		t.Errorf("saved as %v", s1.body["path"])
	}
}
