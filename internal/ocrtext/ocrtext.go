// Package ocrtext reads the words of scans and pictures for the content
// index (docs/copilot-v2.md, step S2b): text out, nothing written to the
// file. The person's own "Recognise text" in the PDF workspace is another
// thing (internal/pdfops OCR): it lays the words into the PDF, and only
// when asked. Both read with the same helper (internal/ocrengine,
// PP-OCRv6; decisions.md, "Text recognition on PP-OCR"), unless
// OCR_INDEX_MODEL names a LiteLLM OCR model for the index (litellm.go).
//
// A PDF's page is drawn by the PDF engine as Recognise text draws it
// (ocr_render: a scan at its own resolution, at most 300 dpi), a
// picture by the picture engine when it needs it (upright, at most
// MaxSide a side, a PNG for formats the helper does not read), and the
// helper reads the drawing. One page a call: the caller, the index's
// "ocr" lane, asks for one page a job, so a pause or a deploy loses at
// most that page, and each reading is its own process, so the models'
// memory is given back after every page.
//
// Every engine is its Background copy (internal/app): a slot of its own
// and the idle priority, so a backlog of thousands never slows a
// person's request or takes their place in the PDF or picture tools.
package ocrtext

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"

	"hearth/internal/imageops"
	"hearth/internal/ocrengine"
	"hearth/internal/pdfengine"
)

// Recogniser reads one page of a scanned PDF or a picture. A nil
// *Recogniser means there is no recognition on this server.
type Recogniser struct {
	ocr    *ocrengine.Engine
	pdf    *pdfengine.Engine
	images *imageops.Engine
	// cloud, when set, reads instead of ocr (NewLiteLLM, litellm.go).
	cloud *litellmOCR
}

// New is the recogniser over the background engines, or nil when there
// is no recognition helper. pdf may be nil (PDFs are then not read), and
// images too: then only the picture formats the helper reads itself are
// read.
func New(ocr *ocrengine.Engine, pdf *pdfengine.Engine, images *imageops.Engine) *Recogniser {
	if ocr == nil {
		return nil
	}
	return &Recogniser{ocr: ocr, pdf: pdf, images: images}
}

// ErrNotReadable is a file that is neither a PDF nor a picture this
// server can read; the index records it as having no text.
var ErrNotReadable = errors.New("ocrtext: not a scan or a picture this server reads")

// MaxSide is the longest side, in pixels, a picture is read at: a phone's
// 48-megapixel photo is scaled down to it first. A document photographed
// whole reads well at it (the helper's detector works at 2,560 and reads
// each line from the full picture).
const MaxSide = 4000

// direct are the picture formats the helper decodes itself; any other
// picture is drawn as a PNG by the picture engine first.
var direct = map[string]string{"image/png": "png", "image/jpeg": "jpg", "image/tiff": "tiff", "image/gif": "gif", "image/bmp": "bmp", "image/webp": "webp"}

// Choose is the model to read with now (ocrengine.Engine.Choose).
func (r *Recogniser) Choose() (model, why string) {
	if r.cloud != nil {
		// Its own model, always: the server's load is no reason to read
		// with less, and the index reads again only what "small" did not
		// read while it is chosen (index markAgain).
		return r.cloud.model, ""
	}
	m, why := r.ocr.Choose()
	return string(m), why
}

// Reading is what Recognise read: the page's text (lines in reading
// order, a blank line between blocks), the file's page count, and the
// model that read it (the index's index.Reading, the same plain struct).
type Reading = struct {
	Text  string
	Pages int
	Model string
}

// Recognise reads page n (1-based) of a scanned PDF, or the picture (its
// only page), with the model. A page with no words, or one the engines
// refuse (too large a picture), is read as "".
func (r *Recogniser) Recognise(ctx context.Context, name, mime string, data []byte, n int, model string) (Reading, error) {
	if r == nil {
		return Reading{}, ErrNotReadable
	}
	var pic ocrengine.Picture
	pages := 1
	switch {
	case mime == "application/pdf" || strings.EqualFold(path.Ext(name), ".pdf"):
		if r.pdf == nil {
			return Reading{}, ErrNotReadable
		}
		var err error
		var skipped bool
		if pic, pages, skipped, err = r.page(ctx, data, n); err != nil || skipped {
			return Reading{Pages: pages, Model: model}, err
		}
	case strings.HasPrefix(mime, "image/"):
		b, ext, err := r.picture(ctx, mime, data)
		if err != nil {
			return Reading{}, err
		}
		pic = ocrengine.Picture{Data: b, Ext: ext}
	default:
		return Reading{}, ErrNotReadable
	}
	if r.cloud != nil {
		text, err := r.cloud.read(ctx, pic.Data, pic.Ext)
		if err != nil {
			return Reading{}, err
		}
		return Reading{Text: text, Pages: pages, Model: r.cloud.model}, nil
	}
	read, err := r.ocr.Read(ctx, ocrengine.Model(model), []ocrengine.Picture{pic})
	if err != nil {
		return Reading{}, err
	}
	out := Reading{Pages: pages, Model: string(read[0].Model)}
	if read[0].Err == nil {
		out.Text = read[0].Text()
	}
	return out, nil
}

// page draws page n of a PDF for the helper, as Recognise text draws it,
// and says the PDF's page count. Every page is drawn, text or not: a
// file that came here has too little text for its pages, and the text
// it has is read again from the page's picture with the rest. skipped:
// the engine would not draw it (it could not be rendered).
func (r *Recogniser) page(ctx context.Context, data []byte, n int) (ocrengine.Picture, int, bool, error) {
	j, err := r.pdf.NewJob()
	if err != nil {
		return ocrengine.Picture{}, 0, false, err
	}
	defer j.Close()
	if err := j.PutBytes("in.pdf", data); err != nil {
		return ocrengine.Picture{}, 0, false, err
	}
	rep, err := j.Run(ctx, []pdfengine.Step{
		{Tool: "doc_open", Args: map[string]any{"path": "in.pdf"}},
		{Tool: "ocr_render", Args: map[string]any{"doc": 1, "page": n, "force_ocr": true}, Out: "page.png"},
	})
	if err != nil {
		return ocrengine.Picture{}, 0, false, err
	}
	var open struct {
		Pages int `json:"pages"`
	}
	if err := rep.First(0, &open); err != nil {
		return ocrengine.Picture{}, 0, false, fmt.Errorf("ocrtext: the open's answer: %w", err)
	}
	var drawn struct {
		Image   string `json:"image"`
		Skipped string `json:"skipped"`
	}
	if err := rep.First(1, &drawn); err != nil {
		return ocrengine.Picture{}, open.Pages, false, fmt.Errorf("ocrtext: the page's picture: %w", err)
	}
	if drawn.Image == "" {
		return ocrengine.Picture{}, open.Pages, true, nil
	}
	png, err := j.ReadFile("page.png")
	return ocrengine.Picture{Data: png, Ext: "png"}, open.Pages, false, err
}

// picture is the picture as the helper reads it: as it is when it is a
// format the helper decodes and small enough, else drawn by the picture
// engine as a PNG, upright (its orientation applied), at most MaxSide a
// side. It answers the bytes and their extension.
func (r *Recogniser) picture(ctx context.Context, mime string, data []byte) ([]byte, string, error) {
	formats := direct
	if r.cloud != nil {
		formats = cloudDirect
	}
	ext, ok := formats[mime]
	if r.images == nil {
		if !ok {
			return nil, "", ErrNotReadable
		}
		return data, ext, nil
	}
	info, err := r.images.Info(ctx, bytes.NewReader(data))
	if err != nil {
		return nil, "", err
	}
	if ok && info.Orientation <= 1 && max(info.Width, info.Height) <= MaxSide && !info.Animated {
		return data, ext, nil
	}
	rec := imageops.Recipe{Output: imageops.Output{Format: imageops.PNG, Metadata: imageops.KeepNone}}
	if max(info.Width, info.Height) > MaxSide {
		rec.Ops = []imageops.Op{{Op: imageops.OpResize, Width: MaxSide, Height: MaxSide, Fit: imageops.FitInside}}
	}
	svgWidth := 0
	if mime == "image/svg+xml" {
		svgWidth = min(MaxSide, max(info.Width, 2000))
	}
	res, err := r.images.Render(ctx, bytes.NewReader(data), rec, nil, svgWidth)
	if err != nil {
		return nil, "", err
	}
	defer res.Close()
	png, err := io.ReadAll(res.File)
	return png, "png", err
}
