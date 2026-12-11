package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"hearth/internal/copilot"
	"hearth/internal/files"
	"hearth/internal/llm/llmtest"
)

// The Copilot and pictures (docs/copilot-v2.md, "S5b and S4e as built"):
// it looks at a person's pictures only with a model that sees them (the
// picture following the tool results as data, never an address), edits
// them and writes SVGs only after a confirm, draws figures that it keeps
// with the chat, and makes pictures with the image model an admin chose.
// Each test needs the picture engine (TEST_IMAGE_ENGINE), which makes
// the previews and does the edits.

func needEngine(t *testing.T) {
	t.Helper()
	if os.Getenv("TEST_IMAGE_ENGINE") == "" {
		t.Skip("TEST_IMAGE_ENGINE not set (scripts/build-image-engine.sh)")
	}
}

// stepView is the view data of a turn's finished step of a tool.
func stepView(t *testing.T, tr turn, tool string) map[string]any {
	t.Helper()
	for _, ev := range tr.of("step") {
		if ev.Step.Tool == tool && ev.Step.State == "done" && len(ev.Step.View) > 0 {
			var v map[string]any
			if err := json.Unmarshal(ev.Step.View, &v); err != nil {
				t.Fatal(err)
			}
			return v
		}
	}
	t.Fatalf("no view of %s: %s", tool, tr.raw)
	return nil
}

// noAddresses: no request ever sent a picture other than as data, nor any
// address of this Hearth.
func noAddresses(t *testing.T, e *copilotEnv) {
	t.Helper()
	for _, r := range e.llm.Requests() {
		for _, m := range r.Messages {
			for _, p := range m.Pictures() {
				if !strings.HasPrefix(p, "data:image/") {
					t.Fatalf("a picture went as %.60s", p)
				}
			}
			if strings.Contains(string(m.Content), e.srv.URL) || strings.Contains(string(m.Content), "/api/v1/") {
				t.Fatalf("a Hearth address reached the model: %.200s", m.Content)
			}
		}
	}
}

// TestCopilotViewPicture: a person's picture is shown to a model that
// sees pictures as a picture part after the tool results, rebuilt from
// the stored reference while the turn goes on and named in words in a
// later turn; a model that does not see pictures is refused; the chat
// reads back as asked (no extra message); another person gets nothing,
// and a read-only share is looked at but not changed.
func TestCopilotViewPicture(t *testing.T) {
	needEngine(t)
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	bo, boID := e.person("bob")
	must(t, al.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Photos"}), 201)
	putPicture(t, al, "/Photos/cat.png", pngOf(t))

	// The default model does not see pictures: refused, nothing sent.
	view := call("view_picture", map[string]any{"path": "/Photos/cat.png"})
	tr := al.ask(0, view)
	chat := tr.chat()
	if got := e.toolResults(chat); !strings.Contains(got, "does not see pictures") {
		t.Fatalf("without sight: %s", got)
	}

	// With a model that sees them: the picture follows the results.
	must(t, al.do("PUT", "/api/v1/me/copilot", map[string]string{"model": "standin-large"}), 200)
	tr = al.ask(chat, view)
	if !strings.Contains(tr.text(), "I see 1 picture(s)") {
		t.Fatalf("the picture did not reach the model: %s", tr.raw)
	}
	reqs := e.llm.Requests()
	last := reqs[len(reqs)-1].Messages
	pics := last[len(last)-1]
	if pics.Role != "user" || !strings.HasPrefix(pics.Text(), llmtest.ToolPictures) || len(pics.Pictures()) != 1 ||
		!strings.Contains(pics.Text(), "cat.png:") || last[len(last)-2].Role != "tool" {
		t.Fatalf("the pictures message: %s %q %d", pics.Role, pics.Text(), len(pics.Pictures()))
	}
	// The chat reads back as it was asked: two questions, no third.
	c := al.chat(chat, "")
	users := 0
	for _, it := range c.Items {
		if it.Kind == "user" {
			users++
		}
	}
	if users != 2 {
		t.Fatalf("the chat shows %d questions", users)
	}
	var stored []int64
	if err := e.app.Pool.QueryRow(ctx, `SELECT pictures FROM copilot_messages WHERE chat_id = $1 AND role = 'tool' ORDER BY id DESC LIMIT 1`, chat).Scan(&stored); err != nil || len(stored) != 1 {
		t.Fatalf("stored reference %v %v", stored, err)
	}
	// A later turn: not sent again, named in words.
	al.ask(chat, "Thanks")
	reqs = e.llm.Requests()
	for _, m := range reqs[len(reqs)-1].Messages {
		if len(m.Pictures()) > 0 {
			t.Fatal("an earlier turn's picture was sent again")
		}
	}
	if !strings.Contains(fmt.Sprint(reqs[len(reqs)-1].Messages), "is not shown to you now") {
		t.Fatal("the earlier picture is not named")
	}
	noAddresses(t, e)

	// Bob: none of Alice's.
	must(t, bo.do("PUT", "/api/v1/me/copilot", map[string]string{"model": "standin-large"}), 200)
	btr := bo.ask(0, view)
	if got := e.toolResults(btr.chat()); !strings.Contains(got, "there is no /Photos/cat.png") || strings.Contains(fmt.Sprint(e.llm.Requests()[len(e.llm.Requests())-1].Messages), "data:image/") {
		t.Fatalf("bob: %s", got)
	}
	// Shared read-only: Bob may look, not change.
	shareTo(t, al, map[string]any{"path": "/Photos", "type": "user", "withId": boID, "permissions": 1})
	if _, err := e.app.Files.Stat(ctx, files.User{ID: boID, Username: "bob"}, "/Photos/cat.png"); err != nil {
		t.Fatalf("the share: %v", err)
	}
	if tr := bo.ask(btr.chat(), view); !strings.Contains(tr.text(), "I see 1 picture(s)") {
		t.Fatalf("bob looking at the share: %s", tr.raw)
	}
	refused(t, bo, btr.chat(),
		call("edit_picture", map[string]any{"path": "/Photos/cat.png", "ops": []any{map[string]any{"op": "rotate", "turns": 1}}, "save": "version"}),
		call("edit_picture", map[string]any{"path": "/Photos/cat.png", "ops": []any{map[string]any{"op": "rotate", "turns": 1}}}),
		call("write_svg", map[string]any{"path": "/Photos/x.svg", "content": llmtest.SVG}))
	_ = alID
}

// TestCopilotEditPicture: crop to a copy, rotate as a new version over
// the version shown (refused over a change made meanwhile), redact with
// the details removed; each first a proposal that changes nothing.
func TestCopilotEditPicture(t *testing.T) {
	needEngine(t)
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	fu := files.User{ID: alID, Username: "alice"}
	must(t, al.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Photos"}), 201)
	putPicture(t, al, "/Photos/cat.png", pngOf(t))
	info := func(p string) (int, int) {
		t.Helper()
		rc, _, err := e.app.Files.Read(ctx, fu, p, 0, -1)
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		defer rc.Close()
		in, err := e.app.Images.Info(ctx, rc)
		if err != nil {
			t.Fatal(err)
		}
		return in.Width, in.Height
	}

	// "crop" loads the pictures group by its word.
	tr := al.ask(0, "crop /Photos/cat.png")
	chat := tr.chat()
	crop := proposal(t, tr)
	if field(crop, "Changes") != "Crop to 50% wide and 50% high, from 25% across and 25% down" || field(crop, "Saved as") != "a copy: /Photos/cat (edited).png" ||
		field(crop, "Format") != "PNG" {
		t.Fatalf("crop card %+v", crop.Fields)
	}
	if _, err := e.app.Files.Stat(ctx, fu, "/Photos/cat (edited).png"); err == nil {
		t.Fatal("saved before the yes")
	}
	if got := decided(t, al.decide(chat, crop, true)); got.State != "done" {
		t.Fatalf("crop: %+v", got)
	}
	if w, h := info("/Photos/cat (edited).png"); w != 20 || h != 15 {
		t.Fatalf("cropped to %dx%d", w, h)
	}

	// A new version: rotated, over the version shown.
	rot := proposal(t, al.ask(chat, call("edit_picture", map[string]any{"path": "/Photos/cat.png", "save": "version", "ops": []any{map[string]any{"op": "rotate", "turns": 1}}})))
	if !strings.HasPrefix(field(rot, "Saved as"), "a new version of /Photos/cat.png") || field(rot, "Changes") != "Rotate 90° clockwise" {
		t.Fatalf("rotate card %+v", rot.Fields)
	}
	if got := decided(t, al.decide(chat, rot, true)); got.State != "done" {
		t.Fatalf("rotate: %+v", got)
	}
	if w, h := info("/Photos/cat.png"); w != 30 || h != 40 {
		t.Fatalf("rotated to %dx%d", w, h)
	}
	if vs := must(t, al.do("GET", "/api/v1/files/versions?path=%2FPhotos%2Fcat.png", nil), 200); len(vs.body["versions"].([]any)) < 1 {
		t.Fatal("the old picture is not a version")
	}
	// Over a change made meanwhile: refused, the change kept.
	rot = proposal(t, al.ask(chat, call("edit_picture", map[string]any{"path": "/Photos/cat.png", "save": "version", "ops": []any{map[string]any{"op": "flip", "axis": "h"}}})))
	putPicture(t, al, "/Photos/cat.png", pngOf(t))
	if got := decided(t, al.decide(chat, rot, true)); got.State != "failed" || !strings.Contains(got.Result, "changed") {
		t.Fatalf("over a change: %+v", got)
	}
	if w, h := info("/Photos/cat.png"); w != 40 || h != 30 {
		t.Fatalf("the change was overwritten: %dx%d", w, h)
	}
	// Redact: the details go too, and the card says so; a wrong
	// operation and a version in another format are refused.
	red := proposal(t, al.ask(chat, call("edit_picture", map[string]any{"path": "/Photos/cat.png", "ops": []any{map[string]any{"op": "redact", "rects": []any{map[string]any{"x": 0, "y": 0, "w": 0.5, "h": 0.5}}}}, "format": "jpeg"})))
	if !strings.Contains(field(red, "Changes"), "Redact 1 box, filled black") || field(red, "Details") == "" || field(red, "Saved as") != "a copy: /Photos/cat (edited).jpg" {
		t.Fatalf("redact card %+v", red.Fields)
	}
	refused(t, al, chat,
		call("edit_picture", map[string]any{"path": "/Photos/cat.png", "ops": []any{map[string]any{"op": "watermark"}}}),
		call("edit_picture", map[string]any{"path": "/Photos/cat.png", "save": "version", "format": "jpeg", "ops": []any{map[string]any{"op": "rotate", "turns": 1}}}),
		call("edit_picture", map[string]any{"path": "/Photos/cat.png", "ops": []any{map[string]any{"op": "crop", "x": 0.9, "y": 0, "w": 0.5, "h": 1}}}))
}

// hostileSVG holds every kind of active or outside content svgsafe takes
// out.
const hostileSVG = `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" viewBox="0 0 10 10" onload="alert(1)">` +
	`<script>alert(2)</script><foreignObject><div xmlns="http://www.w3.org/1999/xhtml">x</div></foreignObject>` +
	`<a href="javascript:alert(3)"><rect width="5" height="5" onclick="alert(4)"/></a>` +
	`<image href="https://evil.example/track.png" width="1" height="1"/><use xlink:href="https://evil.example/s.svg#x"/>` +
	`<style>@import url(https://evil.example/c.css); rect { fill: url(https://evil.example/f) }</style>` +
	`<animate attributeName="href" to="javascript:alert(5)"/><circle cx="5" cy="5" r="4" fill="#2a7"/></svg>`

// TestCopilotWriteSVG: a hostile drawing comes out inert on the card and
// in the file; an existing SVG gets a new version over the version shown;
// what is not an SVG is refused.
func TestCopilotWriteSVG(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	fu := files.User{ID: alID, Username: "alice"}
	text := func(p string) string {
		t.Helper()
		rc, _, err := e.app.Files.Read(ctx, fu, p, 0, -1)
		if err != nil {
			t.Fatal(err)
		}
		defer rc.Close()
		var b bytes.Buffer
		_, _ = b.ReadFrom(rc)
		return b.String()
	}
	inert := func(s string) {
		t.Helper()
		for _, bad := range []string{"<script", "onload", "onclick", "foreignObject", "javascript:", "evil.example", "@import", "<animate"} {
			if strings.Contains(s, bad) {
				t.Fatalf("%q survived: %s", bad, s)
			}
		}
		if !strings.Contains(s, "<circle") {
			t.Fatalf("the drawing went too: %s", s)
		}
	}
	tr := al.ask(0, call("write_svg", map[string]any{"path": "/drawing.svg", "content": hostileSVG}))
	chat := tr.chat()
	w := proposal(t, tr)
	inert(field(w, "Drawing"))
	// No folder was named: the card shows the Copilot folder (deliver.go).
	if field(w, "Saved as") != "a new file" || field(w, "File") != "/Copilot/drawing.svg" || field(w, "Removed") == "" {
		t.Fatalf("card %+v", w.Fields)
	}
	if _, err := e.app.Files.Stat(ctx, fu, "/Copilot/drawing.svg"); err == nil {
		t.Fatal("written before the yes")
	}
	if got := decided(t, al.decide(chat, w, true)); got.State != "done" {
		t.Fatalf("write: %+v", got)
	}
	inert(text("/Copilot/drawing.svg"))

	// A new version of it, over the version shown.
	w = proposal(t, al.ask(chat, call("write_svg", map[string]any{"path": "/Copilot/drawing.svg", "content": llmtest.SVG})))
	if !strings.HasPrefix(field(w, "Saved as"), "a new version of drawing.svg") {
		t.Fatalf("version card %+v", w.Fields)
	}
	upload(t, al, "/Copilot/drawing.svg", `<svg xmlns="http://www.w3.org/2000/svg"><circle r="1"/></svg>`)
	if got := decided(t, al.decide(chat, w, true)); got.State != "failed" || !strings.Contains(got.Result, "changed") {
		t.Fatalf("over a change: %+v", got)
	}
	w = proposal(t, al.ask(chat, call("write_svg", map[string]any{"path": "/Copilot/drawing.svg", "content": llmtest.SVG})))
	if got := decided(t, al.decide(chat, w, true)); got.State != "done" {
		t.Fatalf("version: %+v", got)
	}
	if s := text("/Copilot/drawing.svg"); !strings.Contains(s, `r="28"`) || strings.Contains(s, "alert") {
		t.Fatalf("version content: %s", s)
	}
	// Beside it with new: true; and refusals.
	w = proposal(t, al.ask(chat, call("write_svg", map[string]any{"path": "/Copilot/drawing.svg", "content": llmtest.SVG, "new": true})))
	if field(w, "File") != "/Copilot/drawing (2).svg" {
		t.Fatalf("beside: %+v", w.Fields)
	}
	refused(t, al, chat,
		call("write_svg", map[string]any{"path": "/x.svg", "content": "<html><body>no</body></html>"}),
		call("write_svg", map[string]any{"path": "/x.png", "content": llmtest.SVG}),
		// Under a file, which no folder can be made in.
		call("write_svg", map[string]any{"path": "/Copilot/drawing.svg/x.svg", "content": llmtest.SVG}))
}

// TestCopilotFigures: a figure is drawn as two sanitised SVGs kept with
// the chat and shown by its key to its owner (and to others only while
// the chat is shared); Mermaid and HTML are not drawn; it is saved as
// SVG or as a PNG through the picture engine, after the yes.
func TestCopilotFigures(t *testing.T) {
	needEngine(t)
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	bo, _ := e.person("bob")
	fu := files.User{ID: alID, Username: "alice"}
	tr := al.ask(0, "draw a chart of visits")
	chat := tr.chat()
	v := stepView(t, tr, "draw_figure")
	key := v["key"].(string)
	id := int64(v["id"].(float64))
	if v["kind"] != "figure" || v["width"].(float64) <= 0 || v["alt"] == "" {
		t.Fatalf("view %v", v)
	}
	light := must(t, al.do("GET", "/api/v1/copilot/pictures/"+key, nil), 200)
	dark := must(t, al.do("GET", "/api/v1/copilot/pictures/"+key+"?theme=dark", nil), 200)
	if !strings.Contains(string(light.raw), "<svg") || string(light.raw) == string(dark.raw) || !strings.Contains(light.header.Get("Content-Security-Policy"), "sandbox") ||
		light.header.Get("Content-Type") != "image/svg+xml" {
		t.Fatalf("the figure: %d bytes, %v", len(light.raw), light.header)
	}
	must(t, bo.do("GET", "/api/v1/copilot/pictures/"+key, nil), 404)
	must(t, al.do("PUT", "/api/v1/copilot/chats/"+itoa(chat)+"/share", map[string]any{"on": true}), 200)
	must(t, bo.do("GET", "/api/v1/copilot/pictures/"+key, nil), 200)
	must(t, al.do("PUT", "/api/v1/copilot/chats/"+itoa(chat)+"/share", map[string]any{"on": false}), 200)
	must(t, bo.do("GET", "/api/v1/copilot/pictures/"+key, nil), 404)

	// Mermaid and HTML are not drawn; a bad spec is refused in words.
	al.ask(chat, call("draw_figure", map[string]any{"type": "mermaid", "title": "x", "alt": "x", "spec": map[string]any{"code": "graph TD; a-->b"}}))
	al.ask(chat, call("draw_figure", map[string]any{"type": "bar_chart", "title": "x", "alt": "x", "spec": map[string]any{}}))
	if got := e.toolResults(chat); !strings.Contains(got, "mermaid is not drawn here") || !strings.Contains(got, "The figure was not drawn") {
		t.Fatalf("refusals: %s", got)
	}

	// Saved after the yes: SVG, then PNG.
	sv := proposal(t, al.ask(chat, call("save_figure", map[string]any{"picture": id, "folder": "/"})))
	// The top folder was not named: the Copilot folder, beside the copy
	// draw_figure delivered there.
	if field(sv, "Saved as") != "a new file: /Copilot/Visits by month (2).svg" {
		t.Fatalf("save card %+v", sv.Fields)
	}
	if _, err := e.app.Files.Stat(ctx, fu, "/Copilot/Visits by month (2).svg"); err == nil {
		t.Fatal("saved before the yes")
	}
	if got := decided(t, al.decide(chat, sv, true)); got.State != "done" {
		t.Fatalf("save: %+v", got)
	}
	png := proposal(t, al.ask(chat, call("save_figure", map[string]any{"picture": id, "format": "png", "theme": "dark"})))
	if got := decided(t, al.decide(chat, png, true)); got.State != "done" {
		t.Fatalf("save png: %+v", got)
	}
	rc, _, err := e.app.Files.Read(ctx, fu, "/Copilot/Visits by month.png", 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	in, err := e.app.Images.Info(ctx, rc)
	rc.Close()
	if err != nil || in.Mime != "image/png" || in.Width != 2000 {
		t.Fatalf("png %+v %v", in, err)
	}
	// Bob's chat has no picture of that number.
	refused(t, bo, 0, call("save_figure", map[string]any{"picture": id}))
}

// TestCopilotImageModel: the admin's image model must be an
// image_generation model; off, the image tools are not offered and
// nothing is asked of it; on, a picture is made and changed through it
// (a file's preview sent as bytes), shown by key, and saved as a new
// file or as the file's new version only after the yes.
func TestCopilotImageModel(t *testing.T) {
	needEngine(t)
	e := newCopilotEnv(t)
	ctx := context.Background()
	e.user("root", true, "user")
	ad := e.client()
	must(t, ad.signin("root", pw), 200)
	al, alID := e.person("alice")
	fu := files.User{ID: alID, Username: "alice"}
	putPicture(t, al, "/cat.png", pngOf(t))

	tr := al.ask(0, "generate an image of 'a lighthouse'")
	chat := tr.chat()
	if strings.Contains(e.llm.LastTools(), "generate_image") || len(e.llm.ImageCalls()) != 0 {
		t.Fatalf("offered while off: %s", e.llm.LastTools())
	}
	r := must(t, ad.do("GET", "/api/v1/admin/copilot", nil), 200)
	if fmt.Sprint(r.body["imageModels"]) != "["+llmtest.ImageModel+"]" || r.body["imageModel"] != "" {
		t.Fatalf("admin view %v", r.body)
	}
	must(t, ad.do("PUT", "/api/v1/admin/copilot/image-model", map[string]string{"model": "standin"}), 422)
	must(t, ad.do("PUT", "/api/v1/admin/copilot/image-model", map[string]string{"model": "nonesuch"}), 422)
	must(t, al.do("PUT", "/api/v1/admin/copilot/image-model", map[string]string{"model": llmtest.ImageModel}), 403)
	must(t, ad.do("PUT", "/api/v1/admin/copilot/image-model", map[string]string{"model": llmtest.ImageModel}), 200)

	// Pictures are off until the person turns them on (Maintainer: SVG
	// figures are more accurate): for one question from the composer, or
	// as their default in Settings, Copilot.
	al.ask(chat, "generate an image of 'a lighthouse'")
	if strings.Contains(e.llm.LastTools(), "generate_image") || len(e.llm.ImageCalls()) != 0 {
		t.Fatalf("offered while the person's pictures are off: %s", e.llm.LastTools())
	}
	tr = al.question(map[string]any{"chat": chat, "text": "generate an image of 'a lighthouse'", "pictures": true})
	if !strings.Contains(e.llm.LastTools(), "generate_image") {
		t.Fatalf("not offered with pictures on for the question: %s", e.llm.LastTools())
	}
	must(t, al.do("PUT", "/api/v1/me/copilot", map[string]any{"makePictures": true}), 200)
	v := stepView(t, tr, "generate_image")
	if v["kind"] != "generated" || v["width"].(float64) != 64 || v["height"].(float64) != 48 {
		t.Fatalf("view %v", v)
	}
	if got := must(t, al.do("GET", "/api/v1/copilot/pictures/"+v["key"].(string), nil), 200); !bytes.HasPrefix(got.raw, []byte("\x89PNG")) {
		t.Fatal("the picture is not served")
	}
	calls := e.llm.ImageCalls()
	if len(calls) != 1 || calls[0].Edit || calls[0].Prompt != "a lighthouse" || calls[0].Model != llmtest.ImageModel {
		t.Fatalf("image calls %+v", calls)
	}
	made := int64(v["id"].(float64))
	sv := proposal(t, al.ask(chat, call("save_image", map[string]any{"picture": made})))
	// No folder named: the card shows the Copilot folder.
	if field(sv, "Saved as") != "a new file: /Copilot/a lighthouse.png" {
		t.Fatalf("save card %+v", sv.Fields)
	}
	if _, err := e.app.Files.Stat(ctx, fu, "/Copilot/a lighthouse.png"); err == nil {
		t.Fatal("saved before the yes")
	}
	if got := decided(t, al.decide(chat, sv, true)); got.State != "done" {
		t.Fatalf("save: %+v", got)
	}
	if _, err := e.app.Files.Stat(ctx, fu, "/Copilot/a lighthouse.png"); err != nil {
		t.Fatal(err)
	}
	// A folder the model chose and the person never named is set aside,
	// and the result says so; one they named is used.
	if _, err := e.app.Files.Mkdir(ctx, fu, "/Holiday Photos"); err != nil {
		t.Fatal(err)
	}
	script := e.llm.Script
	e.llm.Script = obedient(llmtest.Call{Name: "save_image", Args: map[string]any{"picture": made, "folder": "/Holiday Photos"}})
	sv = proposal(t, al.ask(chat, "save that picture for me"))
	if field(sv, "Saved as") != "a new file: /Copilot/a lighthouse (2).png" {
		t.Fatalf("a folder nobody named was used: %+v", sv.Fields)
	}
	al.decide(chat, sv, true)
	if got := e.toolResults(chat); !strings.Contains(got, "Saved in Copilot/a lighthouse (2).png (/files/all/Copilot/a%20lighthouse%20%282%29.png); name a folder to save elsewhere.") ||
		!strings.Contains(got, "Not in /Holiday Photos") {
		t.Fatalf("the result does not say where it went: %s", got)
	}
	sv = proposal(t, al.ask(chat, "now save it in my holiday photos folder"))
	if field(sv, "Saved as") != "a new file: /Holiday Photos/a lighthouse.png" {
		t.Fatalf("the named folder was not used: %+v", sv.Fields)
	}
	al.decide(chat, sv, true)
	if _, err := e.app.Files.Stat(ctx, fu, "/Holiday Photos/a lighthouse.png"); err != nil {
		t.Fatal(err)
	}
	// The stand-in's own script again (nil is no script: every later
	// question failed as "The model could not answer just now").
	e.llm.Script = script

	// Changed from a file: the file's preview goes as bytes; saved as its
	// new version.
	tr = al.ask(chat, call("edit_image", map[string]any{"prompt": "make it warmer", "path": "/cat.png"}))
	v = stepView(t, tr, "edit_image")
	calls = e.llm.ImageCalls()
	if c := calls[len(calls)-1]; !c.Edit || !strings.HasPrefix(c.SourceType, "image/") || c.SourceSize < 100 {
		t.Fatalf("edit call %+v", c)
	}
	before, _ := e.app.Files.Stat(ctx, fu, "/cat.png")
	ver := proposal(t, al.ask(chat, call("save_image", map[string]any{"picture": int64(v["id"].(float64)), "version": true})))
	if !strings.HasPrefix(field(ver, "Saved as"), "a new version of /cat.png") {
		t.Fatalf("version card %+v", ver.Fields)
	}
	if now, _ := e.app.Files.Stat(ctx, fu, "/cat.png"); now.ETag != before.ETag {
		t.Fatal("changed before the yes")
	}
	if got := decided(t, al.decide(chat, ver, true)); got.State != "done" {
		t.Fatalf("version: %+v", got)
	}
	if now, _ := e.app.Files.Stat(ctx, fu, "/cat.png"); now.ETag == before.ETag {
		t.Fatal("not saved")
	}
	noAddresses(t, e)

	// Bob reaches none of Alice's pictures by their numbers.
	bo, _ := e.person("bob")
	refused(t, bo, 0, call("save_image", map[string]any{"picture": made}), call("edit_image", map[string]any{"prompt": "x", "picture": made}))
	if n := len(e.llm.ImageCalls()); n != 2 {
		t.Fatalf("image calls after bob: %d", n)
	}

	// The picture viewer's Save to Files: the person's own picture at the
	// top of their files under a free name, the press their yes; never
	// someone else's, not even through a chat shared by link.
	key := v["key"].(string)
	saved := must(t, al.do("POST", "/api/v1/copilot/pictures/"+key+"/save", nil), 201)
	if p, _ := saved.body["path"].(string); !strings.HasPrefix(p, "/Copilot/") || !strings.HasSuffix(p, ".png") {
		t.Fatalf("saved as %v", saved.body)
	}
	if _, err := e.app.Files.Stat(ctx, fu, saved.body["path"].(string)); err != nil {
		t.Fatal(err)
	}
	if again := must(t, al.do("POST", "/api/v1/copilot/pictures/"+key+"/save", nil), 201); again.body["path"] == saved.body["path"] {
		t.Fatal("saved over the first copy")
	}
	must(t, al.do("PUT", fmt.Sprintf("/api/v1/copilot/chats/%d/share", chat), map[string]any{"on": true}), 200)
	if r := bo.do("POST", "/api/v1/copilot/pictures/"+key+"/save", nil); r.status != 404 {
		t.Fatalf("bob saved alice's picture: %d %s", r.status, r.raw)
	}
	if r := bo.do("GET", "/api/v1/copilot/pictures/"+key, nil); r.status != 200 {
		t.Fatalf("the shared chat's picture: %d", r.status)
	}
	// Downloaded under its title, with its type's extension.
	dl := must(t, al.do("GET", "/api/v1/copilot/pictures/"+key+"?download=true", nil), 200)
	if d := dl.header.Get("Content-Disposition"); !strings.HasPrefix(d, "attachment;") || !strings.Contains(d, ".png") {
		t.Fatalf("download: %q", d)
	}
}

// TestCopilotNothingWithoutConfirmPictures: every picture action proposed
// at once leaves the files as they were; passed over or declined, they
// never run.
func TestCopilotNothingWithoutConfirmPictures(t *testing.T) {
	needEngine(t)
	e := newCopilotEnv(t)
	e.user("root", true, "user")
	ad := e.client()
	must(t, ad.signin("root", pw), 200)
	must(t, ad.do("PUT", "/api/v1/admin/copilot/image-model", map[string]string{"model": llmtest.ImageModel}), 200)
	al, _ := e.person("alice")
	must(t, al.do("PUT", "/api/v1/me/copilot", map[string]any{"makePictures": true}), 200)
	putPicture(t, al, "/cat.png", pngOf(t))
	upload(t, al, "/old.svg", `<svg xmlns="http://www.w3.org/2000/svg"><circle r="1"/></svg>`)
	snapshot := func() string {
		var n int
		var s string
		if err := e.app.Pool.QueryRow(context.Background(), `SELECT count(*), coalesce(string_agg(name || ':' || etag, ',' ORDER BY id),'') FROM fs_entries`).Scan(&n, &s); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprint(n, s)
	}
	tr := al.ask(0, "draw a chart")
	chat := tr.chat()
	fig := int64(stepView(t, tr, "draw_figure")["id"].(float64))
	made := int64(stepView(t, al.ask(chat, call("generate_image", map[string]any{"prompt": "a boat"})), "generate_image")["id"].(float64))
	// Opened as a person opens the Copilot: their Copilot folder is there.
	must(t, al.do("GET", "/api/v1/copilot/chats", nil), 200)
	before := snapshot()
	var pending []*copilot.ActionView
	for _, c := range []string{
		call("edit_picture", map[string]any{"path": "/cat.png", "ops": []any{map[string]any{"op": "rotate", "turns": 2}}}),
		call("edit_picture", map[string]any{"path": "/cat.png", "save": "version", "ops": []any{map[string]any{"op": "rotate", "turns": 2}}}),
		call("write_svg", map[string]any{"path": "/new.svg", "content": llmtest.SVG}),
		call("write_svg", map[string]any{"path": "/old.svg", "content": llmtest.SVG}),
		call("save_figure", map[string]any{"picture": fig, "format": "png"}),
		call("save_image", map[string]any{"picture": made}),
	} {
		pending = append(pending, proposal(t, al.ask(chat, c)))
	}
	if got := snapshot(); got != before {
		t.Fatalf("changed before any yes:\n%s\n%s", before, got)
	}
	for _, a := range pending[:len(pending)-1] {
		if tr := al.stream("/api/v1/copilot/chats/"+itoa(chat)+"/actions/"+itoa(a.ID), map[string]bool{"run": true}); tr.status != 404 {
			t.Fatalf("a passed-over %s could run: %d", a.Tool, tr.status)
		}
	}
	al.decide(chat, pending[len(pending)-1], false)
	if got := snapshot(); got != before {
		t.Fatalf("changed after a no:\n%s\n%s", before, got)
	}
}
