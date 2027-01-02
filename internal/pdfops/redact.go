package pdfops

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/pdfengine"
)

// Redaction is what to remove: boxes drawn on pages, every match of some
// words or phrases, and every match of the engine's patterns (phone,
// email, credit-card, ssn, date, iban).
type PDFRedaction struct {
	// ETag is the version the boxes were drawn on: another one (a page
	// taken out by someone meanwhile) has other things under them, and
	// what was meant to go would stay in a file called redacted.
	ETag     string    `json:"etag,omitempty" maxLength:"200"`
	Marks    []PDFMark `json:"marks,omitempty" maxItems:"5000"`
	Find     []string  `json:"find,omitempty" maxItems:"200"`
	Patterns []string  `json:"patterns,omitempty" maxItems:"6"`
	// Sanitize also removes hidden information that may repeat what was
	// redacted (metadata, bookmarks, attachments, hidden text and layers).
	Sanitize bool `json:"sanitize,omitempty"`
}

// Mark is a box on a page ([x0, y0, x1, y1], points from the top-left of
// the page as displayed).
type PDFMark struct {
	Page int        `json:"page" minimum:"1"`
	Rect [4]float64 `json:"rect"`
}

// Patterns are the patterns redaction finds.
var Patterns = []string{"phone", "email", "credit-card", "ssn", "date", "iban"}

func (r PDFRedaction) check() error {
	if len(r.Marks) == 0 && len(r.Find) == 0 && len(r.Patterns) == 0 {
		return ErrNoChange
	}
	for _, p := range r.Patterns {
		ok := false
		for _, k := range Patterns {
			ok = ok || k == p
		}
		if !ok {
			return fault.Invalid("bad_pattern", "Unknown pattern "+p)
		}
	}
	for _, f := range r.Find {
		if strings.TrimSpace(f) == "" || len(f) > 1000 {
			return fault.Invalid("bad_find", "Words to find are one to a thousand characters")
		}
	}
	return nil
}

// marks are the steps that mark r on document 1.
func (r PDFRedaction) marks() []pdfengine.Step {
	var steps []pdfengine.Step
	for _, m := range r.Marks {
		steps = append(steps, step("redact_mark", map[string]any{"doc": 1, "page": m.Page, "rect": m.Rect[:]}))
	}
	if len(r.Find) > 0 {
		steps = append(steps, step("redact_mark", map[string]any{"doc": 1, "words": r.Find}))
	}
	for _, p := range r.Patterns {
		steps = append(steps, step("redact_mark", map[string]any{"doc": 1, "pattern": p}))
	}
	return steps
}

// openIn opens the PDF worked on.
func openIn() pdfengine.Step { return step("doc_open", map[string]any{"path": "in.pdf"}) }

// matches is how many places what (words, or a pattern) would mark in the
// document open opens, and on which pages. It is a run of its own: the
// engine answers what matches nothing with an error, which would stop the
// other steps of a longer one.
func matches(ctx context.Context, j *pdfengine.Job, open pdfengine.Step, what string, v any) (int, []int, error) {
	rep, err := run(ctx, j, open, step("redact_mark", map[string]any{"doc": 1, what: v}))
	if f, ok := fault.As(err); ok && strings.Contains(f.Message, "nothing matched") {
		return 0, nil, nil
	}
	if err != nil {
		return 0, nil, err
	}
	var res struct {
		Marked int   `json:"marked"`
		Pages  []int `json:"pages_marked"`
	}
	err = rep.First(1, &res)
	return res.Marked, res.Pages, err
}

// present is r without the words and patterns in.pdf does not hold, so
// that one found nowhere does not stop the removal of the rest.
func (r PDFRedaction) present(ctx context.Context, j *pdfengine.Job) (PDFRedaction, error) {
	out := r
	out.Find, out.Patterns = nil, nil
	if len(r.Find) > 0 {
		n, _, err := matches(ctx, j, openIn(), "words", r.Find)
		if err != nil {
			return r, err
		}
		if n > 0 {
			out.Find = r.Find
		}
	}
	for _, p := range r.Patterns {
		n, _, err := matches(ctx, j, openIn(), "pattern", p)
		if err != nil {
			return r, err
		}
		if n > 0 {
			out.Patterns = append(out.Patterns, p)
		}
	}
	if len(out.Marks)+len(out.Find)+len(out.Patterns) == 0 {
		return r, fault.New(422, "nothing_matched", "Nothing matched, so there is nothing to remove")
	}
	return out, nil
}

// Found is where a word or pattern occurs, before anything is removed.
type PDFFound struct {
	What  string `json:"what"`
	Count int    `json:"count"`
	// Matches are the words' boxes (patterns report pages only).
	Matches json.RawMessage `json:"matches,omitempty"`
	Pages   []int           `json:"pages,omitempty"`
}

// Preview finds what words and patterns would mark, to show before
// removing anything.
func (s *Service) Preview(ctx context.Context, u files.User, id int64, r PDFRedaction) ([]PDFFound, error) {
	r.Marks = nil
	if err := r.check(); err != nil {
		return nil, err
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
	return preview(ctx, j, r)
}

// preview is Preview of the job's in.pdf.
func preview(ctx context.Context, j *pdfengine.Job, r PDFRedaction) ([]PDFFound, error) {
	steps := []pdfengine.Step{openIn()}
	for _, f := range r.Find {
		steps = append(steps, step("text_find", map[string]any{"doc": 1, "query": f, "limit": 500}))
	}
	rep, err := run(ctx, j, steps...)
	if err != nil {
		return nil, err
	}
	out := []PDFFound{}
	for i, f := range r.Find {
		var res struct {
			Count   int             `json:"count"`
			Matches json.RawMessage `json:"matches"`
		}
		_ = rep.First(1+i, &res)
		out = append(out, PDFFound{What: f, Count: res.Count, Matches: res.Matches})
	}
	for _, p := range r.Patterns {
		n, pages, err := matches(ctx, j, openIn(), "pattern", p)
		if err != nil {
			return nil, err
		}
		out = append(out, PDFFound{What: p, Count: n, Pages: pages})
	}
	return out, nil
}

// Redacted is what Redact made and how it was checked.
type PDFRedacted struct {
	File    files.Node `json:"file"`
	Applied int        `json:"applied"`
	// Checks are the verification's findings: each says what was looked
	// for in the saved file and what was found (nothing, when it passed).
	Checks   []PDFCheck `json:"checks"`
	Warnings []string   `json:"warnings"`
	// Removed lists the hidden information categories removed.
	Removed []string `json:"removed"`
}

// Check is one verification of the saved file.
type PDFCheck struct {
	What  string `json:"what"`
	Found int    `json:"found"`
}

// Redact removes r for good and saves the result as a new file next to
// the original, "name (redacted).pdf": a new file, because the original's
// version history would still hold what was removed. The saved file is
// read again and checked (the engine's own pass, then a search for every
// word, pattern and box); if anything readable is left, nothing is saved.
func (s *Service) Redact(ctx context.Context, u files.User, id int64, r PDFRedaction) (PDFRedacted, error) {
	if err := r.check(); err != nil {
		return PDFRedacted{}, err
	}
	n, err := s.node(ctx, u, id, false)
	if err != nil {
		return PDFRedacted{}, err
	}
	if r.ETag != "" && r.ETag != n.ETag {
		return PDFRedacted{}, files.ErrPrecondition
	}
	j, err := s.job()
	if err != nil {
		return PDFRedacted{}, err
	}
	defer j.Close()
	if err := s.stage(ctx, u, j, n, "in.pdf"); err != nil {
		return PDFRedacted{}, err
	}
	out, final, err := redactJob(ctx, j, r)
	if err != nil {
		return out, err
	}
	if out.File, err = s.writeNew(ctx, u, j, final, path.Dir(n.Path), base(n.Name)+" (redacted).pdf"); err != nil {
		return PDFRedacted{}, err
	}
	return out, nil
}

// redactJob marks and removes r in in.pdf, removes hidden information
// when asked, reads the result again and answers with the file that
// passed every check (red.pdf or clean.pdf). Anything still readable is
// an error and no file is offered.
func redactJob(ctx context.Context, j *pdfengine.Job, r PDFRedaction) (PDFRedacted, string, error) {
	here, err := r.present(ctx, j)
	if err != nil {
		return PDFRedacted{}, "", err
	}
	// The original's own audit first: a file may already draw something
	// over text (a figure over its caption), which is no fault of this
	// redaction and must not stop it.
	steps := append([]pdfengine.Step{openIn(), step("doc_audit_redactions", map[string]any{"doc": 1}), infoStep()}, here.marks()...)
	steps = append(steps, step("redact_apply", map[string]any{"doc": 1}), step("doc_save", map[string]any{"doc": 1, "path": "red.pdf"}), step("doc_hidden_info", map[string]any{"doc": 1}))
	rep, err := run(ctx, j, steps...)
	if err != nil {
		return PDFRedacted{}, "", err
	}
	if err := xfaRefusal(rep, 2); err != nil {
		return PDFRedacted{}, "", err
	}
	var already audit
	_ = rep.First(1, &already)
	var applied struct {
		Applied  int      `json:"applied"`
		Warnings []string `json:"warnings"`
		// Holding counts the places that still hold what was removed.
		Holding struct {
			Comments int `json:"comments"`
		} `json:"still_holding"`
	}
	_ = rep.First(len(steps)-3, &applied)
	out := PDFRedacted{Applied: applied.Applied, Warnings: applied.Warnings, Removed: []string{}, Checks: []PDFCheck{}}
	if out.Warnings == nil {
		out.Warnings = []string{}
	}
	// Words and patterns are looked for in what the pages show; a layer
	// switched off is not searched, and may say them too.
	var hidden struct {
		Categories []PDFHidden `json:"categories"`
	}
	_ = rep.First(len(steps)-1, &hidden)
	if len(r.Find)+len(r.Patterns) > 0 && slices.ContainsFunc(hidden.Categories, func(h PDFHidden) bool { return h.Category == "hidden-layers" && h.Count > 0 }) {
		out.Warnings = append(out.Warnings, "This PDF has hidden layers, which were not searched (Also remove hidden information removes them)")
	}
	final := "red.pdf"
	if r.Sanitize {
		removed, err := sanitize(ctx, j)
		if err != nil {
			return PDFRedacted{}, "", err
		}
		if len(removed) > 0 {
			final, out.Removed, out.Warnings = "clean.pdf", removed, []string{}
			// Comments are not among what sanitize takes out: that some
			// still say what was removed is told, as without it.
			if applied.Holding.Comments > 0 {
				out.Warnings = append(out.Warnings, fmt.Sprintf("Comments in the file still hold text that was removed (%d)", applied.Holding.Comments))
			}
		}
	}
	if out.Checks, err = verify(ctx, j, final, r, already); err != nil {
		return PDFRedacted{}, "", err
	}
	for _, c := range out.Checks {
		if c.Found > 0 {
			return out, "", fault.New(422, "redaction_incomplete", "Redaction was not saved: "+c.What+" was still readable afterwards")
		}
	}
	return out, final, nil
}

// sanitize removes the hidden information red.pdf still holds into
// clean.pdf and names the categories removed (none: nothing written).
func sanitize(ctx context.Context, j *pdfengine.Job) ([]string, error) {
	rep, err := run(ctx, j, step("doc_open", map[string]any{"path": "red.pdf"}), step("doc_hidden_info", map[string]any{"doc": 1}))
	if err != nil {
		return nil, err
	}
	var info struct {
		Categories []struct {
			ID    string `json:"category"`
			Count int    `json:"count"`
		} `json:"categories"`
	}
	_ = rep.First(1, &info)
	wanted := map[string]bool{"metadata": true, "attachments": true, "bookmarks": true, "hidden-text": true, "hidden-layers": true, "private-data": true}
	var cats []string
	for _, c := range info.Categories {
		if wanted[c.ID] && c.Count > 0 {
			cats = append(cats, c.ID)
		}
	}
	if len(cats) == 0 {
		return nil, nil
	}
	_, err = run(ctx, j, step("doc_open", map[string]any{"path": "red.pdf"}),
		step("doc_remove_hidden", map[string]any{"doc": 1, "categories": cats}),
		step("doc_save", map[string]any{"doc": 1, "path": "clean.pdf"}))
	return cats, err
}

// audit is doc_audit_redactions' answer: what it found, where.
type audit struct {
	Findings []struct {
		Kind    string `json:"kind"`
		Page    int    `json:"page"`
		Covered string `json:"covered_text"`
	} `json:"findings"`
}

// newFindings counts the findings of after that before did not have.
func newFindings(before, after audit) int {
	seen := map[string]int{}
	key := func(kind string, page int, text string) string {
		return kind + "\x00" + strconv.Itoa(page) + "\x00" + text
	}
	for _, f := range before.Findings {
		seen[key(f.Kind, f.Page, f.Covered)]++
	}
	n := 0
	for _, f := range after.Findings {
		if k := key(f.Kind, f.Page, f.Covered); seen[k] > 0 {
			seen[k]--
			continue
		}
		n++
	}
	return n
}

// valuesOf are the texts of a form field's value (a string, or a list of
// them; a check box has none).
func valuesOf(value json.RawMessage) []string {
	var one string
	var many []string
	if json.Unmarshal(value, &one) == nil {
		many = []string{one}
	} else if json.Unmarshal(value, &many) != nil {
		return nil
	}
	return slices.DeleteFunc(many, func(v string) bool { return strings.TrimSpace(v) == "" })
}

// says whether a form field's value holds words, as the search on the
// pages compares them: capitals and the kind of spaces between them aside.
func says(value json.RawMessage, words string) bool {
	plain := func(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }
	return slices.ContainsFunc(valuesOf(value), func(v string) bool { return strings.Contains(plain(v), plain(words)) })
}

// valuesPage is the step that makes a PDF of the values, for the engine's
// patterns, which search pages only. A ";" between two values keeps them
// from reading as one. A character its fonts may lack is no part of a number;
// a letter of an address or a name stands as x.
func valuesPage(values []string) pdfengine.Step {
	text := strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r) || unicode.IsControl(r):
			return ' '
		case r <= unicode.MaxLatin1:
			return r
		case unicode.IsLetter(r):
			return 'x'
		}
		return ';'
	}, strings.Join(values, " ; "))
	return step("doc_create", map[string]any{"from": "text", "text": text})
}

// verify reads the saved file again: the engine's audit for covers over
// live text and unapplied marks (only what the original did not already
// have), every word and pattern searched for, on the pages and in the
// form's values (a field without a drawn appearance is on no page the
// engine reads, and viewers show its value all the same), and every box's
// text extracted.
func verify(ctx context.Context, j *pdfengine.Job, name string, r PDFRedaction, already audit) ([]PDFCheck, error) {
	steps := []pdfengine.Step{step("doc_open", map[string]any{"path": name}), step("doc_audit_redactions", map[string]any{"doc": 1}), step("form_fields", map[string]any{"doc": 1})}
	for _, f := range r.Find {
		steps = append(steps, step("text_find", map[string]any{"doc": 1, "query": f, "limit": 1}))
	}
	for _, m := range r.Marks {
		steps = append(steps, step("text_extract", map[string]any{"doc": 1, "pages": []int{m.Page}, "rect": m.Rect[:]}))
	}
	rep, err := run(ctx, j, steps...)
	if err != nil {
		return nil, err
	}
	var checks []PDFCheck
	var after audit
	_ = rep.First(1, &after)
	checks = append(checks, PDFCheck{What: "text under covers or unapplied marks", Found: newFindings(already, after)})
	var form struct {
		Fields []struct {
			Name  string          `json:"name"`
			Value json.RawMessage `json:"value"`
		} `json:"fields"`
	}
	_ = rep.First(2, &form)
	var values []string
	for _, field := range form.Fields {
		values = append(values, valuesOf(field.Value)...)
	}
	k := 3
	for _, f := range r.Find {
		var res struct {
			Count int `json:"count"`
		}
		_ = rep.First(k, &res)
		checks = append(checks, PDFCheck{What: "“" + f + "”", Found: res.Count})
		for _, field := range form.Fields {
			if says(field.Value, f) {
				checks = append(checks, PDFCheck{What: "“" + f + "” in the form field “" + field.Name + "”", Found: 1})
			}
		}
		k++
	}
	for _, m := range r.Marks {
		var res struct {
			Pages []struct {
				Text string `json:"text"`
			} `json:"pages"`
			Text string `json:"text"`
		}
		_ = rep.First(k, &res)
		left := strings.TrimSpace(res.Text)
		for _, p := range res.Pages {
			left += strings.TrimSpace(p.Text)
		}
		found := 0
		if left != "" {
			found = 1
		}
		checks = append(checks, PDFCheck{What: "text in the box on page " + strconv.Itoa(m.Page), Found: found})
		k++
	}
	for _, p := range r.Patterns {
		n, _, err := matches(ctx, j, step("doc_open", map[string]any{"path": name}), "pattern", p)
		if err != nil {
			return nil, err
		}
		checks = append(checks, PDFCheck{What: p + " matches", Found: n})
		if len(values) == 0 {
			continue
		}
		if n, _, err = matches(ctx, j, valuesPage(values), "pattern", p); err != nil {
			return nil, err
		}
		checks = append(checks, PDFCheck{What: p + " matches in the form’s fields", Found: n})
	}
	return checks, nil
}
