package pdfops

// The PDF editing fidelity harness (docs/decisions.md, "PDF editing
// fidelity"; scripts/test-pdf-fidelity.sh runs it). Every operation the
// PDF workspace offers is applied to real-world public PDFs exactly as
// Hearth applies it (the same engine steps, built by the same functions
// Edit, Redact, Compress and the rest use; the browser's save through the
// same pdf.js), and the result is compared with the original: pixels
// outside the operation's own boxes, untouched pages' content streams,
// fonts, text positions, annotations, bookmarks, attachments, tags,
// layers, form fields, metadata, validity and signatures
// (internal/pdfops/fidelity).
//
// Settings (environment):
//
//	TEST_PDF_ENGINE, TEST_PDF_MODELS  the engine (pdf/bin), as for every PDF test
//	TEST_OCR_HELPER, TEST_OCR_MODELS  the recognition helper (ocr/bin), for Recognise text
//	FIDELITY=full                     the whole corpus (default: the quick subset)
//	FIDELITY_CORPUS=DIR               where downloaded corpus files are kept
//	FIDELITY_FILE=a.pdf,b.pdf         only these files
//	FIDELITY_EXTRA=/x/a.pdf,/y/b.pdf  local PDFs run as well (a person's own file,
//	                                  copied for a check; never committed or listed)
//	FIDELITY_OP=block_word,redact_box  only these operations
//	FIDELITY_OUT=DIR                  write report.md, report.html and pictures there
//	FIDELITY_POPPLER=1                cross-check pixel failures with poppler
//
// The quick subset (committed files, a few operations) runs in the
// ordinary test run when the engine and the tools image are there.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"

	"hearth/internal/confined/jailtest"
	"hearth/internal/fault"
	"hearth/internal/ocrengine"
	"hearth/internal/ocrengine/ocrtest"
	"hearth/internal/pdfdetect"
	"hearth/internal/pdfengine"
	"hearth/internal/pdfengine/pdftest"
	"hearth/internal/pdfops/fidelity"
)

// harness is one run: the engine, the renderers, the tools container and
// the report.
type harness struct {
	t      *testing.T
	ctx    context.Context
	engine *pdfengine.Engine
	// ocr is the recognition helper Recognise text reads with; nil: the
	// operation is skipped.
	ocr    *ocrengine.Engine
	pdfium *fidelity.PDFium
	tools  *fidelity.Tools
	dir    string // the run folder the tools container sees
	web    string // web/, for pdf.js
	report *fidelity.Report
	pki    *pdftest.PKI
	quick  bool
	// insert is a small PDF other operations insert or merge.
	insert string
}

func TestFidelity(t *testing.T) {
	path := os.Getenv("TEST_PDF_ENGINE")
	if path == "" {
		t.Skip("TEST_PDF_ENGINE not set (scripts/build-pdf-engine.sh builds pdf/bin/hearth-pdf)")
	}
	if !fidelity.HaveTools() {
		t.Skipf("the %s image is missing (scripts/pdftools/build.sh)", fidelity.ToolsImage)
	}
	quick := os.Getenv("FIDELITY") != "full"
	out := os.Getenv("FIDELITY_OUT")
	if out == "" {
		out = t.TempDir()
	}
	out, _ = filepath.Abs(out)
	runDir := filepath.Join(out, "run")
	_ = os.RemoveAll(runDir)
	if err := os.MkdirAll(filepath.Join(runDir, "files"), 0o755); err != nil {
		t.Fatal(err)
	}
	e, err := pdfengine.New(pdfengine.Config{Path: path, Limiter: jailtest.Program(t), ModelsDir: os.Getenv("TEST_PDF_MODELS"), Workers: 1,
		Timeout: 5 * time.Minute, MemoryMB: 4096, WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	var ocr *ocrengine.Engine
	if helper, models := ocrtest.Paths(); helper != "" && models != "" {
		if ocr, err = ocrengine.New(ocrengine.Config{Path: helper, ModelsDir: models, Limiter: jailtest.Program(t), Workers: 1, Threads: 2,
			Timeout: 5 * time.Minute, MemoryMB: 2048, WorkDir: t.TempDir()}); err != nil {
			t.Fatal(err)
		}
	}
	pd, err := fidelity.NewPDFium()
	if err != nil {
		t.Fatal(err)
	}
	defer pd.Close()

	entries, err := fidelity.Corpus()
	if err != nil {
		t.Fatal(err)
	}
	var chosen []fidelity.Entry
	files := list(os.Getenv("FIDELITY_FILE"))
	for _, en := range entries {
		if (quick && !en.Quick) || (len(files) > 0 && !slices.Contains(files, en.Name)) {
			continue
		}
		chosen = append(chosen, en)
	}
	corpus := os.Getenv("FIDELITY_CORPUS")
	if corpus == "" {
		corpus = filepath.Join(out, "corpus")
	}
	if err := fidelity.Fetch(context.Background(), corpus, "fidelity/testdata", chosen); err != nil {
		t.Fatal(err)
	}
	for _, p := range list(os.Getenv("FIDELITY_EXTRA")) {
		en, err := fidelity.Local(corpus, p)
		if err != nil {
			t.Fatal(err)
		}
		chosen = append(chosen, en)
	}
	tools, err := fidelity.StartTools(runDir, fmt.Sprintf("hearth-fidelity-%d", os.Getpid()))
	if err != nil {
		t.Fatal(err)
	}
	defer tools.Stop()

	web, _ := filepath.Abs("../../web")
	h := &harness{t: t, ctx: context.Background(), engine: e, ocr: ocr, pdfium: pd, tools: tools, dir: runDir, web: web, quick: quick,
		report: &fidelity.Report{Dir: out, Title: "PDF editing fidelity (" + time.Now().UTC().Format("2006-01-02 15:04") + " UTC)"},
		pki:    pdftest.New(t)}
	h.insert = h.copyIn(filepath.Join("fidelity", "testdata", "libreoffice-hebrew.pdf"), "insert-libreoffice-hebrew.pdf")

	ops := append(operations(), toolOperations()...)
	only := list(os.Getenv("FIDELITY_OP"))
	for _, en := range chosen {
		in := h.copyIn(filepath.Join(corpus, en.Name), en.Name)
		h.file(en, in, ops, only)
	}
	for _, d := range h.derived(chosen, corpus) {
		h.file(d.entry, d.path, ops, only)
	}
	if err := h.report.Write(); err != nil {
		t.Fatal(err)
	}
	t.Logf("report: %s", filepath.Join(out, "report.md"))
	for _, s := range h.report.ByOp() {
		t.Logf("%-26s runs %3d  pass %3d  fail %3d  limit %3d  skip %3d  error %3d", s.Op, s.Runs, s.Pass, s.Fail, s.Limit, s.Skip, s.Errs)
	}
	for _, r := range h.report.Results {
		if r.Status == "fail" || r.Status == "error" {
			t.Errorf("%s / %s: %s %s", r.File, r.Op, r.Status, r.Note)
			for _, f := range r.Failures {
				t.Logf("    %s", f.String())
			}
		}
	}
}

func list(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// copyIn copies a file into the run folder (which the tools container
// sees) and returns its path there.
func (h *harness) copyIn(src, name string) string {
	data, err := os.ReadFile(src)
	if err != nil {
		h.t.Fatal(err)
	}
	dst := filepath.Join(h.dir, "files", name)
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		h.t.Fatal(err)
	}
	return dst
}

// derivedFile is a corpus file made from another during the run: one a
// test certificate signed (a signed PDF whose signature can be checked
// offline), one encrypted with permissions by qpdf.
type derivedFile struct {
	entry fidelity.Entry
	path  string
}

func (h *harness) derived(chosen []fidelity.Entry, corpus string) []derivedFile {
	var out []derivedFile
	for _, en := range chosen {
		if en.Name != "libreoffice-hebrew.pdf" {
			continue
		}
		src := filepath.Join(h.dir, "files", en.Name)
		signed, err := h.sign(src, "hearth-signed.pdf")
		if err != nil {
			h.t.Errorf("signing the derived file: %v", err)
		} else {
			out = append(out, derivedFile{fidelity.Entry{Name: "hearth-signed.pdf", Source: "libreoffice-hebrew.pdf signed during the run with a test certificate", Features: []string{"signed", "signed-hearth", "rtl", "tagged", "libreoffice"}}, signed})
		}
	}
	if !h.quick {
		for _, en := range chosen {
			if en.Name != "fw9-2024.pdf" {
				continue
			}
			dst := filepath.Join(h.dir, "files", "fw9-encrypted.pdf")
			cmd := exec.Command("docker", "run", "--rm", "--network", "none", "-v", h.dir+"/files:/f", fidelity.ToolsImage,
				"qpdf", "--encrypt", "", "owner-secret", "256", "--modify=form", "--extract=n", "--", "/f/fw9-2024.pdf", "/f/fw9-encrypted.pdf")
			if b, err := cmd.CombinedOutput(); err != nil {
				h.t.Errorf("encrypting: %v %s", err, b)
				continue
			}
			out = append(out, derivedFile{fidelity.Entry{Name: "fw9-encrypted.pdf", Source: "fw9-2024.pdf encrypted by qpdf (AES-256, no password to open, owner password, forms only)", Features: []string{"forms", "encrypted", "gov"}}, dst})
		}
	}
	return out
}

// sign signs src invisibly with a test certificate (no timestamp: the
// harness works offline) into the run folder.
func (h *harness) sign(src, name string) (string, error) {
	j, err := h.engine.NewJob()
	if err != nil {
		return "", err
	}
	defer j.Close()
	data, _ := os.ReadFile(src)
	_ = j.PutBytes("in.pdf", data)
	_ = j.PutBytes("id.p12", h.pki.Identity(h.t, "Fidelity Signer", "signer@example.org", "pw"))
	if _, err := j.Run(h.ctx, []pdfengine.Step{{Tool: "hearth_sign", Args: map[string]any{"path": "in.pdf", "out": "signed.pdf", "id": "id.p12", "password": "pw", "reason": "Approved"}}}); err != nil {
		return "", err
	}
	return h.keep(j, "signed.pdf", filepath.Join("files", name))
}

// keep copies a job's output into the run folder.
func (h *harness) keep(j *pdfengine.Job, name, rel string) (string, error) {
	data, err := j.ReadFile(name)
	if err != nil {
		return "", err
	}
	dst := filepath.Join(h.dir, rel)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	return dst, os.WriteFile(dst, data, 0o644)
}

// file runs every operation on one file.
func (h *harness) file(en fidelity.Entry, in string, ops []fidOp, only []string) {
	before, err := h.snapshot(in, en.Password, nil)
	if err != nil {
		h.report.Results = append(h.report.Results, fidelity.Result{File: en.Name, Op: "open", Status: "error", Note: err.Error()})
		return
	}
	h.t.Logf("%s: %d pages", en.Name, before.Count)
	for _, op := range ops {
		if (h.quick && !op.quick) || (len(only) > 0 && !slices.Contains(only, op.name)) {
			continue
		}
		start := time.Now()
		r := h.apply(op, en, in, before)
		r.Took = time.Since(start)
		h.report.Results = append(h.report.Results, r)
		h.t.Logf("  %-24s %-5s %6.2fs %s", op.name, r.Status, r.Took.Seconds(), r.Note)
	}
}

// opRun is what an operation is given.
type opRun struct {
	h      *harness
	entry  fidelity.Entry
	in     string
	before *fidelity.Snapshot
	op     string
}

// opResult is what an operation made: the result file and what it was
// allowed to change, or why it did not apply.
type opResult struct {
	out    string
	expect fidelity.Expect
	// skip: the operation does not apply to this file (no pictures, no
	// fields); limit: Hearth refused and said why, a stated limit.
	skip, limit string
	note        string
	// extra are failures the operation found itself (a signature no
	// longer valid, text placed somewhere else than asked).
	extra []fidelity.Failure
}

// fidOp is one operation of the PDF workspace.
type fidOp struct {
	name  string
	quick bool
	do    func(r *opRun) (*opResult, error)
}

func (h *harness) apply(op fidOp, en fidelity.Entry, in string, before *fidelity.Snapshot) fidelity.Result {
	res := fidelity.Result{File: en.Name, Op: op.name}
	r := &opRun{h: h, entry: en, in: in, before: before, op: op.name}
	out, err := op.do(r)
	switch {
	case err != nil:
		res.Status, res.Note = "error", err.Error()
		return res
	case out.skip != "":
		res.Status, res.Note = "skip", out.skip
		return res
	case out.limit != "":
		res.Status, res.Note = "limit", out.limit
		return res
	}
	res.Note = out.note
	// A file whose cross-reference table the engine had to rebuild is
	// written anew on its first save: the repair is part of the save.
	if en.Has("brokenxref") {
		out.expect.Incremental = false
	}
	// An operation on a copy (a signed one) compares with that copy.
	before = r.before
	pages := h.pagesToDraw(before.Count, out.expect)
	after, err := h.snapshot(out.out, en.Password, pages)
	if err != nil {
		res.Status, res.Note = "error", "reading the result: "+err.Error()
		return res
	}
	// The original's pages the result's drawn pages come from, drawn once
	// per file and kept.
	need := []int{}
	for _, i := range pages {
		if j := out.expect.PageMap[i]; j >= 0 && before.Pages[j] == nil {
			need = append(need, j)
		}
	}
	if len(need) > 0 {
		more, _, err := h.pdfium.Pages(before.Data, before.Password, need)
		if err != nil {
			res.Status, res.Note = "error", err.Error()
			return res
		}
		for k, v := range more {
			before.Pages[k] = v
		}
	}
	fails, diffs := fidelity.Check(en.Name, op.name, before, after, out.expect)
	for _, x := range out.extra {
		if x.Kind == "unverifiable" {
			res.Note = strings.TrimSpace(res.Note + "; " + x.Detail)
			continue
		}
		fails = append(fails, x)
	}
	for i := range fails {
		f := &fails[i]
		if f.Kind != "pixels" {
			continue
		}
		for _, d := range diffs {
			if d.Page == f.Page {
				h.report.Picture(f, d)
				if os.Getenv("FIDELITY_POPPLER") != "" {
					f.Renderer = h.poppler(before, after, out.expect, d.Page)
				}
			}
		}
	}
	// A pixel difference only PDFium sees is a renderer quirk, not the
	// file's: the second renderer is the referee (when it ran). So is
	// poppler's reading of the words for text PDFium says moved.
	kept := fails[:0]
	for _, f := range fails {
		if f.Kind == "text" && os.Getenv("FIDELITY_POPPLER") != "" && f.Page > 0 && h.popplerTextSame(before, after, out.expect, f.Page) {
			res.Note = strings.TrimSpace(res.Note + fmt.Sprintf("; page %d: PDFium reads text outside the edit differently, poppler reads it the same (%s)", f.Page, f.Detail))
			continue
		}
		if f.Kind == "pixels" && strings.HasPrefix(f.Renderer, "pdfium only") {
			res.Note = strings.TrimSpace(res.Note + fmt.Sprintf("; page %d: %d pixels differ for PDFium only, poppler sees none", f.Page, f.Pixels))
			continue
		}
		kept = append(kept, f)
	}
	fails = kept
	res.Failures = fails
	res.Status = "pass"
	if len(fails) > 0 {
		res.Status = "fail"
	}
	return res
}

// poppler draws the failing page before and after with poppler and says
// whether it sees the difference too.
func (h *harness) poppler(before, after *fidelity.Snapshot, e fidelity.Expect, page int) string {
	j := e.PageMap[page-1]
	// A page the operation drew itself (a crop): poppler draws both pages
	// by their crop boxes at exactly the DPI, and the original's picture is
	// cut at the box. Without -cropbox pdftoppm draws the media box, saw
	// two uncropped pages and excused anything. PDFium's own drawings of
	// the two can still differ where its f32 positions put a line of text
	// on a pixel's edge: the second renderer rules that quirk out.
	if dr, ok := e.Drawn[page-1]; ok {
		b, err1 := h.tools.PopplerShown(before.Path, before.Password, j+1, fidelity.DPI)
		a, err2 := h.tools.PopplerShown(after.Path, after.Password, page, fidelity.DPI)
		if err1 != nil || err2 != nil {
			return "pdfium (poppler failed)"
		}
		b, a = fidelity.Common(fidelity.CropTo(b, dr.Box, float64(fidelity.DPI)/72), a)
		d := fidelity.Compare(b, a, float64(fidelity.DPI)/72, nil, e.Tolerance)
		if d.Beyond > 0 || d.SizeChanged {
			return fmt.Sprintf("pdfium+poppler (%d pixels)", d.Beyond)
		}
		return "pdfium only (poppler sees none)"
	}
	b, err1 := h.tools.Poppler(before.Path, before.Password, j+1, fidelity.DPI)
	a, err2 := h.tools.Poppler(after.Path, after.Password, page, fidelity.DPI)
	if err1 != nil || err2 != nil {
		return "pdfium (poppler failed)"
	}
	mask := fidelity.Mask(nil)
	if e.Changed[page-1] {
		for _, r := range e.Masks[page-1] {
			mask = append(mask, r.Pad(fidelity.MaskPad))
		}
	}
	d := fidelity.Compare(fidelity.Rotate(b, e.Turned[page-1]), a, float64(fidelity.DPI)/72, mask, e.Tolerance)
	if d.Beyond > 0 || d.SizeChanged {
		return fmt.Sprintf("pdfium+poppler (%d pixels)", d.Beyond)
	}
	return "pdfium only (poppler sees none)"
}

// popplerTextSame says whether poppler reads the words outside the
// operation's boxes on a page (1-based, the result's) the same before and
// after (a page moved whole: the same letters).
func (h *harness) popplerTextSame(before, after *fidelity.Snapshot, e fidelity.Expect, page int) bool {
	j := e.PageMap[page-1]
	if j < 0 {
		return false
	}
	if e.Redrawn[page-1] {
		// Moved whole: the same letters, wherever they went (a turned
		// line may break into words elsewhere).
		b, err1 := h.tools.PopplerWords(before.Path, before.Password, j+1)
		a, err2 := h.tools.PopplerWords(after.Path, after.Password, page)
		if err1 != nil || err2 != nil || len(b) == 0 {
			return false
		}
		count := map[rune]int{}
		for _, w := range b {
			for _, c := range w.Text {
				count[c]++
			}
		}
		for _, w := range a {
			for _, c := range w.Text {
				count[c]--
			}
		}
		for _, n := range count {
			if n != 0 {
				return false
			}
		}
		return true
	}
	if e.Turned[page-1] != 0 {
		return false
	}
	b, err1 := h.tools.PopplerWords(before.Path, before.Password, j+1)
	a, err2 := h.tools.PopplerWords(after.Path, after.Password, page)
	if err1 != nil || err2 != nil || len(b) == 0 {
		return false
	}
	return len(fidelity.CheckText(b, a, e.Masks[page-1])) == 0
}

// pagesToDraw picks the result's pages to draw: every page of a short
// document; for a long one the changed pages, their neighbours, the first
// and last pages and two from the middle (every page's structure is still
// compared).
func (h *harness) pagesToDraw(count int, e fidelity.Expect) []int {
	n := len(e.PageMap)
	if n <= 16 {
		out := make([]int, n)
		for i := range out {
			out[i] = i
		}
		return out
	}
	set := map[int]bool{0: true, 1: true, n - 1: true, n / 2: true, n/2 + 1: true}
	for i := range e.Changed {
		set[i] = true
		if i > 0 {
			set[i-1] = true
		}
		if i+1 < n {
			set[i+1] = true
		}
	}
	var out []int
	for i := range set {
		if i >= 0 && i < n {
			out = append(out, i)
		}
	}
	slices.Sort(out)
	return out
}

// snapshot reads a file's structure and draws the given pages (nil: the
// pages a long document is sampled at, or all of a short one).
func (h *harness) snapshot(path, password string, pages []int) (*fidelity.Snapshot, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	st, err := h.tools.Inspect(path, password)
	if err != nil {
		return nil, err
	}
	if st.Error != "" {
		return &fidelity.Snapshot{Path: path, Data: data, Password: password, Struct: st, Pages: map[int]*fidelity.Page{}}, nil
	}
	if pages == nil {
		pages = h.pagesToDraw(len(st.Pages), fidelity.Expect{PageMap: make([]int, len(st.Pages))})
	}
	drawn, count, err := h.pdfium.Pages(data, password, pages)
	if err != nil {
		return nil, err
	}
	return &fidelity.Snapshot{Path: path, Data: data, Password: password, Struct: st, Pages: drawn, Count: count}, nil
}

// ---- helpers the operations share ----

// job is an engine job holding the file under test as in.pdf.
func (r *opRun) job() (*pdfengine.Job, error) {
	j, err := r.h.engine.NewJob()
	if err != nil {
		return nil, err
	}
	return j, j.PutBytes("in.pdf", r.before.Data)
}

// query runs read-only steps on in.pdf (doc 1) and returns the report.
func (r *opRun) query(steps ...pdfengine.Step) (*pdfengine.Report, error) {
	j, err := r.job()
	if err != nil {
		return nil, err
	}
	defer j.Close()
	return j.Run(r.h.ctx, append([]pdfengine.Step{step("doc_open", map[string]any{"path": "in.pdf"})}, steps...))
}

// queryFile is query on another file.
func (r *opRun) queryFile(path string, steps ...pdfengine.Step) (*pdfengine.Report, error) {
	j, err := r.h.engine.NewJob()
	if err != nil {
		return nil, err
	}
	defer j.Close()
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	_ = j.PutBytes("q.pdf", data)
	return j.Run(r.h.ctx, append([]pdfengine.Step{step("doc_open", map[string]any{"path": "q.pdf"})}, steps...))
}

// keep copies the job's output into the run folder as this operation's
// result.
func (r *opRun) keep(j *pdfengine.Job, name string) (string, error) {
	return r.h.keep(j, name, filepath.Join("results", strings.TrimSuffix(r.entry.Name, ".pdf"), r.op+".pdf"))
}

// refused turns an engine refusal into a stated limit (the person is
// told why), anything else into an error.
func refused(err error) (*opResult, error) {
	if f, ok := fault.As(err); ok {
		// Hearth's own refusals the screen turns into a question
		// (breaks_signatures, missing_glyphs) or a message.
		return &opResult{limit: f.Code + ": " + f.Message}, nil
	}
	var se *pdfengine.StepError
	if ok := asStepError(err, &se); ok {
		return &opResult{limit: "refused: " + se.Message}, nil
	}
	return nil, err
}

func asStepError(err error, se **pdfengine.StepError) bool {
	e, ok := err.(*pdfengine.StepError)
	if ok {
		*se = e
	}
	return ok
}

// edit runs ops through Hearth's own Edit steps and keeps the result.
func (r *opRun) edit(ops ...PDFOp) (string, error) {
	j, err := r.job()
	if err != nil {
		return "", err
	}
	defer j.Close()
	steps, checks, err := editSteps(ops, "fidelity", func(i int, op PDFOp, kind stageKind) (string, error) {
		if len(op.PNG) > 0 {
			return stagePNG(j, i, op.PNG)
		}
		if kind == asPicture {
			name := fmt.Sprintf("file%d.png", i)
			return name, j.PutBytes(name, samplePicture())
		}
		data, err := os.ReadFile(r.h.insert)
		if err != nil {
			return "", err
		}
		name := fmt.Sprintf("file%d.pdf", i)
		return name, j.PutBytes(name, data)
	})
	if err != nil {
		return "", err
	}
	rep, err := run(r.h.ctx, j, steps...)
	if err != nil {
		return "", err
	}
	if err := xfaRefusal(rep, 2); err != nil {
		return "", err
	}
	if err := blockRefusal(rep, checks); err != nil {
		return "", err
	}
	if !onlyComments(ops) {
		if err := signedRefusal(rep); err != nil {
			return "", err
		}
	}
	return r.keep(j, "out.pdf")
}

// samplePicture is a 240 x 160 picture with a gradient and a frame, the
// replacement and added picture in the picture operations.
func samplePicture() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 240, 160))
	for y := 0; y < 160; y++ {
		for x := 0; x < 240; x++ {
			c := color.RGBA{uint8(x), uint8(120 + y/2), uint8(255 - x), 255}
			if x < 4 || y < 4 || x >= 236 || y >= 156 {
				c = color.RGBA{20, 20, 60, 255}
			}
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

// identity is the page map of an operation that keeps every page.
func identity(n int) []int {
	m := make([]int, n)
	for i := range m {
		m[i] = i
	}
	return m
}

// onPage is an Expect that edits one page within mask, in place, saved as
// an incremental update.
func (r *opRun) onPage(page int, mask fidelity.Mask) fidelity.Expect {
	return fidelity.Expect{PageMap: identity(len(r.before.Struct.Pages)), Changed: map[int]bool{page - 1: true},
		Masks: map[int]fidelity.Mask{page - 1: mask}, Incremental: true}
}

// line is a text line as text_lines lists it.
type line struct {
	Line int        `json:"line"`
	Text string     `json:"text"`
	Rect [4]float64 `json:"rect"`
	Font string     `json:"font"`
	Size float64    `json:"size"`
}

// lines lists the text lines of a page of path.
func (r *opRun) lines(path string, page int) ([]line, error) {
	rep, err := r.queryFile(path, step("text_lines", map[string]any{"doc": 1, "page": page}))
	if err != nil {
		return nil, err
	}
	var out struct {
		Lines []line `json:"lines"`
	}
	return out.Lines, rep.First(1, &out)
}

// pickLine finds a line in the middle of a page's running text: the page
// (of the first five) with the most lines of four words or more, and of
// those the middle one.
func (r *opRun) pickLine() (int, line, bool) {
	best, bestPage := []line(nil), 0
	for p := 1; p <= min(5, len(r.before.Struct.Pages)); p++ {
		ls, err := r.lines(r.in, p)
		if err != nil {
			continue
		}
		var good []line
		for _, l := range ls {
			if len(strings.Fields(l.Text)) >= 4 && len([]rune(l.Text)) >= 20 {
				good = append(good, l)
			}
		}
		if len(good) > len(best) {
			best, bestPage = good, p
		}
	}
	if len(best) == 0 {
		return 0, line{}, false
	}
	return bestPage, best[len(best)/2], true
}

// swapWords is a realistic edit that needs no new glyph: two neighbouring
// words in the middle of the line change places.
func swapWords(s string) string {
	w := strings.Fields(s)
	k := len(w) / 2
	if k == 0 {
		return s
	}
	w[k-1], w[k] = w[k], w[k-1]
	return strings.Join(w, " ")
}

// toRect turns engine rectangle numbers into a Rect.
func toRect(v [4]float64) fidelity.Rect { return fidelity.Rect(v) }

// blankSpot finds a place on a page with no text within the given size
// (points), for text, comments, pictures and fields that are added.
func (r *opRun) blankSpot(page int, w, h float64) (fidelity.Rect, bool) {
	pg := r.before.Pages[page-1]
	if pg == nil {
		return fidelity.Rect{}, false
	}
	b := pg.Image.Bounds()
	pw, ph := float64(b.Dx())/pg.Scale, float64(b.Dy())/pg.Scale
	for y := 10.0; y+h < ph-10; y += 6 {
		for x := 10.0; x+w < pw-10; x += 6 {
			cand := fidelity.Rect{x, y, x + w, y + h}
			if blank(pg, cand.Pad(3)) {
				return cand, true
			}
		}
	}
	return fidelity.Rect{}, false
}

// blank says whether a region of a drawn page is white paper.
func blank(pg *fidelity.Page, rc fidelity.Rect) bool {
	b := pg.Image.Bounds()
	x0, y0 := max(0, int(rc[0]*pg.Scale)), max(0, int(rc[1]*pg.Scale))
	x1, y1 := min(b.Dx(), int(rc[2]*pg.Scale)), min(b.Dy(), int(rc[3]*pg.Scale))
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			o := pg.Image.PixOffset(x, y)
			if pg.Image.Pix[o] < 250 || pg.Image.Pix[o+1] < 250 || pg.Image.Pix[o+2] < 250 {
				return false
			}
		}
	}
	return true
}

// newAnnotRects are the display boxes of annotations a page gained.
func newAnnotRects(before, after fidelity.PageStruct) fidelity.Mask {
	had := map[string]bool{}
	for _, a := range before.Annots {
		had[a.Ref] = true
	}
	var m fidelity.Mask
	for _, a := range after.Annots {
		if !had[a.Ref] || a.Ref == "" {
			m = append(m, fidelity.Display(a.Rect, after))
		}
	}
	return m
}

// ---- the operations ----

func operations() []fidOp {
	return []fidOp{
		{"block_word", true, opBlockWord},
		{"block_grow", false, opBlockGrow},
		{"block_shrink", false, opBlockShrink},
		{"block_new_glyph", false, opBlockNewGlyph},
		{"block_typo", true, opBlockTypo},
		{"replace", false, opReplace},
		{"add_text", true, opAddText},
		{"comment", true, opComment},
		{"picture_replace", false, opPicture("replace")},
		{"picture_turn", false, opPicture("rotate_by")},
		{"picture_flip", false, opPicture("flip_horizontal")},
		{"picture_delete", false, opPicture("delete")},
		{"picture_move", false, opPicture("move")},
		{"picture_resize", false, opPicture("resize")},
		{"picture_crop", false, opPicture("crop")},
		{"picture_add", true, opPictureAdd},
		{"picture_add_centred", false, opPictureAddCentred},
		{"form_fill", true, opFormFill},
		{"form_fill_engine", true, opFormFillEngine},
		{"field_add", false, opFieldAdd},
		{"field_props", false, opFieldProps},
		{"field_delete", false, opFieldDelete},
		{"flatten", true, opFlatten},
		{"annotate_pdfjs", true, opAnnotate},
		{"page_turn", true, opPageTurn},
		{"page_delete", false, opPageDelete},
		{"page_move", false, opPageMove},
		{"page_blank", false, opPageBlank},
		{"page_insert", false, opPageInsert},
		{"extract", true, opExtract},
		{"split", false, opSplit},
		{"merge", false, opMerge},
		{"compress", true, opCompress},
		{"ocr", false, opOCR},
		{"redact_box", true, opRedactBox},
		{"redact_word", false, opRedactWord},
		{"redact_pattern", false, opRedactPattern},
		{"sign", false, opSign},
		{"signed_then_annotate", true, opSignedThenAnnotate},
		{"signed_then_fill", false, opSignedThenFill},
		{"fill_detected", true, opFillDetected},
		{"place_text_suggestion", true, opPlaceText},
		{"place_signature_suggestion", true, opPlaceSignature},
	}
}

// pickBlock finds a paragraph of running text: the page (of the first
// five) with the most paragraphs of three rows or more, and of those the
// middle one, as a person editing an abstract or a report picks one.
func (r *opRun) pickBlock() (int, paragraph, bool) {
	var best []paragraph
	bestPage := 0
	for p := 1; p <= min(5, len(r.before.Struct.Pages)); p++ {
		ps, err := r.paragraphs(r.in, p)
		if err != nil {
			continue
		}
		var good []paragraph
		for _, q := range ps {
			if strings.Count(q.EditorText, "\n") >= 2 && len(strings.Fields(q.Text)) >= 12 {
				good = append(good, q)
			}
		}
		if len(good) > len(best) {
			best, bestPage = good, p
		}
	}
	if len(best) == 0 {
		return 0, paragraph{}, false
	}
	return bestPage, best[len(best)/2], true
}

// editBlock rewrites paragraph p of page with text as the in-place editor
// does (edit_block), and expects only the paragraph's old and new boxes to
// change: each padded down and up by a third of the font size, for the
// glyphs that reach past the typographic box (descenders, accents).
func (r *opRun) editBlock(page int, p paragraph, text, what string) (*opResult, error) {
	out, err := r.edit(PDFOp{Op: "edit_block", Page: page, Paragraph: p.Paragraph, Before: p.EditorText, Text: text})
	if err != nil {
		return refused(err)
	}
	pad := func(q paragraph) fidelity.Rect {
		d := max(q.Size, 4) / 3
		return fidelity.Rect{q.Rect[0] - 1, q.Rect[1] - d, q.Rect[2] + 1, q.Rect[3] + d}
	}
	// The edited text may read as one paragraph or as several after the
	// rewrite, or as part of a neighbour (as the page's grouping reads the
	// new rows): every paragraph that is not on the page as it was and
	// where it was holds the edit. Its box is the region allowed to change;
	// the pixels and words outside it are what the harness compares.
	mask := fidelity.Mask{pad(p)}
	before, _ := r.paragraphs(r.in, page)
	key := func(q paragraph) string {
		return fmt.Sprintf("%s|%.1f|%.1f|%.1f|%.1f", q.Text, q.Rect[0], q.Rect[1], q.Rect[2], q.Rect[3])
	}
	had := map[string]bool{}
	for _, b := range before {
		had[key(b)] = true
	}
	after, _ := r.paragraphs(out, page)
	for _, a := range after {
		if !had[key(a)] && strings.Contains(letters(a.Text), letters(firstWords(text, 4))) {
			mask = append(mask, pad(a))
		}
	}
	return &opResult{out: out, expect: r.onPage(page, mask), note: fmt.Sprintf("page %d paragraph %d, %s: %q", page, p.Paragraph, what, text)}, nil
}

// firstWords is the first n words of s.
func firstWords(s string, n int) string {
	w := strings.Fields(s)
	return strings.Join(w[:min(n, len(w))], " ")
}

// opBlockWord replaces a word in the middle of a paragraph (two
// neighbouring words change places, so no glyph is new).
func opBlockWord(r *opRun) (*opResult, error) {
	page, p, ok := r.pickBlock()
	if !ok {
		return &opResult{skip: "no paragraph of running text in the first pages"}, nil
	}
	return r.editBlock(page, p, swapWords(strings.ReplaceAll(p.EditorText, "\n", " ")), "a word replaced")
}

// opBlockGrow adds a row's worth of the paragraph's own words at its end:
// it grows by a line, downward, and nothing outside it moves.
func opBlockGrow(r *opRun) (*opResult, error) {
	page, p, ok := r.pickBlock()
	if !ok {
		return &opResult{skip: "no paragraph of running text in the first pages"}, nil
	}
	first, _, _ := strings.Cut(p.EditorText, "\n")
	return r.editBlock(page, p, strings.ReplaceAll(p.EditorText, "\n", " ")+" "+first, "grown by a line")
}

// opBlockShrink drops the paragraph's last row: it shrinks by a line.
func opBlockShrink(r *opRun) (*opResult, error) {
	page, p, ok := r.pickBlock()
	if !ok {
		return &opResult{skip: "no paragraph of running text in the first pages"}, nil
	}
	rows := strings.Split(p.EditorText, "\n")
	return r.editBlock(page, p, strings.Join(rows[:len(rows)-1], " "), "shrunk by a line")
}

// opBlockNewGlyph types a character the paragraph's font (a subset, in
// most files) has no glyph for. Hearth must not silently set it in
// another face: it refuses and says so (the editor asks the person at the
// block first), or the font has the glyph.
func opBlockNewGlyph(r *opRun) (*opResult, error) {
	page, p, ok := r.pickBlock()
	if !ok {
		return &opResult{skip: "no paragraph of running text in the first pages"}, nil
	}
	w := strings.Fields(p.EditorText)
	w[len(w)/2] = "Žižek"
	return r.editBlock(page, p, strings.Join(w, " "), "a letter the subset lacks")
}

// opBlockTypo fixes a typo in a paragraph's first row: two letters of
// its last word change places, each row kept on its own (the editor sends
// a row the page ends early, a heading or a centred line, as a line of its
// own). Only that row may change: every row below stays exactly where it
// was (Maintainer's book, 2026-11-25: such an edit moved the rows below down
// by half the font size). PDFium's characters give the first row's band.
func opBlockTypo(r *opRun) (*opResult, error) {
	page, p, ok := r.pickBlock()
	if !ok {
		return &opResult{skip: "no paragraph of running text in the first pages"}, nil
	}
	rows := strings.Split(p.EditorText, "\n")
	words := strings.Fields(rows[0])
	last := []rune(words[len(words)-1])
	if len(last) < 2 || last[0] == last[1] {
		return &opResult{skip: "the first row's last word has no two letters to swap"}, nil
	}
	last[0], last[1] = last[1], last[0]
	rows[0] = strings.TrimRight(rows[0][:strings.LastIndex(rows[0], words[len(words)-1])], " ") + " " + string(last)
	rows[0] = strings.TrimLeft(rows[0], " ")
	band, ok := r.firstRow(page, p)
	if !ok {
		return &opResult{skip: "PDFium reads no characters in the paragraph"}, nil
	}
	out, err := r.edit(PDFOp{Op: "edit_block", Page: page, Paragraph: p.Paragraph, Before: p.EditorText, Text: strings.Join(rows, "\n")})
	if err != nil {
		return refused(err)
	}
	return &opResult{out: out, expect: r.onPage(page, fidelity.Mask{band}), note: fmt.Sprintf("page %d paragraph %d, a typo fixed in the first row: %q", page, p.Paragraph, rows[0])}, nil
}

// firstRow is the band of paragraph p's first row as PDFium reads the page
// before the edit (points from the displayed page's top-left), across the
// paragraph's width and padded for the glyphs' reach.
func (r *opRun) firstRow(page int, p paragraph) (fidelity.Rect, bool) {
	pg := r.before.Pages[page-1]
	if pg == nil {
		return fidelity.Rect{}, false
	}
	in := fidelity.Rect{p.Rect[0] - 1, p.Rect[1] - 1, p.Rect[2] + 1, p.Rect[3] + 1}
	top := math.Inf(1)
	for _, c := range pg.Chars {
		if strings.TrimSpace(c.Text) != "" && in.Contains((c.Box[0]+c.Box[2])/2, (c.Box[1]+c.Box[3])/2) {
			top = min(top, c.Box[1])
		}
	}
	if math.IsInf(top, 1) {
		return fidelity.Rect{}, false
	}
	bottom := top
	for _, c := range pg.Chars {
		if strings.TrimSpace(c.Text) != "" && in.Contains((c.Box[0]+c.Box[2])/2, (c.Box[1]+c.Box[3])/2) && c.Box[1] < top+p.Size*0.6 {
			bottom = max(bottom, c.Box[3])
		}
	}
	d := max(p.Size, 4) / 3
	return fidelity.Rect{p.Rect[0] - 1, top - d, p.Rect[2] + 1, bottom + d}, true
}

// paragraph is one of text_paragraphs' paragraphs.
type paragraph struct {
	Paragraph  int        `json:"paragraph"`
	Text       string     `json:"text"`
	EditorText string     `json:"editor_text"`
	Rect       [4]float64 `json:"rect"`
	Size       float64    `json:"size"`
}

func (r *opRun) paragraphs(path string, page int) ([]paragraph, error) {
	rep, err := r.queryFile(path, step("text_paragraphs", map[string]any{"doc": 1, "page": page}))
	if err != nil {
		return nil, err
	}
	var out struct {
		Paragraphs []paragraph `json:"paragraphs"`
	}
	return out.Paragraphs, rep.First(1, &out)
}

// opReplace corrects a word throughout one page: a word that occurs in a
// paragraph is replaced by another word of the same paragraph (so its
// font has the glyphs), the way a typo is fixed.
func opReplace(r *opRun) (*opResult, error) {
	page, l, ok := r.pickLine()
	if !ok {
		return &opResult{skip: "no running text"}, nil
	}
	words := strings.Fields(l.Text)
	var find, repl string
	for _, w := range words {
		w = strings.TrimFunc(w, func(c rune) bool { return !unicode.IsLetter(c) })
		if len([]rune(w)) >= 5 && find == "" {
			find = w
		} else if len([]rune(w)) >= 4 && find != "" && w != find && repl == "" {
			repl = w
		}
	}
	if find == "" || repl == "" {
		return &opResult{skip: "no two words to swap in the chosen line"}, nil
	}
	pb, err := r.paragraphs(r.in, page)
	if err != nil {
		return nil, err
	}
	out, err := r.edit(PDFOp{Op: "replace", Find: find, Text: repl, Pages: []int{page}})
	if err != nil {
		return refused(err)
	}
	pa, _ := r.paragraphs(out, page)
	var mask fidelity.Mask
	// Find and replace ignores letter case, as the find bar does.
	has := func(text, word string) bool { return strings.Contains(strings.ToLower(text), strings.ToLower(word)) }
	for _, p := range pb {
		if has(p.Text, find) {
			mask = append(mask, toRect(p.Rect))
		}
	}
	for _, p := range pa {
		if has(p.Text, repl) {
			mask = append(mask, toRect(p.Rect))
		}
	}
	return &opResult{out: out, expect: r.onPage(page, mask), note: fmt.Sprintf("page %d: %q -> %q", page, find, repl)}, nil
}

func opAddText(r *opRun) (*opResult, error) {
	spot, ok := r.blankSpot(1, 150, 18)
	if !ok {
		return &opResult{skip: "no blank place on page 1"}, nil
	}
	// The point is the text's top-left corner, where the person clicked.
	at := []float64{spot[0], spot[1]}
	out, err := r.edit(PDFOp{Op: "add_text", Page: 1, Point: at, Text: "Reviewed by Ada", Size: 12})
	if err != nil {
		return refused(err)
	}
	e := r.onPage(1, fidelity.Mask{spot})
	e.NewFonts = true
	return &opResult{out: out, expect: e, note: fmt.Sprintf("at %.0f,%.0f", at[0], at[1])}, nil
}

func opComment(r *opRun) (*opResult, error) {
	spot, ok := r.blankSpot(1, 30, 30)
	if !ok {
		return &opResult{skip: "no blank place on page 1"}, nil
	}
	out, err := r.edit(PDFOp{Op: "note", Page: 1, Point: []float64{spot[0], spot[1]}, Text: "Please check this figure."})
	if err != nil {
		return refused(err)
	}
	after, err := r.h.tools.Inspect(out, r.entry.Password)
	if err != nil {
		return nil, err
	}
	// The note's icon is drawn upright where the person clicked, also on
	// a turned page (comments do not turn with it): that place too.
	mask := append(newAnnotRects(r.before.Struct.Pages[0], after.Pages[0]), spot)
	res := &opResult{out: out, expect: r.onPage(1, mask)}
	// A comment is a change a signature allows: the signature must hold.
	if r.entry.Has("signed-hearth") {
		res.extra = r.signaturesValid(out, true)
	}
	return res, nil
}

// picture is one of page_images' pictures.
type picture struct {
	Image   int        `json:"image"`
	Rect    [4]float64 `json:"rect"`
	Visible []float64  `json:"visible_rect"`
	Kind    string     `json:"kind"`
	Pixels  [2]int     `json:"pixels"`
}

func (r *opRun) pictures(path string, page int) ([]picture, error) {
	rep, err := r.queryFile(path, step("page_images", map[string]any{"doc": 1, "page": page}))
	if err != nil {
		return nil, err
	}
	var out struct {
		Images []picture `json:"images"`
	}
	return out.Images, rep.First(1, &out)
}

// pickPicture finds the largest raster picture on the first pages that
// have one: its page and its listing (page_images), or page 0.
func (r *opRun) pickPicture() (int, picture) {
	for p := 1; p <= min(6, len(r.before.Struct.Pages)); p++ {
		pics, err := r.pictures(r.in, p)
		if err != nil {
			continue
		}
		var pick *picture
		for i := range pics {
			pc := &pics[i]
			if pc.Kind != "image" || pc.Pixels[0] < 16 {
				continue
			}
			if pick == nil || area(pc.Rect) > area(pick.Rect) {
				pick = pc
			}
		}
		if pick != nil {
			return p, *pick
		}
	}
	return 0, picture{}
}

// shown is the part of a picture the page shows: its crop, if it has one.
func (pc picture) shown() fidelity.Rect {
	if len(pc.Visible) == 4 {
		return fidelity.Rect{pc.Visible[0], pc.Visible[1], pc.Visible[2], pc.Visible[3]}
	}
	return toRect(pc.Rect)
}

// opPicture applies one of the picture menu's actions to the largest
// raster picture of the first pages. Move, resize and crop are what the
// Edit mode's handles send (image move with the whole new box, image
// crop with the part to keep).
func opPicture(action string) func(r *opRun) (*opResult, error) {
	return func(r *opRun) (*opResult, error) {
		p, pick := r.pickPicture()
		if p == 0 {
			return &opResult{skip: "no picture in the first pages"}, nil
		}
		op := PDFOp{Op: "image", Page: p, Image: pick.Image, Action: action}
		rc := toRect(pick.Rect)
		mask := fidelity.Mask{rc}
		var want fidelity.Rect // the box the picture must end in (move, resize, crop)
		switch action {
		case "rotate_by":
			op.Degrees = 90
			cx, cy := (rc[0]+rc[2])/2, (rc[1]+rc[3])/2
			hw, hh := (rc[3]-rc[1])/2, (rc[2]-rc[0])/2
			mask = append(mask, fidelity.Rect{cx - hw, cy - hh, cx + hw, cy + hh})
		case "move":
			// A whole number of the harness's pixels toward the page's
			// middle, so the moved picture can be compared pixel for pixel.
			d := movePixels * 72 / float64(fidelity.DPI)
			pg := r.before.Struct.Pages[p-1]
			box := fidelity.Display(pg.CropBox, pg)
			dx, dy := d, d
			if (rc[0]+rc[2])/2 > (box[0]+box[2])/2 {
				dx = -d
			}
			if (rc[1]+rc[3])/2 > (box[1]+box[3])/2 {
				dy = -d
			}
			want = fidelity.Rect{rc[0] + dx, rc[1] + dy, rc[2] + dx, rc[3] + dy}
			op.Action, op.Rect = "move", want[:]
			mask = append(mask, want)
		case "resize":
			// Three quarters of its size from its top-left corner, as a
			// corner handle drags it.
			want = fidelity.Rect{rc[0], rc[1], rc[0] + (rc[2]-rc[0])*0.75, rc[1] + (rc[3]-rc[1])*0.75}
			op.Action, op.Rect = "move", want[:]
		case "crop":
			// The middle three fifths of what shows.
			v := pick.shown()
			w, h := v[2]-v[0], v[3]-v[1]
			want = fidelity.Rect{v[0] + w/5, v[1] + h/5, v[2] - w/5, v[3] - h/5}
			op.Rect = want[:]
		}
		before, err := r.h.tools.Images(r.in, r.entry.Password, p)
		if err != nil {
			return nil, err
		}
		// For a move, the page without the picture (deleted; kept under
		// its own name, as a result's file is named after the operation),
		// to tell the picture's own pixels from what else is drawn there.
		bare := ""
		if action == "move" {
			if path, err := r.edit(PDFOp{Op: "image", Page: p, Image: pick.Image, Action: "delete"}); err == nil {
				bare = strings.TrimSuffix(path, ".pdf") + "-bare.pdf"
				if os.Rename(path, bare) != nil {
					bare = ""
				}
			}
		}
		out, err := r.edit(op)
		if err != nil {
			return refused(err)
		}
		res := &opResult{out: out, expect: r.onPage(p, mask), note: fmt.Sprintf("page %d picture %d (%dx%d)", p, pick.Image, pick.Pixels[0], pick.Pixels[1])}
		res.extra = append(res.extra, r.picturePlaced(out, p, pick, action, want)...)
		// Every picture stored in the file is kept byte for byte (none
		// decoded and stored again at another quality), but the one a
		// replace or delete took out.
		after, err := r.h.tools.Images(out, r.entry.Password, p)
		if err != nil {
			return nil, err
		}
		res.extra = append(res.extra, keptPictures(p, before, after, action == "replace" || action == "delete")...)
		if action == "move" || action == "crop" {
			res.extra = append(res.extra, r.samePixels(p, r.in, out, bare, pick.shown(), want, action)...)
		}
		return res, nil
	}
}

// movePixels is how far picture_move moves a picture, in the harness's
// pixels (at fidelity.DPI).
const movePixels = 36

// picturePlaced checks where the edited picture ended, by the engine's
// own listing of the result: a move or resize in the box asked for, a
// crop showing the part asked for, a replacement in its own shape (the
// sample picture's 3:2) inside the old box.
func (r *opRun) picturePlaced(out string, page int, pick picture, action string, want fidelity.Rect) []fidelity.Failure {
	fail := func(format string, args ...any) []fidelity.Failure {
		return []fidelity.Failure{{Page: page, Kind: "picture", Detail: fmt.Sprintf(format, args...)}}
	}
	if action == "delete" || action == "rotate_by" || action == "flip_horizontal" {
		return nil
	}
	pics, err := r.pictures(out, page)
	if err != nil || pick.Image > len(pics) {
		return fail("picture %d is not listed after the edit (%v)", pick.Image, err)
	}
	got := pics[pick.Image-1]
	near := func(a, b fidelity.Rect, tol float64) bool {
		for i := range a {
			if math.Abs(a[i]-b[i]) > tol {
				return false
			}
		}
		return true
	}
	switch action {
	case "move", "resize":
		if !near(toRect(got.Rect), want, 0.05) {
			return fail("picture %d is at %v, asked for %v", pick.Image, got.Rect, want)
		}
	case "crop":
		if !near(got.shown(), want, 0.05) {
			return fail("picture %d shows %v, asked to keep %v", pick.Image, got.shown(), want)
		}
		if !near(toRect(got.Rect), toRect(pick.Rect), 0.05) {
			return fail("cropping moved picture %d from %v to %v", pick.Image, pick.Rect, got.Rect)
		}
	case "replace":
		g, old := toRect(got.Rect), toRect(pick.Rect)
		w, h := g[2]-g[0], g[3]-g[1]
		if h <= 0 || math.Abs(w/h-1.5) > 0.01 {
			return fail("the replacement is %.1f × %.1f, not in its own 3:2 shape", w, h)
		}
		if !old.Pad(0.05).Contains(g[0], g[1]) || !old.Pad(0.05).Contains(g[2], g[3]) {
			return fail("the replacement at %v is not inside the old picture's box %v", g, old)
		}
		if math.Abs(w-(old[2]-old[0])) > 0.05 && math.Abs(h-(old[3]-old[1])) > 0.05 {
			return fail("the replacement at %v does not fill the old box %v in either direction", g, old)
		}
	}
	return nil
}

// keptPictures says which stored pictures an edit changed: every image
// object the page drew is still there with the same bytes, but for one
// the edit took out (taking, for replace and delete).
func keptPictures(page int, before, after []fidelity.StoredImage, taking bool) []fidelity.Failure {
	now := map[string]string{}
	for _, im := range after {
		now[im.Ref] = im.SHA
	}
	var fails []fidelity.Failure
	gone := 0
	for _, im := range before {
		sha, ok := now[im.Ref]
		switch {
		case !ok:
			gone++
		case sha != im.SHA:
			fails = append(fails, fidelity.Failure{Page: page, Kind: "picture", Detail: fmt.Sprintf("picture %s (%dx%d, %s) is stored differently after the edit", im.Ref, im.Width, im.Height, im.Filter)})
		}
	}
	if allowed := map[bool]int{true: 1, false: 0}[taking]; gone > allowed {
		fails = append(fails, fidelity.Failure{Page: page, Kind: "picture", Detail: fmt.Sprintf("%d stored pictures are gone after the edit", gone)})
	}
	return fails
}

// samePixels compares a picture with itself after a move or a crop: the
// pixels of what showed at from in the original against those at to in
// the result (a move: the same size; a crop: to inside from, in place).
// For a move, only pixels where the page without the picture (bareFile:
// the same page with the picture deleted) is paper both at the old place
// and at the new one are compared: there the picture is drawn on nothing
// else, so what is seen is the picture alone (another object drawn over
// or under it, a caption, a blended background, stays where it was and
// is not the picture's). At most one in a hundred may differ by more
// than the harness's tolerance, in PDFium's drawing and in poppler's
// both: each resamples a picture differently at another place or under
// a clip on some files (PDFium on the PDF 2.0 sample, poppler on Free
// Culture's cover), and as for the page's pixels, a difference only one
// renderer sees is that renderer's.
func (r *opRun) samePixels(page int, in, out, bareFile string, from, to fidelity.Rect, action string) []fidelity.Failure {
	type drawn struct{ before, after, bare *image.RGBA }
	pdfium := func(path string) *image.RGBA {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		pages, _, err := r.h.pdfium.Pages(data, r.entry.Password, []int{page - 1})
		if err != nil || pages[page-1] == nil {
			return nil
		}
		return pages[page-1].Image
	}
	poppler := func(path string) *image.RGBA {
		img, err := r.h.tools.Poppler(path, r.entry.Password, page, fidelity.DPI)
		if err != nil {
			return nil
		}
		return img
	}
	var notes []string
	failed := 0
	for _, rd := range []struct {
		name string
		draw func(string) *image.RGBA
	}{{"PDFium", pdfium}, {"poppler", poppler}} {
		d := drawn{rd.draw(in), rd.draw(out), nil}
		if action == "move" && bareFile != "" {
			d.bare = rd.draw(bareFile)
		}
		if d.before == nil || d.after == nil || (action == "move" && d.bare == nil) {
			return []fidelity.Failure{{Page: page, Kind: "unverifiable", Detail: "the picture's pixels not compared: " + rd.name + " did not draw the page"}}
		}
		differ, total := pixelsDiffer(d.before, d.after, d.bare, float64(fidelity.DPI)/72, from, to, action)
		if total == 0 {
			return []fidelity.Failure{{Page: page, Kind: "unverifiable", Detail: "no bare paper where the picture went to compare its pixels on"}}
		}
		notes = append(notes, fmt.Sprintf("%s %d of %d (%.1f%%)", rd.name, differ, total, 100*float64(differ)/float64(total)))
		if differ*100 > total {
			failed++
		}
	}
	verb := map[string]string{"move": "moved", "crop": "cropped"}[action]
	switch failed {
	case 2:
		return []fidelity.Failure{{Page: page, Kind: "picture", Detail: fmt.Sprintf("the %s picture's pixels differ from the original's: %s", verb, strings.Join(notes, ", "))}}
	case 1:
		return []fidelity.Failure{{Page: page, Kind: "unverifiable", Detail: fmt.Sprintf("the %s picture's pixels differ for one renderer only: %s", verb, strings.Join(notes, ", "))}}
	}
	return nil
}

// pixelsDiffer counts the pixels samePixels compares, and those that
// differ by more than the tolerance, on pages drawn at k pixels a point.
// A renderer snaps a picture's edges to its pixel grid, so a move by a
// whole number of pixels can land a pixel off either way: the best of
// the nine alignments within a pixel counts (where the picture is, to a
// twentieth of a point, is checked from the engine's own listing).
func pixelsDiffer(before, after, bare *image.RGBA, k float64, from, to fidelity.Rect, action string) (differ, total int) {
	src := to
	if action == "move" {
		src = fidelity.Rect{from[0], from[1], from[0] + (to[2] - to[0]), from[1] + (to[3] - to[1])}
	}
	ox, oy := int(math.Round((src[0]-to[0])*k)), int(math.Round((src[1]-to[1])*k))
	differ = -1
	for _, dy := range []int{0, -1, 1} {
		for _, dx := range []int{0, -1, 1} {
			if action != "move" && (dx != 0 || dy != 0) {
				continue
			}
			d, t := pixelsDifferAt(before, after, bare, k, to, ox+dx, oy+dy, action)
			if differ < 0 || d*total < differ*t || (total == 0 && t > 0) {
				differ, total = d, t
			}
		}
	}
	return max(differ, 0), total
}

// pixelsDifferAt compares the result's pixels in to with the original's
// (ox, oy) pixels away.
func pixelsDifferAt(before, after, bare *image.RGBA, k float64, to fidelity.Rect, ox, oy int, action string) (differ, total int) {
	b, a := before.Bounds(), after.Bounds()
	x0, y0 := int(math.Ceil(to[0]*k))+1, int(math.Ceil(to[1]*k))+1
	x1, y1 := int(math.Floor(to[2]*k))-1, int(math.Floor(to[3]*k))-1
	paper := func(img *image.RGBA, x, y int) bool {
		o := img.PixOffset(x, y)
		return img.Pix[o] >= 250 && img.Pix[o+1] >= 250 && img.Pix[o+2] >= 250
	}
	for y := max(y0, 0); y < min(y1, a.Dy()); y++ {
		for x := max(x0, 0); x < min(x1, a.Dx()); x++ {
			bx, by := x+ox, y+oy
			if bx < 0 || by < 0 || bx >= b.Dx() || by >= b.Dy() || x >= b.Dx() || y >= b.Dy() {
				continue
			}
			if action == "move" && (!paper(bare, x, y) || !paper(bare, bx, by)) {
				continue
			}
			total++
			pa, pb := after.PixOffset(x, y), before.PixOffset(bx, by)
			for c := 0; c < 3; c++ {
				if d := int(after.Pix[pa+c]) - int(before.Pix[pb+c]); d > 8 || d < -8 {
					differ++
					break
				}
			}
		}
	}
	return differ, total
}

func area(r [4]float64) float64 { return math.Abs(r[2]-r[0]) * math.Abs(r[3]-r[1]) }

func opPictureAdd(r *opRun) (*opResult, error) {
	spot, ok := r.blankSpot(1, 120, 80)
	if !ok {
		return &opResult{skip: "no blank place on page 1"}, nil
	}
	out, err := r.edit(PDFOp{Op: "add_image", Page: 1, Rect: spot[:], File: 1})
	if err != nil {
		return refused(err)
	}
	return &opResult{out: out, expect: r.onPage(1, fidelity.Mask{spot})}, nil
}

// opPictureAddCentred adds a picture as the Edit mode's Add a picture
// does: no box, the engine places it centred in its own shape. The
// change may cover only where the engine listed it.
func opPictureAddCentred(r *opRun) (*opResult, error) {
	before, err := r.pictures(r.in, 1)
	if err != nil {
		return refused(err)
	}
	out, err := r.edit(PDFOp{Op: "add_image", Page: 1, File: 1})
	if err != nil {
		return refused(err)
	}
	after, err := r.pictures(out, 1)
	if err != nil || len(after) != len(before)+1 {
		return nil, fmt.Errorf("the added picture is not listed (%d before, %d after): %v", len(before), len(after), err)
	}
	got := after[len(after)-1]
	res := &opResult{out: out, expect: r.onPage(1, fidelity.Mask{toRect(got.Rect)})}
	w, h := got.Rect[2]-got.Rect[0], got.Rect[3]-got.Rect[1]
	if h <= 0 || math.Abs(w/h-1.5) > 0.01 {
		res.extra = append(res.extra, fidelity.Failure{Page: 1, Kind: "picture", Detail: fmt.Sprintf("the added picture is %.1f x %.1f, not in its own 3:2 shape", w, h)})
	}
	return res, nil
}

// pdfjsSave runs the browser's save path (pdf.js saveDocument) with spec.
func (r *opRun) pdfjsSave(in string, spec any) (string, [][]float64, error) {
	if !r.h.havePdfjs() {
		return "", nil, errNoPdfjs
	}
	if r.dynamicXFA() {
		return "", nil, ErrDynamicXFA
	}
	out := filepath.Join(r.h.dir, "results", strings.TrimSuffix(r.entry.Name, ".pdf"), r.op+".pdf")
	_ = os.MkdirAll(filepath.Dir(out), 0o755)
	body, _ := json.Marshal(spec)
	cmd := exec.Command("node", "fidelity/pdfjs-save.mjs", r.h.web, in, out)
	cmd.Stdin = bytes.NewReader(body)
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	if err := cmd.Run(); err != nil {
		return "", nil, fmt.Errorf("pdf.js save: %v: %s", err, lastLine(se.String()))
	}
	var res struct {
		Rects [][]float64 `json:"rects"`
	}
	if err := json.Unmarshal(so.Bytes(), &res); err != nil {
		return "", nil, err
	}
	return out, res.Rects, nil
}

// dynamicXFA says whether the file is a dynamic XFA form, which the
// workspace opens read-only (pdf.js's save cannot write to one either).
func (r *opRun) dynamicXFA() bool {
	rep, err := r.query(infoStep())
	return err == nil && xfaRefusal(rep, 1) != nil
}

// errNoPdfjs: web/node_modules is missing, so the browser's save path
// cannot run; the operations that need it are skipped.
var errNoPdfjs = fmt.Errorf("web/node_modules is missing (npm ci in web/)")

func (h *harness) havePdfjs() bool {
	_, err := os.Stat(filepath.Join(h.web, "node_modules", "pdfjs-dist"))
	return err == nil
}

func lastLine(s string) string {
	ls := strings.Split(strings.TrimSpace(s), "\n")
	return ls[len(ls)-1]
}

// pdfjsExpect is the Expect of a pdf.js save that changed the boxes rects
// ([page, x0, y0, x1, y1]).
func (r *opRun) pdfjsExpect(rects [][]float64) fidelity.Expect {
	e := fidelity.Expect{PageMap: identity(len(r.before.Struct.Pages)), Changed: map[int]bool{}, Masks: map[int]fidelity.Mask{}, Incremental: true}
	for _, rc := range rects {
		p := int(rc[0]) - 1
		e.Changed[p] = true
		e.Masks[p] = append(e.Masks[p], fidelity.Rect{rc[1], rc[2], rc[3], rc[4]})
	}
	return e
}

func opFormFill(r *opRun) (*opResult, error) {
	if len(r.before.Struct.Fields) == 0 {
		return &opResult{skip: "no form fields"}, nil
	}
	out, rects, err := r.pdfjsSave(r.in, map[string]any{"fields": "auto"})
	if err == errNoPdfjs {
		return &opResult{skip: err.Error()}, nil
	}
	if err == ErrDynamicXFA {
		return refused(err)
	}
	if err != nil {
		return nil, err
	}
	if len(rects) == 0 {
		return &opResult{skip: "no fillable text field or checkbox"}, nil
	}
	e := r.pdfjsExpect(rects)
	e.Allow = map[string]bool{"annots": true}
	return &opResult{out: out, expect: e, note: fmt.Sprintf("%d fields", len(rects))}, nil
}

// opFormFillEngine fills the form as the Copilot does (FillForm: the
// engine's own form_fill, an incremental update): every text field
// that takes text and every check box, at most 20. Only the fields'
// places may change on the pages.
func opFormFillEngine(r *opRun) (*opResult, error) {
	if len(r.before.Struct.Fields) == 0 {
		return &opResult{skip: "no form fields"}, nil
	}
	rep, err := r.query(step("form_fields", map[string]any{"doc": 1}))
	if err != nil {
		return refused(err)
	}
	var ff struct {
		Fields []struct {
			Name     string      `json:"name"`
			Type     string      `json:"type"`
			Page     *int        `json:"page"`
			Rect     *[4]float64 `json:"rect"`
			ReadOnly bool        `json:"read_only"`
			MaxLen   int         `json:"max_length"`
		} `json:"fields"`
	}
	if err := rep.First(1, &ff); err != nil {
		return nil, err
	}
	values := map[string]any{}
	var rects [][]float64
	for _, f := range ff.Fields {
		if f.ReadOnly || f.Page == nil || f.Rect == nil || len(values) == 20 {
			continue
		}
		switch f.Type {
		case "text":
			v := "Fidelity"
			if f.MaxLen > 0 && f.MaxLen < len(v) {
				v = v[:f.MaxLen]
			}
			values[f.Name] = v
		case "checkbox":
			values[f.Name] = true
		default:
			continue
		}
		rc := *f.Rect
		rects = append(rects, []float64{float64(*f.Page), rc[0], rc[1], rc[2], rc[3]})
	}
	if len(values) == 0 {
		return &opResult{skip: "no fillable text field or checkbox"}, nil
	}
	j, err := r.job()
	if err != nil {
		return nil, err
	}
	defer j.Close()
	if err := fillJob(r.h.ctx, j, values); err != nil {
		return refused(err)
	}
	out, err := r.keep(j, "out.pdf")
	if err != nil {
		return nil, err
	}
	e := r.pdfjsExpect(rects)
	e.Allow = map[string]bool{"annots": true}
	return &opResult{out: out, expect: e, note: fmt.Sprintf("%d fields", len(values))}, nil
}

func opAnnotate(r *opRun) (*opResult, error) {
	spot, ok := r.blankSpot(1, 160, 70)
	if !ok {
		return &opResult{skip: "no blank place on page 1"}, nil
	}
	editors := []map[string]any{
		{"type": "freetext", "page": 1, "rect": []float64{spot[0], spot[1], spot[0] + 150, spot[1] + 16}, "text": "Checked"},
		{"type": "ink", "page": 1, "rect": []float64{spot[0], spot[1] + 22, spot[0] + 60, spot[1] + 50}},
		{"type": "highlight", "page": 1, "rect": []float64{spot[0] + 70, spot[1] + 22, spot[0] + 150, spot[1] + 34}},
	}
	out, rects, err := r.pdfjsSave(r.in, map[string]any{"editors": editors})
	if err == errNoPdfjs {
		return &opResult{skip: err.Error()}, nil
	}
	if err == ErrDynamicXFA {
		return refused(err)
	}
	if err != nil {
		return nil, err
	}
	return &opResult{out: out, expect: r.pdfjsExpect(rects)}, nil
}

func opFieldAdd(r *opRun) (*opResult, error) {
	spot, ok := r.blankSpot(1, 160, 20)
	if !ok {
		return &opResult{skip: "no blank place on page 1"}, nil
	}
	out, err := r.edit(PDFOp{Op: "add_field", Page: 1, Rect: spot[:], Type: "text", Name: "FidelityField"})
	if err != nil {
		return refused(err)
	}
	e := r.onPage(1, fidelity.Mask{spot})
	return &opResult{out: out, expect: e}, nil
}

// opFieldProps is Prepare form's change of a field: one placed, then
// moved and resized lower in the same blank place, renamed, made
// required and given a text size, as one edit. Only that place may
// change.
func opFieldProps(r *opRun) (*opResult, error) {
	spot, ok := r.blankSpot(1, 200, 60)
	if !ok {
		return &opResult{skip: "no blank place on page 1"}, nil
	}
	yes, size := true, 11.0
	out, err := r.edit(
		PDFOp{Op: "add_field", Page: 1, Rect: []float64{spot[0], spot[1], spot[0] + 160, spot[1] + 20}, Type: "text", Name: "FidelityField"},
		PDFOp{Op: "field_props", Field: "FidelityField", Name: "FidelityMoved", Rect: []float64{spot[0] + 10, spot[1] + 30, spot[0] + 200, spot[1] + 56},
			Required: &yes, FontSize: &size})
	if err != nil {
		return refused(err)
	}
	return &opResult{out: out, expect: r.onPage(1, fidelity.Mask{spot})}, nil
}

// opFieldDelete is Prepare form's Delete: a field placed and removed in
// one edit leaves the pages as they were.
func opFieldDelete(r *opRun) (*opResult, error) {
	spot, ok := r.blankSpot(1, 160, 20)
	if !ok {
		return &opResult{skip: "no blank place on page 1"}, nil
	}
	out, err := r.edit(
		PDFOp{Op: "add_field", Page: 1, Rect: spot[:], Type: "text", Name: "FidelityGone"},
		PDFOp{Op: "delete_field", Field: "FidelityGone"})
	if err != nil {
		return refused(err)
	}
	return &opResult{out: out, expect: r.onPage(1, fidelity.Mask{spot})}, nil
}

// opFlatten bakes comments and fields into the pages: every annotation's
// box may change, nothing else.
func opFlatten(r *opRun) (*opResult, error) {
	e := fidelity.Expect{PageMap: identity(len(r.before.Struct.Pages)), Changed: map[int]bool{}, Masks: map[int]fidelity.Mask{},
		Incremental: true, Rewrites: true, NewFonts: true, Allow: map[string]bool{"annots": true, "fields": true}}
	n := 0
	for i, p := range r.before.Struct.Pages {
		for _, a := range p.Annots {
			if a.Subtype == "Link" || a.Subtype == "Popup" {
				continue
			}
			e.Changed[i] = true
			e.Masks[i] = append(e.Masks[i], fidelity.Display(a.Rect, p))
			n++
		}
	}
	if n == 0 {
		return &opResult{skip: "no fields or comments to flatten"}, nil
	}
	out, err := r.edit(PDFOp{Op: "flatten"})
	if err != nil {
		return refused(err)
	}
	// Flattening an XFA form takes the XFA out, which is written anew.
	if r.before.Struct.XFA {
		e.Incremental = false
		e.Allow["xfa"] = true
	}
	return &opResult{out: out, expect: e, note: fmt.Sprintf("%d annotations", n)}, nil
}

// pageOp is the Expect of a page operation: pages kept as they are, only
// their order or turn changes.
func (r *opRun) pageOp(pm []int) fidelity.Expect {
	return fidelity.Expect{PageMap: pm, Changed: map[int]bool{}, Masks: map[int]fidelity.Mask{}, Turned: map[int]int{}, Incremental: true,
		Allow: map[string]bool{"outlines": true}}
}

func opPageTurn(r *opRun) (*opResult, error) {
	out, err := r.edit(PDFOp{Op: "rotate", Pages: []int{1}, Degrees: 90})
	if err != nil {
		return refused(err)
	}
	e := r.pageOp(identity(len(r.before.Struct.Pages)))
	e.Allow = nil
	e.Turned[0] = 90
	return &opResult{out: out, expect: e}, nil
}

func opPageDelete(r *opRun) (*opResult, error) {
	n := len(r.before.Struct.Pages)
	if n < 2 {
		return &opResult{skip: "one page"}, nil
	}
	out, err := r.edit(PDFOp{Op: "delete", Pages: []int{2}})
	if err != nil {
		return refused(err)
	}
	pm := []int{0}
	for i := 2; i < n; i++ {
		pm = append(pm, i)
	}
	e := r.pageOp(pm)
	e.Allow["fields"] = true // fields on the deleted page go with it
	// Deleting pages writes the file anew (the engine's rule): an update
	// appended would keep the deleted pages in the earlier revision.
	e.Incremental = false
	return &opResult{out: out, expect: e}, nil
}

func opPageMove(r *opRun) (*opResult, error) {
	n := len(r.before.Struct.Pages)
	if n < 2 {
		return &opResult{skip: "one page"}, nil
	}
	out, err := r.edit(PDFOp{Op: "move", Pages: []int{n}, To: 1})
	if err != nil {
		return refused(err)
	}
	pm := []int{n - 1}
	for i := 0; i < n-1; i++ {
		pm = append(pm, i)
	}
	return &opResult{out: out, expect: r.pageOp(pm)}, nil
}

func opPageBlank(r *opRun) (*opResult, error) {
	n := len(r.before.Struct.Pages)
	out, err := r.edit(PDFOp{Op: "blank", At: 2})
	if err != nil {
		return refused(err)
	}
	pm := []int{0, -1}
	for i := 1; i < n; i++ {
		pm = append(pm, i)
	}
	return &opResult{out: out, expect: r.pageOp(pm)}, nil
}

func opPageInsert(r *opRun) (*opResult, error) {
	n := len(r.before.Struct.Pages)
	out, err := r.edit(PDFOp{Op: "insert", At: 2, File: 1})
	if err != nil {
		return refused(err)
	}
	pm := []int{0, -1}
	for i := 1; i < n; i++ {
		pm = append(pm, i)
	}
	e := r.pageOp(pm)
	// The inserted file brings its own fields, tags and layers along.
	e.Allow["tags"], e.Allow["layers"] = true, true
	return &opResult{out: out, expect: e}, nil
}

// newFile is the Expect of a tool that makes a new file from some pages:
// those pages exactly, no update to append to.
func (r *opRun) newFile(pm []int) fidelity.Expect {
	return fidelity.Expect{PageMap: pm, Changed: map[int]bool{}, Masks: map[int]fidelity.Mask{},
		Allow: map[string]bool{"outlines": true, "fields": true, "attachments": true, "signatures": true}}
}

func opExtract(r *opRun) (*opResult, error) {
	n := len(r.before.Struct.Pages)
	pages, pm := []int{1}, []int{0}
	if n >= 3 {
		pages, pm = []int{1, 3}, []int{0, 2}
	}
	j, err := r.job()
	if err != nil {
		return nil, err
	}
	defer j.Close()
	names, err := partsJob(r.h.ctx, j, [][]int{pages})
	if err != nil {
		return refused(err)
	}
	out, err := r.keep(j, names[0])
	if err != nil {
		return nil, err
	}
	return &opResult{out: out, expect: r.newFile(pm)}, nil
}

// opSplit cuts the file in two and checks the second part (the first is
// what extract checks).
func opSplit(r *opRun) (*opResult, error) {
	n := len(r.before.Struct.Pages)
	if n < 2 {
		return &opResult{skip: "one page"}, nil
	}
	j, err := r.job()
	if err != nil {
		return nil, err
	}
	defer j.Close()
	half := (n + 1) / 2
	names, err := splitJob(r.h.ctx, j, PDFSplit{Every: half})
	if err != nil {
		return refused(err)
	}
	if len(names) != 2 {
		return nil, fmt.Errorf("split made %d parts, expected 2", len(names))
	}
	out, err := r.keep(j, names[1])
	if err != nil {
		return nil, err
	}
	var pm []int
	for i := half; i < n; i++ {
		pm = append(pm, i)
	}
	return &opResult{out: out, expect: r.newFile(pm)}, nil
}

// opMerge joins the file with another and checks the file's pages in the
// result (the first pages).
func opMerge(r *opRun) (*opResult, error) {
	j, err := r.job()
	if err != nil {
		return nil, err
	}
	defer j.Close()
	other, _ := os.ReadFile(r.h.insert)
	_ = j.PutBytes("in1.pdf", other)
	// The file under test is in.pdf; mergeSteps takes the staged names.
	if _, err := j.Run(r.h.ctx, mergeSteps([]string{"in.pdf", "in1.pdf"})); err != nil {
		return refused(err)
	}
	out, err := r.keep(j, "out.pdf")
	if err != nil {
		return nil, err
	}
	pm := identity(len(r.before.Struct.Pages))
	st, err := r.h.tools.Inspect(out, "")
	if err != nil {
		return nil, err
	}
	for len(pm) < len(st.Pages) {
		pm = append(pm, -1)
	}
	e := r.newFile(pm)
	e.Allow["info"], e.Allow["xmp"], e.Allow["tags"], e.Allow["layers"], e.Allow["encryption"] = true, true, true, true, true
	// A merged file is a new document: no signature of a part can hold
	// in it, so their (invisible) signature widgets do not come along.
	if r.before.Struct.Signatures > 0 {
		e.Allow["annots"] = true
	}
	return &opResult{out: out, expect: e}, nil
}

// opCompress: the declared exception. "Unchanged" means every page looks
// the same within a small tolerance (pictures may be stored again), the
// text is the same characters in the same places, the fonts stay.
func opCompress(r *opRun) (*opResult, error) {
	j, err := r.job()
	if err != nil {
		return nil, err
	}
	defer j.Close()
	rep, err := j.Run(r.h.ctx, compressSteps("standard"))
	if err != nil {
		return refused(err)
	}
	if err := xfaRefusal(rep, 1); err != nil {
		return refused(err)
	}
	var res struct {
		Before int64 `json:"bytes_before"`
		After  int64 `json:"bytes_after"`
	}
	_ = rep.First(2, &res)
	out, err := r.keep(j, "out.pdf")
	if err != nil {
		return nil, err
	}
	n := len(r.before.Struct.Pages)
	e := fidelity.Expect{PageMap: identity(n), Changed: map[int]bool{}, Masks: map[int]fidelity.Mask{}, Rewrites: true,
		Tolerance: compressTolerance, AllowedBeyond: compressBeyond}
	for i := 0; i < n; i++ {
		e.Changed[i] = true
	}
	return &opResult{out: out, expect: e, note: fmt.Sprintf("%d -> %d bytes", res.Before, res.After)}, nil
}

// The compress tolerance (docs/decisions.md, "PDF editing fidelity"): a
// pixel may differ by up to 8 of 255 in a channel (a picture stored again
// without loss shows none; a JPEG stored again at high quality a little),
// and at most 0.1% of a page's pixels by more.
const (
	compressTolerance = 8
	compressBeyond    = 0.001
)

// opOCR lays recognised text over the pages as Recognise text does (the
// helper reads, the engine lays the words): the pages must look exactly
// the same (the layer is invisible) and keep every character they had.
func opOCR(r *opRun) (*opResult, error) {
	if r.h.ocr == nil {
		return &opResult{skip: "no recognition helper (TEST_OCR_HELPER)"}, nil
	}
	if !r.entry.Has("scan") && !r.entry.Has("latex") {
		return &opResult{skip: "OCR is checked on scans and one text file"}, nil
	}
	j, err := r.job()
	if err != nil {
		return nil, err
	}
	defer j.Close()
	res, err := recogniseJob(r.h.ctx, j, r.h.ocr, ocrengine.Small, r.entry.Has("scan"), signedRefusal)
	if err != nil {
		if f, ok := fault.As(err); ok && f.Code == "breaks_signatures" {
			return &opResult{limit: "asks first: " + err.Error()}, nil
		}
		return refused(err)
	}
	if !res.written {
		// Nothing to lay (a text file's pages are left alone): saved as
		// it is, which must change nothing either.
		if _, err := run(r.h.ctx, j, step("doc_open", map[string]any{"path": "in.pdf"}), saveStep("out.pdf")); err != nil {
			return nil, err
		}
	}
	out, err := r.keep(j, "out.pdf")
	if err != nil {
		return nil, err
	}
	n := len(r.before.Struct.Pages)
	e := fidelity.Expect{PageMap: identity(n), Changed: map[int]bool{}, Masks: map[int]fidelity.Mask{}, Rewrites: true, NewFonts: true,
		TextMayGrow: true, Incremental: true}
	if res.words > 0 {
		for i := 0; i < n; i++ {
			e.Changed[i] = true
		}
	}
	return &opResult{out: out, expect: e, note: fmt.Sprintf("%d words on %d pages", res.words, res.pages)}, nil
}

// redaction runs Hearth's redaction (marks, apply, the saved file read
// again) and keeps the file it would save.
func (r *opRun) redaction(red PDFRedaction) (string, *PDFRedacted, error) {
	j, err := r.job()
	if err != nil {
		return "", nil, err
	}
	defer j.Close()
	got, final, err := redactJob(r.h.ctx, j, red)
	if err != nil {
		return "", nil, err
	}
	out, err := r.keep(j, final)
	return out, &got, err
}

// redactExpect: the marked boxes change (blacked out), nothing else; a
// redacted file is written anew (nothing of the original may remain), so
// no update is appended.
//
// A glyph the box touches is removed whole (half a letter would still
// say what it was), so the mask is each box grown by the glyphs it
// touches.
func (r *opRun) redactExpect(boxes map[int]fidelity.Mask) fidelity.Expect {
	// Metadata that repeats removed text is removed with it (the
	// engine's last check); that is the one change beyond the boxes.
	e := fidelity.Expect{PageMap: identity(len(r.before.Struct.Pages)), Changed: map[int]bool{}, Masks: map[int]fidelity.Mask{},
		Allow: map[string]bool{"info": true, "xmp": true}}
	for p, m := range boxes {
		e.Changed[p] = true
		e.Masks[p] = append(m, r.glyphsTouching(p, m)...)
	}
	return e
}

// glyphsTouching are the boxes of the original's characters on page
// (0-based) that overlap the mask.
func (r *opRun) glyphsTouching(page int, m fidelity.Mask) fidelity.Mask {
	pg := r.before.Pages[page]
	if pg == nil {
		if more, _, err := r.h.pdfium.Pages(r.before.Data, r.before.Password, []int{page}); err == nil {
			pg = more[page]
			r.before.Pages[page] = pg
		}
	}
	var out fidelity.Mask
	if pg == nil {
		return out
	}
	for _, c := range pg.Chars {
		for _, b := range m {
			if c.Box.Overlaps(b) {
				out = append(out, c.Box)
				break
			}
		}
	}
	return out
}

func opRedactBox(r *opRun) (*opResult, error) {
	page, l, ok := r.pickLine()
	if !ok {
		return &opResult{skip: "no running text"}, nil
	}
	box := l.Rect
	// The middle third of the line, as a person drags over some words.
	w := box[2] - box[0]
	box[0], box[2] = box[0]+w/3, box[0]+2*w/3
	out, got, err := r.redaction(PDFRedaction{Marks: []PDFMark{{Page: page, Rect: box}}})
	if err != nil {
		return refused(err)
	}
	return &opResult{out: out, expect: r.redactExpect(map[int]fidelity.Mask{page - 1: {toRect(box)}}), note: fmt.Sprintf("page %d, %d applied", page, got.Applied)}, nil
}

func opRedactWord(r *opRun) (*opResult, error) {
	_, l, ok := r.pickLine()
	if !ok {
		return &opResult{skip: "no running text"}, nil
	}
	var word string
	for _, w := range strings.Fields(l.Text) {
		w = strings.TrimFunc(w, func(c rune) bool { return !unicode.IsLetter(c) && !unicode.IsDigit(c) })
		if len([]rune(w)) >= 5 {
			word = w
			break
		}
	}
	if word == "" {
		return &opResult{skip: "no word to redact"}, nil
	}
	red := PDFRedaction{Find: []string{word}}
	boxes, err := r.markedBoxes(red)
	if err != nil {
		return refused(err)
	}
	out, got, err := r.redaction(red)
	if err != nil {
		return refused(err)
	}
	return &opResult{out: out, expect: r.redactExpect(boxes), note: fmt.Sprintf("%q: %d applied", word, got.Applied)}, nil
}

// markedBoxes are the boxes the engine marks for a redaction (its own
// Redact annotations, saved as an update and read by qpdf), page by page
// (0-based): the operation's own report of where it will remove things.
func (r *opRun) markedBoxes(red PDFRedaction) (map[int]fidelity.Mask, error) {
	j, err := r.job()
	if err != nil {
		return nil, err
	}
	defer j.Close()
	steps := append([]pdfengine.Step{step("doc_open", map[string]any{"path": "in.pdf"})}, red.marks()...)
	if _, err := j.Run(r.h.ctx, append(steps, saveStep("marks.pdf"))); err != nil {
		return nil, err
	}
	path, err := r.h.keep(j, "marks.pdf", filepath.Join("results", strings.TrimSuffix(r.entry.Name, ".pdf"), r.op+"-marks.pdf"))
	if err != nil {
		return nil, err
	}
	st, err := r.h.tools.Inspect(path, r.entry.Password)
	if err != nil {
		return nil, err
	}
	out := map[int]fidelity.Mask{}
	for i, p := range st.Pages {
		for _, a := range p.Annots {
			if a.Subtype == "Redact" {
				out[i] = append(out[i], fidelity.Display(a.Rect, p))
			}
		}
	}
	return out, nil
}

func opRedactPattern(r *opRun) (*opResult, error) {
	for _, p := range []string{"email", "date", "phone"} {
		red := PDFRedaction{Patterns: []string{p}}
		boxes, err := r.markedBoxes(red)
		if err != nil {
			continue // nothing matched: the engine refuses a pattern with no match
		}
		if len(boxes) == 0 {
			continue
		}
		out, got, err := r.redaction(red)
		if err != nil {
			return refused(err)
		}
		return &opResult{out: out, expect: r.redactExpect(boxes), note: fmt.Sprintf("%s: %d applied", p, got.Applied)}, nil
	}
	return &opResult{skip: "no email address, date or phone number"}, nil
}

// opSign signs the file invisibly: nothing on any page may change, the
// signature is appended, and pyHanko must judge it valid.
func opSign(r *opRun) (*opResult, error) {
	if r.before.Struct.Encrypted {
		return &opResult{skip: "encrypted files are signed after removing protection"}, nil
	}
	out, err := r.h.sign(r.in, filepath.Join("..", "results", strings.TrimSuffix(r.entry.Name, ".pdf"), "sign.pdf"))
	if err != nil {
		return refused(err)
	}
	e := fidelity.Expect{PageMap: identity(len(r.before.Struct.Pages)), Changed: map[int]bool{}, Masks: map[int]fidelity.Mask{},
		Incremental: true, Allow: map[string]bool{"fields": true}}
	res := &opResult{out: out, expect: e}
	res.extra = r.signaturesValid(out, false)
	return res, nil
}

// signaturesValid checks with pyHanko that the signatures the harness
// made (a test certificate) are still valid in path. A file pyHanko
// cannot read even before anything was done to it (a damaged original)
// is said so in the note, not counted against the operation.
//
// comments: the update adds comments. pyHanko's change analysis covers
// form filling and signatures but not comments (it calls any change to a
// page dictionary unexplained), so for comments the signed revision's
// integrity and the certificate are checked with the analysis off, and
// what the analysis would say goes in the note.
func (r *opRun) signaturesValid(path string, comments bool) []fidelity.Failure {
	if exec.Command("docker", "image", "inspect", pdftest.PyHankoImage).Run() != nil {
		return []fidelity.Failure{{Kind: "unverifiable", Detail: "signature not checked: the pyHanko image is missing (scripts/pyhanko/build.sh)"}}
	}
	data, _ := os.ReadFile(path)
	roots := [][]byte{r.h.pki.CAPEM()}
	var extra []string
	if comments {
		extra = []string{"--no-diff-analysis"}
	}
	report, ok := pdftest.PyHankoArgs(r.h.t, roots, data, false, extra...)
	// pyHanko refuses files with hybrid cross-references (an xref table
	// and streams, as Word writes them) unless told to be lenient; the
	// original was such a file before anything was done to it.
	if !ok && strings.Contains(report, "hybrid-reference") {
		extra = append(extra, "--no-strict-syntax")
		report, ok = pdftest.PyHankoArgs(r.h.t, roots, data, false, extra...)
	}
	// A signature the file already had, which pyHanko judged invalid
	// before the operation (a test file's broken one), says nothing
	// about the operation.
	if !ok && r.before.Struct.Signatures > 0 {
		if _, was := pdftest.PyHankoArgs(r.h.t, roots, r.before.Data, false, extra...); !was {
			return []fidelity.Failure{{Kind: "unverifiable", Detail: "the file's own signature did not pass pyHanko before the operation either"}}
		}
	}
	if ok {
		if comments {
			if strict, sok := pdftest.PyHankoArgs(r.h.t, roots, data, false); !sok {
				return []fidelity.Failure{{Kind: "unverifiable", Detail: "signature intact; pyHanko's change analysis, which does not cover comments: " + lastLine(strict)}}
			}
		}
		return nil
	}
	// pyHanko's change analysis stops with an error of its own on some
	// fields (it expects every appearance entry to be a reference); then
	// only the signed revision's integrity can be judged by it.
	if strings.Contains(report, "Illegal generation") {
		return []fidelity.Failure{{Kind: "unverifiable", Detail: "pyHanko cannot read the original's cross-reference table (an entry with generation 65536)"}}
	}
	if strings.Contains(report, "indirect object expected") || strings.Contains(report, "Error in diff operation") {
		if intact, iok := pdftest.PyHankoArgs(r.h.t, roots, data, false, "--no-diff-analysis"); iok {
			return []fidelity.Failure{{Kind: "unverifiable", Detail: "signature intact; pyHanko's change analysis stops with an error of its own on this file"}}
		} else {
			return []fidelity.Failure{{File: r.entry.Name, Op: r.op, Kind: "signatures", Detail: "pyHanko judges the signed revision broken: " + lastLine(intact)}}
		}
	}
	if why := pyHankoCannotRead(r.before.Data); why != "" {
		return []fidelity.Failure{{File: r.entry.Name, Op: r.op, Kind: "unverifiable", Detail: "pyHanko cannot read the original: " + why}}
	}
	return []fidelity.Failure{{File: r.entry.Name, Op: r.op, Kind: "signatures", Detail: "pyHanko no longer judges the signature valid: " + lastLine(report)}}
}

// pyHankoCannotRead says why pyHanko cannot read data at all ("" when it
// can): listing the signature fields parses the whole file.
func pyHankoCannotRead(data []byte) string {
	dir, err := os.MkdirTemp("", "fidelity-pyhanko-")
	if err != nil {
		return ""
	}
	defer os.RemoveAll(dir)
	_ = os.WriteFile(filepath.Join(dir, "doc.pdf"), data, 0o644)
	out, err := exec.Command("docker", "run", "--rm", "--network", "none", "-v", dir+":/w:ro", "-w", "/w", pdftest.PyHankoImage, "sign", "list", "doc.pdf").CombinedOutput()
	if err == nil {
		return ""
	}
	return lastLine(string(out))
}

// signedCopy is the file under test signed by the harness (or the file
// itself when it is the signed derived file).
func (r *opRun) signedCopy() (string, *fidelity.Snapshot, *opResult, error) {
	if r.entry.Has("signed-hearth") {
		return r.in, r.before, nil, nil
	}
	if r.before.Struct.Encrypted || r.before.Struct.Signatures > 0 {
		return "", nil, &opResult{skip: "signed or encrypted already"}, nil
	}
	if !r.h.quick && !r.entry.Has("forms") && !r.entry.Has("multicolumn") {
		return "", nil, &opResult{skip: "checked on forms and multi-column files"}, nil
	}
	signed, err := r.h.sign(r.in, filepath.Join("..", "results", strings.TrimSuffix(r.entry.Name, ".pdf"), r.op+"-signed.pdf"))
	if err != nil {
		// A file the engine refuses to sign (a dynamic XFA form,
		// xfa_dynamic) has no signed copy to go on with: the operation
		// is refused with it, a stated limit like the sign operation's.
		res, rerr := refused(err)
		return "", nil, res, rerr
	}
	snap, err := r.h.snapshot(signed, "", nil)
	return signed, snap, nil, err
}

// opSignedThenAnnotate adds comments through the browser's save to a
// signed file: an incremental update the signature allows, so pyHanko
// must still judge it valid.
func opSignedThenAnnotate(r *opRun) (*opResult, error) {
	signed, snap, skip, err := r.signedCopy()
	if skip != nil || err != nil {
		return skip, err
	}
	spot, ok := r.blankSpot(1, 160, 20)
	if !ok {
		return &opResult{skip: "no blank place on page 1"}, nil
	}
	out, rects, err := r.pdfjsSave(signed, map[string]any{"editors": []map[string]any{
		{"type": "freetext", "page": 1, "rect": []float64{spot[0], spot[1], spot[0] + 150, spot[1] + 16}, "text": "Seen"}}})
	if err == errNoPdfjs {
		return &opResult{skip: err.Error()}, nil
	}
	if err == ErrDynamicXFA {
		return refused(err)
	}
	if err != nil {
		return nil, err
	}
	r.before = snap
	res := &opResult{out: out, expect: r.pdfjsExpect(rects)}
	res.extra = r.signaturesValid(out, true)
	return res, nil
}

// opSignedThenFill fills a signed form through the browser's save.
func opSignedThenFill(r *opRun) (*opResult, error) {
	if len(r.before.Struct.Fields) == 0 {
		return &opResult{skip: "no form fields"}, nil
	}
	signed, snap, skip, err := r.signedCopy()
	if skip != nil || err != nil {
		return skip, err
	}
	out, rects, err := r.pdfjsSave(signed, map[string]any{"fields": "auto"})
	if err == errNoPdfjs {
		return &opResult{skip: err.Error()}, nil
	}
	if err == ErrDynamicXFA {
		return refused(err)
	}
	if err != nil {
		return nil, err
	}
	if len(rects) == 0 {
		return &opResult{skip: "no fillable field"}, nil
	}
	r.before = snap
	e := r.pdfjsExpect(rects)
	e.Allow = map[string]bool{"annots": true}
	res := &opResult{out: out, expect: e}
	res.extra = r.signaturesValid(out, false)
	return res, nil
}

// detected is the detection's answer for the file (internal/pdfdetect),
// as Fill & Sign reads it.
func (r *opRun) detected() (pdfdetect.Result, error) {
	j, err := r.job()
	if err != nil {
		return pdfdetect.Result{}, err
	}
	defer j.Close()
	return AnalyseJob(r.h.ctx, j, r.h.engine.OCR())
}

// opFillDetected fills the first three empty text fields the detection
// lists, through the browser's save path, as Fill & Sign does.
func opFillDetected(r *opRun) (*opResult, error) {
	res, err := r.detected()
	if err != nil {
		return refused(err)
	}
	values := map[string]any{}
	for _, f := range res.Fields {
		if f.Type == "text" && !f.Filled && !f.ReadOnly && !f.Sign && len(values) < 3 {
			values[f.Name] = "Ada Lovelace"
		}
	}
	if len(values) == 0 {
		return &opResult{skip: "no empty text field detected"}, nil
	}
	out, rects, err := r.pdfjsSave(r.in, map[string]any{"fields": values})
	if err == errNoPdfjs {
		return &opResult{skip: err.Error()}, nil
	}
	if err == ErrDynamicXFA {
		return refused(err)
	}
	if err != nil {
		return nil, err
	}
	if len(rects) == 0 {
		return &opResult{skip: "the detected fields have no widget pdf.js fills"}, nil
	}
	e := r.pdfjsExpect(rects)
	e.Allow = map[string]bool{"annots": true}
	return &opResult{out: out, expect: e, note: fmt.Sprintf("%d fields", len(rects))}, nil
}

// placeFor is the first place of the given kinds Fill & Sign offers: a
// suggestion, or for signatures an empty signature field or a text field
// its label calls a signature.
func placeFor(res pdfdetect.Result, kinds ...string) (int, pdfdetect.Rect, bool) {
	for _, s := range res.Suggestions {
		if slices.Contains(kinds, s.Kind) {
			return s.Page, s.Box, true
		}
	}
	if slices.Contains(kinds, pdfdetect.KindSignature) {
		for _, sg := range res.Signatures {
			if !sg.Signed && sg.Page > 0 {
				return sg.Page, sg.Box, true
			}
		}
		for _, f := range res.Fields {
			if f.Sign && !f.Filled {
				return f.Page, f.Box, true
			}
		}
	}
	return 0, pdfdetect.Rect{}, false
}

// opPlaceText writes a date in the first date, name or text place found,
// as Fill & Sign does on a flat document (add_text, an incremental
// update). Only the place may change.
func opPlaceText(r *opRun) (*opResult, error) {
	res, err := r.detected()
	if err != nil {
		return refused(err)
	}
	page, box, ok := placeFor(res, pdfdetect.KindDate, pdfdetect.KindName, pdfdetect.KindText)
	if !ok {
		return &opResult{skip: "no date, name or text place detected"}, nil
	}
	// Sized to fit the place as Fill & Sign does (FillSign.tsx textSize).
	const text = "24/11/2026"
	size := min(11, box.H()*0.7, (box.W()-4)/(0.55*float64(len(text))))
	at := []float64{box[0] + 2, box[3] - size - 2}
	out, err := r.edit(PDFOp{Op: "add_text", Page: page, Point: at, Text: text, Size: size})
	if err != nil {
		return refused(err)
	}
	e := r.onPage(page, fidelity.Mask{toRect([4]float64(box))})
	e.NewFonts = true
	return &opResult{out: out, expect: e, note: fmt.Sprintf("page %d at %.0f,%.0f", page, at[0], at[1])}, nil
}

// opPlaceSignature puts a signature picture in the first place to sign
// found (add_image with the picture sent along, an incremental update).
func opPlaceSignature(r *opRun) (*opResult, error) {
	res, err := r.detected()
	if err != nil {
		return refused(err)
	}
	page, box, ok := placeFor(res, pdfdetect.KindSignature, pdfdetect.KindInitials)
	if !ok {
		return &opResult{skip: "no place to sign detected"}, nil
	}
	out, err := r.edit(PDFOp{Op: "add_image", Page: page, Rect: box[:], PNG: samplePicture()})
	if err != nil {
		return refused(err)
	}
	return &opResult{out: out, expect: r.onPage(page, fidelity.Mask{toRect([4]float64(box))}), note: fmt.Sprintf("page %d", page)}, nil
}
