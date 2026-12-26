package httpapi_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/confined/jailtest"
	"hearth/internal/ocrengine/ocrtest"
	"hearth/internal/pdfengine/pdftest"
)

// pdfEnv is a test server with the PDF engine (TEST_PDF_ENGINE, built by
// scripts/build-pdf-engine.sh); the PDF tests skip without it.
func pdfEnv(t *testing.T) *env {
	t.Helper()
	engine := os.Getenv("TEST_PDF_ENGINE")
	if engine == "" {
		t.Skip("TEST_PDF_ENGINE not set (scripts/build-pdf-engine.sh)")
	}
	return newEnv(t, func(c *config.Config) {
		c.PDF = config.PDF{Engine: engine, Limiter: jailtest.Program(t), Workers: 2, Timeout: 2 * time.Minute,
			MemoryMB: 2048}
		c.OCR = ocrConfig(t)
	})
}

// ocrConfig is the recognition helper the environment names
// (ocrtest.Paths), or none.
func ocrConfig(t *testing.T) config.OCR {
	helper, models := ocrtest.Paths()
	if helper == "" {
		return config.OCR{}
	}
	return config.OCR{Helper: helper, ModelsDir: models, Limiter: jailtest.Program(t), Workers: 2, Threads: 2, Timeout: 3 * time.Minute, MemoryMB: 2048}
}

// num reads a JSON number field as int64.
func pnum(v any) int64 { f, _ := v.(float64); return int64(f) }

// newPDF makes a PDF from text through the API and returns its id.
func newPDF(t *testing.T, c *client, folder, name, text string) int64 {
	t.Helper()
	r := must(t, c.do("POST", "/api/v1/pdf/new", map[string]any{"folder": folder, "name": name, "from": "text", "text": text}), 200)
	return pnum(r.body["id"])
}

// download fetches a file's bytes by path.
func download(t *testing.T, c *client, p string) []byte {
	t.Helper()
	res, b := c.raw("GET", "/api/v1/files/content?path="+q(p), nil, nil)
	if res.StatusCode != 200 {
		t.Fatalf("download %s: %d %s", p, res.StatusCode, b)
	}
	return b
}

func info(t *testing.T, c *client, id int64) resp {
	t.Helper()
	return must(t, c.do("GET", fmt.Sprintf("/api/v1/pdf/%d", id), nil), 200)
}

// picturePages makes a PDF from a lying and a standing picture on A4 with
// a 20 mm edge, in the order given, and reads the pages back as pictures:
// each sheet lies as its picture does, the edge is empty, and the picture
// fills what is left one way.
func picturePages(t *testing.T, c *client) {
	t.Helper()
	ids := []int64{}
	for _, p := range []struct {
		name string
		w, h int
		fill color.RGBA
	}{{"/Docs/wide.png", 300, 150, color.RGBA{200, 0, 0, 255}}, {"/Docs/tall.png", 100, 400, color.RGBA{0, 0, 200, 255}}} {
		m := image.NewRGBA(image.Rect(0, 0, p.w, p.h))
		draw.Draw(m, m.Bounds(), image.NewUniform(p.fill), image.Point{}, draw.Src)
		var b bytes.Buffer
		if err := png.Encode(&b, m); err != nil {
			t.Fatal(err)
		}
		c.put(p.name, b.String())
		ids = append(ids, pnum(must(t, c.do("GET", "/api/v1/files/stat?path="+q(p.name), nil), 200).body["id"]))
	}
	id := pnum(must(t, c.do("POST", "/api/v1/pdf/new", map[string]any{"folder": "/Docs", "name": "Pictures", "from": "images", "images": ids, "paper": "a4", "margin": 20}), 200).body["id"])
	near := func(got, want int) bool { return got >= want-2 && got <= want+2 }
	white := func(m image.Image, x, y int) bool {
		r, g, b, _ := m.At(x, y).RGBA()
		return r > 0xf000 && g > 0xf000 && b > 0xf000
	}
	// At 72 dpi a pixel is a point: 20 mm is 57 of them.
	for page, want := range map[int]image.Point{1: {842, 595}, 2: {595, 842}} {
		r := must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/to-images", id), map[string]any{"format": "png", "dpi": 72, "pages": []int{page}}), 200)
		m, err := png.Decode(bytes.NewReader(download(t, c, r.body["path"].(string))))
		if err != nil {
			t.Fatal(err)
		}
		b := m.Bounds()
		if !near(b.Dx(), want.X) || !near(b.Dy(), want.Y) {
			t.Fatalf("page %d is %v, want %v", page, b.Max, want)
		}
		mid := image.Pt(b.Dx()/2, b.Dy()/2)
		// The wide picture reaches the side edges, the tall one the top.
		edge, inside := image.Pt(50, mid.Y), image.Pt(64, mid.Y)
		if page == 2 {
			edge, inside = image.Pt(mid.X, 50), image.Pt(mid.X, 64)
		}
		if !white(m, edge.X, edge.Y) || white(m, inside.X, inside.Y) || white(m, mid.X, mid.Y) {
			t.Fatalf("page %d: edge white %v, inside white %v, middle white %v", page, white(m, edge.X, edge.Y), white(m, inside.X, inside.Y), white(m, mid.X, mid.Y))
		}
	}
}

// TestPDFBlockEdit is the in-place text editor's server side: a block
// rewritten as an incremental update (the earlier bytes untouched), a
// block that changed meanwhile refused, a letter the font lacks asked
// about, the editor's background picture, and undo back to the exact
// bytes before.
func TestPDFBlockEdit(t *testing.T) {
	e := pdfEnv(t)
	e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	id := newPDF(t, c, "/", "Note", "A short note.\n\nSigned in Lagos.")
	before := download(t, c, "/Note.pdf")
	etag := info(t, c, id).body["etag"].(string)
	type para struct {
		Paragraph  int    `json:"paragraph"`
		EditorText string `json:"editor_text"`
	}
	var list struct {
		Paragraphs []para `json:"paragraphs"`
	}
	paras := must(t, c.do("GET", fmt.Sprintf("/api/v1/pdf/%d/paragraphs?page=1", id), nil), 200)
	if err := json.Unmarshal(paras.raw, &list); err != nil {
		t.Fatal(err)
	}
	k := slices.IndexFunc(list.Paragraphs, func(p para) bool { return strings.Contains(p.EditorText, "Lagos") })
	if k < 0 {
		t.Fatalf("paragraphs: %s", paras.raw)
	}
	n, was := list.Paragraphs[k].Paragraph, list.Paragraphs[k].EditorText
	edit := func(text, before string, substitute bool) resp {
		return c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", id), map[string]any{"etag": etag, "ops": []map[string]any{
			{"op": "edit_block", "page": 1, "paragraph": n, "before": before, "text": text, "substitute": substitute},
		}})
	}
	if r := edit("Signed in Abuja.", "Some other text", false); r.status != 409 || !strings.Contains(string(r.raw), "block_moved") {
		t.Fatalf("a block that changed: %d %s", r.status, r.raw)
	}
	if r := edit("Signed in Łódź.", was, false); r.status != 409 || !strings.Contains(string(r.raw), "missing_glyphs") {
		t.Fatalf("a letter the font lacks: %d %s", r.status, r.raw)
	}
	r := must(t, edit("Signed in Abuja.", was, false), 200)
	after := download(t, c, "/Note.pdf")
	if !bytes.HasPrefix(after, before) {
		t.Fatal("the edit is not an incremental update: the earlier bytes changed")
	}
	if got := pdftest.Text(t, after); !strings.Contains(got, "Signed in Abuja.") || strings.Contains(got, "Lagos") {
		t.Fatalf("edited text: %q", got)
	}
	undo, ok := r.body["undo"].(map[string]any)
	if !ok || pnum(undo["length"]) != int64(len(before)) {
		t.Fatalf("undo: %s", r.raw)
	}
	res, png := c.raw("GET", fmt.Sprintf("/api/v1/pdf/%d/background?page=1&paragraph=%d&dpi=72", id, n), nil, nil)
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/png" || !bytes.HasPrefix(png, []byte("\x89PNG")) {
		t.Fatalf("background: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	etag = r.body["etag"].(string)
	back := must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/undo", id), map[string]any{"etag": etag, "undo": undo}), 200)
	if !bytes.Equal(download(t, c, "/Note.pdf"), before) {
		t.Fatal("undo did not give back the bytes before the edit")
	}
	if r := c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/undo", id), map[string]any{"etag": back.body["etag"], "undo": undo}); r.status != 409 {
		t.Fatalf("undo past the start: %d %s", r.status, r.raw)
	}
}

func TestPDFWorkspaceTools(t *testing.T) {
	e := pdfEnv(t)
	e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	must(t, c.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Docs"}), 201)

	id := newPDF(t, c, "/Docs", "Contract", "Contract between Alpha and Beta\nAccount 4711-0815 is closed.\nWrite to ada@example.org\nSigned in Lagos.")
	in := info(t, c, id)
	if in.body["name"] != "Contract.pdf" || pnum(in.body["pages"]) != 1 || in.body["canEdit"] != true || in.body["canCreate"] != true {
		t.Fatalf("open: %s", in.raw)
	}
	etag := in.body["etag"].(string)

	// Pages: a blank page after the first, turned; one new version.
	r := must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", id), map[string]any{"etag": etag, "ops": []map[string]any{
		{"op": "blank", "at": 2}, {"op": "rotate", "pages": []int{2}, "degrees": 90},
	}}), 200)
	etag2 := r.body["etag"].(string)
	if pnum(info(t, c, id).body["pages"]) != 2 {
		t.Fatal("blank page not added")
	}
	// The old content is a version; a stale etag is refused.
	if v := must(t, c.do("GET", "/api/v1/files/versions?path="+q("/Docs/Contract.pdf"), nil), 200); len(v.body["versions"].([]any)) != 1 {
		t.Fatalf("versions: %s", v.raw)
	}
	must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", id), map[string]any{"etag": etag, "ops": []map[string]any{{"op": "delete", "pages": []int{2}}}}), 412)
	// A change the engine refuses comes back with its reason.
	if r := c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", id), map[string]any{"etag": etag2, "ops": []map[string]any{{"op": "delete", "pages": []int{9}}}}); r.status != 422 {
		t.Fatalf("delete page 9: %d %s", r.status, r.raw)
	}

	// Text edit in place, read back by PDFium.
	paras := must(t, c.do("GET", fmt.Sprintf("/api/v1/pdf/%d/paragraphs?page=1", id), nil), 200)
	if !strings.Contains(string(paras.raw), "Signed in Lagos.") {
		t.Fatalf("paragraphs: %s", paras.raw)
	}
	var listed struct {
		Paragraphs []struct {
			Paragraph  int    `json:"paragraph"`
			EditorText string `json:"editor_text"`
		} `json:"paragraphs"`
	}
	if err := json.Unmarshal(paras.raw, &listed); err != nil {
		t.Fatal(err)
	}
	k := slices.IndexFunc(listed.Paragraphs, func(p struct {
		Paragraph  int    `json:"paragraph"`
		EditorText string `json:"editor_text"`
	}) bool {
		return strings.Contains(p.EditorText, "Lagos")
	})
	if k < 0 {
		t.Fatalf("paragraphs: %s", paras.raw)
	}
	lagosPara := listed.Paragraphs[k]
	// Find and replace across the document is gone (it held an engine slot
	// for minutes on a long PDF): the op is refused.
	must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", id), map[string]any{"etag": etag2, "ops": []map[string]any{
		{"op": "replace", "find": "Lagos", "text": "Abuja"}}}), 422)
	r = must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", id), map[string]any{"etag": etag2, "ops": []map[string]any{
		{"op": "edit_block", "page": 1, "paragraph": lagosPara.Paragraph, "before": lagosPara.EditorText,
			"text": strings.ReplaceAll(lagosPara.EditorText, "Lagos", "Abuja")},
		{"op": "add_text", "page": 1, "point": []float64{72, 300}, "text": "Added note", "size": 12},
		{"op": "add_field", "page": 1, "type": "text", "rect": []float64{72, 400, 300, 420}, "name": "Reviewer"},
	}}), 200)
	etag3 := r.body["etag"].(string)
	// The version just put aside (still "Lagos") is named, so the
	// thinning of versions saved close together keeps it for the
	// comparison below whatever the timing.
	lagos := pnum(must(t, c.do("GET", "/api/v1/files/versions?path="+q("/Docs/Contract.pdf"), nil), 200).body["versions"].([]any)[0].(map[string]any)["id"])
	must(t, c.do("PATCH", fmt.Sprintf("/api/v1/files/versions/%d", lagos), map[string]any{"path": "/Docs/Contract.pdf", "label": "Before Abuja"}), 204)
	got := pdftest.Text(t, download(t, c, "/Docs/Contract.pdf"))
	if !strings.Contains(got, "Abuja") || strings.Contains(got, "Lagos") || !strings.Contains(got, "Added note") {
		t.Fatalf("edited text: %q", got)
	}
	if f := must(t, c.do("GET", fmt.Sprintf("/api/v1/pdf/%d/fields", id), nil), 200); !strings.Contains(string(f.raw), "Reviewer") {
		t.Fatalf("fields: %s", f.raw)
	}

	// Extract, split, merge: new files next to it.
	r = must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/extract", id), map[string]any{"pages": []int{1}}), 200)
	if f := r.body["files"].([]any); len(f) != 1 || f[0].(map[string]any)["name"] != "Contract (pages 1).pdf" {
		t.Fatalf("extract: %s", r.raw)
	}
	r = must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/split", id), map[string]any{"every": 1}), 200)
	parts := r.body["files"].([]any)
	if len(parts) != 2 || parts[1].(map[string]any)["name"] != "Contract (part 2).pdf" {
		t.Fatalf("split: %s", r.raw)
	}
	r = must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/split", id), map[string]any{"ranges": [][2]int{{1, 1}, {1, 2}}}), 200)
	if len(r.body["files"].([]any)) != 2 {
		t.Fatalf("split ranges: %s", r.raw)
	}
	p1, p2 := pnum(parts[0].(map[string]any)["id"]), pnum(parts[1].(map[string]any)["id"])
	r = must(t, c.do("POST", "/api/v1/pdf/merge", map[string]any{"files": []int64{p2, p1, id}, "folder": "/Docs", "name": "Joined"}), 200)
	if pnum(info(t, c, pnum(r.body["id"])).body["pages"]) != 4 {
		t.Fatalf("merge: %s", r.raw)
	}

	// Compress: reports sizes; only a smaller file is kept.
	r = must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/compress", id), map[string]any{"etag": etag3}), 200)
	if pnum(r.body["before"]) == 0 || pnum(r.body["after"]) > pnum(r.body["before"]) {
		t.Fatalf("compress: %s", r.raw)
	}
	etag4 := r.body["doc"].(map[string]any)["etag"].(string)

	// Redaction: preview, then removal into a new file, checked; the
	// original is untouched, the new file holds no trace (PDFium).
	r = must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/redact/preview", id), map[string]any{"find": []string{"4711-0815"}}), 200)
	if f := r.body["found"].([]any); pnum(f[0].(map[string]any)["count"]) != 1 {
		t.Fatalf("preview: %s", r.raw)
	}
	r = must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/redact", id), map[string]any{"find": []string{"4711-0815"}, "patterns": []string{"email"},
		"marks": []map[string]any{{"page": 1, "rect": []float64{60, 290, 300, 315}}}}), 200)
	red := r.body["file"].(map[string]any)
	if red["name"] != "Contract (redacted).pdf" || pnum(r.body["applied"]) < 2 {
		t.Fatalf("redact: %s", r.raw)
	}
	for _, ch := range r.body["checks"].([]any) {
		if pnum(ch.(map[string]any)["found"]) != 0 {
			t.Fatalf("redaction check failed: %s", r.raw)
		}
	}
	redText := pdftest.Text(t, download(t, c, red["path"].(string)))
	if strings.Contains(redText, "4711") || strings.Contains(redText, "0815") || strings.Contains(redText, "Added note") || strings.Contains(redText, "ada@example.org") {
		t.Fatalf("redacted text still readable: %q", redText)
	}
	if !strings.Contains(redText, "Contract between Alpha") {
		t.Fatalf("redaction removed too much: %q", redText)
	}
	if !strings.Contains(pdftest.Text(t, download(t, c, "/Docs/Contract.pdf")), "4711-0815") {
		t.Fatal("the original changed")
	}

	// Export to Word: a .docx (a zip) next to it.
	r = must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/export", id), map[string]any{"format": "docx"}), 200)
	if r.body["name"] != "Contract.docx" || !bytes.HasPrefix(download(t, c, r.body["path"].(string)), []byte("PK")) {
		t.Fatalf("export: %s", r.raw)
	}

	// Compare with the version before the replace: Lagos became Abuja.
	r = must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/compare", id), map[string]any{"version": lagos}), 200)
	if !strings.Contains(string(r.raw), "Lagos") || !strings.Contains(string(r.raw), "Abuja") {
		t.Fatalf("compare: %s", r.raw)
	}

	// Saving what the browser wrote: a PDF only, at the current etag.
	cur := download(t, c, "/Docs/Contract.pdf")
	res, b := c.raw("PUT", fmt.Sprintf("/api/v1/pdf/%d/content?etag=%s", id, q(etag4)), bytes.NewReader([]byte("not a pdf")), nil)
	if res.StatusCode != 422 && res.StatusCode != 400 {
		t.Fatalf("non-PDF save: %d %s", res.StatusCode, b)
	}
	if res, b = c.raw("PUT", fmt.Sprintf("/api/v1/pdf/%d/content?etag=%s", id, q(etag)), bytes.NewReader(cur), nil); res.StatusCode != 412 {
		t.Fatalf("stale save: %d %s", res.StatusCode, b)
	}
	if res, b = c.raw("PUT", fmt.Sprintf("/api/v1/pdf/%d/content?etag=%s", id, q(etag4)), bytes.NewReader(cur), nil); res.StatusCode != 200 {
		t.Fatalf("save: %d %s", res.StatusCode, b)
	}

	// Flatten the form.
	etag5 := info(t, c, id).body["etag"].(string)
	must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", id), map[string]any{"etag": etag5, "ops": []map[string]any{{"op": "flatten"}}}), 200)
	if pnum(info(t, c, id).body["fields"]) != 0 {
		t.Fatal("fields left after flattening")
	}

	// New PDFs: blank, and from a picture; recent lists PDFs only.
	c.put("/Docs/scan.png", string(pdftest.TextPNG(t, "HELLO OCR WORLD", "SEARCHABLE TEXT")))
	img := must(t, c.do("GET", "/api/v1/files/stat?path="+q("/Docs/scan.png"), nil), 200)
	r = must(t, c.do("POST", "/api/v1/pdf/new", map[string]any{"folder": "/Docs", "name": "Scan", "from": "images", "images": []int64{pnum(img.body["id"])}}), 200)
	scan := pnum(r.body["id"])
	picturePages(t, c)
	blank := pnum(must(t, c.do("POST", "/api/v1/pdf/new", map[string]any{"folder": "/Docs", "name": "Blank", "from": "blank", "pages": 3}), 200).body["id"])
	// A PDF that names no title is exported titled by the file's name, not
	// by the engine's working copy "in.pdf".
	r = must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/export", blank), map[string]any{"format": "docx"}), 200)
	if core := zipPart(t, download(t, c, r.body["path"].(string)), "docProps/core.xml"); !strings.Contains(core, "<dc:title>Blank</dc:title>") {
		t.Fatalf("export title: %s", core)
	}
	rec := must(t, c.do("GET", "/api/v1/pdf/recent", nil), 200)
	if strings.Contains(string(rec.raw), "scan.png") || !strings.Contains(string(rec.raw), "Blank.pdf") {
		t.Fatalf("recent: %s", rec.raw)
	}
	rec = must(t, c.do("GET", "/api/v1/pdf/recent?q=blan", nil), 200)
	if list := rec.body["files"].([]any); len(list) != 1 || rec.body["more"] != false || list[0].(map[string]any)["lastAt"] == nil {
		t.Fatalf("recent by name: %s", rec.raw)
	}

	// OCR the picture's PDF: its words become searchable text.
	if helper, _ := ocrtest.Paths(); helper != "" {
		si := info(t, c, scan)
		// Queued (TestRecogniseTextInBackground has the details), then
		// run by the job runner.
		must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/ocr", scan), map[string]any{"etag": si.body["etag"]}), 202)
		e.runJobs()
		deadline := time.Now().Add(3 * time.Minute)
		for got := ""; !strings.Contains(strings.ToUpper(got), "SEARCHABLE"); got = pdftest.Text(t, download(t, c, "/Docs/Scan.pdf")) {
			if time.Now().After(deadline) {
				t.Fatalf("ocr text: %q", got)
			}
			time.Sleep(500 * time.Millisecond)
		}
	}

	// Office to PDF with no office engine set up: refused, plainly
	// (through the engines: officeconvert_test.go).
	c.put("/Docs/a.docx", "x")
	n := must(t, c.do("GET", "/api/v1/files/stat?path="+q("/Docs/a.docx"), nil), 200)
	if r := c.do("POST", "/api/v1/pdf/convert", map[string]any{"file": pnum(n.body["id"])}); r.status != 503 {
		t.Fatalf("convert without an office engine: %d %s", r.status, r.raw)
	}
}

// Who may do what: a read-only share opens and reads but changes nothing
// and makes no files in the owner's folder; a stranger sees nothing.
func TestPDFPermissions(t *testing.T) {
	e := pdfEnv(t)
	e.user("dan", false, "user")
	eve := e.user("eve", false, "user")
	e.user("mal", false, "user")
	d, ev, ml := e.client(), e.client(), e.client()
	must(t, d.signin("dan", pw), 200)
	must(t, ev.signin("eve", pw), 200)
	must(t, ml.signin("mal", pw), 200)
	must(t, d.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Shared"}), 201)
	id := newPDF(t, d, "/Shared", "Plan", "The plan\nPage text")
	shareTo(t, d, map[string]any{"path": "/Shared", "type": "user", "withId": eve.ID, "permissions": 1})

	in := info(t, ev, id)
	if in.body["canEdit"] != false || in.body["canCreate"] != false {
		t.Fatalf("eve's view: %s", in.raw)
	}
	etag := in.body["etag"].(string)
	// Others are asked to sign only by who may share it.
	if own := info(t, d, id); own.body["canShare"] != true || in.body["canShare"] != false {
		t.Fatalf("canShare: dan %v, eve %v", own.body["canShare"], in.body["canShare"])
	}
	must(t, ev.do("GET", fmt.Sprintf("/api/v1/pdf/%d/paragraphs?page=1", id), nil), 200)
	must(t, ev.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", id), map[string]any{"etag": etag, "ops": []map[string]any{{"op": "blank", "at": 1}}}), 403)
	must(t, ev.do("POST", fmt.Sprintf("/api/v1/pdf/%d/compress", id), map[string]any{"etag": etag}), 403)
	must(t, ev.do("POST", fmt.Sprintf("/api/v1/pdf/%d/ocr", id), map[string]any{"etag": etag}), map[bool]int{true: 403, false: 503}[e.app.OCR != nil])
	if res, _ := ev.raw("PUT", fmt.Sprintf("/api/v1/pdf/%d/content?etag=%s", id, q(etag)), strings.NewReader("%PDF-1.7\n"), nil); res.StatusCode != 403 {
		t.Fatalf("eve saved: %d", res.StatusCode)
	}
	if r := ev.do("POST", fmt.Sprintf("/api/v1/pdf/%d/split", id), map[string]any{"every": 1}); r.status != 403 {
		t.Fatalf("eve split into dan's folder: %d %s", r.status, r.raw)
	}
	if r := ev.do("POST", fmt.Sprintf("/api/v1/pdf/%d/redact", id), map[string]any{"find": []string{"plan"}}); r.status != 403 {
		t.Fatalf("eve redacted into dan's folder: %d %s", r.status, r.raw)
	}
	// Eve may merge dan's PDF into her own folder.
	ownID := newPDF(t, ev, "/", "Mine", "Eve's own")
	must(t, ev.do("POST", "/api/v1/pdf/merge", map[string]any{"files": []int64{id, ownID}, "folder": "/", "name": "Both"}), 200)

	// Mal sees none of it.
	for _, p := range []string{"", "/paragraphs?page=1", "/fields", "/background?page=1&paragraph=1&dpi=72"} {
		if r := ml.do("GET", fmt.Sprintf("/api/v1/pdf/%d%s", id, p), nil); r.status != 404 {
			t.Fatalf("mal GET %s: %d", p, r.status)
		}
	}
	if r := ml.do("POST", fmt.Sprintf("/api/v1/pdf/%d/export", id), map[string]any{"format": "md"}); r.status != 404 {
		t.Fatalf("mal export: %d", r.status)
	}
	if r := ml.do("POST", "/api/v1/pdf/merge", map[string]any{"files": []int64{id, id}, "folder": "/", "name": "Stolen"}); r.status != 404 {
		t.Fatalf("mal merge: %d", r.status)
	}
	if r := ml.do("POST", fmt.Sprintf("/api/v1/pdf/%d/compare", id), map[string]any{"other": ownID}); r.status != 404 {
		t.Fatalf("mal compare: %d", r.status)
	}
	// A picture of someone else's cannot be put into one's PDF either.
	mine := newPDF(t, ml, "/", "M", "x")
	mi := info(t, ml, mine)
	if r := ml.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", mine), map[string]any{"etag": mi.body["etag"], "ops": []map[string]any{{"op": "insert", "at": 1, "file": id}}}); r.status != 404 {
		t.Fatalf("mal inserted dan's pages: %d %s", r.status, r.raw)
	}
}

// zipPart is one part of a zip (a Word or PowerPoint file) as text.
func zipPart(t *testing.T, b []byte, name string) string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	f, err := zr.Open(name)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	defer f.Close()
	part, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(part)
}
