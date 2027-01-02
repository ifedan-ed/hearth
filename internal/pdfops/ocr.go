package pdfops

import (
	"context"
	"os"
	"path/filepath"
	"strconv"

	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/ocrengine"
	"hearth/internal/pdfengine"
)

// Recognise text (decisions.md, "Text recognition on PP-OCR"): the PDF
// engine draws each page as its own Recognize Text would (ocr_render: a
// scan at its own resolution, at most 300 dpi; pages with text of their
// own left alone unless forced), the reader OCR_PROVIDER names reads the
// drawings (the helper, internal/ocrengine: PP-OCRv6, columns in reading
// order, tilted lines along their slant; or Google Vision or Mistral OCR,
// internal/ocrcloud), and the engine lays the words it found as the
// invisible text layer (ocr_add_words: one undoable step, an incremental
// save). The content index reads scans with the same reader. Mistral's
// text has no word boxes: a page's text is one word over the page.

// ocrBatch is how many pages are drawn and read in one engine run and
// one helper process: the models load once per batch (about half a
// second), and the helper's memory stays near a page's (each page is
// read and let go before the next).
const ocrBatch = 6

// PDFOCRResult is what OCR read.
type PDFOCRResult struct {
	Words int `json:"words"`
	// Pages read; pages that already had text are left as they are.
	Pages   int `json:"pages"`
	Skipped int `json:"skipped"`
	// Unread pages could not be read.
	Unread int  `json:"unread"`
	Saved  bool `json:"saved"`
	// Model is the recognition model that read the pages ("small", or
	// "tiny" while the server was busy).
	Model string `json:"model"`
	Doc   PDFDoc `json:"doc"`
}

// OCRReady reports whether Recognise text can run here: the PDF engine
// and the recognition helper.
func (s *Service) OCRReady() bool { return s.Enabled() && s.ocr != nil }

// OCRPlaced says whether Recognise text lays each word at its place, so
// places to sign can be found on a recognised scan (ocrengine.Reader
// Placed: the helper and Google Vision do, Mistral OCR does not).
func (s *Service) OCRPlaced() bool { return s.OCRReady() && s.ocr.Placed() }

// OCR recognises the text of scanned pages and lays it invisibly over
// them (the pictures stay as they are), so the PDF can be searched and
// its text selected. Pages with text are skipped unless force.
//
// The text layer changes the pages, so on a signed PDF it is refused with
// breaks_signatures unless breakSignatures says the person agreed.
//
// It is the body of a background job (internal/pdfneeds, kind pdf.ocr),
// never of a request: a long scan takes minutes. The request checks
// first with CanRecognise and queues.
func (s *Service) OCR(ctx context.Context, u files.User, id int64, etag string, force, breakSignatures bool) (PDFOCRResult, error) {
	if !s.OCRReady() {
		return PDFOCRResult{}, fault.New(503, "ocr_off", "Text recognition is not set up on this server")
	}
	n, err := s.editable(ctx, u, id, etag)
	if err != nil {
		return PDFOCRResult{}, err
	}
	j, err := s.job()
	if err != nil {
		return PDFOCRResult{}, err
	}
	defer j.Close()
	if err := s.stage(ctx, u, j, n, "in.pdf"); err != nil {
		return PDFOCRResult{}, err
	}
	model, _ := s.ocr.Choose()
	r, err := recogniseJob(ctx, j, s.ocr, model, force, func(info *pdfengine.Report) error {
		if breakSignatures {
			return nil
		}
		return signedRefusal(info)
	})
	if err != nil {
		return PDFOCRResult{}, err
	}
	out := PDFOCRResult{Words: r.words, Pages: r.pages, Skipped: r.skipped, Unread: r.unread, Model: string(model), Doc: s.doc(ctx, u, n)}
	if !r.written {
		return out, nil
	}
	saved, err := s.writeBack(ctx, u, j, "out.pdf", n)
	if err != nil {
		return PDFOCRResult{}, err
	}
	out.Saved, out.Doc = true, s.doc(ctx, u, saved)
	return out, nil
}

// CanRecognise checks, before Recognise text is queued, what the person
// can act on at once: recognition set up, the file a PDF they may change
// at etag, not a dynamic XFA form, and, unless breakSignatures, not
// signed (breaks_signatures, which the workspace asks about and sends
// again). A short engine run that reads the signatures and the form
// type; it recognises nothing. The job checks it all again when it runs.
func (s *Service) CanRecognise(ctx context.Context, u files.User, id int64, etag string, breakSignatures bool) error {
	if !s.OCRReady() {
		return fault.New(503, "ocr_off", "Text recognition is not set up on this server")
	}
	n, err := s.editable(ctx, u, id, etag)
	if err != nil {
		return err
	}
	j, err := s.job()
	if err != nil {
		return err
	}
	defer j.Close()
	if err := s.stage(ctx, u, j, n, "in.pdf"); err != nil {
		return err
	}
	info, err := run(ctx, j, step("doc_open", map[string]any{"path": "in.pdf"}), step("sign_list", map[string]any{"doc": 1}), infoStep())
	if err != nil {
		return err
	}
	if err := xfaRefusal(info, 2); err != nil {
		return err
	}
	if breakSignatures {
		return nil
	}
	return signedRefusal(info)
}

// ocrRun is what recogniseJob did.
type ocrRun struct {
	// info is the first run's report: doc_open, sign_list, doc_info.
	info *pdfengine.Report
	// words laid, pages read, pages left as they were, pages the reader
	// could not read.
	words, pages, skipped, unread int
	// written: out.pdf holds the PDF with its new text layer (only when
	// there were words to lay).
	written bool
}

// ocrPage is one page of ocr_add_words: the size of the picture read and
// the lines found on it, in reading order (a column read to its end
// before the next). The engine lays a space across the gap after each
// word but a line's last, so every extractor (pdftotext -raw too) and a
// copy from the viewer read the words apart and in this order.
type ocrPage struct {
	Page   int       `json:"page"`
	Width  int       `json:"width"`
	Height int       `json:"height"`
	Lines  []ocrLine `json:"lines"`
	// unread: the reader could not read the picture.
	unread bool
}

// ocrLine is one line of a page: its words from first to last.
type ocrLine struct {
	Words []ocrWord `json:"words"`
}

type ocrWord struct {
	Text string     `json:"text"`
	Quad [8]float64 `json:"quad"`
	Conf float64    `json:"conf"`
}

// recogniseJob reads in.pdf's pages in the job with the model and writes
// out.pdf with the words laid on them. beforeWrite, when there are words,
// may refuse the write (a signed PDF) from the first run's report.
func recogniseJob(ctx context.Context, j *pdfengine.Job, ocr ocrengine.Reader, model ocrengine.Model, force bool,
	beforeWrite func(info *pdfengine.Report) error) (ocrRun, error) {
	info, err := run(ctx, j, step("doc_open", map[string]any{"path": "in.pdf"}), step("sign_list", map[string]any{"doc": 1}), infoStep())
	if err != nil {
		return ocrRun{}, err
	}
	if err := xfaRefusal(info, 2); err != nil {
		return ocrRun{}, err
	}
	var open struct {
		Pages int `json:"pages"`
	}
	if err := info.First(0, &open); err != nil {
		return ocrRun{}, err
	}
	r := ocrRun{info: info}
	var laid []ocrPage
	for first := 1; first <= open.Pages; first += ocrBatch {
		last := min(first+ocrBatch-1, open.Pages)
		pages, err := readBatch(ctx, j, ocr, model, force, first, last)
		if err != nil {
			return ocrRun{}, err
		}
		for _, p := range pages {
			if p.Width == 0 {
				r.skipped++
				continue
			}
			if p.unread {
				r.unread++
				continue
			}
			r.pages++
			if len(p.Lines) > 0 {
				laid = append(laid, p)
			}
		}
	}
	if r.unread > 0 && r.pages == 0 {
		return ocrRun{}, errUnread
	}
	if len(laid) == 0 {
		return r, nil
	}
	if beforeWrite != nil {
		if err := beforeWrite(info); err != nil {
			return ocrRun{}, err
		}
	}
	rep, err := run(ctx, j, step("doc_open", map[string]any{"path": "in.pdf"}),
		step("ocr_add_words", map[string]any{"doc": 1, "source": "hearth-ocr " + string(model), "pages": laid}),
		saveStep("out.pdf"))
	if err != nil {
		return ocrRun{}, err
	}
	var added struct {
		Words int `json:"words"`
	}
	if err := rep.First(1, &added); err != nil {
		return ocrRun{}, err
	}
	r.words, r.written = added.Words, added.Words > 0
	return r, nil
}

// errUnread ends a run that read none of the pages it was to read.
var errUnread = fault.New(422, "ocr_unread", "its pages could not be read")

// readBatch draws pages first to last (1-based) and reads them. A page
// the engine leaves alone (it has text of its own) comes back with no
// size; a page the helper cannot read, marked unread.
func readBatch(ctx context.Context, j *pdfengine.Job, ocr ocrengine.Reader, model ocrengine.Model, force bool, first, last int) ([]ocrPage, error) {
	steps := []pdfengine.Step{step("doc_open", map[string]any{"path": "in.pdf"})}
	for p := first; p <= last; p++ {
		steps = append(steps, pdfengine.Step{Tool: "ocr_render", Args: map[string]any{"doc": 1, "page": p, "force_ocr": force},
			Out: "ocr-" + strconv.Itoa(p) + ".png"})
	}
	rep, err := run(ctx, j, steps...)
	if err != nil {
		return nil, err
	}
	out := make([]ocrPage, 0, last-first+1)
	var pics []ocrengine.Picture
	var drawn []int // indexes into out of the pages drawn, in pics' order
	for i := 1; i < len(steps); i++ {
		var d struct {
			Image  string `json:"image"`
			Width  int    `json:"width"`
			Height int    `json:"height"`
		}
		if err := rep.First(i, &d); err != nil {
			return nil, err
		}
		page := first + i - 1
		if d.Image == "" {
			out = append(out, ocrPage{Page: page})
			continue
		}
		name := steps[i].Out
		data, err := j.ReadFile(name)
		if err != nil {
			return nil, err
		}
		// The drawing is in memory now; its file goes, so a long scan
		// never holds all its pages on disk at once.
		_ = os.Remove(filepath.Join(j.Root(), name))
		pics = append(pics, ocrengine.Picture{Data: data, Ext: "png"})
		drawn = append(drawn, len(out))
		out = append(out, ocrPage{Page: page, Width: d.Width, Height: d.Height})
	}
	read, err := ocr.Read(ctx, model, pics)
	if err != nil {
		return nil, err
	}
	for k, p := range read {
		o := &out[drawn[k]]
		if p.Err != nil {
			o.unread = true
			continue
		}
		if p.Width != o.Width || p.Height != o.Height {
			return nil, fault.New(500, "ocr_failed", "The page's picture changed size while it was read")
		}
		for _, l := range p.Lines {
			line := ocrLine{Words: make([]ocrWord, 0, len(l.Words))}
			for _, w := range l.Words {
				line.Words = append(line.Words, ocrWord{Text: w.Text, Quad: w.Quad, Conf: w.Conf})
			}
			if len(line.Words) > 0 {
				o.Lines = append(o.Lines, line)
			}
		}
	}
	return out, nil
}
