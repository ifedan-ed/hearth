package pdfops

// Prepare form (docs/plans/prepare-form.md): what the PDF workspace's
// Prepare form mode reads besides the fields themselves. FindFields
// proposes fields for a flat form (the engine's automatic field
// detection, as Acrobat's Prepare a form runs it); FieldLabels names
// fields placed by hand from the words printed beside them. Neither
// writes anything: the fields are added by the Edit ops add_field,
// field_props and delete_field.

import (
	"context"
	"strings"
	"unicode"

	"hearth/internal/files"
	"hearth/internal/pdfdetect"
)

// PDFFieldProposal is a field the detection found: where a printed form
// asks to be filled (a line, an underscore run, an empty box, a row of
// comb boxes, a small square).
type PDFFieldProposal struct {
	// Kind: text, checkbox, signature, initials or date (the last three
	// from the document's places to sign, added by the caller).
	Kind string `json:"kind"`
	Page int    `json:"page"`
	// Rect is in points from the top-left of the page as displayed, as
	// add_field takes it.
	Rect [4]float64 `json:"rect"`
	// Name is from the label printed beside it.
	Name string `json:"name"`
	// Comb is the number of boxes of a comb row (a text field of that
	// many characters, one a box), 0 otherwise.
	Comb int `json:"comb,omitempty"`
}

// maxProposals bounds one answer (a long printed form has a few hundred).
const maxProposals = 2000

// FindFields proposes form fields for the PDF with id as u sees it, on
// the pages up to maxFormPages. Nothing is written.
func (s *Service) FindFields(ctx context.Context, u files.User, id int64) ([]PDFFieldProposal, error) {
	n, err := s.node(ctx, u, id, false)
	if err != nil {
		return nil, err
	}
	j, err := s.job()
	if err != nil {
		return nil, err
	}
	defer j.Close()
	if err := s.stage(ctx, u, j, n, "in.pdf"); err != nil {
		return nil, err
	}
	rep, err := run(ctx, j, step("doc_open", map[string]any{"path": "in.pdf"}), infoStep())
	if err != nil {
		return nil, err
	}
	if err := xfaRefusal(rep, 1); err != nil {
		return nil, err
	}
	var info struct {
		Pages []struct{} `json:"pages"`
	}
	if err := rep.First(1, &info); err != nil {
		return nil, err
	}
	pages := make([]int, 0, min(len(info.Pages), maxFormPages))
	for p := 1; p <= len(info.Pages) && p <= maxFormPages; p++ {
		pages = append(pages, p)
	}
	if len(pages) == 0 {
		return []PDFFieldProposal{}, nil
	}
	rep, err = run(ctx, j, step("doc_open", map[string]any{"path": "in.pdf"}),
		step("form_detect_fields", map[string]any{"doc": 1, "pages": pages, "add": false}))
	if err != nil {
		return nil, err
	}
	var found struct {
		Fields []struct {
			Page int         `json:"page"`
			Kind string      `json:"kind"`
			Name string      `json:"name"`
			Box  *[4]float64 `json:"box"`
			Comb int         `json:"comb"`
		} `json:"fields"`
	}
	if err := rep.First(1, &found); err != nil {
		return nil, err
	}
	out := make([]PDFFieldProposal, 0, len(found.Fields))
	for _, f := range found.Fields {
		if f.Box == nil || len(out) == maxProposals {
			continue
		}
		out = append(out, PDFFieldProposal{Kind: f.Kind, Page: f.Page, Rect: *f.Box, Name: f.Name, Comb: f.Comb})
	}
	return out, nil
}

// PDFLabelQuery asks for the labels of boxes on one page.
type PDFLabelQuery struct {
	Page  int          `json:"page" minimum:"1"`
	Rects [][4]float64 `json:"rects" maxItems:"200"`
}

// FieldLabels answers, for each box on a page of the PDF with id, the
// label printed nearest it (labelFor: on its row to its left, else just
// above it) made into a field name, "" where there is none.
func (s *Service) FieldLabels(ctx context.Context, u files.User, id int64, q PDFLabelQuery) ([]string, error) {
	out := make([]string, len(q.Rects))
	if len(q.Rects) == 0 {
		return out, nil
	}
	n, err := s.node(ctx, u, id, false)
	if err != nil {
		return nil, err
	}
	j, err := s.job()
	if err != nil {
		return nil, err
	}
	defer j.Close()
	if err := s.stage(ctx, u, j, n, "in.pdf"); err != nil {
		return nil, err
	}
	rep, err := run(ctx, j, step("doc_open", map[string]any{"path": "in.pdf"}), step("text_lines", map[string]any{"doc": 1, "page": q.Page}))
	if err != nil {
		// A page out of range, or text that may not be copied: no names.
		return out, nil
	}
	var lines struct {
		Lines []pdfdetect.Line `json:"lines"`
	}
	if rep.First(1, &lines) != nil {
		return out, nil
	}
	for i, r := range q.Rects {
		out[i] = FieldName(labelFor(pdfdetect.Rect(r), lines.Lines))
	}
	return out, nil
}

// FieldName makes a printed label into a field's name: the words without
// the colon, underscores, dots and brackets forms put after a label, at
// most 40 characters cut at a word ("Date of birth (dd/mm/yyyy):" is
// "Date of birth"). A period would make a dotted (parent.child) name, so
// none is kept.
func FieldName(label string) string {
	if i := strings.IndexAny(label, "(["); i > 0 {
		label = label[:i]
	}
	label = strings.Map(func(r rune) rune {
		switch {
		case r == '.' || r == '_' || r == ':' || r == '*':
			return ' '
		case unicode.IsControl(r):
			return -1
		}
		return r
	}, label)
	words := strings.Fields(label)
	name := ""
	for _, w := range words {
		if len([]rune(name))+1+len([]rune(w)) > 40 {
			break
		}
		if name != "" {
			name += " "
		}
		name += w
	}
	return name
}
