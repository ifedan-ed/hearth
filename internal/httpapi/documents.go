package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/readaudit"
	"hearth/internal/typst"
	"hearth/internal/typstbib"
	"hearth/internal/typstlive"
)

// Documents to PDF (internal/docpdf over Typst): a .typ or Markdown file
// downloaded as a PDF, or saved beside it. The file is named by id and
// read as the signed-in person, with the files it uses; Browser access
// (the web app, never an app password).

type documentIDPath struct {
	FileID int64 `path:"id" doc:"The .typ or Markdown file's id"`
}

type documentSavedOutput struct {
	Body struct {
		File     FileItem           `json:"file"`
		Pages    int                `json:"pages"`
		TookMS   int64              `json:"tookMs" doc:"The compiler's time"`
		Warnings []typst.Diagnostic `json:"warnings"`
	}
}

type typstFontsOutput struct {
	Body struct {
		Files  []string `json:"files" doc:"The bundled fonts' file names, in the order the server's typst finds them; empty when export is off"`
		Shared []string `json:"shared" doc:"The fonts for everyone an admin added, in name order (after the bundled ones)"`
	}
}

type sharedFontPath struct {
	Name string `path:"name" doc:"The font file's name"`
}

type sharedFontIn struct {
	Name    string `path:"name" doc:"The font file's name (.ttf, .otf, .ttc, .otc)"`
	RawBody []byte `contentType:"application/octet-stream"`
}

type documentExportIn struct {
	FileID int64  `path:"id" doc:"The .typ file's id"`
	Format string `path:"format" enum:"png,svg,html" doc:"Pictures of the pages (a .zip for several) or typst's HTML (experimental)"`
}

// registerDocuments registers the document export operations.
func (s *Server) registerDocuments() {
	tags := []string{"Documents"}
	register(s, huma.Operation{OperationID: "document-export", Method: http.MethodGet, Path: "/documents/{id}/export/{format}", Tags: tags,
		Summary:   "A .typ file as PNG or SVG pictures of its pages, or as HTML (download)",
		Responses: map[string]*huma.Response{"200": {Description: "The file", Content: map[string]*huma.MediaType{"application/octet-stream": {}}}}}, Browser,
		func(ctx context.Context, in *documentExportIn) (*huma.StreamResponse, error) {
			if err := s.freshBibliographies(ctx, in.FileID); err != nil {
				return nil, err
			}
			x, err := s.documents.Export(ctx, fuser(principal(ctx)), in.FileID, in.Format)
			if err != nil {
				return nil, err
			}
			s.reads.File(ctx, principal(ctx).User.ID, in.FileID, x.Of, readaudit.Downloaded)
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				hctx.SetHeader("Content-Type", x.Mime)
				hctx.SetHeader("Content-Disposition", contentDisposition("attachment", x.Name))
				hctx.SetHeader("Cache-Control", "private, no-store")
				// The HTML is the document's own markup: never run as a
				// page of Hearth's (downloaded, sandboxed if opened).
				hctx.SetHeader("Content-Security-Policy", "sandbox")
				hctx.SetHeader("X-Content-Type-Options", "nosniff")
				hctx.SetStatus(http.StatusOK)
				_, _ = hctx.BodyWriter().Write(x.Data)
			}}, nil
		})
	// The preview's font book is built in the server's order, so typst
	// breaks ties between faces the same way in both (typst.loadFonts).
	// Public: a visitor of a shared document compiles it too.
	register(s, huma.Operation{OperationID: "typst-fonts", Method: http.MethodGet, Path: "/typst/fonts", Tags: tags,
		Summary: "The order of the bundled Typst fonts"}, Public,
		func(ctx context.Context, _ *struct{}) (*typstFontsOutput, error) {
			out := &typstFontsOutput{}
			out.Body.Files = s.documents.FontOrder()
			if out.Body.Files == nil {
				out.Body.Files = []string{}
			}
			out.Body.Shared = s.documents.Engine().SharedFonts()
			if out.Body.Shared == nil {
				out.Body.Shared = []string{}
			}
			return out, nil
		})
	// Fonts for everyone (internal/typst shared.go): public, as the
	// bundled fonts, since a visitor's preview uses them too.
	register(s, huma.Operation{OperationID: "typst-shared-font", Method: http.MethodGet, Path: "/typst/shared-fonts/{name}", Tags: tags,
		Summary:   "A font for everyone",
		Responses: map[string]*huma.Response{"200": {Description: "The font", Content: map[string]*huma.MediaType{"font/sfnt": {}}}}}, Public,
		func(ctx context.Context, in *sharedFontPath) (*huma.StreamResponse, error) {
			data, err := s.documents.Engine().SharedFont(in.Name)
			if err != nil {
				return nil, err
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				hctx.SetHeader("Content-Type", "font/sfnt")
				hctx.SetHeader("Cache-Control", "no-cache")
				hctx.SetStatus(http.StatusOK)
				_, _ = hctx.BodyWriter().Write(data)
			}}, nil
		})
	register(s, huma.Operation{OperationID: "admin-typst-font-add", Method: http.MethodPut, Path: "/admin/typst/fonts/{name}", Tags: tags,
		Summary: "Add (or replace) a font for everyone", DefaultStatus: http.StatusNoContent, MaxBodyBytes: typst.MaxSharedFont}, Admin,
		func(ctx context.Context, in *sharedFontIn) (*struct{}, error) {
			return nil, s.documents.Engine().AddSharedFont(in.Name, in.RawBody)
		})
	register(s, huma.Operation{OperationID: "admin-typst-font-remove", Method: http.MethodDelete, Path: "/admin/typst/fonts/{name}", Tags: tags,
		Summary: "Remove a font for everyone", DefaultStatus: http.StatusNoContent}, Admin,
		func(ctx context.Context, in *sharedFontPath) (*struct{}, error) {
			return nil, s.documents.Engine().RemoveSharedFont(in.Name)
		})
	dl := huma.Operation{OperationID: "document-pdf", Method: http.MethodGet, Path: "/documents/{id}/pdf", Tags: tags,
		Summary:   "A .typ or Markdown file as a PDF (download)",
		Responses: map[string]*huma.Response{"200": {Description: "The PDF", Content: map[string]*huma.MediaType{"application/pdf": {}}}}}
	register(s, dl, Browser,
		func(ctx context.Context, in *documentIDPath) (*huma.StreamResponse, error) {
			if err := s.freshBibliographies(ctx, in.FileID); err != nil {
				return nil, err
			}
			p, n, err := s.documents.Make(ctx, fuser(principal(ctx)), in.FileID)
			if err != nil {
				return nil, err
			}
			s.reads.File(ctx, principal(ctx).User.ID, n.ID, n.Name, readaudit.Downloaded)
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				hctx.SetHeader("Content-Type", "application/pdf")
				hctx.SetHeader("Content-Disposition", contentDisposition("attachment", p.Name))
				hctx.SetHeader("Cache-Control", "private, no-store")
				hctx.SetStatus(http.StatusOK)
				_, _ = hctx.BodyWriter().Write(p.Data)
			}}, nil
		})
	register(s, huma.Operation{OperationID: "document-pdf-save", Method: http.MethodPost, Path: "/documents/{id}/pdf", Tags: tags,
		Summary: "Save a .typ or Markdown file as a PDF beside it (a new version when that PDF is there)"}, Browser,
		func(ctx context.Context, in *documentIDPath) (*documentSavedOutput, error) {
			u := fuser(principal(ctx))
			if err := s.freshBibliographies(ctx, in.FileID); err != nil {
				return nil, err
			}
			p, n, err := s.documents.Save(ctx, u, in.FileID)
			if err != nil {
				return nil, err
			}
			out := &documentSavedOutput{}
			out.Body.Pages, out.Body.TookMS, out.Body.Warnings = p.Pages, p.TookMS, p.Warnings
			if out.Body.Warnings == nil {
				out.Body.Warnings = []typst.Diagnostic{}
			}
			out.Body.File, err = s.item(ctx, u, n)
			return out, err
		})
}

// freshBibliographies readies a Typst document for export: what people
// are typing in it is written first (internal/typstlive), and its kept
// bibliographies are brought up to date (internal/typstbib), so the
// export is of the document as it is now. A Markdown file has neither.
func (s *Server) freshBibliographies(ctx context.Context, id int64) error {
	p := principal(ctx)
	if err := s.typstlive.Flush(ctx, fuser(p), id); err != nil && !errors.Is(err, typstlive.ErrKind) {
		return err
	}
	_, err := s.typstbib.Refresh(ctx, fuser(p), refActor(p), id)
	if errors.Is(err, typstbib.ErrDoc) {
		return nil
	}
	return err
}
