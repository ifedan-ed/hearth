package httpapi_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"hearth/internal/copilot"
	"hearth/internal/llm/llmtest"
)

// report is a report's view as alice's card reads it.
func report(t *testing.T, c *client, key string) copilot.ReportView {
	t.Helper()
	r := must(t, c.do("GET", "/api/v1/copilot/reports/"+key, nil), 200)
	var v copilot.ReportView
	if err := json.Unmarshal(r.raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// docxText is a .docx's document part.
func docxText(t *testing.T, data []byte) string {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range z.File {
		if f.Name == "word/document.xml" {
			r, _ := f.Open()
			b, _ := io.ReadAll(r)
			return string(b)
		}
	}
	t.Fatal("no word/document.xml")
	return ""
}

// make_report keeps a report with the chat and makes it in the slides'
// lane: its sections come as events, its material is read as alice and
// cited by the chat's number, its file a .docx with every section and the
// references; another person sees nothing of it, nothing reaches Files
// before Save, and the presentations' routes do not answer for it.
func TestCopilotReports(t *testing.T) {
	e := newCopilotEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = e.app.Jobs.Run(ctx) }()
	al, alID := e.person("alice")
	bo, _ := e.person("bob")
	must(t, al.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Notes"}), 201)
	must(t, al.put("/Notes/bees.txt", "Bees make honey from nectar and pollinate crops."), 200)
	sub := e.app.Hub.Subscribe(alID, "")
	t.Cleanup(func() { e.app.Hub.Unsubscribe(sub) })

	tr := al.ask(0, "Write a report on 'honeybees' from /Notes/bees.txt")
	key, _ := stepView(t, tr, "make_report")["report"].(string)
	if key == "" || !strings.Contains(e.toolResults(tr.chat()), "being made") {
		t.Fatalf("results %s", e.toolResults(tr.chat()))
	}
	var v copilot.ReportView
	for range 300 {
		if v = report(t, al, key); v.Status != "building" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if v.Status != "done" || v.Title != "Stand-in: honeybees" || len(v.Sections) != 4 || !v.Mine || v.Sections[1].Tables != 1 || v.Sections[0].Lead == "" {
		t.Fatalf("view %+v", v)
	}
	if v.Times.FirstLine == 0 || v.Times.FirstSection < v.Times.FirstLine || v.Times.Done < v.Times.FirstSection {
		t.Errorf("times %+v", v.Times)
	}
	events := 0
	for done := false; !done; {
		select {
		case ev := <-sub.C:
			if ev.Type == copilot.EventReport {
				events++
			}
		default:
			done = true
		}
	}
	if events < 6 {
		t.Errorf("%d report events", events)
	}
	var system string
	for _, r := range e.llm.Requests() {
		if strings.HasPrefix(r.Messages[0].Text(), llmtest.ReportSystem) {
			system = r.Messages[0].Text()
		}
	}
	if !strings.Contains(system, "[1] bees.txt\nBees make honey") {
		t.Errorf("the material: %.400s", system)
	}

	file := must(t, al.do("GET", "/api/v1/copilot/reports/"+key+"/file", nil), 200)
	doc := docxText(t, file.raw)
	for _, want := range []string{"1  Section 1 of the stand-in", "4  Section 4 of the stand-in", ">References<", "bees.txt", "Table 1. "} {
		if !strings.Contains(doc, want) {
			t.Errorf("the .docx has no %q", want)
		}
	}
	if !strings.HasSuffix(file.header.Get("Content-Disposition"), `.docx"`) && !strings.Contains(file.header.Get("Content-Disposition"), ".docx") {
		t.Errorf("file name: %s", file.header.Get("Content-Disposition"))
	}
	if r := al.do("GET", "/api/v1/files/list?path=/", nil); strings.Contains(string(r.raw), ".docx") {
		t.Errorf("a .docx in Files before Save: %s", r.raw)
	}
	for _, path := range []string{"", "/file"} {
		must(t, bo.do("GET", "/api/v1/copilot/reports/"+key+path, nil), 404)
	}
	must(t, bo.do("POST", "/api/v1/copilot/reports/"+key+"/save", map[string]string{}), 404)
	// A report is not a presentation.
	must(t, al.do("GET", "/api/v1/copilot/presentations/"+key, nil), 404)
	must(t, al.do("GET", "/api/v1/copilot/presentations/"+key+"/file", nil), 404)

	s1 := must(t, al.do("POST", "/api/v1/copilot/reports/"+key+"/save", map[string]string{"folder": "/Notes"}), 200)
	if s1.body["path"] != "/Notes/Stand-in- honeybees.docx" {
		t.Errorf("saved as %v", s1.body["path"])
	}
	saved := must(t, al.do("GET", "/api/v1/files/content?path=/Notes/Stand-in-%20honeybees.docx", nil), 200)
	if !bytes.Equal(saved.raw, file.raw) {
		t.Error("the file saved is not the report made")
	}
	if v := report(t, al, key); v.Saved == nil {
		t.Error("the saved file is not recorded")
	}
}
