package references

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"hearth/internal/csl"
	"hearth/internal/ncbi"
)

// derived is what ref_items keeps beside the CSL record: the list's
// columns, the identifiers, the duplicate keys and the search text by
// weight (A title, B authors and identifiers, C journal, abstract and
// tags, D notes).
type derived struct {
	Type, Title, Authors, Container string
	Year                            *int32
	DOI, PMID, PMCID                *string
	TitleKey, FirstAuthor           string
	WA, WB, WC, WD                  string
}

// derive works the columns out from the record, its tags and notes.
func derive(it csl.Item, tags, notes []string) derived {
	d := derived{Type: it.Type, Title: strings.TrimSpace(it.Title), Authors: it.AuthorsShort(3),
		Container: it.ContainerTitle, TitleKey: foldKey(it.Title)}
	if d.Container == "" {
		d.Container = it.ContainerTitleShort
	}
	if d.Container == "" {
		d.Container = it.Publisher
	}
	if y := it.Year(); y > 0 {
		y32 := int32(y)
		d.Year = &y32
	}
	if v := ncbi.NormalizeDOI(it.DOI); v != "" {
		d.DOI = &v
	}
	if v, ok := ncbi.ParsePMID(it.PMID); ok {
		d.PMID = &v
	}
	if v, ok := ncbi.ParsePMCID(it.PMCID); ok {
		d.PMCID = &v
	}
	names := it.Author
	if len(names) == 0 {
		names = it.Editor
	}
	if len(names) > 0 {
		n := names[0].Family
		if n == "" {
			n = names[0].Literal
		}
		d.FirstAuthor = foldKey(n)
	}
	var people []string
	for _, n := range append(append([]csl.Name{}, it.Author...), it.Editor...) {
		people = append(people, n.String())
	}
	d.WA = it.Title + " " + it.TitleShort
	d.WB = strings.Join(people, " ") + " " + it.DOI + " " + it.PMID + " " + it.PMCID
	d.WC = strings.Join([]string{it.ContainerTitle, it.ContainerTitleShort, it.Publisher, it.PublisherPlace, it.Abstract, strings.Join(tags, " ")}, " ")
	d.WD = strings.Join(notes, " ")
	return d
}

// foldKey is text reduced for comparing: accents removed, letters and
// digits only, lower case. "The Lancet: Respiratory-Medicine!" and
// "the lancet respiratory medicine" fold alike.
func foldKey(s string) string {
	var b strings.Builder
	for _, r := range norm.NFKD.String(s) {
		switch {
		case unicode.Is(unicode.Mn, r):
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

// cleanTags trims tags, drops empty ones and repeats (ignoring case),
// and keeps at most 100 of at most 100 characters.
func cleanTags(tags []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, t := range tags {
		t = strings.Join(strings.Fields(t), " ")
		if t == "" || len([]rune(t)) > 100 || seen[strings.ToLower(t)] {
			continue
		}
		seen[strings.ToLower(t)] = true
		out = append(out, t)
		if len(out) == 100 {
			break
		}
	}
	return out
}
