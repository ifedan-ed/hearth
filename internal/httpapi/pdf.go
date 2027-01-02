package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/files"
	"hearth/internal/pdfengine"
	"hearth/internal/pdfops"
)

// The PDF workspace (internal/pdfops): opening a PDF, saving what the
// browser drew into it, and the server-side tools. Every operation names
// the file by id and acts as the signed-in person through files.Service,
// so what they may read, change or create decides; Browser access (the
// web app, guests included, never an app password).

// pdfIDPath names the PDF. Each input below spells the field out rather
// than embedding this type: Huma does not see path parameters in an
// embedded struct that is also used on its own.
type pdfIDPath struct {
	FileID int64 `path:"id" doc:"The PDF's file id"`
}

type pdfInfoOutput struct{ Body pdfops.PDFInfo }

type pdfDocOutput struct{ Body pdfops.PDFDoc }

type pdfRawOutput struct{ Body json.RawMessage }

// pdfMadeOutput lists the files a tool made, as Files lists them (the
// file system's own Node is never a schema of its own: Notes has a Node
// too).
type pdfMadeOutput struct {
	Body struct {
		Files []FileItem `json:"files"`
	}
}

type pdfNodeOutput struct{ Body FileItem }

type pdfSaveInput struct {
	FileID int64  `path:"id" doc:"The PDF's file id"`
	ETag   string `query:"etag" maxLength:"200" doc:"The version the page was loaded at"`
	// Append: the body is only what comes after the file's present bytes
	// (pdf.js's incremental update), which number this many.
	Append int64 `query:"append" minimum:"0" doc:"The body is what follows the file's present bytes, this many (an incremental update)"`
	// Letters: a text box or field holds letters the PDF standard fonts
	// lack; the server draws them (pdfops Save).
	Letters bool `query:"letters" doc:"What was typed has letters past Western European ones: draw them with embedded fonts"`
	// Check: the page asks the person first when a signature would be lost.
	Check bool `query:"check" doc:"Refuse with breaks_signatures when the change makes a signature invalid"`
	streamBody
}

type pdfEditInput struct {
	FileID int64 `path:"id" doc:"The PDF's file id"`
	Body   struct {
		ETag string         `json:"etag" maxLength:"200"`
		Ops  []pdfops.PDFOp `json:"ops" minItems:"1" maxItems:"200"`
		// BreakSignatures: the person agreed that the change makes the
		// PDF's signatures invalid (asked after a breaks_signatures answer).
		BreakSignatures bool `json:"breakSignatures,omitempty"`
	}
}

type pdfPageQuery struct {
	FileID int64 `path:"id" doc:"The PDF's file id"`
	Page   int   `query:"page" minimum:"1"`
}

type pdfUndoInput struct {
	FileID int64 `path:"id" doc:"The PDF's file id"`
	Body   struct {
		ETag string         `json:"etag" maxLength:"200"`
		Undo pdfops.PDFUndo `json:"undo"`
	}
}

type pdfBackgroundInput struct {
	FileID    int64   `path:"id" doc:"The PDF's file id"`
	Page      int     `query:"page" minimum:"1"`
	Paragraph int     `query:"paragraph" minimum:"1" doc:"The block left out, numbered as /paragraphs lists them"`
	DPI       float64 `query:"dpi" minimum:"36" maximum:"300"`
	V         string  `query:"v" maxLength:"200" doc:"The version the page has (for caching)"`
}

type pdfPagesInput struct {
	FileID int64 `path:"id" doc:"The PDF's file id"`
	Body   struct {
		Pages []int `json:"pages" minItems:"1" maxItems:"10000"`
	}
}

type pdfSplitInput struct {
	FileID int64 `path:"id" doc:"The PDF's file id"`
	Body   pdfops.PDFSplit
}

type pdfMergeInput struct {
	Body struct {
		Files  []int64 `json:"files" minItems:"2" maxItems:"100"`
		Folder string  `json:"folder" maxLength:"4096"`
		Name   string  `json:"name" maxLength:"250"`
	}
}

type pdfCompressInput struct {
	FileID int64 `path:"id" doc:"The PDF's file id"`
	Body   struct {
		ETag   string `json:"etag" maxLength:"200"`
		Preset string `json:"preset,omitempty" enum:"standard,mobile,"`
	}
}

type pdfCompressOutput struct{ Body pdfops.PDFCompressed }

type pdfOCRInput struct {
	FileID int64 `path:"id" doc:"The PDF's file id"`
	Body   struct {
		ETag  string `json:"etag" maxLength:"200"`
		Force bool   `json:"force,omitempty" doc:"Also read pages that already have text"`
		// BreakSignatures: as for edits.
		BreakSignatures bool `json:"breakSignatures,omitempty"`
	}
}

type pdfOCROutput struct {
	Body struct {
		// Recognising: the job is queued; the person is notified when it
		// is done, and the new version carries the text.
		Recognising bool `json:"recognising"`
	}
}

type pdfRedactInput struct {
	FileID int64 `path:"id" doc:"The PDF's file id"`
	Body   pdfops.PDFRedaction
}

type pdfPreviewOutput struct {
	Body struct {
		Found []pdfops.PDFFound `json:"found"`
	}
}

type pdfRedactedOutput struct{ Body pdfops.PDFRedacted }

type pdfExportInput struct {
	FileID int64 `path:"id" doc:"The PDF's file id"`
	Body   struct {
		Format string `json:"format" enum:"docx,pptx,rtf,html,md,txt"`
	}
}

type pdfCompareInput struct {
	FileID int64 `path:"id" doc:"The PDF's file id"`
	Body   struct {
		Other   int64 `json:"other,omitempty" doc:"Another PDF's file id"`
		Version int64 `json:"version,omitempty" doc:"One of this file's versions"`
	}
}

type pdfCompareOutput struct{ Body pdfops.PDFComparison }

type pdfNewInput struct{ Body pdfops.NewPDF }

type pdfConvertInput struct {
	Body struct {
		File int64 `json:"file" doc:"The office file's id"`
	}
}

// pdfsAPage is how many PDFs a page of the app's first view holds.
const pdfsAPage = 24

type pdfRecentInput struct {
	Q    string `query:"q" maxLength:"200" doc:"Only PDFs with these words in their names"`
	Page int32  `query:"page" minimum:"1" maximum:"10000" default:"1" doc:"Which 24 of them, the newest first"`
}

// RecentPDF is a PDF with when one last opened it, or it last changed.
type RecentPDF struct {
	FileItem
	LastAt time.Time `json:"lastAt"`
}

type pdfRecentOutput struct {
	Body struct {
		Files []RecentPDF `json:"files"`
		More  bool        `json:"more" doc:"Whether another page follows"`
	}
}

type pdfProtectInput struct {
	FileID int64 `path:"id" doc:"The PDF's file id"`
	Body   pdfops.PDFProtect
}

type pdfUnprotectInput struct {
	FileID int64 `path:"id" doc:"The PDF's file id"`
	Body   struct {
		ETag     string `json:"etag" maxLength:"200"`
		Password string `json:"password" minLength:"1" maxLength:"127"`
		// BreakSignatures: as for edits.
		BreakSignatures bool `json:"breakSignatures,omitempty"`
	}
}

type pdfRepairInput struct {
	FileID int64 `path:"id" doc:"The PDF's file id"`
	Body   struct {
		ETag            string `json:"etag" maxLength:"200"`
		BreakSignatures bool   `json:"breakSignatures,omitempty"`
	}
}

type pdfCopyInput struct {
	FileID int64 `path:"id" doc:"The PDF's file id"`
	Body   struct {
		ETag string `json:"etag" minLength:"1" maxLength:"200"`
	}
}

type pdfRepairOutput struct{ Body pdfops.PDFRepaired }

type pdfLayoutInput struct {
	FileID int64 `path:"id" doc:"The PDF's file id"`
	Body   pdfops.PDFLayout
}

type pdfToImagesInput struct {
	FileID int64 `path:"id" doc:"The PDF's file id"`
	Body   pdfops.PDFImages
}

type pdfBlankOutput struct{ Body pdfops.PDFBlank }

type pdfPropertiesOutput struct{ Body pdfops.PDFProperties }

type pdfAttachmentsInput struct {
	FileID int64 `path:"id" doc:"The PDF's file id"`
	Body   struct {
		Which []int `json:"which,omitempty" maxItems:"500" doc:"The attachments' 1-based numbers (none: all)"`
	}
}

// recentPDFs is a page of the PDFs one opened or changed last.
func (s *Server) recentPDFs(ctx context.Context, u files.User, in *pdfRecentInput) (*pdfRecentOutput, error) {
	used, err := s.usedFiles(ctx, u)
	if err != nil {
		return nil, err
	}
	nodes, more, err := s.files.RecentPage(ctx, u, files.KindPDF, in.Q, used, (in.Page-1)*pdfsAPage, pdfsAPage)
	if err != nil {
		return nil, err
	}
	items, err := s.items(ctx, u, nodes)
	if err != nil {
		return nil, err
	}
	at := make(map[int64]time.Time, len(used))
	for _, x := range used {
		at[x.ID] = x.At
	}
	out := &pdfRecentOutput{}
	out.Body.More, out.Body.Files = more, make([]RecentPDF, len(items))
	for i, it := range items {
		out.Body.Files[i] = RecentPDF{FileItem: it, LastAt: it.MTime}
		if t := at[it.ID]; t.After(it.MTime) {
			out.Body.Files[i].LastAt = t
		}
	}
	return out, nil
}

// registerPDF registers the PDF workspace's operations.
func (s *Server) registerPDF() {
	tags := []string{"PDF"}
	op := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: path, Summary: summary, Tags: tags}
	}
	t := s.pdftools

	register(s, op("pdf-recent", http.MethodGet, "/pdf/recent", "The PDFs one worked on lately"), Browser,
		func(ctx context.Context, in *pdfRecentInput) (*pdfRecentOutput, error) {
			return s.recentPDFs(ctx, fuser(principal(ctx)), in)
		})
	register(s, op("pdf-open", http.MethodGet, "/pdf/{id}", "A PDF as the workspace opens it: pages, fields, signatures, what may be done"), Browser,
		func(ctx context.Context, in *pdfIDPath) (*pdfInfoOutput, error) {
			info, err := t.Open(ctx, fuser(principal(ctx)), in.FileID)
			s.opened(ctx, principal(ctx), in.FileID, err)
			return &pdfInfoOutput{Body: info}, err
		})
	register(s, op("pdf-save", http.MethodPut, "/pdf/{id}/content", "Save the PDF the browser wrote (comments, drawings, form values) as a new version"), Browser,
		func(ctx context.Context, in *pdfSaveInput) (*pdfDocOutput, error) {
			d, err := t.Save(ctx, fuser(principal(ctx)), in.FileID, in.ETag, in.Append, in.Letters, in.Check, in.body)
			return &pdfDocOutput{Body: d}, err
		})
	register(s, op("pdf-copy", http.MethodPost, "/pdf/{id}/copy", "Copy the PDF as it was loaded to a new file next to it, to go on in"), Browser,
		func(ctx context.Context, in *pdfCopyInput) (*pdfDocOutput, error) {
			d, err := t.Copy(ctx, fuser(principal(ctx)), in.FileID, in.Body.ETag)
			return &pdfDocOutput{Body: d}, err
		})
	// A signature or initials placed on many pages are a picture (1 MB at
	// most) in each of the edit's steps.
	edit := op("pdf-edit", http.MethodPost, "/pdf/{id}/edit", "Change pages, text, pictures or form fields, as one new version")
	edit.MaxBodyBytes = 32 << 20
	register(s, edit, Browser,
		func(ctx context.Context, in *pdfEditInput) (*pdfDocOutput, error) {
			d, err := t.Edit(ctx, fuser(principal(ctx)), in.FileID, in.Body.ETag, in.Body.Ops, in.Body.BreakSignatures)
			return &pdfDocOutput{Body: d}, err
		})
	register(s, op("pdf-paragraphs", http.MethodGet, "/pdf/{id}/paragraphs", "The text blocks of a page as the engine groups them"), Browser,
		func(ctx context.Context, in *pdfPageQuery) (*pdfRawOutput, error) {
			r, err := t.Paragraphs(ctx, fuser(principal(ctx)), in.FileID, in.Page)
			return &pdfRawOutput{Body: r}, err
		})
	register(s, op("pdf-undo", http.MethodPost, "/pdf/{id}/undo", "Go back to the version before an edit, byte for byte"), Browser,
		func(ctx context.Context, in *pdfUndoInput) (*pdfDocOutput, error) {
			d, err := t.Undo(ctx, fuser(principal(ctx)), in.FileID, in.Body.ETag, in.Body.Undo)
			return &pdfDocOutput{Body: d}, err
		})
	register(s, withBytes("The page drawn", []string{"image/png"}, op("pdf-background", http.MethodGet, "/pdf/{id}/background", "A page drawn without one text block: what the in-place editor draws a draft on")), Browser,
		func(ctx context.Context, in *pdfBackgroundInput) (*huma.StreamResponse, error) {
			data, err := t.Background(ctx, fuser(principal(ctx)), in.FileID, in.Page, in.Paragraph, in.DPI)
			if err != nil {
				return nil, err
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				// The address names the version (v), so the picture never changes.
				hctx.SetHeader("Cache-Control", "private, max-age=86400")
				hctx.SetHeader("Content-Type", "image/png")
				hctx.SetHeader("Content-Length", strconv.Itoa(len(data)))
				hctx.SetStatus(http.StatusOK)
				_, _ = hctx.BodyWriter().Write(data)
			}}, nil
		})
	register(s, op("pdf-images", http.MethodGet, "/pdf/{id}/images", "The pictures on a page"), Browser,
		func(ctx context.Context, in *pdfPageQuery) (*pdfRawOutput, error) {
			r, err := t.Images(ctx, fuser(principal(ctx)), in.FileID, in.Page)
			return &pdfRawOutput{Body: r}, err
		})
	register(s, op("pdf-fields", http.MethodGet, "/pdf/{id}/fields", "The form fields"), Browser,
		func(ctx context.Context, in *pdfIDPath) (*pdfRawOutput, error) {
			r, err := t.Fields(ctx, fuser(principal(ctx)), in.FileID)
			return &pdfRawOutput{Body: r}, err
		})
	register(s, op("pdf-extract", http.MethodPost, "/pdf/{id}/extract", "Copy pages into a new PDF next to it"), Browser,
		func(ctx context.Context, in *pdfPagesInput) (*pdfMadeOutput, error) {
			m, err := t.Extract(ctx, fuser(principal(ctx)), in.FileID, in.Body.Pages)
			return s.pdfMade(ctx, m, err)
		})
	register(s, op("pdf-split", http.MethodPost, "/pdf/{id}/split", "Split into new PDFs next to it"), Browser,
		func(ctx context.Context, in *pdfSplitInput) (*pdfMadeOutput, error) {
			m, err := t.SplitPDF(ctx, fuser(principal(ctx)), in.FileID, in.Body)
			return s.pdfMade(ctx, m, err)
		})
	register(s, op("pdf-merge", http.MethodPost, "/pdf/merge", "Join PDFs into a new one"), Browser,
		func(ctx context.Context, in *pdfMergeInput) (*pdfNodeOutput, error) {
			n, err := t.Merge(ctx, fuser(principal(ctx)), in.Body.Files, in.Body.Folder, in.Body.Name)
			return s.pdfNode(ctx, n, err)
		})
	register(s, op("pdf-compress", http.MethodPost, "/pdf/{id}/compress", "Make the PDF smaller (kept only when it is)"), Browser,
		func(ctx context.Context, in *pdfCompressInput) (*pdfCompressOutput, error) {
			c, err := t.Compress(ctx, fuser(principal(ctx)), in.FileID, in.Body.ETag, in.Body.Preset)
			return &pdfCompressOutput{Body: c}, err
		})
	// Recognise text is queued, never run in the request (a long scan
	// takes minutes): 202, then a notification and the new version.
	ocrOp := op("pdf-ocr", http.MethodPost, "/pdf/{id}/ocr", "Recognise the text of scanned pages so it can be searched, in the background")
	ocrOp.DefaultStatus = http.StatusAccepted
	register(s, ocrOp, Browser,
		func(ctx context.Context, in *pdfOCRInput) (*pdfOCROutput, error) {
			if err := s.pdfneeds.Recognise(ctx, fuser(principal(ctx)), in.FileID, in.Body.ETag, in.Body.Force, in.Body.BreakSignatures); err != nil {
				return nil, err
			}
			out := &pdfOCROutput{}
			out.Body.Recognising = true
			return out, nil
		})
	register(s, op("pdf-redact-preview", http.MethodPost, "/pdf/{id}/redact/preview", "Where words and patterns occur, before redacting"), Browser,
		func(ctx context.Context, in *pdfRedactInput) (*pdfPreviewOutput, error) {
			out := &pdfPreviewOutput{}
			var err error
			out.Body.Found, err = t.Preview(ctx, fuser(principal(ctx)), in.FileID, in.Body)
			return out, err
		})
	register(s, op("pdf-redact", http.MethodPost, "/pdf/{id}/redact", "Remove boxes, words and patterns for good, into a checked new file"), Browser,
		func(ctx context.Context, in *pdfRedactInput) (*pdfRedactedOutput, error) {
			r, err := t.Redact(ctx, fuser(principal(ctx)), in.FileID, in.Body)
			return &pdfRedactedOutput{Body: r}, err
		})
	register(s, op("pdf-export", http.MethodPost, "/pdf/{id}/export", "Write the PDF as Word, PowerPoint, RTF, HTML or Markdown next to it"), Browser,
		func(ctx context.Context, in *pdfExportInput) (*pdfNodeOutput, error) {
			n, err := t.Export(ctx, fuser(principal(ctx)), in.FileID, in.Body.Format)
			return s.pdfNode(ctx, n, err)
		})
	register(s, op("pdf-protect", http.MethodPost, "/pdf/{id}/protect", "Write a copy with a password and restrictions next to it"), Browser,
		func(ctx context.Context, in *pdfProtectInput) (*pdfNodeOutput, error) {
			n, err := t.Protect(ctx, fuser(principal(ctx)), in.FileID, in.Body)
			return s.pdfNode(ctx, n, err)
		})
	register(s, op("pdf-unprotect", http.MethodPost, "/pdf/{id}/unprotect", "Remove the password and restrictions, given the password"), Browser,
		func(ctx context.Context, in *pdfUnprotectInput) (*pdfDocOutput, error) {
			d, err := t.Unprotect(ctx, fuser(principal(ctx)), in.FileID, in.Body.ETag, in.Body.Password, in.Body.BreakSignatures)
			return &pdfDocOutput{Body: d}, err
		})
	register(s, op("pdf-repair", http.MethodPost, "/pdf/{id}/repair", "Write the PDF anew from what can be read of it"), Browser,
		func(ctx context.Context, in *pdfRepairInput) (*pdfRepairOutput, error) {
			r, err := t.Repair(ctx, fuser(principal(ctx)), in.FileID, in.Body.ETag, in.Body.BreakSignatures)
			return &pdfRepairOutput{Body: r}, err
		})
	register(s, op("pdf-layout", http.MethodPost, "/pdf/{id}/layout", "Lay the pages out for printing (several to a sheet, a booklet) into a new PDF"), Browser,
		func(ctx context.Context, in *pdfLayoutInput) (*pdfNodeOutput, error) {
			n, err := t.Layout(ctx, fuser(principal(ctx)), in.FileID, in.Body)
			return s.pdfNode(ctx, n, err)
		})
	register(s, op("pdf-to-images", http.MethodPost, "/pdf/{id}/to-images", "Write pages as pictures next to the PDF (one picture, or a zip)"), Browser,
		func(ctx context.Context, in *pdfToImagesInput) (*pdfNodeOutput, error) {
			n, err := t.ToImages(ctx, fuser(principal(ctx)), in.FileID, in.Body)
			return s.pdfNode(ctx, n, err)
		})
	register(s, op("pdf-blank", http.MethodGet, "/pdf/{id}/blank", "Which pages are blank"), Browser,
		func(ctx context.Context, in *pdfIDPath) (*pdfBlankOutput, error) {
			b, err := t.Blank(ctx, fuser(principal(ctx)), in.FileID)
			return &pdfBlankOutput{Body: b}, err
		})
	register(s, op("pdf-properties", http.MethodGet, "/pdf/{id}/properties", "The document's properties, bookmarks, attachments and hidden information"), Browser,
		func(ctx context.Context, in *pdfIDPath) (*pdfPropertiesOutput, error) {
			p, err := t.Properties(ctx, fuser(principal(ctx)), in.FileID)
			return &pdfPropertiesOutput{Body: p}, err
		})
	register(s, op("pdf-attachments-save", http.MethodPost, "/pdf/{id}/attachments/save", "Save the PDF's attachments as files next to it"), Browser,
		func(ctx context.Context, in *pdfAttachmentsInput) (*pdfMadeOutput, error) {
			m, err := t.SaveAttachments(ctx, fuser(principal(ctx)), in.FileID, in.Body.Which)
			return s.pdfMade(ctx, m, err)
		})
	register(s, op("pdf-compare", http.MethodPost, "/pdf/{id}/compare", "Compare with an older version or another PDF"), Browser,
		func(ctx context.Context, in *pdfCompareInput) (*pdfCompareOutput, error) {
			c, err := t.Compare(ctx, fuser(principal(ctx)), in.FileID, in.Body.Other, in.Body.Version)
			return &pdfCompareOutput{Body: c}, err
		})
	made := op("pdf-new", http.MethodPost, "/pdf/new", "Make a new PDF: blank, from text or from pictures")
	made.MaxBodyBytes = 6 << 20 // A million characters, of up to four bytes each.
	register(s, made, Browser,
		func(ctx context.Context, in *pdfNewInput) (*pdfNodeOutput, error) {
			n, err := t.Create(ctx, fuser(principal(ctx)), in.Body)
			return s.pdfNode(ctx, n, err)
		})
	register(s, op("pdf-convert", http.MethodPost, "/pdf/convert", "Turn a document, spreadsheet or presentation into a PDF next to it"), Browser,
		func(ctx context.Context, in *pdfConvertInput) (*pdfNodeOutput, error) {
			n, err := t.Convert(ctx, fuser(principal(ctx)), in.Body.File)
			return s.pdfNode(ctx, n, err)
		})

	// The complete faces the engine embeds when an edit needs a letter a
	// PDF's subset of that same font lacks (PDF_SERVER_FONTS_DIR, the
	// Office core fonts). The in-place editor's draft runs the engine in
	// the browser, so it fetches the faces a block's fonts need from here
	// and lays the draft out as the save will. Signed-in people only, as
	// Office sends these fonts to its editors; not under /pdf/, whose
	// /pdf/{id}/... paths would overlap.
	register(s, op("pdf-server-fonts", http.MethodGet, "/pdf-fonts", "The complete fonts the PDF engine may embed in edits"), Browser,
		func(ctx context.Context, _ *struct{}) (*pdfServerFontsOutput, error) {
			out := &pdfServerFontsOutput{}
			out.Body.Fonts = s.pdf.ServerFonts()
			if out.Body.Fonts == nil {
				out.Body.Fonts = []pdfengine.ServerFont{}
			}
			return out, nil
		})
	register(s, huma.Operation{OperationID: "pdf-server-font", Method: http.MethodGet, Path: "/pdf-fonts/{sha256}", Tags: tags,
		Summary:   "One of those fonts, by its file's SHA-256",
		Responses: map[string]*huma.Response{"200": {Description: "The font file", Content: map[string]*huma.MediaType{"font/ttf": {}, "font/otf": {}}}}}, Browser,
		func(ctx context.Context, in *pdfServerFontInput) (*huma.StreamResponse, error) {
			f, meta, err := s.pdf.OpenServerFont(in.SHA256)
			if err != nil {
				return nil, err
			}
			ctype := "font/ttf"
			if strings.HasSuffix(strings.ToLower(f.Name()), ".otf") {
				ctype = "font/otf"
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				defer f.Close()
				hctx.SetHeader("Content-Type", ctype)
				hctx.SetHeader("Content-Length", strconv.FormatInt(meta.Size, 10))
				hctx.SetHeader("X-Content-Type-Options", "nosniff")
				// Addressed by its hash: a changed file is a new address.
				hctx.SetHeader("Cache-Control", "private, max-age=31536000, immutable")
				hctx.SetStatus(http.StatusOK)
				_, _ = io.Copy(hctx.BodyWriter(), f)
			}}, nil
		})
}

type pdfServerFontsOutput struct {
	Body struct {
		Fonts []pdfengine.ServerFont `json:"fonts"`
	}
}

type pdfServerFontInput struct {
	SHA256 string `path:"sha256" pattern:"^[0-9a-f]{64}$" doc:"The font file's SHA-256, from the list"`
}

// pdfNode answers with a file a tool made, as Files shows it.
func (s *Server) pdfNode(ctx context.Context, n files.Node, err error) (*pdfNodeOutput, error) {
	if err != nil {
		return nil, err
	}
	it, err := s.item(ctx, fuser(principal(ctx)), n)
	return &pdfNodeOutput{Body: it}, err
}

// pdfMade answers with the files a tool made, as Files shows them.
func (s *Server) pdfMade(ctx context.Context, m pdfops.PDFMade, err error) (*pdfMadeOutput, error) {
	if err != nil {
		return nil, err
	}
	out := &pdfMadeOutput{}
	out.Body.Files, err = s.items(ctx, fuser(principal(ctx)), m.Files)
	return out, err
}
