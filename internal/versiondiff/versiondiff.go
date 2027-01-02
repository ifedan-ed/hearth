// Package versiondiff compares a kept version of a file with the current
// one, for a file's details (Versions, "Compare with current"). It reads
// both on the server and answers what changed in the terms of the kind of
// file:
//
//   - text and code: the changed lines, numbered, with three around each
//     change and the words that changed inside an edited line;
//   - documents (Word, OpenDocument, PowerPoint): a redline, the
//     paragraphs that changed with the words removed and added marked
//     inside them, under the slide they are on;
//   - spreadsheets (.xlsx): the cells that changed, by sheet and address,
//     with their values and formulas before and after.
//
// Why on the server and not in the editor: Hearth Office's own Compare
// (Word only) writes the differences into the open document as tracked
// changes, which changes the file for everyone editing it, and it has
// nothing for spreadsheets or slides (docs/decisions.md, 2026-12-02,
// "Comparing versions"). Reading the text here costs one pass over each
// file with the readers the content index already uses
// (internal/extract) and the pairing of internal/textdiff.
package versiondiff

import (
	"bytes"
	"context"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sync/errgroup"

	"hearth/internal/extract"
	"hearth/internal/fault"
	"hearth/internal/textdiff"
)

// Refusals, as the API answers them.
var (
	// ErrUnsupported is a kind of file with no text to compare (a
	// picture, an archive).
	ErrUnsupported = fault.New(422, "not_comparable", "This kind of file cannot be compared")
	// ErrUnreadable is a version or file whose text could not be read (a
	// damaged document, a workbook past extract.MaxCells).
	ErrUnreadable = fault.New(422, "unreadable", "This version could not be read to compare")
	// ErrTooLarge is a side past MaxInput or maxLines.
	ErrTooLarge = fault.New(413, "too_large", "Too large to compare")
)

// MaxInput is the largest file compared: each side is read whole (the
// office readers and PDFium need random access), as the content index
// reads them.
const MaxInput = extract.MaxInput

// Kinds of comparison (Comparison.Kind).
const (
	KindLines    = "lines"
	KindDocument = "document"
	KindCells    = "cells"
)

// maxShown bounds the lines (or cells) an answer carries: past it the
// rest is counted but not shown (Comparison.Cut), so a rewrite of a long
// book stays a short answer.
const maxShown = 2000

// maxLines is the most lines (or paragraphs) a side may have. MaxInput
// does not bound them: 40 MB of empty lines is 40 million, and each costs
// some hundred bytes here however short it is.
const maxLines = 500_000

// Bounds on marking words, the costly part: a line over maxWordLine bytes
// (a minified script, data on one line) is shown removed and added whole,
// and one comparison fills at most wordRoom cells of pairing tables, a few
// seconds' work, before its remaining edited lines are shown that way too.
const (
	maxWordLine = 20_000
	wordRoom    = 1_000_000_000
)

// Comparison is what changed from the version (before) to the current file
// (after).
type Comparison struct {
	Kind string `json:"kind" enum:"lines,document,cells" doc:"lines: text and code; document: a redline of paragraphs; cells: a spreadsheet's changed cells"`
	// Counts: lines or paragraphs (cells for a spreadsheet).
	Added   int `json:"added"`
	Removed int `json:"removed"`
	Changed int `json:"changed"`
	// Hunks are the changes with a little unchanged text around each
	// (lines and document).
	Hunks []DiffHunk `json:"hunks"`
	// Tail counts the unchanged lines after the last hunk.
	Tail int `json:"tail"`
	// Cells are a spreadsheet's changed cells.
	Cells []CellChange `json:"cells"`
	// Cut: more changed than is shown.
	Cut bool `json:"cut"`
}

// DiffHunk is a run of changes with its context.
type DiffHunk struct {
	// Skipped counts the unchanged lines before this hunk.
	Skipped int        `json:"skipped"`
	Lines   []DiffLine `json:"lines"`
}

// DiffLine is one line or paragraph of a hunk.
type DiffLine struct {
	Kind string `json:"kind" enum:"same,added,removed,changed"`
	// Section is where it is: "Slide 3", "Page 2", "footnotes" ("" for
	// the body and for text files).
	Section string `json:"section,omitempty"`
	// A and B are its line numbers before and after (text files; 0 where
	// it is not on that side).
	A int `json:"a,omitempty"`
	B int `json:"b,omitempty"`
	// Text is the line (same, added, removed); Parts the changed line's
	// words, in order, each marked same, added or removed.
	Text  string     `json:"text,omitempty"`
	Parts []DiffPart `json:"parts,omitempty"`
}

// DiffPart is a piece of a changed line.
type DiffPart struct {
	Kind string `json:"kind" enum:"same,added,removed"`
	Text string `json:"text"`
}

// CellChange is one cell that differs.
type CellChange struct {
	Kind          string `json:"kind" enum:"added,removed,changed"`
	Sheet         string `json:"sheet"`
	Ref           string `json:"ref"`
	Before        string `json:"before,omitempty"`
	After         string `json:"after,omitempty"`
	BeforeFormula string `json:"beforeFormula,omitempty"`
	AfterFormula  string `json:"afterFormula,omitempty"`
}

// Comparer reads files through an extractor (PDFs through PDFium).
type Comparer struct {
	x *extract.Extractor
}

// New is a comparer reading through x.
func New(x *extract.Extractor) *Comparer { return &Comparer{x: x} }

// Supported says whether a file of this name and type can be compared.
// PDFs are not: the PDF engine compares them itself, page by page with
// what changed in a page's look too (POST /pdf/{id}/compare, its
// compare.rs), and Versions uses that (one comparison of PDFs, not two).
func (c *Comparer) Supported(name, mime string) bool {
	return !isPDF(name, mime) && (isWorkbook(name) || c.x.Supported(name, mime))
}

func isPDF(name, mime string) bool {
	return strings.EqualFold(path.Ext(name), ".pdf") || mime == "application/pdf"
}

// Compare is the difference from before (a kept version) to after (the
// current file), both of the file name and type given.
func (c *Comparer) Compare(ctx context.Context, name, mime string, before, after []byte) (Comparison, error) {
	if len(before) > MaxInput || len(after) > MaxInput {
		return Comparison{}, ErrTooLarge
	}
	r, err := c.compare(ctx, name, mime, before, after)
	if err != nil && ctx.Err() == nil {
		if _, ok := fault.As(err); !ok {
			// The readers' errors are all about the bytes given (not a
			// zip, no document part, too many cells).
			return Comparison{}, ErrUnreadable
		}
	}
	return r, err
}

func (c *Comparer) compare(ctx context.Context, name, mime string, before, after []byte) (Comparison, error) {
	switch {
	case !c.Supported(name, mime):
		return Comparison{}, ErrUnsupported
	case isWorkbook(name):
		return cells(before, after)
	case c.x.Plain(name, mime):
		if lineCount(before) > maxLines || lineCount(after) > maxLines {
			return Comparison{}, ErrTooLarge
		}
		return lines(ctx, textLines(before), textLines(after), KindLines, 3)
	case c.x.Supported(name, mime):
		var a, b []item
		g, gctx := errgroup.WithContext(ctx)
		g.Go(func() (err error) { a, err = c.paragraphs(gctx, name, mime, before); return })
		g.Go(func() (err error) { b, err = c.paragraphs(gctx, name, mime, after); return })
		if err := g.Wait(); err != nil {
			return Comparison{}, err
		}
		return lines(ctx, a, b, KindDocument, 1)
	}
	return Comparison{}, ErrUnsupported
}

// isWorkbook: an Excel workbook, compared cell by cell.
func isWorkbook(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".xlsx", ".xlsm":
		return true
	}
	return false
}

// item is one line or paragraph with the section it is in.
type item struct {
	text, section string
}

// lineCount is how many line ends data has (\n, \r\n or \r), counted
// before anything is made of them.
func lineCount(data []byte) int {
	return bytes.Count(data, []byte("\n")) + bytes.Count(data, []byte("\r")) - bytes.Count(data, []byte("\r\n"))
}

// textLines is a text file's lines, as they are numbered in an editor.
func textLines(data []byte) []item {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	s := strings.ToValidUTF8(string(data), "�")
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	parts := strings.Split(s, "\n")
	out := make([]item, len(parts))
	for i, p := range parts {
		out[i] = item{text: p}
	}
	return out
}

// marker is the extractor's heading of a part ("--- Slide 3 ---", "---
// Page 2 ---", "--- footnotes ---"): it names where the paragraphs
// below it are, and is not itself compared, so a slide put in early does
// not show every later slide's heading as changed.
var marker = regexp.MustCompile(`^--- (.{1,80}) ---$`)

// paragraphs is a document's text as the extractor reads it, one item a
// non-empty paragraph, each with its section.
func (c *Comparer) paragraphs(ctx context.Context, name, mime string, data []byte) ([]item, error) {
	text, err := c.x.Text(ctx, name, mime, data)
	if err != nil {
		return nil, err
	}
	var out []item
	section := ""
	for l := range strings.SplitSeq(text, "\n") {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		if m := marker.FindStringSubmatch(l); m != nil {
			section = m[1]
			continue
		}
		if len(out) == maxLines {
			return nil, ErrTooLarge
		}
		out = append(out, item{text: l, section: section})
	}
	return out, nil
}

// lines compares two lists of lines or paragraphs: paired by
// textdiff.Diff on their text, then, inside each run of changes, a line
// removed and a line added at the same place that share enough words are
// one changed line with its words marked. around is how many unchanged
// lines are shown on each side of a change. It stops when ctx ends: the
// person closed the comparison.
func lines(ctx context.Context, a, b []item, kind string, around int) (Comparison, error) {
	ta, tb := texts(a), texts(b)
	ops := textdiff.Diff(ta, tb)
	// Walk the pairing into lines, numbering both sides.
	var all []DiffLine
	ai, bi, room := 0, 0, wordRoom
	for k := 0; k < len(ops); {
		if ops[k].Kind == ' ' {
			all = append(all, DiffLine{Kind: "same", Section: b[bi].section, A: ai + 1, B: bi + 1, Text: ops[k].Text})
			ai, bi, k = ai+1, bi+1, k+1
			continue
		}
		// A run of changes: its removals and additions in order.
		var rem, add []int
		for ; k < len(ops) && ops[k].Kind != ' '; k++ {
			if ops[k].Kind == '-' {
				rem, ai = append(rem, ai), ai+1
			} else {
				add, bi = append(add, bi), bi+1
			}
		}
		for i := 0; i < max(len(rem), len(add)); i++ {
			if err := ctx.Err(); err != nil {
				return Comparison{}, err
			}
			switch {
			case i < len(rem) && i < len(add):
				if parts, ok := words(a[rem[i]].text, b[add[i]].text, &room); ok {
					all = append(all, DiffLine{Kind: "changed", Section: b[add[i]].section, A: rem[i] + 1, B: add[i] + 1, Parts: parts})
					continue
				}
				all = append(all, DiffLine{Kind: "removed", Section: a[rem[i]].section, A: rem[i] + 1, Text: a[rem[i]].text},
					DiffLine{Kind: "added", Section: b[add[i]].section, B: add[i] + 1, Text: b[add[i]].text})
			case i < len(rem):
				all = append(all, DiffLine{Kind: "removed", Section: a[rem[i]].section, A: rem[i] + 1, Text: a[rem[i]].text})
			default:
				all = append(all, DiffLine{Kind: "added", Section: b[add[i]].section, B: add[i] + 1, Text: b[add[i]].text})
			}
		}
	}
	r := Comparison{Kind: kind, Hunks: []DiffHunk{}, Cells: []CellChange{}}
	for _, l := range all {
		switch l.Kind {
		case "added":
			r.Added++
		case "removed":
			r.Removed++
		case "changed":
			r.Changed++
		}
	}
	if kind == KindDocument {
		// Paragraph numbers mean nothing to a reader of a document.
		for i := range all {
			all[i].A, all[i].B = 0, 0
		}
	}
	r.Hunks, r.Tail, r.Cut = hunks(all, around)
	return r, nil
}

func texts(items []item) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.text
	}
	return out
}

// hunks groups the lines into runs of changes with up to around
// unchanged lines on each side; runs closer than twice that are joined.
// At most maxShown lines are kept: a run past that is cut where it is.
func hunks(all []DiffLine, around int) (out []DiffHunk, tail int, cut bool) {
	out = []DiffHunk{}
	shown, last := 0, 0 // last: the first line not yet in a hunk
	for k := 0; k < len(all); {
		if all[k].Kind == "same" {
			k++
			continue
		}
		start := max(k-around, last)
		end := k
		for end < len(all) {
			if all[end].Kind != "same" {
				end++
				continue
			}
			run := end
			for run < len(all) && all[run].Kind == "same" {
				run++
			}
			if run < len(all) && run-end <= 2*around {
				end = run
				continue
			}
			end = min(end+around, len(all))
			break
		}
		if room := maxShown - shown; end-start > room {
			if room > 0 {
				out = append(out, DiffHunk{Skipped: start - last, Lines: all[start : start+room]})
			}
			return out, 0, true
		}
		out = append(out, DiffHunk{Skipped: start - last, Lines: all[start:end]})
		shown += end - start
		last, k = end, end
	}
	return out, len(all) - last, false
}

// words marks the words that changed between two versions of a line, or
// says the two have too little in common to be read as one line edited
// (then they show as one removed and one added). So it says of lines too
// long to mark, or once room, the pairing left to this comparison, is used.
func words(a, b string, room *int) ([]DiffPart, bool) {
	if len(a) > maxWordLine || len(b) > maxWordLine || *room <= 0 {
		return nil, false
	}
	ta, tb := tokens(a), tokens(b)
	*room -= min(len(ta)*len(tb), textdiff.MaxCells)
	ops := textdiff.Diff(ta, tb)
	var parts []DiffPart
	var text strings.Builder // the last part's text, until the next begins
	same, total := 0, max(utf8.RuneCountInString(a), utf8.RuneCountInString(b))
	for _, o := range ops {
		kind := partKinds[o.Kind]
		if o.Kind == ' ' && strings.TrimSpace(o.Text) != "" {
			same += utf8.RuneCountInString(o.Text)
		}
		if n := len(parts); n == 0 || parts[n-1].Kind != kind {
			if n > 0 {
				parts[n-1].Text = text.String()
				text.Reset()
			}
			parts = append(parts, DiffPart{Kind: kind})
		}
		text.WriteString(o.Text)
	}
	if n := len(parts); n > 0 {
		parts[n-1].Text = text.String()
	}
	// Under a third in common: a different paragraph, not an edit.
	return parts, total > 0 && same*3 >= total
}

// partKinds names textdiff's kinds of op as parts.
var partKinds = map[byte]string{' ': "same", '-': "removed", '+': "added"}

// tokens splits a line into words, runs of spaces and single other
// characters (punctuation), so a changed word is marked whole and a
// changed comma alone.
func tokens(s string) []string {
	var out []string
	start := 0
	class := func(r rune) int {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r):
			return 1
		case unicode.IsSpace(r):
			return 2
		}
		return 3
	}
	prev := 0
	for i, r := range s {
		c := class(r)
		if i > start && (c != prev || c == 3) {
			out = append(out, s[start:i])
			start = i
		}
		prev = c
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}

// cells compares two workbooks cell by cell: by sheet name (in the
// current workbook's order, then sheets only the version had), then row
// and column.
func cells(before, after []byte) (Comparison, error) {
	var a, b []extract.Sheet
	var g errgroup.Group
	g.Go(func() (err error) { a, err = extract.Workbook(before); return })
	g.Go(func() (err error) { b, err = extract.Workbook(after); return })
	if err := g.Wait(); err != nil {
		return Comparison{}, err
	}
	old := map[string]map[string]extract.Cell{}
	for _, s := range a {
		m := map[string]extract.Cell{}
		for _, c := range s.Cells {
			m[c.Ref] = c
		}
		old[s.Name] = m
	}
	r := Comparison{Kind: KindCells, Hunks: []DiffHunk{}, Cells: []CellChange{}}
	add := func(c CellChange) {
		switch c.Kind {
		case "added":
			r.Added++
		case "removed":
			r.Removed++
		default:
			r.Changed++
		}
		if len(r.Cells) < maxShown {
			r.Cells = append(r.Cells, c)
		} else {
			r.Cut = true
		}
	}
	seen := map[string]bool{}
	for _, s := range b {
		seen[s.Name] = true
		was := old[s.Name]
		var changes []CellChange
		for _, c := range s.Cells {
			p, ok := was[c.Ref]
			switch {
			case !ok:
				changes = append(changes, CellChange{Kind: "added", Sheet: s.Name, Ref: c.Ref, After: c.Value, AfterFormula: c.Formula})
			case p.Value != c.Value || p.Formula != c.Formula:
				changes = append(changes, CellChange{Kind: "changed", Sheet: s.Name, Ref: c.Ref, Before: p.Value, After: c.Value, BeforeFormula: p.Formula, AfterFormula: c.Formula})
			}
			delete(was, c.Ref)
		}
		for _, p := range was {
			changes = append(changes, CellChange{Kind: "removed", Sheet: s.Name, Ref: p.Ref, Before: p.Value, BeforeFormula: p.Formula})
		}
		sortCells(changes)
		for _, c := range changes {
			add(c)
		}
	}
	for _, s := range a {
		if seen[s.Name] {
			continue
		}
		for _, c := range s.Cells {
			add(CellChange{Kind: "removed", Sheet: s.Name, Ref: c.Ref, Before: c.Value, BeforeFormula: c.Formula})
		}
	}
	return r, nil
}

// sortCells puts one sheet's changes in reading order: row, then column.
func sortCells(cs []CellChange) {
	slices.SortFunc(cs, func(x, y CellChange) int {
		xr, xc := address(x.Ref)
		yr, yc := address(y.Ref)
		if xr != yr {
			return xr - yr
		}
		return xc - yc
	})
}

// address splits "AB12" into its row (12) and column (28).
func address(ref string) (row, col int) {
	i := 0
	for ; i < len(ref) && ref[i] >= 'A' && ref[i] <= 'Z'; i++ {
		col = col*26 + int(ref[i]-'A'+1)
	}
	row, _ = strconv.Atoi(ref[i:])
	return row, col
}
