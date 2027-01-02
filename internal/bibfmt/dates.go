package bibfmt

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"hearth/internal/csl"
)

// Dates arrive as RIS's "2019/06/10/" (any part empty), ISO and BibLaTeX
// EDTF ("2019-06-10", ranges "2019-06/2019-08"), PubMed's "2019 Jun 10"
// and "2019 Jan-Feb", EndNote's "Mar 3" beside a separate year, and the
// free text Zotero stores ("October 2006", "June 10, 2019"). All become
// CSL date-parts; text with no recognisable year is kept as CSL "raw",
// which citation processors parse themselves.

// ymd is one date's parts; zero means unknown.
type ymd struct{ y, m, d int }

func (p ymd) parts() []any {
	out := []any{p.y}
	if p.m > 0 {
		out = append(out, p.m)
		if p.d > 0 {
			out = append(out, p.d)
		}
	}
	return out
}

// toDate is the CSL date of from (and to, for a range); nil without a
// year.
func toDate(from, to ymd) *csl.Date {
	if from.y == 0 {
		return nil
	}
	d := &csl.Date{DateParts: [][]any{from.parts()}}
	if to.y != 0 && to != from {
		d.DateParts = append(d.DateParts, to.parts())
	}
	return d
}

var monthNames = map[string]int{
	"jan": 1, "january": 1, "feb": 2, "february": 2, "mar": 3, "march": 3, "apr": 4, "april": 4, "may": 5,
	"jun": 6, "june": 6, "jul": 7, "july": 7, "aug": 8, "august": 8, "sep": 9, "sept": 9, "september": 9,
	"oct": 10, "october": 10, "nov": 11, "november": 11, "dec": 12, "december": 12,
}

var seasons = map[string]int{"spring": 1, "summer": 2, "autumn": 3, "fall": 3, "winter": 4}

// parseDate reads a date in any of the forms above; nil for empty text.
func parseDate(s string) *csl.Date {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	from, to, season, ok := parseDateParts(s)
	if !ok || from.y == 0 {
		return &csl.Date{Raw: s}
	}
	d := toDate(from, to)
	if season > 0 {
		d.Season = season
	}
	return d
}

// parseDateParts reads s into parts; a date without a year ("Mar 3")
// still gives its month and day, for formats that keep the year apart.
func parseDateParts(s string) (from, to ymd, season int, ok bool) {
	// ISO and EDTF, with "/" for a range ("2019-06-10/2019-06-12").
	if a, b, found := strings.Cut(s, "/"); found && !strings.Contains(b, "/") {
		if f, okA := parseISO(a); okA {
			if t, okB := parseISO(b); okB || strings.TrimSpace(b) == "" || b == ".." {
				return f, t, 0, true
			}
		}
	}
	if f, ok := parseISO(s); ok {
		return f, ymd{}, 0, true
	}
	// "1998-1999": a range of years.
	if a, b, found := strings.Cut(s, "-"); found && len(a) == 4 && len(b) == 4 && allDigits(a) && allDigits(b) {
		ya, _ := strconv.Atoi(a)
		yb, _ := strconv.Atoi(b)
		return ymd{y: ya}, ymd{y: yb}, 0, true
	}
	return parseLooseDate(s)
}

// parseISO reads yyyy, yyyy-mm or yyyy-mm-dd (a time after "T" or a space,
// "2016-03-22 04:55:27", is ignored).
func parseISO(s string) (ymd, bool) {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "T "); i > 0 && strings.Contains(s[i:], ":") {
		s = s[:i]
	}
	parts := strings.Split(s, "-")
	if len(parts) > 3 || len(parts[0]) != 4 {
		return ymd{}, false
	}
	var n [3]int
	for i, p := range parts {
		if p == "" || len(p) > 4 || !allDigits(p) {
			return ymd{}, false
		}
		n[i], _ = strconv.Atoi(p)
	}
	if n[1] > 12 || n[2] > 31 {
		return ymd{}, false
	}
	return ymd{n[0], n[1], n[2]}, true
}

// parseLooseDate reads written dates: "2019 Jun 10", "June 10, 2019",
// "10 June 2019", "October 2006", "Spring 2019", "06/10/2019" (month
// first, as Zotero reads it, unless the first number cannot be a month),
// "10.06.2019" (day first), "Mar 3".
func parseLooseDate(s string) (from, to ymd, season int, ok bool) {
	var nums []int
	var numLens []int
	dotted := strings.Count(s, ".") >= 2 && !strings.ContainsAny(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ")
	for _, w := range strings.FieldsFunc(s, func(r rune) bool {
		return r == ' ' || r == ',' || r == '/' || r == '.' || r == '-' || r == '–'
	}) {
		lw := strings.ToLower(w)
		switch {
		case allDigits(w):
			n, _ := strconv.Atoi(w)
			nums = append(nums, n)
			numLens = append(numLens, len(w))
		case monthNames[lw] > 0:
			if from.m == 0 {
				from.m = monthNames[lw]
			}
		case len(lw) > 3 && monthNames[lw[:3]] > 0 && strings.HasPrefix(monthFull(monthNames[lw[:3]]), lw):
			if from.m == 0 {
				from.m = monthNames[lw[:3]]
			}
		case seasons[lw] > 0:
			season = seasons[lw]
		}
	}
	var small []int
	for i, n := range nums {
		if numLens[i] == 4 && from.y == 0 {
			from.y = n
		} else if numLens[i] <= 2 {
			small = append(small, n)
		}
	}
	switch {
	case from.m == 0 && len(small) >= 2:
		// Numeric: month first unless that cannot be; day first for
		// dotted dates.
		a, b := small[0], small[1]
		if dotted || a > 12 {
			a, b = b, a
		}
		if a > 12 || b > 31 {
			return ymd{}, ymd{}, 0, false
		}
		from.m, from.d = a, b
	case from.m > 0 && len(small) >= 1 && small[0] <= 31:
		from.d = small[0]
	case from.m == 0 && len(small) == 1 && from.y > 0 && small[0] <= 12:
		from.m = small[0]
	}
	ok = from.y > 0 || from.m > 0
	return from, ymd{}, season, ok
}

func monthFull(m int) string {
	return [...]string{"", "january", "february", "march", "april", "may", "june", "july", "august", "september", "october", "november", "december"}[m]
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// parseRISDate reads RIS's "YYYY/MM/DD/other" with any part empty
// ("2019///", "/06/10/"), falling back to parseDateParts for the free
// text some exporters put there.
func parseRISDate(s string) (ymd, bool) {
	s = strings.TrimSpace(s)
	f := strings.Split(s, "/")
	if len(f) >= 2 && len(f) <= 4 && (f[0] == "" || allDigits(f[0])) {
		var p ymd
		vals := []*int{&p.y, &p.m, &p.d}
		for i := 0; i < 3 && i < len(f); i++ {
			v := strings.TrimSpace(f[i])
			if v == "" {
				continue
			}
			if !allDigits(v) {
				return ymd{}, false
			}
			*vals[i], _ = strconv.Atoi(v)
		}
		if p.m > 12 || p.d > 31 {
			return ymd{}, false
		}
		return p, p.y > 0 || p.m > 0
	}
	if allDigits(s) && len(s) <= 4 {
		y, _ := strconv.Atoi(s)
		return ymd{y: y}, y > 0
	}
	from, _, _, ok := parseDateParts(s)
	return from, ok
}

// dateParts reads a CSL date's first (and second) parts, whatever their
// JSON form (numbers or strings).
func dateParts(d *csl.Date) (from, to ymd, ok bool) {
	if d == nil || len(d.DateParts) == 0 || len(d.DateParts[0]) == 0 {
		return ymd{}, ymd{}, false
	}
	read := func(ps []any) ymd {
		var p ymd
		vals := []*int{&p.y, &p.m, &p.d}
		for i := 0; i < 3 && i < len(ps); i++ {
			*vals[i] = anyInt(ps[i])
		}
		return p
	}
	from = read(d.DateParts[0])
	if len(d.DateParts) > 1 {
		to = read(d.DateParts[1])
	}
	return from, to, from.y != 0
}

func anyInt(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case float64:
		return int(x)
	case json.Number:
		n, _ := x.Int64()
		return int(n)
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(x))
		return n
	}
	return 0
}

// dateText is a date that has no parts: its raw or literal text.
func dateText(d *csl.Date) string {
	if d == nil {
		return ""
	}
	if d.Raw != "" {
		return d.Raw
	}
	return d.Literal
}

// formatISO is p as yyyy, yyyy-mm or yyyy-mm-dd. A month above 12 is a
// season, which has no place there: the year alone.
func formatISO(p ymd) string {
	s := fmt.Sprintf("%04d", p.y)
	if p.m > 0 && p.m <= 12 {
		s += fmt.Sprintf("-%02d", p.m)
		if p.d > 0 {
			s += fmt.Sprintf("-%02d", p.d)
		}
	}
	return s
}

// formatEDTF is a CSL date as BibLaTeX writes it: ISO, a range with "/",
// or its text when it has no parts.
func formatEDTF(d *csl.Date) string {
	from, to, ok := dateParts(d)
	if !ok {
		return dateText(d)
	}
	if to.y != 0 {
		return formatISO(from) + "/" + formatISO(to)
	}
	return formatISO(from)
}

// formatRISDate is p as RIS writes it: "2019/06/10/", "2019/06//",
// "2019///".
func formatRISDate(p ymd) string {
	s := fmt.Sprintf("%04d/", p.y)
	if p.m > 0 {
		s += fmt.Sprintf("%02d", p.m)
	}
	s += "/"
	if p.d > 0 {
		s += fmt.Sprintf("%02d", p.d)
	}
	return s + "/"
}
