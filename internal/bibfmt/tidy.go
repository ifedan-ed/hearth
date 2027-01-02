package bibfmt

import (
	"strings"

	"hearth/internal/csl"
	"hearth/internal/ncbi"
)

// tidy applies the rules every format shares to a finished entry:
// identifiers normalised as Hearth stores and compares them (ncbi), an
// unknown type mapped to the nearest CSL type, tags trimmed and each
// kept once, empty notes, files and collections dropped. It reports
// whether the entry holds anything to cite.
func tidy(e *Entry) bool {
	it := &e.Item
	it.Type = cslType(it.Type)
	for _, v := range []string{"title", "title-short", "container-title", "container-title-short", "collection-title",
		"volume", "issue", "page", "number", "edition", "publisher", "publisher-place", "genre", "language",
		"abstract", "note", "URL", "ISSN", "ISBN"} {
		p := textField(it, v)
		*p = strings.TrimSpace(*p)
	}
	if it.DOI != "" {
		d := ncbi.NormalizeDOI(it.DOI)
		if d == "" {
			keep(e, "invalid:DOI", it.DOI)
		}
		it.DOI = d
	}
	if it.PMID != "" {
		p, ok := ncbi.ParsePMID(it.PMID)
		if !ok {
			keep(e, "invalid:PMID", it.PMID)
		}
		it.PMID = p
	}
	if it.PMCID != "" {
		p, ok := ncbi.ParsePMCID(it.PMCID)
		if !ok {
			keep(e, "invalid:PMCID", it.PMCID)
		}
		it.PMCID = p
	}
	e.settle()
	e.Tags = uniqueTrimmed(e.Tags)
	e.Notes = nonEmptyTrimmed(e.Notes)
	files := e.Files[:0]
	for _, f := range e.Files {
		f.Path, f.URL = strings.TrimSpace(f.Path), strings.TrimSpace(f.URL)
		if f.Path != "" || f.URL != "" {
			files = append(files, f)
		}
	}
	e.Files = nilIfEmpty(files)
	cols := e.Collections[:0]
	for _, c := range e.Collections {
		if len(c) > 0 {
			cols = append(cols, c)
		}
	}
	e.Collections = nilIfEmpty(cols)
	for k, v := range e.Extra {
		if strings.TrimSpace(v) == "" {
			delete(e.Extra, k)
		}
	}
	if len(e.Extra) == 0 {
		e.Extra = nil
	}
	if len(it.Extra) == 0 {
		it.Extra = nil
	}
	return it.Title != "" || it.ContainerTitle != "" || len(it.Author)+len(it.Editor) > 0 ||
		it.DOI != "" || it.PMID != "" || it.PMCID != "" || it.ISBN != "" || it.URL != ""
}

// cslType is t when it is a CSL type, else the CSL type Zotero maps its
// item type t to, else "document" (CSL's catch-all).
func cslType(t string) string {
	if csl.IsType(t) {
		return t
	}
	if c, ok := zoteroToCSL[t]; ok {
		return c
	}
	return "document"
}

// keep stores a source field with no CSL home for e.Extra (settle);
// repeated fields are kept one per line.
func keep(e *Entry, key, val string) {
	if strings.TrimSpace(val) == "" {
		return
	}
	if e.kept == nil {
		e.kept = map[string][]string{}
	}
	e.kept[key] = append(e.kept[key], val)
}

// idLine reads one "PMID: 123", "PMCID: PMC123" or "DOI: 10.1/x" line
// (the way Zotero's Extra, BibTeX notes and RIS notes carry identifiers
// that have no field of their own) into it, without replacing an
// identifier already known. It reports whether the line was one.
func idLine(it *csl.Item, line string) bool {
	label, val, ok := strings.Cut(strings.TrimSpace(line), ":")
	if !ok {
		return false
	}
	val = strings.TrimSpace(val)
	switch strings.ToUpper(strings.TrimSpace(label)) {
	case "PMID":
		if p, ok := ncbi.ParsePMID(val); ok {
			setTextOnce(it, "PMID", p)
			return true
		}
	case "PMCID":
		if p, ok := ncbi.ParsePMCID(val); ok {
			setTextOnce(it, "PMCID", p)
			return true
		}
	case "DOI":
		if d := ncbi.NormalizeDOI(val); d != "" {
			setTextOnce(it, "DOI", d)
			return true
		}
	}
	return false
}

// idLines reads every identifier line of a text (idLine) and returns the
// lines that were not identifiers.
func idLines(it *csl.Item, text string) string {
	var rest []string
	for _, l := range strings.Split(text, "\n") {
		if !idLine(it, l) {
			rest = append(rest, l)
		}
	}
	return strings.TrimSpace(strings.Join(rest, "\n"))
}

func uniqueTrimmed(ss []string) []string {
	seen := make(map[string]bool, len(ss))
	out := ss[:0]
	for _, s := range ss {
		s = strings.TrimSpace(s)
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return nilIfEmpty(out)
}

func nonEmptyTrimmed(ss []string) []string {
	out := ss[:0]
	for _, s := range ss {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return nilIfEmpty(out)
}

// serials gathers a record's ISSNs or ISBNs, each once.
type serials struct {
	list []string
	seen map[string]bool
}

func (s *serials) add(v string) {
	if s.seen[v] {
		return
	}
	if s.seen == nil {
		s.seen = map[string]bool{}
	}
	s.seen[v] = true
	s.list = append(s.list, v)
}

// String is the list as one variable holds it.
func (s *serials) String() string { return strings.Join(s.list, ", ") }

func nilIfEmpty[T any](s []T) []T {
	if len(s) == 0 {
		return nil
	}
	return s
}

// oneLine collapses a value's runs of white space (line breaks in a
// wrapped title) to single spaces. Most values have none, and are only
// trimmed: this runs on every field of every record.
func oneLine(s string) string {
	s = strings.TrimSpace(s)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\n' || c == '\t' || c == '\r' || c == '\v' || c == '\f' || c >= 0x80 || c == ' ' && i+1 < len(s) && s[i+1] == ' ' {
			return strings.Join(strings.Fields(s), " ")
		}
	}
	return s
}
