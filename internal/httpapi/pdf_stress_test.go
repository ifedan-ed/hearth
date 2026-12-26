package httpapi_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"hearth/internal/files"
	"hearth/internal/pdfengine/pdftest"
	"hearth/internal/testpdf"
)

// TestPDFStress runs every change the workspace sends to the server
// against files that stress it, not the plain one-page PDFs of the other
// tests: pages of mixed sizes shown turned by each quarter, the same with
// form fields on a turned page, text that reads from the right, a signed
// file, a file whose own security refuses changes, damaged files and a
// 300 MB one. For each change it holds what a person relies on:
//
//   - it answers, never with a server error;
//   - the page count afterwards is what the change says, and a change
//     that only adds (a comment, a stamp, text, a field, a mark) leaves
//     every word that was there;
//   - Undo gives back the bytes before the change, exactly;
//   - a signed file is changed only after the question, and a comment
//     leaves its signature valid;
//   - a file that refuses changes is left byte for byte as it was;
//   - a damaged file is refused in words or repaired, never half-opened.
func TestPDFStress(t *testing.T) {
	e, _, _ := signingEnv(t)
	dan := e.user("dan", false, "user")
	fu := files.User{ID: dan.ID, Username: "dan"}
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	ctx := context.Background()

	write := func(p string, data []byte) int64 {
		t.Helper()
		n, _, err := e.app.Files.Write(ctx, fu, p, bytes.NewReader(data), int64(len(data)), files.WriteOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return n.ID
	}
	sum := func(p string) [32]byte { return sha256.Sum256(e.readFile(fu, p)) }
	etagOf := func(id int64) string { return info(t, c, id).body["etag"].(string) }
	pagesOf := func(id int64) int64 { return pnum(info(t, c, id).body["pages"]) }
	edit := func(id int64, agreed bool, ops ...map[string]any) resp {
		return c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", id), map[string]any{"etag": etagOf(id), "ops": ops, "breakSignatures": agreed})
	}

	// A page of each size and turn, each with words of its own.
	mixed := testpdf.Sheets(
		testpdf.Sheet{W: 595, H: 842, Runs: []testpdf.Run{{X: 72, Y: 760, S: "Upright first page"}, {X: 72, Y: 700, S: "Second line of the first page"}}},
		testpdf.Sheet{W: 612, H: 792, Rotate: 90, Runs: []testpdf.Run{{X: 72, Y: 720, S: "Quarter turned letter page"}}},
		testpdf.Sheet{W: 420, H: 595, Rotate: 180, Runs: []testpdf.Run{{X: 50, Y: 500, S: "Upside down small page"}}},
		testpdf.Sheet{W: 1000, H: 1400, Rotate: 270, Runs: []testpdf.Run{{X: 100, Y: 1300, Size: 20, S: "Three quarters turned poster"}}},
		testpdf.Sheet{W: 842, H: 595, Runs: []testpdf.Run{{X: 72, Y: 500, S: "Landscape last page"}}},
	)
	other := write("/other.pdf", testpdf.Layout([]testpdf.Run{{X: 72, Y: 700, S: "Inserted page one"}}, []testpdf.Run{{X: 72, Y: 700, S: "Inserted page two"}}))
	png := signaturePNG()

	// change is one change: its ops, how many pages it adds, and whether
	// every word from before must still be there.
	type change struct {
		name  string
		ops   []map[string]any
		pages int64
		keeps bool
	}
	changes := []change{
		{"rotate", []map[string]any{{"op": "rotate", "pages": []int{2}, "degrees": 90}}, 0, true},
		{"delete", []map[string]any{{"op": "delete", "pages": []int{3}}}, -1, false},
		{"move", []map[string]any{{"op": "move", "pages": []int{1}, "to": 3}}, 0, true},
		{"blank", []map[string]any{{"op": "blank", "at": 2}}, 1, true},
		{"insert", []map[string]any{{"op": "insert", "at": 2, "file": other}}, 2, true},
		{"reverse", []map[string]any{{"op": "reverse"}}, 0, true},
		{"crop box", []map[string]any{{"op": "crop", "pages": []int{2}, "rect": []float64{20, 20, 400, 400}}}, 0, false},
		{"crop margins", []map[string]any{{"op": "crop", "margins": []float64{10, 10, 10, 10}}}, 0, false},
		{"turn", []map[string]any{{"op": "turn", "pages": []int{2, 4}, "angle": 12.5, "shrink": true}}, 0, true},
		{"fit", []map[string]any{{"op": "fit", "paper": "a4"}}, 0, true},
		{"note", []map[string]any{{"op": "note", "page": 2, "point": []float64{100, 100}, "text": "Check this"}}, 0, true},
		{"stamp", []map[string]any{{"op": "stamp", "page": 4, "stamp": "approved", "rect": []float64{100, 100, 300, 160}}}, 0, true},
		{"add_text", []map[string]any{{"op": "add_text", "page": 3, "point": []float64{60, 200}, "text": "Added here", "size": 12}}, 0, true},
		{"add_image", []map[string]any{{"op": "add_image", "page": 2, "png": png, "rect": []float64{100, 200, 250, 245}}}, 0, true},
		{"watermark", []map[string]any{{"op": "watermark", "mark": map[string]any{"text": "DRAFT", "opacity": 0.3, "degrees": 45}}}, 0, true},
		{"header_footer", []map[string]any{{"op": "header_footer", "mark": map[string]any{"footer": []string{"", "Page <<1>> of <<n>>", ""}}}}, 0, true},
		{"set_info", []map[string]any{{"op": "set_info", "name": "Title", "text": "Stress"}}, 0, true},
		{"bookmark", []map[string]any{{"op": "bookmark", "action": "add", "text": "Poster", "page": 4}}, 0, true},
		{"add_field", []map[string]any{{"op": "add_field", "page": 2, "type": "text", "rect": []float64{100, 300, 300, 322}, "name": "Stress field"}}, 0, true},
		{"flatten", []map[string]any{{"op": "flatten"}}, 0, true},
		{"remove", []map[string]any{{"op": "remove", "categories": []string{"metadata"}}}, 0, true},
	}
	// wordsOf is every word on the file's pages, as the engine reads them
	// (the text blocks the editor shows).
	wordsOf := func(id int64) map[string]bool {
		out := map[string]bool{}
		for n := int64(1); n <= pagesOf(id); n++ {
			r := must(t, c.do("GET", fmt.Sprintf("/api/v1/pdf/%d/paragraphs?page=%d", id, n), nil), 200)
			var listed struct {
				Paragraphs []struct {
					Text string `json:"text"`
				} `json:"paragraphs"`
			}
			if err := json.Unmarshal(r.raw, &listed); err != nil {
				t.Fatal(err)
			}
			for _, p := range listed.Paragraphs {
				for _, w := range strings.Fields(p.Text) {
					out[w] = true
				}
			}
		}
		return out
	}
	// every runs each change on the file at p, then Undo; it answers what
	// was found wrong, by change.
	every := func(p string, id int64, agreed bool) (faults []string) {
		for _, ch := range changes {
			bytesBefore := e.readFile(fu, p)
			before, was := sha256.Sum256(bytesBefore), pagesOf(id)
			var wordsBefore map[string]bool
			if ch.keeps {
				wordsBefore = wordsOf(id)
			}
			etagBefore := etagOf(id)
			r := edit(id, agreed, ch.ops...)
			if refusedRightly(ch.name, r) {
				continue
			}
			if r.status != 200 {
				faults = append(faults, fmt.Sprintf("%s: %d %s", ch.name, r.status, r.raw))
				continue
			}
			// The same version back: nothing to do on this file (a flatten
			// with nothing to flatten), and nothing written.
			if r.body["etag"] == etagBefore {
				if sum(p) != before {
					faults = append(faults, fmt.Sprintf("%s: unchanged, yet the file changed", ch.name))
				}
				continue
			}
			if got := pagesOf(id); got != was+ch.pages {
				faults = append(faults, fmt.Sprintf("%s: %d pages, want %d", ch.name, got, was+ch.pages))
			}
			if ch.keeps {
				after := wordsOf(id)
				for w := range wordsBefore {
					if !after[w] {
						faults = append(faults, fmt.Sprintf("%s: the word %q is gone", ch.name, w))
						break
					}
				}
			}
			undo, ok := r.body["undo"].(map[string]any)
			if !ok {
				faults = append(faults, fmt.Sprintf("%s: no undo offered", ch.name))
				// Put back by hand, so the next change starts from the same file.
				write(p, bytesBefore)
				continue
			}
			back := c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/undo", id), map[string]any{"etag": r.body["etag"], "undo": undo})
			if back.status != 200 {
				faults = append(faults, fmt.Sprintf("%s: undo %d %s", ch.name, back.status, back.raw))
				continue
			}
			if sum(p) != before {
				faults = append(faults, fmt.Sprintf("%s: undo did not give back the bytes before", ch.name))
			}
		}
		return faults
	}
	report := func(name string, faults []string) {
		t.Helper()
		for _, f := range faults {
			t.Errorf("%s: %s", name, f)
		}
	}

	t.Run("mixed sizes and turned pages", func(t *testing.T) {
		id := write("/mixed.pdf", mixed)
		if n := pagesOf(id); n != 5 {
			t.Fatalf("pages: %d", n)
		}
		report("mixed", every("/mixed.pdf", id, false))
	})

	t.Run("a form on turned pages", func(t *testing.T) {
		id := write("/form.pdf", mixed)
		r := edit(id, false,
			map[string]any{"op": "add_field", "page": 2, "type": "text", "rect": []float64{100, 100, 300, 122}, "name": "Name"},
			map[string]any{"op": "add_field", "page": 3, "type": "checkbox", "rect": []float64{60, 60, 74, 74}, "name": "Agree"},
			map[string]any{"op": "add_field", "page": 4, "type": "signature", "rect": []float64{100, 400, 300, 460}, "name": "Signature"})
		must(t, r, 200)
		if n := pnum(info(t, c, id).body["fields"]); n != 3 {
			t.Fatalf("fields: %d", n)
		}
		report("form", every("/form.pdf", id, false))
		// The fields are still the form's after every change was undone.
		if f := must(t, c.do("GET", fmt.Sprintf("/api/v1/pdf/%d/fields", id), nil), 200); !strings.Contains(string(f.raw), "Agree") || !strings.Contains(string(f.raw), "Signature") {
			t.Fatalf("fields afterwards: %s", f.raw)
		}
	})

	t.Run("text that reads from the right", func(t *testing.T) {
		id := newPDF(t, c, "/", "rtl", "مرحبا بالعالم\nשלום עולם\nA line in English.\f صفحة ثانية\f \f Third.\f Fourth.\f Fifth.")
		if n := pagesOf(id); n != 6 {
			t.Fatalf("pages: %d", n)
		}
		report("rtl", every("/rtl.pdf", id, false))
	})

	t.Run("a signed file", func(t *testing.T) {
		id := write("/signed.pdf", mixed)
		must(t, c.do("POST", "/api/v1/signing/certificates/hearth", nil), 200)
		must(t, c.do("POST", "/api/v1/signing/marks", map[string]any{"role": "signature", "source": "drawn", "png": png}), 200)
		must(t, c.do("POST", "/api/v1/signing/sign", map[string]any{"fileId": id, "certificate": "hearth",
			"box": map[string]any{"page": 1, "x": 50, "y": 50, "w": 180, "h": 50}}), 200)
		valid := func() string {
			v := must(t, c.do("GET", fmt.Sprintf("/api/v1/signing/verify?file=%d", id), nil), 200)
			sigs, _ := v.body["signatures"].([]any)
			if len(sigs) != 1 {
				return fmt.Sprintf("%d signatures", len(sigs))
			}
			return sigs[0].(map[string]any)["status"].(string)
		}
		if s := valid(); s != "valid" {
			t.Fatalf("signed: %s", s)
		}
		// Without the question's yes nothing but a comment is saved.
		for _, ch := range changes {
			before := sum("/signed.pdf")
			r := edit(id, false, ch.ops...)
			if ch.name == "note" || ch.name == "stamp" {
				if r.status != 200 {
					t.Errorf("%s on a signed file: %d %s", ch.name, r.status, r.raw)
				} else if s := valid(); s != "valid" {
					t.Errorf("%s left the signature %s", ch.name, s)
				}
				continue
			}
			if (r.status != 409 || r.code() != "breaks_signatures") && !refusedRightly(ch.name, r) {
				t.Errorf("%s on a signed file without the yes: %d %s", ch.name, r.status, r.raw)
			}
			if r.status != 200 && sum("/signed.pdf") != before {
				t.Errorf("%s was refused and changed the file", ch.name)
			}
		}
		// With it, every change and its undo.
		report("signed, agreed", every("/signed.pdf", id, true))
	})

	t.Run("a file that refuses changes", func(t *testing.T) {
		src := write("/open.pdf", mixed)
		r := must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/protect", src), map[string]any{"owner": "owner-pw", "changes": "none", "printing": "none"}), 200)
		id := pnum(r.body["id"])
		p := "/" + r.body["name"].(string)
		in := info(t, c, id).body
		if in["locked"] == true || in["encrypted"] != true || pnum(in["pages"]) != 5 {
			t.Fatalf("a restricted copy opens without a password: %v", in)
		}
		before := sum(p)
		for _, ch := range changes {
			r := edit(id, false, ch.ops...)
			if r.status < 400 || r.status >= 500 {
				t.Errorf("%s on a file that refuses changes: %d %s", ch.name, r.status, r.raw)
			} else if !strings.Contains(string(r.raw), "This PDF") {
				t.Errorf("%s: refused without Hearth's words: %s", ch.name, r.raw)
			}
		}
		if sum(p) != before {
			t.Error("a refused change altered the restricted file")
		}
	})

	t.Run("damaged files", func(t *testing.T) {
		broken := map[string][]byte{
			"/cut.pdf":     mixed[:len(mixed)*6/10],
			"/noxref.pdf":  bytes.Replace(mixed, []byte("startxref\n"), []byte("startxref\n9"), 1),
			"/garbage.pdf": append([]byte("%PDF-1.7\n"), bytes.Repeat([]byte("not a pdf at all \x00\xff"), 200)...),
			"/empty.pdf":   []byte("%PDF-1.7\n%%EOF\n"),
		}
		for p, data := range broken {
			id := write(p, data)
			before := sum(p)
			r := c.do("GET", fmt.Sprintf("/api/v1/pdf/%d", id), nil)
			if r.status >= 500 {
				t.Errorf("%s: opening answered %d %s", p, r.status, r.raw)
				continue
			}
			t.Logf("%s: open %d %.120s", p, r.status, r.raw)
			if r.status != 200 {
				continue
			}
			etag, _ := r.body["etag"].(string)
			for _, ch := range changes[:4] {
				er := c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", id), map[string]any{"etag": etag, "ops": ch.ops})
				if er.status >= 500 {
					t.Errorf("%s: %s answered %d %s", p, ch.name, er.status, er.raw)
				}
				if er.status != 200 && sum(p) != before {
					t.Errorf("%s: a refused %s changed the file", p, ch.name)
				}
				if er.status == 200 {
					etag = er.body["etag"].(string)
					before = sum(p)
				}
			}
			rr := c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/repair", id), map[string]any{"etag": etag})
			if rr.status >= 500 {
				t.Errorf("%s: repair answered %d %s", p, rr.status, rr.raw)
			}
			t.Logf("%s: repair %d %.120s", p, rr.status, rr.raw)
			if rr.status == 200 {
				if got := pdftest.Text(t, e.readFile(fu, p)); p == "/noxref.pdf" && !strings.Contains(got, "Landscape last page") {
					t.Errorf("%s: repaired without its last page: %q", p, got)
				}
			}
		}
	})

	// The tools that write new files or the whole file anew, and the
	// text editor's own change, on the same files: each answers, on a file
	// they cannot take in words (never a server error), and what they make
	// is what they say (a redaction on a turned page takes the words out).
	t.Run("whole-file tools and text edits", func(t *testing.T) {
		id := write("/tools.pdf", mixed)
		post := func(id int64, what string, body map[string]any) resp {
			return c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/%s", id, what), body)
		}
		// A word edited on the quarter-turned page, and taken back.
		var listed struct {
			Paragraphs []struct {
				Paragraph  int    `json:"paragraph"`
				EditorText string `json:"editor_text"`
			} `json:"paragraphs"`
		}
		paras := must(t, c.do("GET", fmt.Sprintf("/api/v1/pdf/%d/paragraphs?page=2", id), nil), 200)
		if err := json.Unmarshal(paras.raw, &listed); err != nil || len(listed.Paragraphs) == 0 || !strings.Contains(listed.Paragraphs[0].EditorText, "Quarter turned") {
			t.Fatalf("the turned page's text: %s", paras.raw)
		}
		before := sum("/tools.pdf")
		r := edit(id, false, map[string]any{"op": "edit_block", "page": 2, "paragraph": listed.Paragraphs[0].Paragraph,
			"before": listed.Paragraphs[0].EditorText, "text": strings.Replace(listed.Paragraphs[0].EditorText, "Quarter", "Sideways", 1)})
		if r.status != 200 {
			t.Errorf("text edited on a turned page: %d %s", r.status, r.raw)
		} else {
			if w := wordsOf(id); !w["Sideways"] || w["Quarter"] || !w["Upright"] || !w["poster"] {
				t.Errorf("after the edit the pages read %v", w)
			}
			undo, _ := r.body["undo"].(map[string]any)
			must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/undo", id), map[string]any{"etag": r.body["etag"], "undo": undo}), 200)
			if sum("/tools.pdf") != before {
				t.Error("undo of the text edit did not give back the bytes before")
			}
		}
		// New files out of it.
		for _, tool := range []struct {
			what string
			body map[string]any
		}{
			{"extract", map[string]any{"pages": []int{2, 4}}},
			{"split", map[string]any{"every": 2}},
			{"to-images", map[string]any{"format": "png", "pages": []int{2}, "dpi": 72}},
			{"layout", map[string]any{"kind": "nup", "perSheet": 2, "paper": "A4"}},
			{"export", map[string]any{"format": "txt"}},
			{"redact/preview", map[string]any{"find": []string{"turned"}}},
			{"compare", map[string]any{"other": other}},
		} {
			if r := post(id, tool.what, tool.body); r.status != 200 {
				t.Errorf("%s on mixed pages: %d %s", tool.what, r.status, r.raw)
			}
		}
		if got := string(e.readFile(fu, "/tools.txt")); !strings.Contains(got, "Upside down small page") || !strings.Contains(got, "Three quarters turned poster") {
			t.Errorf("exported text: %q", got)
		}
		// Redaction on the turned pages: the words are out of the new file.
		red := post(id, "redact", map[string]any{"find": []string{"turned"}})
		if red.status != 200 {
			t.Errorf("redact: %d %s", red.status, red.raw)
		} else if f, _ := red.body["file"].(map[string]any); f != nil {
			if w := wordsOf(pnum(f["id"])); w["turned"] || !w["Upright"] {
				t.Errorf("the redacted file reads %v", w)
			}
		}
		if sum("/tools.pdf") != before {
			t.Error("a tool that makes new files changed the file")
		}
		// The file written anew: smaller or left, and repaired; its pages
		// and words stay.
		for _, what := range []string{"compress", "repair"} {
			body := map[string]any{"etag": etagOf(id)}
			if what == "compress" {
				body["preset"] = "standard"
			}
			if r := post(id, what, body); r.status != 200 {
				t.Errorf("%s: %d %s", what, r.status, r.raw)
			}
			if w := wordsOf(id); pagesOf(id) != 5 || !w["Landscape"] || !w["poster"] {
				t.Errorf("after %s: %d pages reading %v", what, pagesOf(id), w)
			}
		}
		// On a file that refuses changes and on one with a password: an
		// answer in words.
		pr := must(t, post(id, "protect", map[string]any{"owner": "owner-pw", "changes": "none", "printing": "none", "copy": false}), 200)
		locked := must(t, post(id, "protect", map[string]any{"open": "sesame", "owner": "owner-pw"}), 200)
		for _, target := range []int64{pnum(pr.body["id"]), pnum(locked.body["id"])} {
			for _, tool := range []struct {
				what string
				body map[string]any
			}{
				{"extract", map[string]any{"pages": []int{1}}},
				{"split", map[string]any{"every": 2}},
				{"to-images", map[string]any{"format": "png", "pages": []int{1}, "dpi": 72}},
				{"layout", map[string]any{"kind": "nup", "perSheet": 2, "paper": "A4"}},
				{"export", map[string]any{"format": "txt"}},
				{"redact", map[string]any{"find": []string{"turned"}}},
				{"compress", map[string]any{"etag": etagOf(target), "preset": "standard"}},
			} {
				if r := post(target, tool.what, tool.body); r.status >= 500 {
					t.Errorf("%s on a protected file: %d %s", tool.what, r.status, r.raw)
				} else {
					t.Logf("%s on protected file %d: %d %.100s", tool.what, target, r.status, r.raw)
				}
			}
		}
	})

	// What the browser saves is an incremental update (pdf.js adds its
	// objects after the file's bytes), sent as only what it added: the
	// file becomes its bytes and those, and Undo gives back the bytes
	// before. Made from other bytes than the file's present ones, it is
	// refused and nothing is written.
	t.Run("a save of only what the browser added", func(t *testing.T) {
		id := write("/appended.pdf", mixed)
		tail := []byte("\n% what the browser added\n")
		put := func(at int) (int, []byte) {
			res, b := c.raw("PUT", fmt.Sprintf("/api/v1/pdf/%d/content?etag=%s&append=%d", id, q(etagOf(id)), at), bytes.NewReader(tail), nil)
			return res.StatusCode, b
		}
		if st, b := put(len(mixed) - 1); st != 409 {
			t.Fatalf("appended at the wrong length: %d %s", st, b)
		}
		if !bytes.Equal(e.readFile(fu, "/appended.pdf"), mixed) {
			t.Fatal("a refused save changed the file")
		}
		st, b := put(len(mixed))
		if st != 200 {
			t.Fatalf("appended save: %d %s", st, b)
		}
		if got := e.readFile(fu, "/appended.pdf"); !bytes.Equal(got, append(append([]byte{}, mixed...), tail...)) {
			t.Fatalf("saved %d bytes, want the file and what was added", len(got))
		}
		var saved struct {
			ETag string         `json:"etag"`
			Undo map[string]any `json:"undo"`
		}
		if err := json.Unmarshal(b, &saved); err != nil || saved.Undo == nil {
			t.Fatalf("no undo with the save: %s", b)
		}
		must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/undo", id), map[string]any{"etag": saved.ETag, "undo": saved.Undo}), 200)
		if !bytes.Equal(e.readFile(fu, "/appended.pdf"), mixed) {
			t.Fatal("undo of the save did not give back the bytes before")
		}
	})

	t.Run("a 300 MB file", func(t *testing.T) {
		if testing.Short() {
			t.Skip("300 MB: not with -short")
		}
		var b bytes.Buffer
		// 600 pages, each with a picture of half a megabyte.
		if _, err := testpdf.WriteBook(&b, 600, 100, map[int]string{599: "A pangolin near the end."}, 530_000); err != nil {
			t.Fatal(err)
		}
		if b.Len() < 290<<20 {
			t.Fatalf("the file is only %d MB", b.Len()>>20)
		}
		id := write("/big.pdf", b.Bytes())
		b.Reset()
		t0 := time.Now()
		// Too large for the engine's memory (PDF_MEMORY_MB, 1.5 GB by
		// default): it still opens, read only, saying why.
		if in := info(t, c, id).body; in["readOnlyReason"] != nil && strings.Contains(in["readOnlyReason"].(string), "too large") {
			t.Logf("300 MB: opened read only: %v", in["readOnlyReason"])
			return
		}
		if n := pagesOf(id); n != 600 {
			t.Fatalf("pages: %d", n)
		}
		t.Logf("300 MB: opened in %s", time.Since(t0).Round(time.Millisecond))
		before := sum("/big.pdf")
		for _, ch := range []change{changes[0], changes[10], changes[12]} {
			t0 = time.Now()
			r := edit(id, false, ch.ops...)
			// The engine's memory (PDF_MEMORY_MB, 1.5 GB by default) may not
			// hold the file: refused in words, the file untouched.
			if r.status == 413 && r.code() == "too_large" {
				t.Logf("300 MB: %s refused: %s", ch.name, r.raw)
				if sum("/big.pdf") != before {
					t.Fatalf("%s on 300 MB: refused and the file changed", ch.name)
				}
				continue
			}
			must(t, r, 200)
			t.Logf("300 MB: %s in %s", ch.name, time.Since(t0).Round(time.Millisecond))
			undo, ok := r.body["undo"].(map[string]any)
			if !ok {
				t.Fatalf("%s on 300 MB: no undo", ch.name)
			}
			t0 = time.Now()
			must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/undo", id), map[string]any{"etag": r.body["etag"], "undo": undo}), 200)
			t.Logf("300 MB: undo of %s in %s", ch.name, time.Since(t0).Round(time.Millisecond))
			if sum("/big.pdf") != before {
				t.Fatalf("%s on 300 MB: undo did not give back the bytes before", ch.name)
			}
		}
	})
}

// refusedRightly says whether a change was refused in words for a reason
// that is the file's, not a fault: Remove hidden information with
// nothing of that kind in the file, or on a signed file (the engine
// rewrites the whole file for it, which no signature survives, so it is
// refused even when the person agreed to break them).
func refusedRightly(name string, r resp) bool {
	if name != "remove" {
		return false
	}
	// The engine's own refusal: hidden data only goes with the whole file
	// written anew.
	if r.status == 409 && r.code() == "signed" {
		return true
	}
	if r.status != 422 {
		return false
	}
	msg := string(r.raw)
	return strings.Contains(msg, "nothing to remove") || strings.Contains(msg, "isn't possible in a signed document")
}
