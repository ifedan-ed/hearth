package pdfops

// Forms (AcroForm) for callers that fill them without the browser: the
// fields with the words printed beside them, and filling them with the
// engine's own form_fill as one new version. The Copilot's
// fill_pdf_form is the caller; the PDF workspace fills forms in the
// browser (pdf.js) and saves with Save.

import (
	"context"
	"encoding/json"
	"math"
	"regexp"
	"strings"

	"hearth/internal/fault"
	"hearth/internal/fieldrules"
	"hearth/internal/files"
	"hearth/internal/pdfdetect"
	"hearth/internal/pdfengine"
)

// PDFFormField is one form field as a filler needs it.
type PDFFormField struct {
	// Name is the field's full name, what FillForm's values are keyed by.
	Name string `json:"name"`
	// Type: text, checkbox, radio, combo, list, signature, button.
	Type string `json:"type"`
	// Label is the text printed nearest the field on its page (to its
	// left on the same row, else just above it), or the field's tooltip:
	// what a person filling the form reads as its question. Forms often
	// name fields only by a code ("f1_01"), so without it a filler could
	// not know which is which.
	Label string `json:"label,omitempty"`
	// Value is its value now (JSON as the engine gives it: a string, true
	// or false, a list, or null).
	Value   json.RawMessage `json:"value"`
	Options []string        `json:"options,omitempty"`
	// Editable: a combo box that also takes text of one's own.
	Editable bool `json:"editable,omitempty"`
	Page     int  `json:"page"`
	ReadOnly bool `json:"readOnly"`
	Required bool `json:"required"`
	MaxLen   int  `json:"maxLength,omitempty"`
	// Rules are what a text field takes (rules.go), read back from the
	// file: a filler checks values against them before filling.
	Rules *PDFFieldRules `json:"rules,omitempty"`
}

// PDFForm is a PDF's fields and the version they were read from.
type PDFForm struct {
	Doc    PDFDoc         `json:"doc"`
	Fields []PDFFormField `json:"fields"`
}

// maxFormPages bounds the pages read for labels (a form's fields are on
// its first pages; a long document's beyond these get no label).
const maxFormPages = 40

// FormFields reads the PDF's form fields as u sees it, each with the
// text printed beside it. Nothing is written.
func (s *Service) FormFields(ctx context.Context, u files.User, id int64) (PDFForm, error) {
	n, err := s.node(ctx, u, id, false)
	if err != nil {
		return PDFForm{}, err
	}
	j, err := s.job()
	if err != nil {
		return PDFForm{}, err
	}
	defer j.Close()
	if err := s.stage(ctx, u, j, n, "in.pdf"); err != nil {
		return PDFForm{}, err
	}
	rep, err := run(ctx, j, step("doc_open", map[string]any{"path": "in.pdf"}), step("form_fields", map[string]any{"doc": 1}))
	if err != nil {
		return PDFForm{}, err
	}
	var ff struct {
		Fields []struct {
			fieldrules.Listed
			Name     string            `json:"name"`
			Tooltip  string            `json:"tooltip"`
			Value    json.RawMessage   `json:"value"`
			Options  []json.RawMessage `json:"options"`
			Editable bool              `json:"editable"`
			Page     *int              `json:"page"`
			Rect     *[4]float64       `json:"rect"`
			ReadOnly bool              `json:"read_only"`
		} `json:"fields"`
	}
	if err := rep.First(1, &ff); err != nil {
		return PDFForm{}, err
	}
	form := PDFForm{Doc: s.doc(ctx, u, n), Fields: []PDFFormField{}}
	rects := map[int][]pdfdetect.Rect{}
	idx := map[int][]int{}
	for _, f := range ff.Fields {
		pf := PDFFormField{Name: f.Name, Type: f.Type, Label: strings.TrimSpace(f.Tooltip), Value: f.Value, ReadOnly: f.ReadOnly,
			Required: f.Required, MaxLen: f.MaxLen, Options: optionNames(f.Options), Editable: f.Editable, Rules: fieldrules.Of(f.Listed)}
		if len(pf.Value) == 0 {
			pf.Value = json.RawMessage("null")
		}
		if f.Page != nil {
			pf.Page = *f.Page
			if f.Rect != nil && pf.Label == "" && pf.Page <= maxFormPages {
				rects[pf.Page] = append(rects[pf.Page], pdfdetect.Rect(*f.Rect))
				idx[pf.Page] = append(idx[pf.Page], len(form.Fields))
			}
		}
		form.Fields = append(form.Fields, pf)
	}
	if len(rects) == 0 {
		return form, nil
	}
	// The pages' text, in one more run, for the labels.
	steps := []pdfengine.Step{step("doc_open", map[string]any{"path": "in.pdf"})}
	var pages []int
	for p := range rects {
		pages = append(pages, p)
		steps = append(steps, step("text_lines", map[string]any{"doc": 1, "page": p}))
	}
	rep, err = run(ctx, j, steps...)
	if err != nil {
		// A document whose permissions forbid copying its text: the
		// fields without labels.
		return form, nil
	}
	for k, p := range pages {
		var lines struct {
			Lines []pdfdetect.Line `json:"lines"`
		}
		if rep.First(1+k, &lines) != nil {
			continue
		}
		for i, r := range rects[p] {
			form.Fields[idx[p][i]].Label = labelFor(r, lines.Lines)
		}
	}
	return form, nil
}

// optionNames are a field's options as names to fill with: a radio
// group's and a check box's are names; a combo or list box's are
// {value, label}, filled by the value.
func optionNames(raw []json.RawMessage) []string {
	var out []string
	for _, r := range raw {
		var s string
		if json.Unmarshal(r, &s) == nil {
			out = append(out, s)
			continue
		}
		var o struct {
			Value string `json:"value"`
		}
		if json.Unmarshal(r, &o) == nil {
			out = append(out, o.Value)
		}
	}
	return out
}

// labelFor is the text nearest a field: the words before the blank it
// sits on when its line runs on into it ("City: ________"), else a line
// on the field's row ending left of it (the closest), else a line just
// above it that overlaps it across (the lowest), cut to 100 characters.
// Distances in points.
func labelFor(f pdfdetect.Rect, lines []pdfdetect.Line) string {
	best, bestGap := "", math.Inf(1)
	for _, l := range lines {
		r := l.Rect
		midY := (r[1] + r[3]) / 2
		if midY < f[1]-2 || midY > f[3]+2 || r[0] > f[0]+2 {
			continue
		}
		if r[2] <= f[0]+2 {
			if gap := f[0] - r[2]; gap < 250 && gap < bestGap {
				best, bestGap = l.Text, gap
			}
			continue
		}
		// The line runs into the field: its words before the blank there.
		if w := wordsBeforeBlank(l, f[0]); w != "" {
			best, bestGap = w, 0
		}
	}
	if best == "" {
		for _, l := range lines {
			r := l.Rect
			if r[3] <= f[1]+2 && r[0] < f[2] && r[2] > f[0] {
				if gap := f[1] - r[3]; gap < 30 && gap < bestGap {
					best, bestGap = l.Text, gap
				}
			}
		}
	}
	best = strings.Join(strings.Fields(best), " ")
	if r := []rune(best); len(r) > 100 {
		best = string(r[:100]) + "..."
	}
	return best
}

// blankRun matches what a printed form leaves to write on: three or more
// underscores or dots.
var blankRun = regexp.MustCompile(`[_.]{3,}`)

// wordsBeforeBlank is the text of line l between the blank that x (a
// field's left edge) falls in or just after and the blank before it:
// "Name: ____ City: ____" gives "City:" for a field over the second
// blank. A line's characters are taken as evenly spaced across it (the
// engine gives the line's box, not each letter's), which places a blank
// well enough to tell the runs of one line apart. "" when x is on no
// blank of the line.
func wordsBeforeBlank(l pdfdetect.Line, x float64) string {
	text := []rune(l.Text)
	if len(text) == 0 || l.Rect[2] <= l.Rect[0] {
		return ""
	}
	per := (l.Rect[2] - l.Rect[0]) / float64(len(text))
	runs := blankRun.FindAllStringIndex(string(text), -1)
	// Byte offsets to rune offsets.
	toRune := func(b int) int { return len([]rune(string(text)[:b])) }
	prevEnd := 0
	for _, run := range runs {
		start, end := toRune(run[0]), toRune(run[1])
		x0, x1 := l.Rect[0]+per*float64(start), l.Rect[0]+per*float64(end)
		if x >= x0-per*2 && x <= x1 {
			return strings.TrimSpace(string(text[prevEnd:start]))
		}
		prevEnd = end
	}
	return ""
}

// maxFill bounds one FillForm (fields set at once).
const maxFill = 1000

// FillForm sets form fields (AcroForm) as one new version: values maps a
// field's name (as Fields lists it) to its value as the engine's
// form_fill takes it (text for a text field, a choice or a radio
// option; true or false for a check box; a list for a list box). It is
// the engine's own filling, the step signing uses before signatures,
// saved as an incremental update: the pages' content and every other
// object stay byte for byte, the fields' appearances are drawn again so
// every viewer shows the values. etag is the version the values were
// chosen against (a file changed meanwhile is refused); a dynamic XFA
// form is refused, and so is a fill a signature does not permit (a
// certification that allows no changes, a field an earlier signature
// locked: brokenRefusal); filling a signed form is otherwise what its
// signatures allow, and they stay valid; a value naming no option of its
// field is refused with the options. The Copilot's fill_pdf_form uses it; the PDF
// workspace fills forms in the browser and saves with Save.
func (s *Service) FillForm(ctx context.Context, u files.User, id int64, etag string, values map[string]any) (PDFDoc, error) {
	if len(values) == 0 || len(values) > maxFill {
		return PDFDoc{}, ErrNoChange
	}
	n, err := s.editable(ctx, u, id, etag)
	if err != nil {
		return PDFDoc{}, err
	}
	j, err := s.job()
	if err != nil {
		return PDFDoc{}, err
	}
	defer j.Close()
	if err := s.stage(ctx, u, j, n, "in.pdf"); err != nil {
		return PDFDoc{}, err
	}
	// The fields' rules first, so a value they refuse is refused with
	// their own message (the engine would refuse it too, running the
	// file's scripts, but in its own words).
	rep, err := run(ctx, j, step("doc_open", map[string]any{"path": "in.pdf"}), step("form_fields", map[string]any{"doc": 1}))
	if err != nil {
		return PDFDoc{}, err
	}
	var listed struct {
		Fields []struct {
			fieldrules.Listed
			Name string `json:"name"`
		} `json:"fields"`
	}
	if err := rep.First(1, &listed); err != nil {
		return PDFDoc{}, err
	}
	for _, f := range listed.Fields {
		v, ok := values[f.Name].(string)
		if r := fieldrules.Of(f.Listed); ok && r != nil {
			if msg := r.Check(v); msg != "" {
				return PDFDoc{}, fault.Invalid("breaks_rule", f.Name+": "+msg)
			}
		}
	}
	if err := fillJob(ctx, j, values); err != nil {
		return PDFDoc{}, err
	}
	undo, err := undoOf(j, "in.pdf", "out.pdf")
	if err != nil {
		return PDFDoc{}, err
	}
	out, err := s.writeBack(ctx, u, j, "out.pdf", n)
	if err != nil {
		return PDFDoc{}, err
	}
	d := s.doc(ctx, u, out)
	d.Undo = undo
	return d, nil
}

// fillJob fills the job's in.pdf into out.pdf (FillForm's work, and the
// fidelity harness's form_fill_engine): opened, its signatures and kind
// read, filled and saved as an incremental update, then refused when it
// is a dynamic XFA form or the fill breaks a signature, before anything
// is written back.
func fillJob(ctx context.Context, j *pdfengine.Job, values map[string]any) error {
	steps := []pdfengine.Step{step("doc_open", map[string]any{"path": "in.pdf"}), step("sign_list", map[string]any{"doc": 1}), infoStep(),
		step("form_fill", map[string]any{"doc": 1, "values": values}), saveStep("out.pdf")}
	steps = append(steps, afterListing(steps, "out.pdf")...)
	rep, err := run(ctx, j, steps...)
	if err != nil {
		return err
	}
	if err := xfaRefusal(rep, 2); err != nil {
		return err
	}
	return brokenRefusal(rep, 1, len(steps)-1)
}
