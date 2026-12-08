package httpapi

// Prepare form's reads (docs/plans/prepare-form.md): fields proposed for
// a flat form, and names for fields placed by hand. Fields are added,
// changed and removed through the ordinary edit (add_field, field_props,
// delete_field), so Undo and the signed-file question cover them.

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/pdfdetect"
	"hearth/internal/pdfops"
)

type pdfFindOutput struct {
	Body struct {
		Fields []pdfops.PDFFieldProposal `json:"fields"`
	}
}

type pdfLabelsInput struct {
	FileID int64 `path:"id" doc:"The PDF's file id"`
	Body   pdfops.PDFLabelQuery
}

type pdfLabelsOutput struct {
	Body struct {
		Names []string `json:"names"`
	}
}

func (s *Server) registerPDFForm() {
	tags := []string{"PDF"}
	op := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: path, Summary: summary, Tags: tags}
	}
	register(s, op("pdf-form-find", http.MethodPost, "/pdf/{id}/form/find", "Fields proposed for a flat form (nothing is written)"), Browser,
		func(ctx context.Context, in *pdfIDPath) (*pdfFindOutput, error) {
			u := fuser(principal(ctx))
			found, err := s.pdftools.FindFields(ctx, u, in.FileID)
			if err != nil {
				return nil, err
			}
			// The document's places to sign, initial or date (the
			// analysis's suggestions, which Request signatures reads too)
			// where the detection found nothing: a signature line is a
			// field of its own kind. Nothing is proposed over a field the
			// document already has.
			if s.pdfneeds != nil {
				if n, err := s.pdfneeds.Get(ctx, u, in.FileID); err == nil {
					found = append(found, signPlaces(n.Suggestions, found)...)
					found = clearOf(found, n.Fields, n.Signatures)
				}
			}
			out := &pdfFindOutput{}
			out.Body.Fields = found
			return out, nil
		})
	register(s, op("pdf-form-labels", http.MethodPost, "/pdf/{id}/form/labels", "Names for fields from the words printed beside them"), Browser,
		func(ctx context.Context, in *pdfLabelsInput) (*pdfLabelsOutput, error) {
			names, err := s.pdftools.FieldLabels(ctx, fuser(principal(ctx)), in.FileID, in.Body)
			out := &pdfLabelsOutput{}
			out.Body.Names = names
			return out, err
		})
}

// signPlaces are the analysis's places to sign, initial or date that no
// proposal already covers (overlapping by half of the smaller box).
func signPlaces(sugg []pdfdetect.DetectedSuggestion, found []pdfops.PDFFieldProposal) []pdfops.PDFFieldProposal {
	var out []pdfops.PDFFieldProposal
	for _, g := range sugg {
		if g.Kind != pdfdetect.KindSignature && g.Kind != pdfdetect.KindInitials && g.Kind != pdfdetect.KindDate {
			continue
		}
		r := [4]float64(g.Box)
		covered := false
		for _, f := range found {
			if f.Page == g.Page && overlapShare(f.Rect, r) > 0.5 {
				covered = true
				break
			}
		}
		if covered {
			continue
		}
		name := pdfops.FieldName(g.Label)
		out = append(out, pdfops.PDFFieldProposal{Kind: g.Kind, Page: g.Page, Rect: r, Name: name})
	}
	return out
}

// clearOf leaves out the proposals that overlap a field or signature
// field the document has (by a fifth of the smaller box: a proposal
// touching a field's edge stays).
func clearOf(found []pdfops.PDFFieldProposal, fields []pdfdetect.DetectedField, sigs []pdfdetect.DetectedSignature) []pdfops.PDFFieldProposal {
	type box struct {
		page int
		r    [4]float64
	}
	var have []box
	for _, f := range fields {
		have = append(have, box{f.Page, [4]float64(f.Box)})
	}
	for _, sg := range sigs {
		have = append(have, box{sg.Page, [4]float64(sg.Box)})
	}
	out := found[:0]
	for _, f := range found {
		clear := true
		for _, h := range have {
			if h.page == f.Page && overlapShare(f.Rect, h.r) > 0.2 {
				clear = false
				break
			}
		}
		if clear {
			out = append(out, f)
		}
	}
	return out
}

// overlapShare is the share of the smaller of two boxes that they have in
// common (0 to 1).
func overlapShare(a, b [4]float64) float64 {
	w := min(a[2], b[2]) - max(a[0], b[0])
	h := min(a[3], b[3]) - max(a[1], b[1])
	if w <= 0 || h <= 0 {
		return 0
	}
	small := min((a[2]-a[0])*(a[3]-a[1]), (b[2]-b[0])*(b[3]-b[1]))
	if small <= 0 {
		return 0
	}
	return w * h / small
}
