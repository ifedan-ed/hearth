package references

import (
	"regexp"
	"slices"
	"strconv"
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
	// ISBN: every ISBN of the record as ISBN-13 (isbns).
	ISBN                  []string
	TitleKey, FirstAuthor string
	WA, WB, WC, WD        string
}

// derive works the columns out from the record, its tags and notes.
func derive(it csl.Item, tags, notes []string) derived {
	d := derived{Type: it.Type, Title: strings.TrimSpace(it.Title), Authors: it.AuthorsShort(3),
		Container: it.ContainerTitle, TitleKey: foldKey(stripMarkup(it.Title)), ISBN: isbns(it.ISBN)}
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
	// The year is with the people (B), so a search of titles, creators and
	// years (Zotero's quick search; ListQuery.Fields) is one weight filter.
	d.WB = strings.Join(people, " ") + " " + it.DOI + " " + it.PMID + " " + it.PMCID + " " + strings.Join(d.ISBN, " ")
	if d.Year != nil {
		d.WB += " " + strconv.Itoa(int(*d.Year))
	}
	d.WC = strings.Join([]string{it.ContainerTitle, it.ContainerTitleShort, it.Publisher, it.PublisherPlace, it.Abstract, strings.Join(tags, " ")}, " ")
	d.WD = strings.Join(notes, " ")
	return d
}

// markup is the inline markup CSL allows in titles and that Crossref and
// some exports write (<i>Staphylococcus aureus</i>, CO<sub>2</sub>).
// Only these tags: a title may hold a real "<" ("p < 0.05 in children >
// 5 years"). Migration 00125 strips the same set from stored titles.
var markup = regexp.MustCompile(`(?i)</?(i|b|u|em|strong|sup|sub|sc|span)( [^>]*)?>`)

// stripMarkup is a title without its inline markup, for comparing: the
// same paper from PubMed (no markup) and Crossref (<i>) folds alike.
func stripMarkup(s string) string {
	if !strings.Contains(s, "<") {
		return s
	}
	return markup.ReplaceAllString(s, "")
}

// isbns finds every ISBN in a CSL ISBN variable ("978-0-19-852663-6",
// "0198526636 (pbk.)", several separated by spaces or commas) and gives
// each as ISBN-13 digits, once, in order. A number whose check digit is
// wrong is no ISBN and is left out, so a typing slip never matches two
// different books.
func isbns(raw string) []string {
	if raw == "" {
		return nil
	}
	var out []string
	var digits []byte
	flush := func() {
		if d := isbn13(digits); d != "" && !slices.Contains(out, d) {
			out = append(out, d)
		}
		digits = digits[:0]
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		switch {
		case c >= '0' && c <= '9':
			digits = append(digits, c)
		case (c == 'X' || c == 'x') && len(digits) == 9:
			digits = append(digits, 'X') // an ISBN-10's check digit
		case (c == '-' || c == ' ') && inISBN(digits) && i+1 < len(raw) && (raw[i+1] >= '0' && raw[i+1] <= '9' || raw[i+1]|0x20 == 'x'):
			// A separator inside a number ("978-0-19-852663-6"); after a
			// whole ISBN a space starts the next one.
		default:
			flush()
		}
	}
	flush()
	return out
}

// inISBN says the digits so far are a started ISBN, not a whole one:
// fewer than ten, or fewer than thirteen after 978 or 979.
func inISBN(d []byte) bool {
	if len(d) == 0 {
		return false
	}
	if len(d) < 10 {
		return true
	}
	return len(d) < 13 && d[0] == '9' && d[1] == '7' && (d[2] == '8' || d[2] == '9')
}

// isbn13 is an ISBN-10 or ISBN-13 (digits, an ISBN-10 may end in X) as
// ISBN-13, or "" when it is neither or its check digit is wrong.
func isbn13(d []byte) string {
	val := func(c byte) int {
		if c == 'X' {
			return 10
		}
		return int(c - '0')
	}
	switch len(d) {
	case 10:
		sum := 0
		for i, c := range d {
			if c == 'X' && i != 9 {
				return ""
			}
			sum += (10 - i) * val(c)
		}
		if sum%11 != 0 {
			return ""
		}
		out := append([]byte("978"), d[:9]...)
		return string(append(out, isbn13Check(out)))
	case 13:
		if d[0] != '9' || d[1] != '7' || (d[2] != '8' && d[2] != '9') || isbn13Check(d[:12]) != d[12] {
			return ""
		}
		return string(d)
	}
	return ""
}

// isbn13Check is the check digit of ISBN-13's first twelve digits.
func isbn13Check(d []byte) byte {
	sum := 0
	for i, c := range d[:12] {
		w := 1
		if i%2 == 1 {
			w = 3
		}
		sum += w * int(c-'0')
	}
	return byte('0' + (10-sum%10)%10)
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
