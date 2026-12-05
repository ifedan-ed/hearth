package pdfops

// Reading a PDF for what it asks of its reader (internal/pdfdetect): the
// engine job that gathers the fields, the signatures, each page's text
// and picture, and the text recognised on scanned pages, handed to
// pdfdetect.Analyse. The cache, the background job and the API are
// internal/pdfneeds'; this file only reads.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"log/slog"
	"time"

	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/pdfdetect"
	"hearth/internal/pdfengine"
)

// Bounds of one analysis, so a 2,000-page book or a hostile file costs a
// known amount. A long document is read at its first and last pages,
// where forms and signature blocks are; scanned pages are recognised
// only a few at a time, the last ones first (signature pages close a
// document), within their own time limit.
const (
	// detectAllUpTo: documents this long are read whole.
	detectAllUpTo = 40
	// detectHead and detectTail are the pages read of a longer one.
	detectHead = 10
	detectTail = 30
	// detectOCRPages is how many scanned pages are recognised.
	detectOCRPages = 4
	// detectOCRTime bounds the recognition.
	detectOCRTime = 2 * time.Minute
	// darkDrawn and darkScan are the grey levels counted as ink
	// (pdfdetect.FindRules): a drawn page's thin rules are anti-aliased
	// to light grey; a scan's paper is itself grey.
	darkDrawn = 200
	darkScan  = 140
)

// Detection is a PDF's analysis and the SHA-256 of the bytes analysed
// (the cache's key).
type Detection struct {
	Result pdfdetect.Result
	SHA256 []byte
	// Took is how long the analysis took (recorded with it).
	Took time.Duration
}

// Detect reads the PDF with id as u sees it and analyses it. Nothing is
// written.
func (s *Service) Detect(ctx context.Context, u files.User, id int64) (Detection, error) {
	n, err := s.node(ctx, u, id, false)
	if err != nil {
		return Detection{}, err
	}
	r, _, err := s.files.Read(ctx, u, n.Path, 0, -1)
	if err != nil {
		return Detection{}, err
	}
	defer r.Close()
	return s.DetectReader(ctx, r)
}

// DetectReader analyses the PDF r holds (the background job reads files
// by their entry, for no one in particular), hashing it on the way in.
func (s *Service) DetectReader(ctx context.Context, r io.Reader) (Detection, error) {
	if !s.Enabled() {
		return Detection{}, pdfengine.ErrOff
	}
	start := time.Now()
	j, err := s.detector.NewJob()
	if err != nil {
		return Detection{}, err
	}
	defer j.Close()
	sum := sha256.New()
	if err := j.Put("in.pdf", io.TeeReader(r, sum), MaxInput); err != nil {
		return Detection{}, err
	}
	res, err := AnalyseJob(ctx, j, s.engine.OCR(), s.log)
	if passwordFault(err) == ErrPassword {
		// A PDF that needs a password to open asks for nothing anyone
		// can fill here; it is analysed again once the password is gone
		// (that is a new version).
		return Detection{SHA256: sum.Sum(nil), Took: time.Since(start)}, nil
	}
	if err != nil {
		return Detection{}, err
	}
	return Detection{Result: res, SHA256: sum.Sum(nil), Took: time.Since(start)}, nil
}

// AnalyseJob analyses in.pdf in the job (the fidelity harness and the
// corpus test call it on their own files). ocr: scanned pages may be
// recognised; log (nil: none) hears of a page recognition failed on.
func AnalyseJob(ctx context.Context, j *pdfengine.Job, ocr bool, log *slog.Logger) (pdfdetect.Result, error) {
	// First the document: its pages and sizes, fields, signatures, XFA.
	rep, err := run(ctx, j,
		step("doc_open", map[string]any{"path": "in.pdf"}),
		infoStep(),
		step("form_fields", map[string]any{"doc": 1}),
		step("sign_list", map[string]any{"doc": 1}))
	if err != nil {
		return pdfdetect.Result{}, err
	}
	var info struct {
		XFA   *string `json:"xfa"`
		Pages []struct {
			Page   int     `json:"page"`
			Width  float64 `json:"width"`
			Height float64 `json:"height"`
		} `json:"pages"`
	}
	if err := rep.First(1, &info); err != nil {
		return pdfdetect.Result{}, err
	}
	in := pdfdetect.Input{Pages: len(info.Pages)}
	if info.XFA != nil {
		in.XFA = *info.XFA
	}
	if in.Fields, err = readFields(rep, 2); err != nil {
		return pdfdetect.Result{}, err
	}
	if in.Signatures, err = readSignatures(rep, 3, in.Fields); err != nil {
		return pdfdetect.Result{}, err
	}
	// Then the pages to read: their text and pictures, in one process.
	pages := pagesToRead(in.Pages)
	steps := []pdfengine.Step{step("doc_open", map[string]any{"path": "in.pdf"})}
	for _, p := range pages {
		steps = append(steps,
			step("text_lines", map[string]any{"doc": 1, "page": p}),
			pdfengine.Step{Tool: "page_render", Args: map[string]any{"doc": 1, "page": p, "dpi": pdfdetect.RenderDPI}, Out: fmt.Sprintf("p%d.png", p)})
	}
	if rep, err = run(ctx, j, steps...); err != nil {
		// The engine refuses to read the text of a document whose
		// permissions forbid copying it: its fields and signatures are
		// still what it asks for, without suggestions.
		var f *fault.Error
		if errors.As(err, &f) && f.Code == "pdf_failed" {
			return pdfdetect.Analyse(in), nil
		}
		return pdfdetect.Result{}, err
	}
	var scanned []int
	for k, p := range pages {
		var lines struct {
			Lines []pdfdetect.Line `json:"lines"`
		}
		if err := rep.First(1+2*k, &lines); err != nil {
			return pdfdetect.Result{}, err
		}
		pg := pdfdetect.Page{Number: p, Lines: lines.Lines}
		if p-1 < len(info.Pages) {
			pg.Width, pg.Height = info.Pages[p-1].Width, info.Pages[p-1].Height
		}
		dark := uint8(darkDrawn)
		if len(lines.Lines) == 0 {
			dark = darkScan
		}
		ink, err := readRules(j, fmt.Sprintf("p%d.png", p), dark, &pg)
		if err != nil {
			return pdfdetect.Result{}, err
		}
		// A page with ink but no text is a scan (a blank page is not).
		if len(lines.Lines) == 0 && ink {
			scanned = append(scanned, len(in.Analysed))
		}
		in.Analysed = append(in.Analysed, pg)
	}
	if ocr && len(scanned) > 0 {
		recognise(ctx, j, in.Analysed, scanned, log)
	}
	return pdfdetect.Analyse(in), nil
}

// pagesToRead are the pages a document of n pages is read at.
func pagesToRead(n int) []int {
	var out []int
	for p := 1; p <= n; p++ {
		if n <= detectAllUpTo || p <= detectHead || p > n-detectTail {
			out = append(out, p)
		}
	}
	return out
}

// readRules finds the rules and boxes in a page picture the job drew,
// and says whether the page has any ink at all.
func readRules(j *pdfengine.Job, name string, dark uint8, pg *pdfdetect.Page) (bool, error) {
	data, err := j.ReadFile(name)
	if err != nil {
		return false, err
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return false, fmt.Errorf("pdfops: page %d's picture: %w", pg.Number, err)
	}
	pg.Picture = pdfdetect.NewPicture(img, pdfdetect.RenderDPI, dark)
	pg.Shapes = pg.Picture.Shapes()
	return pg.Picture.Inked(), nil
}

// recognise reads the text of scanned pages (at most detectOCRPages, the
// last first) and puts it on them. One engine process per page: the
// recognition models take most of a job's memory limit, and three pages
// in one process went over it. Recognition is a help, not a
// requirement: a page that fails or runs out of time is left without
// text, and the analysis goes on; the failure is logged, as a scan with
// nothing found looks the same as one that has nothing to sign.
func recognise(ctx context.Context, j *pdfengine.Job, pages []pdfdetect.Page, scanned []int, log *slog.Logger) {
	if len(scanned) > detectOCRPages {
		scanned = scanned[len(scanned)-detectOCRPages:]
	}
	ctx, cancel := context.WithTimeout(ctx, detectOCRTime)
	defer cancel()
	for k := len(scanned) - 1; k >= 0 && ctx.Err() == nil; k-- {
		pg := &pages[scanned[k]]
		rep, err := run(ctx, j,
			step("doc_open", map[string]any{"path": "in.pdf"}),
			step("ocr_words", map[string]any{"doc": 1, "pages": []int{pg.Number}, "skip_text_pages": true}))
		if err != nil {
			if log != nil {
				log.Warn("pdf detect: text recognition failed on a scanned page", "page", pg.Number, "err", err)
			}
			continue
		}
		var out struct {
			Pages []struct {
				Words []struct {
					Text string     `json:"text"`
					Box  [4]float64 `json:"box"` // x, y, width, height
				} `json:"words"`
			} `json:"pages"`
		}
		if rep.First(1, &out) != nil || len(out.Pages) == 0 {
			continue
		}
		ws := make([]pdfdetect.Word, 0, len(out.Pages[0].Words))
		for _, w := range out.Pages[0].Words {
			ws = append(ws, pdfdetect.Word{Text: w.Text, Rect: pdfdetect.Rect{w.Box[0], w.Box[1], w.Box[0] + w.Box[2], w.Box[1] + w.Box[3]}})
		}
		pg.Lines = pdfdetect.LinesFromWords(ws)
		pg.OCR = true
	}
}

// readFields reads form_fields' answer (step i).
func readFields(rep *pdfengine.Report, i int) ([]pdfdetect.DetectedField, error) {
	var ff struct {
		Fields []struct {
			Name     string          `json:"name"`
			Type     string          `json:"type"`
			Page     *int            `json:"page"`
			Rect     *[4]float64     `json:"rect"`
			Required bool            `json:"required"`
			ReadOnly bool            `json:"read_only"`
			Value    json.RawMessage `json:"value"`
		} `json:"fields"`
	}
	if err := rep.First(i, &ff); err != nil {
		return nil, err
	}
	out := make([]pdfdetect.DetectedField, 0, len(ff.Fields))
	for _, f := range ff.Fields {
		if f.Page == nil || f.Rect == nil {
			continue // not shown on any page: nothing to fill there
		}
		out = append(out, pdfdetect.DetectedField{Name: f.Name, Type: f.Type, Page: *f.Page, Box: pdfdetect.Rect(*f.Rect),
			Required: f.Required, ReadOnly: f.ReadOnly, Filled: filled(f.Value)})
	}
	return out, nil
}

// filled says whether a field's value is an answer: not empty, not off.
func filled(v json.RawMessage) bool {
	switch string(bytes.TrimSpace(v)) {
	case "", "null", "false", `""`, `"Off"`, "[]":
		return false
	}
	return true
}

// readSignatures reads sign_list's answer (step i): every signature field,
// signed or not, with its place from the form's fields where the
// signature itself has none.
func readSignatures(rep *pdfengine.Report, i int, fields []pdfdetect.DetectedField) ([]pdfdetect.DetectedSignature, error) {
	var sl struct {
		Signatures []struct {
			Field  string      `json:"field"`
			Page   *int        `json:"page"`
			Rect   *[4]float64 `json:"rect"`
			Signed bool        `json:"signed"`
			Signer *string     `json:"signer"`
		} `json:"signatures"`
	}
	if err := rep.First(i, &sl); err != nil {
		return nil, err
	}
	byName := map[string]pdfdetect.DetectedField{}
	for _, f := range fields {
		byName[f.Name] = f
	}
	seen := map[string]bool{}
	out := []pdfdetect.DetectedSignature{}
	for _, s := range sl.Signatures {
		sg := pdfdetect.DetectedSignature{Field: s.Field, Signed: s.Signed}
		if s.Signer != nil {
			sg.Signer = *s.Signer
		}
		if f, ok := byName[s.Field]; ok {
			sg.Page, sg.Box = f.Page, f.Box
		} else if s.Page != nil && s.Rect != nil {
			sg.Page, sg.Box = *s.Page, pdfdetect.Rect(*s.Rect)
		}
		seen[s.Field] = true
		out = append(out, sg)
	}
	// Empty signature fields the list leaves out.
	for _, f := range fields {
		if f.Type == "signature" && !seen[f.Name] {
			out = append(out, pdfdetect.DetectedSignature{Field: f.Name, Page: f.Page, Box: f.Box, Signed: f.Filled})
		}
	}
	return out, nil
}
