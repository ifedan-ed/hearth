package pdfops

// Reading a PDF for what it asks of its reader (internal/pdfdetect): the
// engine job that gathers the fields, the signatures, each page's text
// and picture, handed to pdfdetect.Analyse. The cache, the background
// jobs and the API are internal/pdfneeds'; this file only reads.
//
// A scanned page is read through the text Recognise text laid over it
// (ocr.go), never recognised here: the analysis runs for every PDF
// uploaded and on first open, and recognition is a heavy job of its own
// (the engine's ocrs needed 2.1 to 3.2 GB for one page, past a job's
// memory, 2026-12-05). A scan with no text yet is listed as unread, and
// Fill & Sign offers Recognise text as a background job
// (internal/pdfneeds).

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"math"
	"strings"
	"time"

	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/pdfdetect"
	"hearth/internal/pdfengine"
)

// Bounds of one analysis, so a 2,000-page book or a hostile file costs a
// known amount. A long document is read at its first and last pages,
// where forms and signature blocks are.
const (
	// detectAllUpTo: documents this long are read whole.
	detectAllUpTo = 40
	// detectHead and detectTail are the pages read of a longer one.
	detectHead = 10
	detectTail = 30
	// darkDrawn and darkScan are the grey levels counted as ink
	// (pdfdetect.FindRules): a drawn page's thin rules are anti-aliased
	// to light grey; a scan's paper is itself grey.
	darkDrawn = 200
	darkScan  = 140
	// scanCover is the share of a page one picture must cover for the
	// page to be a scan (a scanner's or a phone's page; a logo or a
	// photo on a drawn page covers far less).
	scanCover = 0.85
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
	res, err := AnalyseJob(ctx, j)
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
// corpus test call it on their own files). It never recognises text: a
// scanned page is read through the text layer Recognise text laid over
// it, or listed in Result.Unread when it has none (pdfdetect decides
// which pages those are, from each page's text and Page.Scan).
func AnalyseJob(ctx context.Context, j *pdfengine.Job) (pdfdetect.Result, error) {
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
	// Then the pages to read: their text, pictures and drawing, in one
	// process.
	pages := pagesToRead(in.Pages)
	steps := []pdfengine.Step{step("doc_open", map[string]any{"path": "in.pdf"})}
	for _, p := range pages {
		steps = append(steps,
			step("text_lines", map[string]any{"doc": 1, "page": p}),
			step("page_images", map[string]any{"doc": 1, "page": p}),
			pdfengine.Step{Tool: "page_render", Args: map[string]any{"doc": 1, "page": p, "dpi": drawnAt(info.Pages[p-1].Width, info.Pages[p-1].Height)}, Out: fmt.Sprintf("p%d.png", p)})
	}
	if rep, err = run(ctx, j, steps...); err != nil {
		// The engine refuses to read the text of a document whose
		// permissions forbid copying it: its fields and signatures are
		// still what it asks for, without suggestions.
		var f *fault.Error
		if errors.As(err, &f) && (f.Code == "pdf_failed" || f.Code == codeNotAllowed) {
			return pdfdetect.Analyse(in), nil
		}
		return pdfdetect.Result{}, err
	}
	// The engine's part had its own limit; this one is the server's.
	start := time.Now()
	in.Stop = func() bool { return ctx.Err() != nil || time.Since(start) > analysisTime }
	for k, p := range pages {
		if in.Stop() {
			in.Cut = true
			break
		}
		var lines struct {
			Lines []pdfdetect.Line `json:"lines"`
		}
		if err := rep.First(1+3*k, &lines); err != nil {
			return pdfdetect.Result{}, err
		}
		pg := pdfdetect.Page{Number: p, Lines: lines.Lines}
		pg.Width, pg.Height = info.Pages[p-1].Width, info.Pages[p-1].Height
		scan, err := scanned(rep, 2+3*k, pg.Width, pg.Height)
		if err != nil {
			return pdfdetect.Result{}, err
		}
		// A scan's paper is grey: only darker marks are its rules. Its
		// text, when it has any, is the recognised layer over it.
		dark := uint8(darkDrawn)
		if scan || len(lines.Lines) == 0 {
			dark = darkScan
		}
		pg.OCR = scan && len(lines.Lines) > 0
		ink, err := readRules(j, fmt.Sprintf("p%d.png", p), drawnAt(pg.Width, pg.Height), dark, in.Stop, &pg)
		if err != nil {
			return pdfdetect.Result{}, err
		}
		if pg.OCR {
			// A recognised layer's lines end in a space spanning the gap
			// to the next word: their boxes end at their ink.
			for i, l := range pg.Lines {
				if strings.HasSuffix(l.Text, " ") {
					pg.Lines[i].Rect = pg.Picture.TrimToInk(l.Rect)
				}
			}
		}
		// A blank sheet scanned is no scan to recognise.
		pg.Scan = scan && ink
		in.Analysed = append(in.Analysed, pg)
	}
	res := pdfdetect.Analyse(in)
	// Nobody waits any more: half an analysis is not kept as the whole.
	return res, ctx.Err()
}

// scanned says whether page_images' answer (step i) shows a scan: one
// picture covering nearly the whole page (scanCover).
func scanned(rep *pdfengine.Report, i int, w, h float64) (bool, error) {
	var im struct {
		Images []struct {
			Rect    [4]float64  `json:"rect"`
			Visible *[4]float64 `json:"visible_rect"`
		} `json:"images"`
	}
	if err := rep.First(i, &im); err != nil {
		return false, err
	}
	if w <= 0 || h <= 0 {
		return false, nil
	}
	for _, x := range im.Images {
		r := x.Rect
		if x.Visible != nil {
			r = *x.Visible
		}
		// Clipped to the page: a scan placed a little larger than the
		// page still covers it once.
		cw := min(r[2], w) - max(r[0], 0)
		ch := min(r[3], h) - max(r[1], 0)
		if cw > 0 && ch > 0 && cw*ch >= scanCover*w*h {
			return true, nil
		}
	}
	return false, nil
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

// analysisTime is how long the server looks for places to sign or fill in
// one document, the engine's work not counted: a long contract takes well
// under a second. Past it the document has its own fields and signatures
// and what was found until then (pdfdetect Result.Partial); nothing else
// about the file is affected.
const analysisTime = 20 * time.Second

// maxDrawn is the most pixels a page is drawn with for its rules: an A1
// plan at RenderDPI. The pictures of all the pages read are in the
// server's memory together, so forty wall-sized pages of a crafted file
// must not come to gigabytes.
const maxDrawn = 8e6

// drawnAt is the resolution a page of w by h points is drawn at:
// RenderDPI, or less for a page so large that it would pass maxDrawn.
func drawnAt(w, h float64) float64 {
	px := w * h * pdfdetect.RenderDPI * pdfdetect.RenderDPI / (72 * 72)
	if px <= maxDrawn {
		return pdfdetect.RenderDPI
	}
	return pdfdetect.RenderDPI * math.Sqrt(maxDrawn/px)
}

// readRules finds the rules and boxes in a page picture the job drew,
// and says whether the page has any ink at all.
func readRules(j *pdfengine.Job, name string, dpi float64, dark uint8, stop pdfdetect.Stop, pg *pdfdetect.Page) (bool, error) {
	data, err := j.ReadFile(name)
	if err != nil {
		return false, err
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return false, fmt.Errorf("pdfops: page %d's picture: %w", pg.Number, err)
	}
	pg.Picture = pdfdetect.NewPicture(img, dpi, dark)
	pg.Picture.Stop = stop
	pg.Shapes = pg.Picture.Shapes()
	return pg.Picture.Inked(), nil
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
			// Picture: a signature field signed by hand, a picture of
			// the signature drawn in it (sign_field).
			Picture bool `json:"picture"`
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
			Required: f.Required, ReadOnly: f.ReadOnly, Filled: filled(f.Value) || f.Picture})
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
			// SubFilter ETSI.RFC3161: a document timestamp.
			SubFilter *string `json:"sub_filter"`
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
		// A document timestamp (the archive timestamp a finished signing
		// request is sealed with, PAdES B-LTA) is nobody's signature and no
		// place to sign: its invisible field is left out (it was listed as
		// one more signed field). The signatures panel still shows it
		// (signing.Verify).
		if s.SubFilter != nil && *s.SubFilter == "ETSI.RFC3161" {
			seen[s.Field] = true
			continue
		}
		sg := pdfdetect.DetectedSignature{Field: s.Field, Signed: s.Signed, Digital: s.Signed}
		if s.Signer != nil {
			sg.Signer = *s.Signer
		}
		if f, ok := byName[s.Field]; ok {
			sg.Page, sg.Box = f.Page, f.Box
			// Signed by hand in the field (sign_field) is signed too:
			// nothing is left to ask of the reader there.
			sg.Signed = sg.Signed || f.Filled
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
