package httpapi_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"hearth/internal/copilot"
	"hearth/internal/llm/llmtest"
)

// Presentations the Copilot makes (docs/plans/copilot-decks.md, P2),
// with the stand-in model: make_presentation reads the material as the
// person and answers at once; the job in the "slides" lane writes the
// outline, then the slides side by side, telling the person's tabs of
// each step; the presentation is the chat's (another person sees
// nothing), nothing reaches Files before Save, and Save writes the .pptx
// as the person under a new name.

// presentation is a presentation's view as the card reads it.
func presentation(t *testing.T, c *client, key string) copilot.PresentationView {
	t.Helper()
	r := must(t, c.do("GET", "/api/v1/copilot/presentations/"+key, nil), 200)
	var v copilot.PresentationView
	if err := json.Unmarshal(r.raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// waitMade waits until a presentation is made (or failed).
func waitMade(t *testing.T, c *client, key string) copilot.PresentationView {
	t.Helper()
	for range 300 {
		if v := presentation(t, c, key); v.Status != "building" {
			return v
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("the presentation was not made in 30 s")
	return copilot.PresentationView{}
}

func slideCount(t *testing.T, data []byte) (int, string) {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	n, core := 0, ""
	for _, f := range z.File {
		if strings.HasPrefix(f.Name, "ppt/slides/slide") && strings.HasSuffix(f.Name, ".xml") {
			n++
		}
		if f.Name == "docProps/core.xml" {
			r, _ := f.Open()
			b, _ := io.ReadAll(r)
			r.Close()
			core = string(b)
		}
	}
	return n, core
}

func TestCopilotPresentations(t *testing.T) {
	e := newCopilotEnv(t)
	e.runJobs()
	al, alID := e.person("alice")
	bo, _ := e.person("bob")
	must(t, al.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Notes"}), 201)
	must(t, al.put("/Notes/leaves.txt", "Leaves make sugar from light, water and carbon dioxide."), 200)
	sub := e.app.Hub.Subscribe(alID, "")
	t.Cleanup(func() { e.app.Hub.Unsubscribe(sub) })

	tr := al.ask(0, "Make a presentation 'photosynthesis' from /Notes/leaves.txt")
	view := stepView(t, tr, "make_presentation")
	key, _ := view["presentation"].(string)
	if key == "" || !strings.Contains(e.toolResults(tr.chat()), "being made") {
		t.Fatalf("view %v, results %s", view, e.toolResults(tr.chat()))
	}
	v := waitMade(t, al, key)
	if v.Status != "done" || v.Title != "Stand-in: photosynthesis" || len(v.Outline) != 6 || len(v.Slides) != 7 || !v.Slides[6].Sources || !v.Mine {
		t.Fatalf("view %+v", v)
	}
	if v.Times.FirstLine == 0 || v.Times.FirstSlide < v.Times.FirstLine || v.Times.Done < v.Times.FirstSlide {
		t.Errorf("times %+v", v.Times)
	}
	// The person's tabs heard of the steps as they came.
	steps := 0
	for done := false; !done; {
		select {
		case ev := <-sub.C:
			if ev.Type == copilot.EventPresentation {
				steps++
			}
		default:
			done = true
		}
	}
	if steps < 8 {
		t.Errorf("%d presentation events", steps)
	}
	// The material was read as alice and cited by the chat's number.
	var file string
	for _, r := range e.llm.Requests() {
		if strings.HasPrefix(r.Messages[0].Text(), llmtest.PresentationSystem) {
			file = r.Messages[0].Text()
		}
	}
	if !strings.Contains(file, "[1] leaves.txt\nLeaves make sugar") {
		t.Errorf("the material: %.400s", file)
	}

	// Its slides are pictures; its file a .pptx with every slide.
	svg := must(t, al.do("GET", "/api/v1/copilot/presentations/"+key+"/slides/2", nil), 200)
	if svg.header.Get("Content-Type") != "image/svg+xml" || !bytes.Contains(svg.raw, []byte("<svg")) || !strings.Contains(svg.header.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("slide 2: %s", svg.header)
	}
	must(t, al.do("GET", "/api/v1/copilot/presentations/"+key+"/slides/7", nil), 200)
	must(t, al.do("GET", "/api/v1/copilot/presentations/"+key+"/slides/8", nil), 404)
	file1 := must(t, al.do("GET", "/api/v1/copilot/presentations/"+key+"/file", nil), 200)
	if n, core := slideCount(t, file1.raw); n != 7 || !strings.Contains(core, "<dc:creator>alice</dc:creator>") {
		t.Errorf("%d slides, core %s", n, core)
	}

	// Nothing in Files before Save.
	if r := al.do("GET", "/api/v1/files/list?path=/", nil); strings.Contains(string(r.raw), ".pptx") {
		t.Errorf("a .pptx in Files before Save: %s", r.raw)
	}
	// Another person: no such presentation, nothing to save.
	for _, path := range []string{"", "/slides/1", "/file"} {
		must(t, bo.do("GET", "/api/v1/copilot/presentations/"+key+path, nil), 404)
	}
	must(t, bo.do("POST", "/api/v1/copilot/presentations/"+key+"/save", map[string]string{}), 404)

	// Save: as alice, under its title, then under a new name, never over.
	s1 := must(t, al.do("POST", "/api/v1/copilot/presentations/"+key+"/save", map[string]string{"folder": "/Notes"}), 200)
	s2 := must(t, al.do("POST", "/api/v1/copilot/presentations/"+key+"/save", map[string]string{"folder": "/Notes"}), 200)
	if s1.body["path"] != "/Notes/Stand-in- photosynthesis.pptx" || s2.body["path"] != "/Notes/Stand-in- photosynthesis (2).pptx" {
		t.Errorf("saved as %v and %v", s1.body["path"], s2.body["path"])
	}
	saved := must(t, al.do("GET", "/api/v1/files/content?path="+"/Notes/Stand-in-%20photosynthesis.pptx", nil), 200)
	if !bytes.Equal(saved.raw, file1.raw) {
		t.Error("the file saved is not the presentation made")
	}
	saw := presentation(t, al, key)
	if saw.Saved == nil {
		t.Error("the saved file is not recorded")
	}

	// In another theme the sources slide too is a new picture.
	must(t, al.do("POST", "/api/v1/copilot/presentations/"+key+"/theme", map[string]string{"theme": "night"}), 200)
	if v := presentation(t, al, key); saw.Slides[6].Version == "" || v.Slides[6].Version == saw.Slides[6].Version {
		t.Errorf("the sources slide is version %q in both themes", saw.Slides[6].Version)
	}
}

// A presentation's job stopped midway (a deploy) is carried on from the
// state it kept: the outline is not asked for again, nor the slides
// written; and a failed outline is said in words.
func TestCopilotPresentationCarriesOn(t *testing.T) {
	old := llmtest.SlowSlide
	llmtest.SlowSlide = 300 * time.Millisecond
	t.Cleanup(func() { llmtest.SlowSlide = old })
	e := newCopilotEnv(t)
	al, _ := e.person("alice")
	// No job runner: the job is run by hand, stopped, and run again.
	tr := al.ask(0, "Make a presentation 'slowly made'")
	key, _ := stepView(t, tr, "make_presentation")["presentation"].(string)
	var job json.RawMessage
	if err := e.app.Pool.QueryRow(context.Background(), `SELECT payload FROM jobs WHERE kind = $1`, copilot.PresentationKind).Scan(&job); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- e.app.Copilot.MakePresentation(ctx, job) }()
	for range 200 {
		ready := 0
		for _, s := range presentation(t, al, key).Slides {
			if s.Ready {
				ready++
			}
		}
		if ready >= 2 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	stop()
	if err := <-done; err == nil {
		t.Fatal("a stopped job reported success")
	}
	outlines := func() int {
		n := 0
		for _, r := range e.llm.Requests() {
			if len(r.Messages) > 1 && strings.Contains(r.Messages[1].Text(), "Write the presentation's outline") {
				n++
			}
		}
		return n
	}
	before := len(e.llm.Requests())
	if err := e.app.Copilot.MakePresentation(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if v := presentation(t, al, key); v.Status != "done" || len(v.Slides) != 6 {
		t.Fatalf("after carrying on: %+v", v)
	}
	if outlines() != 1 || len(e.llm.Requests())-before > 4 {
		t.Errorf("%d outlines; %d calls after the stop for 6 slides with at least 2 written", outlines(), len(e.llm.Requests())-before)
	}

	tr = al.ask(0, "Make a presentation 'no outline please'")
	key, _ = stepView(t, tr, "make_presentation")["presentation"].(string)
	if err := e.app.Pool.QueryRow(context.Background(), `SELECT payload FROM jobs WHERE kind = $1 ORDER BY id DESC LIMIT 1`, copilot.PresentationKind).Scan(&job); err != nil {
		t.Fatal(err)
	}
	_ = e.app.Copilot.MakePresentation(context.Background(), job)
	if v := presentation(t, al, key); v.Status != "failed" || !strings.Contains(v.Error, "could not be made") || v.Title == "" {
		t.Errorf("a failed outline: %+v", v)
	}
}

// TestCopilotPresentationPictures (P4): the person's pictures read as
// them and placed on their slide, a picture made by the image model, a
// figure drawn in the theme with its SVG, links on the sources slide, and
// the organisation's logo on the title slide: all in the .pptx as
// pictures, embedded in the slides' pictures in the chat; another
// person's picture, or one in an end-to-end folder, is refused.
func TestCopilotPresentationPictures(t *testing.T) {
	needEngine(t)
	e := newCopilotEnv(t)
	e.runJobs()
	e.user("root", true, "user")
	ad := e.client()
	must(t, ad.signin("root", pw), 200)
	must(t, ad.do("PUT", "/api/v1/admin/copilot/image-model", map[string]string{"model": llmtest.ImageModel}), 200)
	must(t, ad.do("PUT", "/api/v1/theming/images/logo", pngOf(t)), 200)
	al, _ := e.person("alice")
	bo, _ := e.person("bob")
	// Made pictures are off until a person turns them on.
	must(t, al.do("PUT", "/api/v1/me/copilot", map[string]any{"makePictures": true}), 200)
	must(t, al.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Garden"}), 201)
	putPicture(t, al, "/Garden/leaf.png", pngOf(t))
	must(t, al.put("/Garden/notes.txt", "Leaves make sugar from light."), 200)

	tr := al.ask(0, "Make a presentation 'garden pictures' with photos in /Garden")
	key, _ := stepView(t, tr, "make_presentation")["presentation"].(string)
	v := waitMade(t, al, key)
	if v.Status != "done" || len(v.Outline) != 6 {
		t.Fatalf("view %+v", v)
	}
	kinds := []string{}
	for _, l := range v.Outline {
		kinds = append(kinds, l.Kind)
	}
	if kinds[1] != "picture" || kinds[2] != "picture" || kinds[3] != "figure" {
		t.Fatalf("kinds %v", kinds)
	}
	for _, n := range []int{2, 3} {
		if v.Slides[n-1].Picture != "" {
			t.Errorf("slide %d picture %q", n, v.Slides[n-1].Picture)
		}
	}
	// The outline was told the picture by name, never shown it.
	var outline string
	for _, r := range e.llm.Requests() {
		if len(r.Messages) > 1 && strings.Contains(r.Messages[1].Text(), "Write the presentation's outline") {
			outline = r.Messages[1].Text()
		}
	}
	if !strings.Contains(outline, "- 1: leaf.png, in /Garden") || strings.Contains(outline, "notes.txt") {
		t.Errorf("outline request: %s", outline)
	}
	if calls := e.llm.ImageCalls(); len(calls) != 1 || !strings.Contains(calls[0].Prompt, "A green leaf in sunlight") || calls[0].Size != "1536x1024" {
		t.Errorf("image calls %+v", calls)
	}
	// The slides' pictures embed theirs; the title slide the logo.
	for _, n := range []int{1, 2, 3, 4} {
		svg := must(t, al.do("GET", fmt.Sprintf("/api/v1/copilot/presentations/%s/slides/%d", key, n), nil), 200)
		want := "jpeg"
		if n == 4 {
			// A figure stays a PNG: its lines and type sharp.
			want = "png"
		}
		if !bytes.Contains(svg.raw, []byte(`href="data:image/`+want+`;base64,`)) {
			t.Errorf("slide %d embeds no %s picture", n, want)
		}
	}
	// The .pptx carries them as pictures, the figure with its SVG, the
	// sources slide's links.
	file := must(t, al.do("GET", "/api/v1/copilot/presentations/"+key+"/file", nil), 200)
	z, err := zip.NewReader(bytes.NewReader(file.raw), int64(len(file.raw)))
	if err != nil {
		t.Fatal(err)
	}
	var media, svgs int
	all := ""
	for _, f := range z.File {
		if strings.HasPrefix(f.Name, "ppt/media/") {
			media++
			if strings.HasSuffix(f.Name, ".svg") {
				svgs++
			}
		}
		if strings.HasPrefix(f.Name, "ppt/slides/") {
			r, _ := f.Open()
			b, _ := io.ReadAll(r)
			r.Close()
			all += string(b)
		}
	}
	if media < 5 || svgs != 1 || strings.Count(all, "<p:pic>") != 4 || !strings.Contains(all, "svgBlip") {
		t.Errorf("%d media, %d svg, %d pictures", media, svgs, strings.Count(all, "<p:pic>"))
	}

	// Pictures are read as the person: bob's, or a missing one, are refused.
	putPicture(t, bo, "/mine.png", pngOf(t))
	tr = al.ask(tr.chat(), "Make a presentation 'more pictures' with photos in /mine.png")
	if !strings.Contains(e.toolResults(tr.chat()), "no /mine.png") {
		t.Errorf("results %s", e.toolResults(tr.chat()))
	}
}

// pptxSlides are a .pptx's slide parts by number.
func pptxSlides(t *testing.T, data []byte) map[int]string {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[int]string{}
	for _, f := range z.File {
		var n int
		if _, err := fmt.Sscanf(f.Name, "ppt/slides/slide%d.xml", &n); err == nil && strings.HasSuffix(f.Name, ".xml") {
			r, _ := f.Open()
			b, _ := io.ReadAll(r)
			r.Close()
			out[n] = string(b)
		}
	}
	return out
}

// TestCopilotPresentationChanges (P5): changes asked for in the chat
// (a slide written again in another kind, one added, one taken out, a
// picture put beside a slide's bullets) each change that slide alone,
// the others the same to the byte; another theme is a redraw with no
// model call, its figure drawn again in the theme's colours and the old
// drawing let go; a saved file is offered again after a change; another
// person changes nothing.
func TestCopilotPresentationChanges(t *testing.T) {
	needEngine(t)
	e := newCopilotEnv(t)
	e.runJobs()
	e.user("root", true, "user")
	ad := e.client()
	must(t, ad.signin("root", pw), 200)
	must(t, ad.do("PUT", "/api/v1/admin/copilot/image-model", map[string]string{"model": llmtest.ImageModel}), 200)
	al, _ := e.person("alice")
	bo, _ := e.person("bob")
	// Made pictures are off until a person turns them on.
	must(t, al.do("PUT", "/api/v1/me/copilot", map[string]any{"makePictures": true}), 200)

	tr := al.ask(0, "Make a presentation 'leaf pictures'")
	chat := tr.chat()
	key, _ := stepView(t, tr, "make_presentation")["presentation"].(string)
	if v := waitMade(t, al, key); v.Status != "done" || v.Outline[3].Kind != "figure" {
		t.Fatalf("made %+v", v)
	}
	must(t, al.do("POST", "/api/v1/copilot/presentations/"+key+"/save", map[string]string{}), 200)
	file := func() []byte {
		return must(t, al.do("GET", "/api/v1/copilot/presentations/"+key+"/file", nil), 200).raw
	}
	before := pptxSlides(t, file())
	calls := len(e.llm.Requests())

	// Slide 5 (a timeline) written again as stats: one slide call.
	tr = al.ask(chat, "Change slide 5: 'make it stats'")
	if !strings.Contains(e.toolResults(chat), "5. stats") {
		t.Fatalf("results %s", e.toolResults(chat))
	}
	slideCalls := 0
	for _, r := range e.llm.Requests()[calls:] {
		if strings.HasPrefix(r.Messages[0].Text(), llmtest.PresentationSystem) {
			slideCalls++
		}
	}
	if slideCalls != 1 {
		t.Errorf("%d slide calls for one slide", slideCalls)
	}
	after := pptxSlides(t, file())
	for n, xml := range before {
		if n != 5 && after[n] != xml {
			t.Errorf("slide %d changed", n)
		}
	}
	if after[5] == before[5] {
		t.Error("slide 5 is the same")
	}
	v := presentation(t, al, key)
	if v.Saved != nil || v.Outline[4].Kind != "stats" {
		t.Errorf("after the change: saved %v, slide 5 %s", v.Saved, v.Outline[4].Kind)
	}

	// Added after 2, then taken out: the rest as they were.
	al.ask(chat, "Add a slide after 2: 'a timeline of leaves'")
	if v := presentation(t, al, key); len(v.Outline) != 7 || v.Outline[2].Kind != "timeline" {
		t.Fatalf("added: %+v", v.Outline)
	}
	al.ask(chat, "Remove slide 3 please")
	if v := presentation(t, al, key); len(v.Outline) != 6 {
		t.Fatalf("removed: %+v", v.Outline)
	}

	// Slide 6 is a comparison: no room for a picture, said in words.
	images := len(e.llm.ImageCalls())
	al.ask(chat, "Put a picture on slide 6: 'a leaf'")
	if !strings.Contains(e.toolResults(chat), "no room for a picture") {
		t.Errorf("results %s", e.toolResults(chat))
	}
	// Slide 3, the made picture: changed as asked (an edit of it).
	al.ask(chat, "Put a picture on slide 3: 'a red leaf' and change its picture")
	got := e.llm.ImageCalls()[images:]
	if len(got) != 1 || !got[0].Edit || got[0].Prompt != "a red leaf" {
		t.Errorf("image calls %+v", got)
	}

	// Pictures are made only with this turn's image model, never the one
	// kept with the presentation: with none now, a picture is refused in
	// words and the image model is not called.
	must(t, ad.do("PUT", "/api/v1/admin/copilot/image-model", map[string]string{"model": ""}), 200)
	images = len(e.llm.ImageCalls())
	al.ask(chat, "Put a picture on slide 3: 'a blue leaf'")
	if !strings.Contains(e.toolResults(chat), "no image model is set up") || len(e.llm.ImageCalls()) != images {
		t.Errorf("a picture made without this turn's image model: %d calls", len(e.llm.ImageCalls())-images)
	}
	must(t, ad.do("PUT", "/api/v1/admin/copilot/image-model", map[string]string{"model": llmtest.ImageModel}), 200)

	// Another theme: no model call; the figure drawn again, the old one let go.
	calls = len(e.llm.Requests())
	figures := func() (n int) {
		_ = e.app.Pool.QueryRow(context.Background(), `SELECT count(*) FROM copilot_presentation_art WHERE kind = 'figure'`).Scan(&n)
		return n
	}
	if figures() != 1 {
		t.Fatalf("%d figures kept", figures())
	}
	r := must(t, al.do("POST", "/api/v1/copilot/presentations/"+key+"/theme", map[string]string{"theme": "night"}), 200)
	if r.body["theme"] != "night" || len(e.llm.Requests()) != calls {
		t.Errorf("theme %v, %d model calls", r.body["theme"], len(e.llm.Requests())-calls)
	}
	if figures() != 1 {
		t.Errorf("%d figures kept after the theme", figures())
	}
	if !strings.Contains(pptxSlides(t, file())[1], `val="0F1B33"`) {
		t.Error("the .pptx is not drawn in the night theme")
	}
	must(t, al.do("POST", "/api/v1/copilot/presentations/"+key+"/theme", map[string]string{"theme": "neon"}), 422)
	must(t, bo.do("POST", "/api/v1/copilot/presentations/"+key+"/theme", map[string]string{"theme": "amber"}), 404)

	// What the slides are, for the model.
	al.ask(chat, "What are the slides now?")
	if !strings.Contains(e.toolResults(chat), "1. title: ") {
		t.Errorf("results %s", e.toolResults(chat))
	}
}

// TestCopilotPresentationGivenUp: a presentation, a report or an
// infographic whose job failed for good says so on its card and keeps
// what was made; one that is made already is left alone.
func TestCopilotPresentationGivenUp(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, _ := e.person("alice")
	for _, c := range []struct{ ask, tool, view, path string }{
		{"Make a presentation 'bees'", "make_presentation", "presentation", "presentations"},
		{"Make an infographic 'bees'", "make_infographic", "infographic", "infographics"},
		{"Make a report about 'bees'", "make_report", "report", "reports"},
	} {
		// No job runner: the job waits, and is given up here by hand.
		tr := al.ask(0, c.ask)
		key, _ := stepView(t, tr, c.tool)[c.view].(string)
		if key == "" {
			t.Fatalf("%s: %s", c.tool, e.toolResults(tr.chat()))
		}
		var job json.RawMessage
		if err := e.app.Pool.QueryRow(ctx, `SELECT payload FROM jobs WHERE kind = $1 ORDER BY id DESC LIMIT 1`, copilot.PresentationKind).Scan(&job); err != nil {
			t.Fatal(err)
		}
		get := func() map[string]any { return must(t, al.do("GET", "/api/v1/copilot/"+c.path+"/"+key, nil), 200).body }
		if v := get(); v["status"] != "building" {
			t.Fatalf("%s before: %v", c.tool, v)
		}
		e.app.Copilot.PresentationFailed(ctx, job, context.DeadlineExceeded)
		v := get()
		if msg, _ := v["error"].(string); v["status"] != "failed" || !strings.Contains(msg, "could not be made") || v["title"] == "" {
			t.Errorf("%s given up: %v", c.tool, v)
		}
		if _, err := e.app.Pool.Exec(ctx, `UPDATE copilot_presentations SET status = 'done' WHERE key = $1`, key); err != nil {
			t.Fatal(err)
		}
		e.app.Copilot.PresentationFailed(ctx, job, context.DeadlineExceeded)
		if v := get(); v["status"] != "done" {
			t.Errorf("%s: one already made was marked %v", c.tool, v["status"])
		}
	}
}
