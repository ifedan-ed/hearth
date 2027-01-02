package httpapi_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"hearth/internal/pdfengine/pdftest"
)

// TestPDFPageAndDocumentTools runs the page and document tools through
// the API on a made PDF, each read back from the saved file: watermark,
// header and footer, page numbers (by PDFium's text), crop (page size),
// a turn by any angle and a fit to Letter, reverse, document properties, bookmarks and attachments (the
// properties answer), attachments saved as files, removal of hidden
// information, and undo of a mark.
func TestPDFPageAndDocumentTools(t *testing.T) {
	e := pdfEnv(t)
	e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	must(t, c.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Docs"}), 201)
	id := newPDF(t, c, "/Docs", "Report", "First page text.\f Second page text.\f Third page text.")
	if n := pnum(info(t, c, id).body["pages"]); n != 3 {
		t.Fatalf("pages: %d", n)
	}
	edit := func(ops ...map[string]any) resp {
		t.Helper()
		etag := info(t, c, id).body["etag"].(string)
		return must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", id), map[string]any{"etag": etag, "ops": ops}), 200)
	}
	text := func() string { return pdftest.Text(t, download(t, c, "/Docs/Report.pdf")) }

	r := edit(map[string]any{"op": "watermark", "mark": map[string]any{"text": "CONFIDENTIAL Ọlọ́run", "opacity": 0.3, "degrees": 45}})
	if r.body["undo"] == nil {
		t.Fatalf("a watermark is an update that can be undone: %s", r.raw)
	}
	undo := r.body["undo"]
	if got := text(); !strings.Contains(got, "CONFIDENTIAL") || !strings.Contains(got, "Ọlọ́run") {
		t.Fatalf("watermark text: %q", got)
	}
	must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/undo", id), map[string]any{"etag": r.body["etag"], "undo": undo}), 200)
	if strings.Contains(text(), "CONFIDENTIAL") {
		t.Fatal("undo left the watermark")
	}

	edit(map[string]any{"op": "header_footer", "pages": []int{2, 3}, "mark": map[string]any{"footer": []string{"", "Page <<1>> of <<n>>", ""}, "start": 2}},
		map[string]any{"op": "header_footer", "mark": map[string]any{"header": []string{"Annual report", "", ""}}})
	got := text()
	if !strings.Contains(got, "Page 2 of 3") || !strings.Contains(got, "Page 3 of 3") || strings.Contains(got, "Page 1 of 3") || strings.Count(got, "Annual report") != 3 {
		t.Fatalf("page numbers and header: %q", got)
	}
	edit(map[string]any{"op": "remove_marks", "name": "header_footer"})
	if got := text(); strings.Contains(got, "Annual report") || strings.Contains(got, "Page 2 of 3") {
		t.Fatalf("headers not removed: %q", got)
	}

	// Crop page 1 to a box; reverse the pages.
	edit(map[string]any{"op": "crop", "pages": []int{1}, "rect": []float64{50, 50, 350, 450}})
	edit(map[string]any{"op": "reverse"})
	if got := text(); strings.Index(got, "Third page") > strings.Index(got, "First page") {
		t.Fatalf("reverse: %q", got)
	}

	// Properties, bookmarks, an attachment.
	c.put("/Docs/data.csv", "a,b\n1,2\n")
	csv := pnum(must(t, c.do("GET", "/api/v1/files/stat?path="+q("/Docs/data.csv"), nil), 200).body["id"])
	edit(map[string]any{"op": "set_info", "name": "Title", "text": "Annual report 2026"},
		map[string]any{"op": "set_info", "name": "Author", "text": "Dan"},
		map[string]any{"op": "bookmark", "action": "add", "text": "Start", "page": 1},
		map[string]any{"op": "bookmark", "action": "add", "text": "End", "page": 3},
		map[string]any{"op": "attach", "file": csv, "name": "data.csv"})
	edit(map[string]any{"op": "bookmark", "action": "rename", "path": []int{2}, "text": "The end"},
		map[string]any{"op": "bookmark", "action": "move", "path": []int{2}, "parent": []int{}, "at": 1})
	props := propsOf(t, c, id)
	if props.Title != "Annual report 2026" || props.Author != "Dan" || len(props.Attachments) != 1 || props.Attachments[0].Name != "data.csv" {
		t.Fatalf("properties: %+v", props)
	}
	if len(props.Bookmarks) != 2 || props.Bookmarks[0].Title != "The end" || props.Bookmarks[1].Title != "Start" {
		t.Fatalf("bookmarks: %+v", props.Bookmarks)
	}
	// Turned by any angle and fitted to a sheet: the words, the bookmarks
	// and the attachment stay.
	edit(map[string]any{"op": "turn", "pages": []int{1}, "angle": 7.5, "shrink": true})
	edit(map[string]any{"op": "fit", "paper": "letter", "fill": true})
	if p := propsOf(t, c, id); len(p.Bookmarks) != 2 || len(p.Attachments) != 1 {
		t.Fatalf("after turning and fitting: %+v", p)
	}
	if got := text(); !strings.Contains(got, "Third page") || !strings.Contains(got, "First page") {
		t.Fatalf("text after turning and fitting: %q", got)
	}
	if r := c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", id), map[string]any{"etag": info(t, c, id).body["etag"], "ops": []map[string]any{{"op": "turn", "angle": 360}}}); r.status != 400 && r.status != 422 {
		t.Fatalf("a turn by a whole circle: %d %s", r.status, r.raw)
	}
	r = must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/attachments/save", id), map[string]any{}), 200)
	if f := r.body["files"].([]any); len(f) != 1 || f[0].(map[string]any)["name"] != "data (2).csv" {
		t.Fatalf("attachments saved: %s", r.raw)
	}
	if got := string(download(t, c, "/Docs/data (2).csv")); got != "a,b\n1,2\n" {
		t.Fatalf("attachment bytes: %q", got)
	}

	// Remove hidden information: metadata and attachments go.
	edit(map[string]any{"op": "remove", "categories": []string{"metadata", "attachments"}})
	if p := propsOf(t, c, id); p.Title != "" || len(p.Attachments) != 0 {
		t.Fatalf("after removing: %+v", p)
	}
}

// TestPDFWholeFileTools: a protected copy that opens only with its
// password (and is shown locked), the password removed again, repair,
// print layouts, pages to pictures, plain text, blank pages.
func TestPDFWholeFileTools(t *testing.T) {
	e := pdfEnv(t)
	e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	must(t, c.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Docs"}), 201)
	id := newPDF(t, c, "/Docs", "Notes", "Page one.\f \f Page three.\f Page four.")

	// Protect: a copy; the original stays open.
	if r := c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/protect", id), map[string]any{"printing": "none"}); r.status != 422 {
		t.Fatalf("restrictions without a password: %d %s", r.status, r.raw)
	}
	r := must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/protect", id), map[string]any{"open": "sesame", "owner": "owner-pw", "printing": "none"}), 200)
	locked := pnum(r.body["id"])
	if r.body["name"] != "Notes (protected).pdf" {
		t.Fatalf("protect: %s", r.raw)
	}
	li := info(t, c, locked).body
	if li["locked"] != true || pnum(li["pages"]) != 0 {
		t.Fatalf("a protected copy opens locked: %v", li)
	}
	if info(t, c, id).body["locked"] == true {
		t.Fatal("the original was protected")
	}
	if r := c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/unprotect", locked), map[string]any{"etag": li["etag"], "password": "wrong"}); r.status != 422 || r.body["code"] != "wrong_password" {
		t.Fatalf("a wrong password: %d %s", r.status, r.raw)
	}
	// The open password alone does not lift what the owner password guards.
	if r := c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/unprotect", locked), map[string]any{"etag": li["etag"], "password": "sesame"}); r.status != 422 || r.body["code"] != "owner_password" {
		t.Fatalf("the open password alone: %d %s", r.status, r.raw)
	}
	must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/unprotect", locked), map[string]any{"etag": li["etag"], "password": "owner-pw"}), 200)
	if b := info(t, c, locked).body; b["locked"] == true || b["encrypted"] == true || pnum(b["pages"]) != 4 {
		t.Fatalf("after removing the password: %v", b)
	}

	// Repair writes the file anew.
	etag := info(t, c, id).body["etag"].(string)
	r = must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/repair", id), map[string]any{"etag": etag}), 200)
	if r.body["doc"].(map[string]any)["etag"] == etag {
		t.Fatalf("repair saved nothing: %s", r.raw)
	}

	// Layouts: 2 per sheet makes 2 sheets of 4 pages; a booklet 2 sheets
	// printed both sides (4 pages).
	r = must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/layout", id), map[string]any{"kind": "nup", "perSheet": 2, "paper": "A4"}), 200)
	if r.body["name"] != "Notes (2 per sheet).pdf" || pnum(info(t, c, pnum(r.body["id"])).body["pages"]) != 2 {
		t.Fatalf("2 per sheet: %s", r.raw)
	}
	r = must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/layout", id), map[string]any{"kind": "booklet", "paper": "Letter"}), 200)
	if r.body["name"] != "Notes (booklet).pdf" || pnum(info(t, c, pnum(r.body["id"])).body["pages"]) != 2 {
		t.Fatalf("booklet: %s", r.raw)
	}

	// Pictures: one page as the picture itself, several as a zip.
	r = must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/to-images", id), map[string]any{"format": "jpeg", "pages": []int{3}, "dpi": 72}), 200)
	if r.body["name"] != "Notes (page 3).jpg" || !bytes.HasPrefix(download(t, c, "/Docs/Notes (page 3).jpg"), []byte{0xff, 0xd8}) {
		t.Fatalf("one page: %s", r.raw)
	}
	r = must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/to-images", id), map[string]any{"format": "png"}), 200)
	zb := download(t, c, "/Docs/Notes (pages).zip")
	zr, err := zip.NewReader(bytes.NewReader(zb), int64(len(zb)))
	if err != nil || len(zr.File) != 4 || zr.File[3].Name != "Notes page 4.png" {
		t.Fatalf("zip: %v %d", err, len(zr.File))
	}

	// Plain text, and the blank page found.
	r = must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/export", id), map[string]any{"format": "txt"}), 200)
	if got := string(download(t, c, "/Docs/Notes.txt")); !strings.Contains(got, "Page three.") {
		t.Fatalf("text: %q", got)
	}
	r = must(t, c.do("GET", fmt.Sprintf("/api/v1/pdf/%d/blank", id), nil), 200)
	if b := r.body["blank"].([]any); len(b) != 1 || pnum(b[0]) != 2 {
		t.Fatalf("blank pages: %s", r.raw)
	}
}

// docProps is the part of the properties answer the tests read.
type docProps struct {
	Title, Author string
	Bookmarks     []struct {
		Title string `json:"title"`
		Page  int    `json:"page"`
	} `json:"bookmarks"`
	Attachments []struct {
		Name string `json:"name"`
	} `json:"attachments"`
}

func propsOf(t *testing.T, c *client, id int64) docProps {
	t.Helper()
	r := must(t, c.do("GET", fmt.Sprintf("/api/v1/pdf/%d/properties", id), nil), 200)
	var p docProps
	if err := json.Unmarshal(r.raw, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

// A merge of files too large together is refused before any is copied.
// (Their sizes are only said to be large: nothing of the kind is made.)
func TestPDFMergeHasATotal(t *testing.T) {
	e := pdfEnv(t)
	e.user("ann", false, "user")
	c := e.client()
	must(t, c.signin("ann", pw), 200)
	var ids []int64
	for i := range 5 {
		ids = append(ids, newPDF(t, c, "/", fmt.Sprintf("part %d", i), "text"))
	}
	if _, err := e.app.Pool.Exec(t.Context(), "UPDATE fs_entries SET size = $1 WHERE id = ANY($2::bigint[])", int64(500<<20), ids); err != nil {
		t.Fatal(err)
	}
	r := c.do("POST", "/api/v1/pdf/merge", map[string]any{"files": ids, "folder": "/", "name": "all"})
	if r.status != 413 || !strings.Contains(string(r.raw), "too large together") {
		t.Fatalf("%d %s", r.status, r.raw)
	}
}

// So is one edit that brings in files too large together, the same one
// named many times too.
func TestPDFEditHasATotal(t *testing.T) {
	e := pdfEnv(t)
	e.user("ann", false, "user")
	c := e.client()
	must(t, c.signin("ann", pw), 200)
	id, other := newPDF(t, c, "/", "main", "text"), newPDF(t, c, "/", "other", "text")
	if _, err := e.app.Pool.Exec(t.Context(), "UPDATE fs_entries SET size = $1 WHERE id = $2", int64(500<<20), other); err != nil {
		t.Fatal(err)
	}
	etag := info(t, c, id).body["etag"]
	for _, op := range []map[string]any{{"op": "insert", "file": other, "at": 1}, {"op": "attach", "file": other, "name": "other.pdf"}} {
		r := c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", id), map[string]any{"etag": etag, "ops": []map[string]any{op, op, op, op, op}})
		if r.status != 413 || !strings.Contains(string(r.raw), "too large together") {
			t.Fatalf("%v: %d %s", op["op"], r.status, r.raw)
		}
	}
}

// Boxes drawn on one version of a PDF never redact another: what they
// were to remove would stay in a file called redacted.
func TestRedactionIsOfTheVersionSeen(t *testing.T) {
	e := pdfEnv(t)
	e.user("ann", false, "user")
	c := e.client()
	must(t, c.signin("ann", pw), 200)
	id := newPDF(t, c, "/", "Two", "Public words.\f Secret words.")
	seen := info(t, c, id).body["etag"]
	must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", id), map[string]any{"etag": seen, "ops": []map[string]any{{"op": "move", "pages": []int{2}, "to": 1}}}), 200)
	redact := func(etag any) resp {
		return c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/redact", id), map[string]any{"etag": etag, "marks": []map[string]any{{"page": 1, "rect": []float64{0, 0, 612, 792}}}})
	}
	if r := redact(seen); r.status != 412 {
		t.Fatalf("boxes of the version before: %d %s", r.status, r.raw)
	}
	must(t, redact(info(t, c, id).body["etag"]), 200)
}
