package httpapi_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/confined/jailtest"
	"hearth/internal/ocrengine/ocrtest"
	"hearth/internal/pdfdetect"
	"hearth/internal/pdfops/fidelity"
)

// uploadPDF puts bytes at path and returns the new file's id.
func uploadPDF(t *testing.T, c *client, p string, data []byte) int64 {
	t.Helper()
	res, b := c.raw("PUT", "/api/v1/files/content?path="+q(p), bytes.NewReader(data), nil)
	if res.StatusCode != 201 && res.StatusCode != 200 {
		t.Fatalf("upload %s: %d %s", p, res.StatusCode, b)
	}
	return pnum(must(t, c.do("GET", "/api/v1/files/stat?path="+q(p), nil), 200).body["id"])
}

// startPDFJobs lets the runner finish releasing its jobs before newEnv
// closes the database. The test context ends just before cleanup starts.
func (e *env) startPDFJobs() {
	ctx := e.t.Context()
	done := make(chan error, 1)
	go func() { done <- e.app.Jobs.Run(ctx) }()
	e.t.Cleanup(func() {
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			e.t.Errorf("run PDF jobs: %v", err)
		}
	})
}

// waitPDFAnalyses checks that jobs alone analysed each distinct input.
// Even a successful GET on just one PDF could fill a missing cache row.
func waitPDFAnalyses(t *testing.T, e *env, ids ...int64) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Minute); ; {
		var ready int
		var active bool
		err := e.app.Pool.QueryRow(t.Context(), `SELECT count(DISTINCT d.content_hash),
			EXISTS (SELECT 1 FROM jobs WHERE kind = 'pdf.detect' AND state IN ('pending', 'running'))
			FROM fs_entries e JOIN pdf_detections d ON d.content_hash = e.content_hash AND d.version = $1
			WHERE e.id = ANY($2::bigint[])`, pdfdetect.Version, ids).Scan(&ready, &active)
		if err != nil {
			t.Fatal(err)
		}
		if ready == len(ids) {
			return
		}
		if !active || time.Now().After(deadline) {
			t.Fatalf("background PDF analyses: %d of %d current contents for %v, job active: %v", ready, len(ids), ids, active)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestPDFNeeds: a form's analysis (fields, the flat signature place as a
// suggestion), made in the background on upload and kept by content (a
// copy is not analysed again), the Files badges in one request (from the
// document's own fields only: a flat form has none), "Needs my
// signature" (files with an empty signature field), and who may see
// what: only files one may open, one's own files in the list, never
// someone else's.
func TestPDFNeeds(t *testing.T) {
	engine := os.Getenv("TEST_PDF_ENGINE")
	if engine == "" {
		t.Skip("TEST_PDF_ENGINE not set (scripts/build-pdf-engine.sh)")
	}
	e := newEnv(t, func(c *config.Config) {
		c.PDF = config.PDF{Engine: engine, Limiter: jailtest.Program(t), Workers: 2, Timeout: 2 * time.Minute, MemoryMB: 2048}
		c.Jobs = config.Jobs{PauseMemory: 100, PauseCPU: 100, TimeZone: time.UTC}
	})
	e.startPDFJobs()
	e.user("dan", false, "user")
	eve := e.user("eve", false, "user")
	e.user("mal", false, "user")
	d, ev, ml := e.client(), e.client(), e.client()
	must(t, d.signin("dan", pw), 200)
	must(t, ev.signin("eve", pw), 200)
	must(t, ml.signin("mal", pw), 200)
	form, err := os.ReadFile("../pdfops/fidelity/testdata/fw9-2024.pdf")
	if err != nil {
		t.Fatal(err)
	}
	flat, err := os.ReadFile("../pdfdetect/testdata/cia-foia-cert-identity.pdf")
	if err != nil {
		t.Fatal(err)
	}
	must(t, d.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Forms"}), 201)
	w9 := uploadPDF(t, d, "/Forms/w9.pdf", form)
	foia := uploadPDF(t, d, "/Forms/foia.pdf", flat)
	plain := newPDF(t, d, "/Forms", "Letter", "Dear Ada,\nThank you.")

	// Both the flat form and the letter have zero counts. The W-9's
	// badge can appear before either of their analyses has finished.
	ids := []int64{w9, foia, plain}
	waitPDFAnalyses(t, e, ids...)
	r := must(t, d.do("POST", "/api/v1/pdf/needs", map[string]any{"ids": ids}), 200)
	items := r.body["items"].([]any)
	if len(items) != 1 || pnum(items[0].(map[string]any)["id"]) != w9 {
		t.Fatalf("badges (the W-9's fields only; the flat form asks nothing of its own): %v", items)
	}

	// The W-9: 23 fields, none filled; its signature and date are flat,
	// found as suggestions and never counted.
	n := must(t, d.do("GET", fmt.Sprintf("/api/v1/pdf/%d/needs", w9), nil), 200)
	if len(n.body["fields"].([]any)) != 23 || len(n.body["suggestions"].([]any)) != 2 {
		t.Fatalf("w9: %s", n.raw)
	}
	counts := n.body["counts"].(map[string]any)
	if pnum(counts["sign"]) != 0 || pnum(counts["fill"]) < 20 {
		t.Fatalf("w9 counts: %v", counts)
	}
	// An ordinary PDF asks for nothing.
	p := must(t, d.do("GET", fmt.Sprintf("/api/v1/pdf/%d/needs", plain), nil), 200)
	if c := p.body["counts"].(map[string]any); pnum(c["fill"]) != 0 || pnum(c["sign"]) != 0 {
		t.Fatalf("plain: %s", p.raw)
	}

	// A copy has the same content: answered from the cache at once.
	must(t, d.do("POST", "/api/v1/files/copy", map[string]any{"from": "/Forms/w9.pdf", "to": "/w9 copy.pdf"}), 200)
	cp := pnum(must(t, d.do("GET", "/api/v1/files/stat?path="+q("/w9 copy.pdf"), nil), 200).body["id"])
	start := time.Now()
	must(t, d.do("GET", fmt.Sprintf("/api/v1/pdf/%d/needs", cp), nil), 200)
	if el := time.Since(start); el > 2*time.Second {
		t.Errorf("the copy was analysed again (%v)", el)
	}
	var rows int
	if err := e.app.Pool.QueryRow(context.Background(), "SELECT count(*) FROM pdf_detections").Scan(&rows); err != nil || rows != 3 {
		t.Errorf("analyses kept: %d, %v (want one per content: 3)", rows, err)
	}

	// Needs my signature: Dan's own files with an empty signature field,
	// none of these (the W-9's and the flat form's lines are printed).
	ts := must(t, d.do("GET", "/api/v1/pdf/to-sign", nil), 200)
	if fs := ts.body["files"].([]any); len(fs) != 0 {
		t.Fatalf("dan's list: %s", ts.raw)
	}
	// A signature field of the document's own: one to sign, in the list.
	sigdoc := newPDF(t, d, "/Forms", "Agreement", "Agreed by both parties.")
	addPDFSignatureField(t, d, sigdoc)
	sn := must(t, d.do("GET", fmt.Sprintf("/api/v1/pdf/%d/needs", sigdoc), nil), 200)
	if c := sn.body["counts"].(map[string]any); pnum(c["sign"]) != 1 || pnum(c["fill"]) != 0 {
		t.Fatalf("the signature field: %s", sn.raw)
	}
	ts = must(t, d.do("GET", "/api/v1/pdf/to-sign", nil), 200)
	if fs := ts.body["files"].([]any); len(fs) != 1 || pnum(fs[0].(map[string]any)["id"]) != sigdoc {
		t.Fatalf("dan's list: %s", ts.raw)
	}

	// Others: no answer for files they cannot open, nothing in their list.
	must(t, ml.do("GET", fmt.Sprintf("/api/v1/pdf/%d/needs", w9), nil), 404)
	if r := must(t, ml.do("POST", "/api/v1/pdf/needs", map[string]any{"ids": []int64{w9, foia}}), 200); len(r.body["items"].([]any)) != 0 {
		t.Fatalf("mal sees badges: %s", r.raw)
	}
	if r := must(t, ml.do("GET", "/api/v1/pdf/to-sign", nil), 200); len(r.body["files"].([]any)) != 0 {
		t.Fatalf("mal's list: %s", r.raw)
	}
	// Shared with Eve: she sees the badge and the analysis, but a shared
	// file is not in her own list.
	shareTo(t, d, map[string]any{"path": "/Forms", "type": "user", "withId": eve.ID, "permissions": 1})
	must(t, ev.do("GET", fmt.Sprintf("/api/v1/pdf/%d/needs", foia), nil), 200)
	if r := must(t, ev.do("POST", "/api/v1/pdf/needs", map[string]any{"ids": []int64{w9, foia, sigdoc}}), 200); len(r.body["items"].([]any)) != 2 {
		t.Fatalf("eve's badges: %s", r.raw)
	}
	if r := must(t, ev.do("GET", "/api/v1/pdf/to-sign", nil), 200); len(r.body["files"].([]any)) != 0 {
		t.Fatalf("eve's list: %s", r.raw)
	}

	// Filling a place keeps it to an incremental update: the signature
	// picture and the date land in the suggested places.
	sug := n.body["suggestions"].([]any)
	box := func(i int) []any { return sug[i].(map[string]any)["box"].([]any) }
	etag := info(t, d, w9).body["etag"].(string)
	b0, b1 := box(0), box(1)
	must(t, d.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", w9), map[string]any{"etag": etag, "ops": []map[string]any{
		{"op": "add_image", "page": 1, "rect": b0, "png": signaturePNG()},
		{"op": "add_text", "page": 1, "point": []any{b1[0], b1[1]}, "text": "11/24/2026", "size": 10},
	}}), 200)
	after := download(t, d, "/Forms/w9.pdf")
	if !bytes.HasPrefix(after, form) {
		t.Fatal("the change rewrote the file instead of appending an update")
	}
	// Something not a PNG is refused.
	etag = info(t, d, w9).body["etag"].(string)
	must(t, d.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", w9), map[string]any{"etag": etag, "ops": []map[string]any{
		{"op": "add_image", "page": 1, "rect": b0, "png": []byte("not a picture")}}}), 422)
}

// addPDFSignatureField puts a real, empty signature field on page one.
func addPDFSignatureField(t *testing.T, d *client, id int64) resp {
	t.Helper()
	etag := info(t, d, id).body["etag"].(string)
	return must(t, d.do("POST", fmt.Sprintf("/api/v1/pdf/%d/edit", id), map[string]any{"etag": etag, "ops": []map[string]any{
		{"op": "add_field", "page": 1, "type": "signature", "rect": []float64{72, 600, 300, 640}, "name": "Signature"}}}), 200)
}

// TestPDFNeedsDuringEdit saves a new version while the first analysis
// is still running. Files must find its signature field without anyone
// opening the document and filling the cache on demand.
func TestPDFNeedsDuringEdit(t *testing.T) {
	e := pdfEnv(t)
	e.user("dan", false, "user")
	d := e.client()
	must(t, d.signin("dan", pw), 200)
	id := newPDF(t, d, "/", "Agreement", "Agreed by both parties.")

	// Let the detector read the original and stop at its INSERT. The
	// lane still owns this job when the edit queues another analysis.
	ctx := t.Context()
	tx, err := e.app.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "LOCK TABLE pdf_detections IN SHARE MODE"); err != nil {
		t.Fatal(err)
	}
	e.startPDFJobs()
	for deadline := time.Now().Add(3 * time.Minute); ; {
		var blocked bool
		err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks
			WHERE relation = 'pdf_detections'::regclass AND NOT granted
			AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))`).Scan(&blocked)
		if err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the detector never reached the original version's cache write")
		}
		time.Sleep(20 * time.Millisecond)
	}
	addPDFSignatureField(t, d, id)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	waitPDFAnalyses(t, e, id)
	checkPDFSignatureBadge(t, d, id)
}

// TestPDFNeedsCopyBeforeAnalysis copies a form before the detector has
// run, then undoes the original's field. Only the copy still has those
// bytes when the worker starts.
func TestPDFNeedsCopyBeforeAnalysis(t *testing.T) {
	e := pdfEnv(t)
	e.user("dan", false, "user")
	d := e.client()
	must(t, d.signin("dan", pw), 200)
	id := newPDF(t, d, "/", "Agreement", "Agreed by both parties.")
	edit := addPDFSignatureField(t, d, id)
	must(t, d.do("POST", "/api/v1/files/copy", map[string]any{"from": edit.body["path"], "to": "/Draft.pdf"}), 200)
	cp := pnum(must(t, d.do("GET", "/api/v1/files/stat?path="+q("/Draft.pdf"), nil), 200).body["id"])
	must(t, d.do("POST", fmt.Sprintf("/api/v1/pdf/%d/undo", id), map[string]any{
		"etag": edit.body["etag"], "undo": edit.body["undo"],
	}), 200)
	e.startPDFJobs()
	waitPDFAnalyses(t, e, id, cp)
	checkPDFSignatureBadge(t, d, cp, id)
}

// checkPDFSignatureBadge checks both cache-only surfaces, including
// the absence of a signature badge on any other file in the listing.
func checkPDFSignatureBadge(t *testing.T, d *client, id int64, others ...int64) {
	t.Helper()
	r := must(t, d.do("POST", "/api/v1/pdf/needs", map[string]any{"ids": append([]int64{id}, others...)}), 200)
	items := r.body["items"].([]any)
	if len(items) != 1 || pnum(items[0].(map[string]any)["id"]) != id || pnum(items[0].(map[string]any)["sign"]) != 1 {
		t.Fatalf("signature badge for %d: %s", id, r.raw)
	}
	list := must(t, d.do("GET", "/api/v1/pdf/to-sign", nil), 200)
	if fs := list.body["files"].([]any); len(fs) != 1 || pnum(fs[0].(map[string]any)["id"]) != id {
		t.Fatalf("expected file %d in Needs my signature: %s", id, list.raw)
	}
}

// TestSigningRefusesDynamicXFA: signing a dynamic XFA form would lay its
// pages out as page content and blank them for viewers without XFA, so
// Signing refuses with the workspace's xfa_dynamic, both signing oneself
// and sending a request. (The form is pdf.js's test file, fetched once
// into the fidelity corpus; skipped when it cannot be had.)
func TestSigningRefusesDynamicXFA(t *testing.T) {
	data := fidelityFile(t, "xfa_issue14315.pdf")
	e := pdfEnv(t)
	e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	id := uploadPDF(t, c, "/xfa.pdf", data)
	must(t, c.do("POST", "/api/v1/signing/marks", map[string]any{"role": "signature", "source": "drawn", "png": signaturePNG()}), 200)
	r := c.do("POST", "/api/v1/signing/sign", map[string]any{"fileId": id, "box": map[string]any{"page": 1, "x": 50, "y": 50, "w": 150, "h": 40}, "certificate": "none", "copy": true})
	if r.status != 422 || !bytes.Contains(r.raw, []byte("xfa_dynamic")) {
		t.Fatalf("self-signing: %d %s", r.status, r.raw)
	}
	r = c.do("POST", "/api/v1/signing/requests", map[string]any{"fileId": id, "ordered": false, "signers": []map[string]any{{"name": "Ada", "email": "ada@example.org", "verify": "link"}},
		"fields": []map[string]any{{"signer": 0, "kind": "signature", "box": map[string]any{"page": 1, "x": 50, "y": 50, "w": 150, "h": 40}}}})
	if r.status != 422 || !bytes.Contains(r.raw, []byte("xfa_dynamic")) {
		t.Fatalf("request: %d %s", r.status, r.raw)
	}
}

// fidelityFile reads a corpus file of the fidelity harness, fetching it
// by its pinned address and digest when it is not there yet.
func fidelityFile(t *testing.T, name string) []byte {
	t.Helper()
	all, err := fidelity.Corpus()
	if err != nil {
		t.Fatal(err)
	}
	dir, _ := filepath.Abs("../../.work/fidelity-corpus")
	for _, en := range all {
		if en.Name == name {
			if err := fidelity.Fetch(context.Background(), dir, "../pdfops/fidelity/testdata", []fidelity.Entry{en}); err != nil {
				t.Skipf("%s cannot be fetched: %v", name, err)
			}
			b, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			return b
		}
	}
	t.Fatalf("%s is not in the fidelity corpus", name)
	return nil
}

// TestPDFNeedsListingSpeed measures what the badges cost a folder of 200
// PDFs: the listing itself is unchanged (the badges come after it, in one
// request), and that request's p95 is measured beside the listing's.
// Figures in docs/performance.md.
func TestPDFNeedsListingSpeed(t *testing.T) {
	e := pdfEnv(t)
	e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	form, err := os.ReadFile("../pdfops/fidelity/testdata/fw9-2024.pdf")
	if err != nil {
		t.Fatal(err)
	}
	must(t, c.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Many"}), 201)
	first := uploadPDF(t, c, "/Many/f000.pdf", form)
	must(t, c.do("GET", fmt.Sprintf("/api/v1/pdf/%d/needs", first), nil), 200) // analysed once
	for i := 1; i < 200; i++ {
		must(t, c.do("POST", "/api/v1/files/copy", map[string]any{"from": "/Many/f000.pdf", "to": fmt.Sprintf("/Many/f%03d.pdf", i)}), 200)
	}
	p95 := func(f func()) time.Duration {
		var ds []time.Duration
		for i := 0; i < 40; i++ {
			s := time.Now()
			f()
			ds = append(ds, time.Since(s))
		}
		slices.Sort(ds)
		return ds[len(ds)*95/100]
	}
	var ids []int64
	list := func() {
		l := must(t, c.do("GET", "/api/v1/files/list?path=/Many", nil), 200)
		ids = ids[:0]
		for _, it := range l.body["children"].([]any) {
			ids = append(ids, pnum(it.(map[string]any)["id"]))
		}
	}
	listing := p95(list)
	var got int
	batch := p95(func() {
		r := must(t, c.do("POST", "/api/v1/pdf/needs", map[string]any{"ids": ids}), 200)
		got = len(r.body["items"].([]any))
	})
	if got != 200 {
		t.Fatalf("badges for %d of 200", got)
	}
	t.Logf("200 PDFs: listing p95 %v; badges (one request) p95 %v", listing, batch)
	if batch > 500*time.Millisecond {
		t.Errorf("the badges' request took %v at p95", batch)
	}
}

// TestRecogniseTextInBackground: Recognise text never runs in the
// request. On a scanned contract with no text, the analysis finds no
// place and lists its pages as unread; asking for Recognise text answers
// 202 at once with the file unchanged (no job runner is running yet, so
// nothing could have read it), and the analysis says it is under way.
// Once the runner runs, the job lays the text, the person is notified
// with a link to the PDF, and the new version's analysis finds the place
// to sign from that text.
func TestRecogniseTextInBackground(t *testing.T) {
	if h, _ := ocrtest.Paths(); h == "" {
		t.Skip("TEST_OCR_HELPER not set (scripts/build-ocr-helper.sh)")
	}
	e := pdfEnv(t)
	e.user("dan", false, "user")
	d := e.client()
	must(t, d.signin("dan", pw), 200)
	scan, err := os.ReadFile("../../web/e2e/fixtures/scanned-contract.pdf")
	if err != nil {
		t.Fatal(err)
	}
	id := uploadPDF(t, d, "/contract.pdf", scan)
	needs := func() map[string]any {
		return must(t, d.do("GET", fmt.Sprintf("/api/v1/pdf/%d/needs", id), nil), 200).body
	}
	n := needs()
	if u, _ := n["unread"].([]any); len(u) == 0 || pnum(n["counts"].(map[string]any)["sign"]) != 0 || n["recognising"] == true {
		t.Fatalf("before: %v", n)
	}

	etag := info(t, d, id).body["etag"].(string)
	start := time.Now()
	r := must(t, d.do("POST", fmt.Sprintf("/api/v1/pdf/%d/ocr", id), map[string]any{"etag": etag}), 202)
	if r.body["recognising"] != true {
		t.Fatalf("queue: %s", r.raw)
	}
	t.Logf("queued in %v", time.Since(start).Round(time.Millisecond))
	if got := info(t, d, id).body["etag"]; got != etag {
		t.Fatal("the file changed in the request: Recognise text ran inline")
	}
	if n := needs(); n["recognising"] != true {
		t.Fatalf("while queued: %v", n)
	}
	// Asked again while it waits: one job, not two.
	must(t, d.do("POST", fmt.Sprintf("/api/v1/pdf/%d/ocr", id), map[string]any{"etag": etag}), 202)
	var jobs int
	if err := e.app.Pool.QueryRow(context.Background(), "SELECT count(*) FROM jobs WHERE kind = 'pdf.ocr' AND state = 'pending'").Scan(&jobs); err != nil || jobs != 1 {
		t.Fatalf("jobs waiting: %d, %v (want 1)", jobs, err)
	}

	e.startPDFJobs()
	link := fmt.Sprintf(`"link":"/pdf/%d"`, id)
	deadline := time.Now().Add(5 * time.Minute)
	for {
		r := must(t, d.do("GET", "/api/v1/notifications", nil), 200)
		if bytes.Contains(r.raw, []byte(link)) {
			if !bytes.Contains(r.raw, []byte("Text recognised in contract.pdf")) {
				t.Fatalf("notification: %s", r.raw)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no notification: %s", r.raw)
		}
		time.Sleep(500 * time.Millisecond)
	}
	if info(t, d, id).body["etag"] == etag {
		t.Fatal("notified, but no new version")
	}
	n = needs()
	if u, _ := n["unread"].([]any); len(u) != 0 || len(n["suggestions"].([]any)) == 0 || n["recognising"] == true {
		t.Fatalf("after: %v", n)
	}
}
