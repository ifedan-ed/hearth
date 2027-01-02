package httpapi_test

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"hearth/internal/files"
	"hearth/internal/pdfengine/pdftest"
)

// After signing a form (Maintainer, 2026-12-10: a journal's authors' form
// signed by the first author, the others' names and degrees still to
// add), the form can still be completed without breaking the signature.
// A made-up form: name and degree fields for two authors, a signature
// field for the first, signed with Hearth's certificate. Then:
//
//  1. the second author's fields filled (the form's own filling, an
//     incremental update): the signature stays valid; pyHanko judges the
//     change FORM_FILLING and DocMDP-compatible;
//  2. text typed on a line that has no field (the editor's add_text):
//     page content, which no signature permits: asked about
//     (breaks_signatures), nothing saved;
//  3. the same words as a comment (a note): saved, as before; Hearth
//     (Acrobat's rules) calls it a permitted change, pyHanko, which
//     holds an approval signature to form filling, does not (logged);
//  4. a page turned: refused with breaks_signatures, as before.
func TestSignedFormCompletedAfterSigning(t *testing.T) {
	e, pki, _ := signingEnv(t)
	ann := e.user("ann", false, "user")
	c := e.client()
	must(t, c.signin("ann", pw), 200)
	fu := files.User{ID: ann.ID, Username: "ann"}
	must(t, c.do("POST", "/api/v1/signing/marks", map[string]any{"role": "signature", "source": "drawn", "png": signaturePNG()}), 200)
	must(t, c.do("POST", "/api/v1/signing/certificates/hearth", nil), 200)

	must(t, c.do("POST", "/api/v1/files/folder", map[string]any{"path": "/Forms"}), 201)
	id := newPDF(t, c, "/Forms", "Authors", "Authors' statement (made up)\n\nAuthor 1 name, degree, signature\n\nAuthor 2 name, degree\n\nAuthor 3 name, degree")
	etag := info(t, c, id).body["etag"].(string)
	must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", id), map[string]any{"etag": etag, "ops": []map[string]any{
		{"op": "add_field", "page": 1, "type": "text", "rect": []float64{60, 150, 220, 170}, "name": "Name1"},
		{"op": "add_field", "page": 1, "type": "text", "rect": []float64{230, 150, 320, 170}, "name": "Degree1"},
		{"op": "add_field", "page": 1, "type": "signature", "rect": []float64{330, 140, 520, 180}, "name": "Signature1"},
		{"op": "add_field", "page": 1, "type": "text", "rect": []float64{60, 210, 220, 230}, "name": "Name2"},
		{"op": "add_field", "page": 1, "type": "text", "rect": []float64{230, 210, 320, 230}, "name": "Degree2"},
	}}), 200)
	path := "/Forms/Authors.pdf"
	must(t, c.do("POST", "/api/v1/signing/sign", map[string]any{"fileId": id, "certificate": "hearth", "field": "Signature1",
		"box": map[string]any{"page": 1, "x": 330, "y": 140, "w": 190, "h": 40}}), 200)
	roots := [][]byte{hearthRoot(t, c), pki.CAPEM()}

	// verdict is Hearth's own check (the engine's, Acrobat's rules) and
	// pyHanko's, for Signature1.
	verdict := func(step string) (string, pdftest.PyHankoSig) {
		t.Helper()
		v := must(t, c.do("GET", fmt.Sprintf("/api/v1/signing/verify?file=%d", id), nil), 200)
		var hearth string
		for _, s := range v.body["signatures"].([]any) {
			m := s.(map[string]any)
			if m["field"] == "Signature1" {
				hearth = fmt.Sprintf("%v %v %v", m["status"], m["modification"], m["changes"])
			}
		}
		var py pdftest.PyHankoSig
		for _, s := range pdftest.PyHankoSignatures(t, roots, download(t, c, path)) {
			if s.Field == "Signature1" {
				py = s
			}
		}
		t.Logf("%s: Hearth %s; pyHanko intact=%v valid=%v modification=%s docmdp_ok=%v", step, hearth, py.Intact, py.Valid, py.Modification, py.DocMDPOK)
		return hearth, py
	}
	if h, py := verdict("signed"); !strings.HasPrefix(h, "valid") || !py.Intact || !py.Valid {
		t.Fatalf("after signing: %s %+v", h, py)
	}

	// 1. The second author's name and degree, in the form's own fields.
	etag = info(t, c, id).body["etag"].(string)
	if _, err := e.app.PDFTools.FillForm(context.Background(), fu, id, etag, map[string]any{"Name2": "Ada Example", "Degree2": "MBBS, MSc"}); err != nil {
		t.Fatalf("filling the signed form: %v", err)
	}
	h, py := verdict("fields filled")
	if !strings.HasPrefix(h, "valid allowed") || !py.Intact || !py.Valid || !py.DocMDPOK || py.Modification != "FORM_FILLING" {
		t.Fatalf("after filling: Hearth %s, pyHanko %+v", h, py)
	}

	// 2. A third author typed on a line with no field: page content.
	etag = info(t, c, id).body["etag"].(string)
	if r := c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", id), map[string]any{"etag": etag, "ops": []map[string]any{
		{"op": "add_text", "page": 1, "point": []float64{60, 268}, "text": "Ben Example, MD", "size": 11},
	}}); r.status != 409 || r.code() != "breaks_signatures" {
		t.Fatalf("typing on a signed page: %d %s", r.status, r.raw)
	}

	// 3. The same words as a comment: saved; each validator's verdict.
	must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", id), map[string]any{"etag": etag, "ops": []map[string]any{
		{"op": "note", "page": 1, "point": []float64{60, 268}, "text": "Ben Example, MD"},
	}}), 200)
	h, py = verdict("comment added")
	if !strings.HasPrefix(h, "valid allowed") || !py.Intact || !py.Valid {
		t.Fatalf("after a comment: Hearth %s, pyHanko %+v", h, py)
	}

	// 4. A change no signature permits: asked about, nothing saved.
	etag = info(t, c, id).body["etag"].(string)
	if r := c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", id), map[string]any{"etag": etag, "ops": []map[string]any{
		{"op": "rotate", "pages": []int{1}, "degrees": 90},
	}}); r.status != 409 || r.code() != "breaks_signatures" {
		t.Fatalf("turning a signed page: %d %s", r.status, r.raw)
	}
	if info(t, c, id).body["etag"] != etag {
		t.Fatal("a refused change was saved")
	}

	// 5. What the browser wrote itself (pdf.js's comments and field values)
	// asks the same when told to check: the turned page is refused until
	// agreed, the comment is saved.
	save := func(body []byte, check bool) (int, []byte) {
		at := info(t, c, id).body["etag"].(string)
		res, b := c.raw("PUT", fmt.Sprintf("/api/v1/pdf/%d/content?etag=%s&check=%t", id, url.QueryEscape(at), check), bytes.NewReader(body), nil)
		return res.StatusCode, b
	}
	commented := download(t, c, path)
	must(t, c.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", id), map[string]any{"etag": etag, "breakSignatures": true, "ops": []map[string]any{
		{"op": "rotate", "pages": []int{1}, "degrees": 90},
	}}), 200)
	turned := download(t, c, path)
	if st, b := save(commented, false); st != 200 {
		t.Fatalf("the version before, saved again: %d %s", st, b)
	}
	if st, b := save(turned, true); st != 409 || !bytes.Contains(b, []byte("breaks_signatures")) {
		t.Fatalf("a save that breaks the signature: %d %s", st, b)
	}
	if !bytes.Equal(download(t, c, path), commented) {
		t.Fatal("a refused save was stored")
	}
	if st, b := save(append(commented, "\n"...), true); st != 200 {
		t.Fatalf("a save the signature permits: %d %s", st, b)
	}
	if st, b := save(turned, false); st != 200 {
		t.Fatalf("a save agreed to: %d %s", st, b)
	}
}
