package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/pdfneeds"
	"hearth/internal/signing"
)

// What PDFs ask of their readers (internal/pdfneeds): one PDF's fields,
// signatures and suggested places (the workspace's bar and Fill & Sign),
// the badge counts of a folder's PDFs in one request, and "PDFNeedsItem my
// signature" (signing requests waiting for the person, and their own
// files with a place to sign). Browser access, as the rest of the PDF
// workspace.

type pdfNeedsOutput struct{ Body pdfneeds.PDFNeeds }

type pdfNeedsBatchInput struct {
	Body struct {
		IDs []int64 `json:"ids" minItems:"1" maxItems:"1000" doc:"File ids from a listing"`
	}
}

type pdfNeedsBatchOutput struct {
	Body struct {
		Items []pdfneeds.PDFNeedsItem `json:"items"`
	}
}

type pdfToSignOutput struct {
	Body struct {
		// Requests are signing requests sent to the person that wait for
		// them.
		Requests []signing.SigningInboxItem `json:"requests"`
		// Files are their own files with a place to sign.
		Files []FileItem `json:"files"`
	}
}

func (s *Server) registerPDFNeeds() {
	tags := []string{"PDF"}
	op := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: path, Summary: summary, Tags: tags}
	}
	n := s.pdfneeds
	register(s, op("pdf-needs", http.MethodGet, "/pdf/{id}/needs", "What the PDF asks for: fields to fill, places to sign (suggestions only; nothing is written)"), Browser,
		func(ctx context.Context, in *pdfIDPath) (*pdfNeedsOutput, error) {
			v, err := n.Get(ctx, fuser(principal(ctx)), in.FileID)
			return &pdfNeedsOutput{Body: v}, err
		})
	register(s, op("pdf-needs-batch", http.MethodPost, "/pdf/needs", "Which of these files need filling or signing (from earlier analyses only)"), Browser,
		func(ctx context.Context, in *pdfNeedsBatchInput) (*pdfNeedsBatchOutput, error) {
			out := &pdfNeedsBatchOutput{}
			var err error
			out.Body.Items, err = n.Batch(ctx, fuser(principal(ctx)), in.Body.IDs)
			return out, err
		})
	register(s, op("pdf-to-sign", http.MethodGet, "/pdf/to-sign", "PDFNeedsItem my signature: requests waiting for me and my own files with a place to sign"), Browser,
		func(ctx context.Context, _ *struct{}) (*pdfToSignOutput, error) {
			out := &pdfToSignOutput{}
			u := principal(ctx)
			out.Body.Requests = []signing.SigningInboxItem{}
			if s.signing != nil {
				all, err := s.signing.Inbox(ctx, suser(u))
				if err != nil {
					return nil, err
				}
				for _, it := range all {
					if it.Mine == "pending" {
						out.Body.Requests = append(out.Body.Requests, it)
					}
				}
			}
			nodes, err := n.ToSign(ctx, fuser(u))
			if err != nil {
				return nil, err
			}
			out.Body.Files, err = s.items(ctx, fuser(u), nodes)
			return out, err
		})
}
