package tables

import (
	"math"
	"net/mail"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/sheets"
)

// An import's reading of cells (step T3): what kind each column of a file
// is, guessed from every value as the file is staged, and each cell read
// as the value its column takes. Both are pure, so they are tested on
// their own (guess_test.go) and run at the speed of the file.

// Guess is a column's kind as guessed from its values, with what reading
// its cells needs.
type Guess struct {
	Kind string `json:"kind" enum:"text,note,number,currency,boolean,date,datetime,choice,url,email"`
	// Choices are a choice column's values, in the order first seen.
	Choices []string `json:"choices,omitempty"`
	// MonthFirst: dates written 03/04/2026 are 4 March (as in the United
	// States); otherwise the day comes first.
	MonthFirst bool `json:"monthFirst,omitempty"`
	// Currency is a currency column's ISO code, from the sign its values
	// carry.
	Currency string `json:"currency,omitempty"`
}

// ImportKinds are the kinds a file's column may be imported as: every
// kind whose value is in the cell itself (a person, a lookup or a
// calculation is not).
var ImportKinds = []string{"text", "note", "number", "currency", "boolean", "date", "datetime", "choice", "multichoice", "url",
	"email", "phone", "rating"}

// choiceMax is the most values a column may have and be guessed a
// choice; each must come at least twice on average.
const choiceMax = 12

// guesser watches one column's values as they are read.
type guesser struct {
	filled int
	// not*: a value was seen that the kind cannot take.
	notBool, notNum, notDate, notDateTime, notURL, notEmail bool
	// A d/m/y or m/d/y date was seen that only that order reads.
	dayFirstOnly, monthFirstOnly bool
	currency                     string // the one currency sign seen; "-" for none or several
	long                         bool   // a value too long for one line of text, or with a line break
	values                       []string
	tooMany                      bool
}

// add takes one cell of the column (empty cells say nothing).
func (g *guesser) add(c sheets.Cell, decimalComma bool) {
	s := cellString(c)
	if strings.TrimSpace(s) == "" {
		return
	}
	g.filled++
	switch c.Kind {
	case sheets.Number:
		g.notBool, g.notDate, g.notDateTime, g.notURL, g.notEmail = true, true, true, true, true
		g.currency = "-"
	case sheets.Bool:
		g.notNum, g.notDate, g.notDateTime, g.notURL, g.notEmail = true, true, true, true, true
	case sheets.Date, sheets.DateTime:
		g.notBool, g.notNum, g.notURL, g.notEmail = true, true, true, true
		if c.Kind == sheets.DateTime {
			g.notDate = true
		}
	default:
		g.text(strings.TrimSpace(s), decimalComma)
	}
	if !g.tooMany {
		v := strings.TrimSpace(s)
		found := false
		for _, x := range g.values {
			if x == v {
				found = true
				break
			}
		}
		if !found {
			if len(g.values) == choiceMax || len([]rune(v)) > 60 {
				g.tooMany, g.values = true, nil
			} else {
				g.values = append(g.values, v)
			}
		}
	}
}

// tooLong says whether a number written out has more than 15 digits
// before its point: an account, a card, a tracking number, which a number
// column would round (as one with a leading zero, it is text).
func tooLong(f float64, s string) bool {
	return math.Abs(f) >= 1e15 && !strings.ContainsAny(s, "eE")
}

// text weighs a text cell against each kind.
func (g *guesser) text(s string, decimalComma bool) {
	if len([]rune(s)) > 255 || strings.ContainsAny(s, "\n\r") {
		g.long = true
	}
	if _, ok := parseBool(s, false); !ok {
		g.notBool = true
	}
	if !g.notNum {
		if f, cur, ok := parseNumber(s, decimalComma); !ok || tooLong(f, s) {
			g.notNum = true
		} else if g.currency == "" {
			g.currency = cur
			if cur == "" {
				g.currency = "-"
			}
		} else if g.currency != cur {
			g.currency = "-"
		}
	}
	if !g.notDate || !g.notDateTime {
		order, hasTime, ok := dateShape(s)
		switch {
		case !ok:
			g.notDate, g.notDateTime = true, true
		default:
			if hasTime {
				g.notDate = true
			}
			switch order {
			case dayFirst:
				g.dayFirstOnly = true
			case monthFirst:
				g.monthFirstOnly = true
			}
			if g.dayFirstOnly && g.monthFirstOnly {
				g.notDate, g.notDateTime = true, true
			}
		}
	}
	if !g.notURL && !webLike(s) {
		g.notURL = true
	}
	if !g.notEmail {
		if a, err := mail.ParseAddress(s); err != nil || a.Address != s {
			g.notEmail = true
		}
	}
}

// guess is the column's kind from what was seen.
func (g *guesser) guess() Guess {
	switch {
	case g.filled == 0:
		return Guess{Kind: "text"}
	case !g.notBool:
		return Guess{Kind: "boolean"}
	case !g.notNum && currencyCodes[g.currency] != "":
		return Guess{Kind: "currency", Currency: currencyCodes[g.currency]}
	case !g.notNum:
		return Guess{Kind: "number"}
	case !g.notDate:
		return Guess{Kind: "date", MonthFirst: g.monthFirstOnly}
	case !g.notDateTime:
		return Guess{Kind: "datetime", MonthFirst: g.monthFirstOnly}
	case !g.notURL:
		return Guess{Kind: "url"}
	case !g.notEmail:
		return Guess{Kind: "email"}
	case g.long:
		return Guess{Kind: "note"}
	case !g.tooMany && g.filled >= 4 && g.filled >= 2*len(g.values):
		return Guess{Kind: "choice", Choices: append([]string(nil), g.values...)}
	}
	return Guess{Kind: "text"}
}

// fits says whether a cell is read as a value of the guess (empty cells
// fit everything): a first row that does not fit is a header.
func fits(c sheets.Cell, g Guess, decimalComma bool) bool {
	if strings.TrimSpace(cellString(c)) == "" {
		return true
	}
	_, ok := read(c, g.Kind, readOpts{decimalComma: decimalComma, monthFirst: g.MonthFirst, loc: time.UTC, choices: g.Choices})
	return ok
}

// ------------------------------------------------------------- reading --

// readOpts is how one column's cells are read.
type readOpts struct {
	decimalComma bool
	monthFirst   bool
	loc          *time.Location // the zone of a time with none of its own
	choices      []string       // the column's own, for a choice written in another case
}

// read is a cell as the value a column of kind takes (what
// cols.CheckValue checks next), or false when the cell cannot be one.
// Empty cells are nil.
func read(c sheets.Cell, kind string, o readOpts) (any, bool) {
	s := strings.TrimSpace(cellString(c))
	if s == "" {
		return nil, true
	}
	switch kind {
	case "number", "currency", "rating":
		switch c.Kind {
		case sheets.Number:
			return c.Num, true
		case sheets.Text:
			if f, _, ok := parseNumber(s, o.decimalComma); ok {
				return f, true
			}
		}
		return nil, false
	case "boolean":
		switch c.Kind {
		case sheets.Bool:
			return c.Bool, true
		case sheets.Number:
			if c.Num == 0 || c.Num == 1 {
				return c.Num == 1, true
			}
		case sheets.Text:
			if b, ok := parseBool(s, true); ok {
				return b, true
			}
		}
		return nil, false
	case "date":
		switch c.Kind {
		case sheets.Date:
			return c.Time.Format("2006-01-02"), true
		case sheets.DateTime:
			if h, m, sec := c.Time.Clock(); h == 0 && m == 0 && sec == 0 {
				return c.Time.Format("2006-01-02"), true
			}
		case sheets.Text:
			if d, ok := parseDate(s, o.monthFirst); ok {
				return d.Format("2006-01-02"), true
			}
		}
		return nil, false
	case "datetime":
		var wall time.Time
		switch c.Kind {
		case sheets.Date, sheets.DateTime:
			wall = c.Time
		case sheets.Text:
			if t, zoned, ok := parseDateTime(s, o.monthFirst); !ok {
				return nil, false
			} else if zoned {
				return t.UTC().Format(time.RFC3339), true
			} else {
				wall = t
			}
		default:
			return nil, false
		}
		t := time.Date(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), wall.Second(), 0, o.loc)
		return t.UTC().Format(time.RFC3339), true
	case "multichoice":
		var out []any
		for _, p := range strings.Split(s, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, asChoice(p, o.choices))
			}
		}
		return out, true
	case "choice":
		return asChoice(s, o.choices), true
	}
	return s, true
}

// asChoice is a value as the column spells it, when only the case of its
// letters differs ("open" beside "Open"); otherwise the value itself.
func asChoice(s string, choices []string) string {
	if slices.Contains(choices, s) {
		return s
	}
	low := strings.ToLower(s)
	for _, c := range choices {
		if strings.ToLower(c) == low {
			return c
		}
	}
	return s
}

// cellString is a cell as text: numbers as written, yes/no, ISO dates,
// times to the second when they have seconds.
func cellString(c sheets.Cell) string {
	switch c.Kind {
	case sheets.Number:
		return strconv.FormatFloat(c.Num, 'f', -1, 64)
	case sheets.Bool:
		if c.Bool {
			return "Yes"
		}
		return "No"
	case sheets.Date:
		return c.Time.Format("2006-01-02")
	case sheets.DateTime:
		return clockText(c.Time)
	}
	return c.Text
}

// clockText is a date and time to the minute, or to the second when it
// has seconds.
func clockText(t time.Time) string {
	if t.Second() != 0 {
		return t.Format("2006-01-02 15:04:05")
	}
	return t.Format("2006-01-02 15:04")
}

// parseBool reads yes or no in the words spreadsheets and forms use;
// digits (1, 0) only when asked (a column of 0s and 1s is guessed a
// number, but a yes/no column takes them).
func parseBool(s string, digits bool) (bool, bool) {
	switch strings.ToLower(s) {
	case "yes", "y", "true", "on", "✓", "✔":
		return true, true
	case "no", "n", "false", "off":
		return false, true
	case "1":
		return true, digits
	case "0":
		return false, digits
	}
	return false, false
}

// currencySigns are the signs a number may carry before or after it.
const currencySigns = "$€£¥₦₹₩₽₺₫₱₵"

// currencyCodes are the signs' currencies, for a column of them ($ is
// taken as the US dollar's, the most written).
var currencyCodes = map[string]string{"$": "USD", "€": "EUR", "£": "GBP", "¥": "JPY", "₦": "NGN", "₹": "INR", "₩": "KRW",
	"₽": "RUB", "₺": "TRY", "₫": "VND", "₱": "PHP", "₵": "GHS"}

var plainNumber = regexp.MustCompile(`^\d+(\.\d+)?([eE][+-]?\d+)?$`)

// parseNumber reads a number as people write them in spreadsheets: a sign
// or accounting brackets, a currency sign (answered as cur), groups of
// thousands (1,234,567.5, or 1.234.567,5 with decimalComma; spaces too).
// A number with a leading zero (01234) is a code, not a number, so a
// column of them stays text and keeps its zeros.
func parseNumber(s string, decimalComma bool) (f float64, cur string, ok bool) {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\u00a0", " "), "\u202f", " ")
	neg := false
	if strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") {
		neg, s = true, strings.TrimSpace(s[1:len(s)-1])
	}
	if strings.HasPrefix(s, "-") || strings.HasPrefix(s, "+") {
		neg, s = neg != (s[0] == '-'), strings.TrimSpace(s[1:])
	}
	for _, r := range currencySigns {
		sign := string(r)
		if strings.HasPrefix(s, sign) {
			cur, s = sign, strings.TrimSpace(strings.TrimPrefix(s, sign))
			break
		}
		if strings.HasSuffix(s, sign) {
			cur, s = sign, strings.TrimSpace(strings.TrimSuffix(s, sign))
			break
		}
	}
	if !neg && strings.HasPrefix(s, "-") { // $-5
		neg, s = true, s[1:]
	}
	group, dec := ",", "."
	if decimalComma {
		group, dec = ".", ","
	}
	whole, frac, hasFrac := strings.Cut(s, dec)
	if strings.Contains(whole, group) || strings.Contains(whole, " ") {
		parts := strings.FieldsFunc(whole, func(r rune) bool { return string(r) == group || r == ' ' })
		if len(parts) < 2 || len(parts[0]) > 3 {
			return 0, "", false
		}
		for _, p := range parts[1:] {
			if len(p) != 3 {
				return 0, "", false
			}
		}
		whole = strings.Join(parts, "")
	}
	n := whole
	if hasFrac {
		n += "." + frac
	}
	if !plainNumber.MatchString(n) || (len(whole) > 1 && whole[0] == '0') {
		return 0, "", false
	}
	f, err := strconv.ParseFloat(n, 64)
	if err != nil || math.IsInf(f, 0) {
		return 0, "", false
	}
	if neg {
		f = -f
	}
	return f, cur, true
}

// webLike says whether a text is an http(s) address (a hyperlink column's).
func webLike(s string) bool {
	l := strings.ToLower(s)
	return (strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "https://")) && !strings.ContainsAny(s, " \t") && len(s) > 10
}

// The order a numeric date's day and month come in.
type order uint8

const (
	eitherOrder order = iota // ISO, a named month, or both parts 12 or less
	dayFirst
	monthFirst
)

var (
	isoDate     = regexp.MustCompile(`^(\d{4})[-/.](\d{1,2})[-/.](\d{1,2})$`)
	numericDate = regexp.MustCompile(`^(\d{1,2})[-/.](\d{1,2})[-/.](\d{2}|\d{4})$`)
	// Dates with the month's name, as spreadsheets and people write them.
	namedDates = []string{"2 Jan 2006", "2 January 2006", "Jan 2, 2006", "January 2, 2006", "Jan 2 2006", "January 2 2006",
		"02-Jan-2006", "2-Jan-2006", "02-Jan-06", "2-Jan-06", "Mon, 2 Jan 2006", "Monday, January 2, 2006", "Monday, 2 January 2006"}
	clocks = []string{"15:04", "15:04:05", "15:04:05.000", "3:04 PM", "3:04:05 PM", "3:04PM", "3:04 pm", "3:04pm", "3 PM", "3PM"}
)

// dateShape says whether a text is a date (with a time of day, or not),
// and which order its day and month must be in.
func dateShape(s string) (o order, hasTime, ok bool) {
	_, zoned, ok := parseDateTime(s, false)
	if !ok {
		_, zoned, ok = parseDateTime(s, true)
	}
	if !ok {
		return 0, false, false
	}
	d, clock := splitDateTime(s)
	return orderOf(d), zoned || clock != "", true
}

// orderOf is the order a numeric date's parts must be read in: the part
// over 12 is the day.
func orderOf(d string) order {
	m := numericDate.FindStringSubmatch(d)
	if m == nil {
		return eitherOrder
	}
	a, _ := strconv.Atoi(m[1])
	b, _ := strconv.Atoi(m[2])
	switch {
	case a > 12:
		return dayFirst
	case b > 12:
		return monthFirst
	}
	return eitherOrder
}

// parseDate reads a date: ISO (2026-03-04), numeric (04/03/2026, day
// first unless monthFirst; two-digit years in 1970 to 2069) or with the
// month's name.
func parseDate(s string, monthFirst bool) (time.Time, bool) {
	if m := isoDate.FindStringSubmatch(s); m != nil {
		return ymd(m[1], m[2], m[3])
	}
	if m := numericDate.FindStringSubmatch(s); m != nil {
		y := m[3]
		if len(y) == 2 {
			n, _ := strconv.Atoi(y)
			if n < 70 {
				n += 2000
			} else {
				n += 1900
			}
			y = strconv.Itoa(n)
		}
		if monthFirst {
			return ymd(y, m[1], m[2])
		}
		return ymd(y, m[2], m[1])
	}
	for _, layout := range namedDates {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// ymd is a date from its parts, if it is one (31 February is not).
func ymd(y, m, d string) (time.Time, bool) {
	yy, _ := strconv.Atoi(y)
	mm, _ := strconv.Atoi(m)
	dd, _ := strconv.Atoi(d)
	t := time.Date(yy, time.Month(mm), dd, 0, 0, 0, 0, time.UTC)
	if t.Year() != yy || int(t.Month()) != mm || t.Day() != dd || yy < 1 {
		return time.Time{}, false
	}
	return t, true
}

// splitDateTime cuts a text into its date and its time of day, at a T or
// the first space after which a clock starts.
func splitDateTime(s string) (string, string) {
	if i := strings.IndexByte(s, 'T'); i == 10 {
		return s[:i], s[i+1:]
	}
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' && i+1 < len(s) && s[i+1] >= '0' && s[i+1] <= '9' && strings.ContainsAny(s[i+1:], ":") {
			if j := strings.IndexByte(s[i+1:], ' '); j < 0 || strings.Contains(s[i+1:i+1+j], ":") {
				return s[:i], strings.TrimSpace(s[i+1:])
			}
		}
	}
	return s, ""
}

// parseDateTime reads a date with or without a time of day: RFC 3339 with
// its zone (zoned), or a date and a clock in no zone (the wall time is
// given in UTC's fields, for the caller to place in its zone).
func parseDateTime(s string, monthFirst bool) (t time.Time, zoned, ok bool) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04Z07:00", "2006-01-02 15:04:05Z07:00", "2006-01-02 15:04Z07:00"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true, true
		}
	}
	d, clock := splitDateTime(s)
	day, ok := parseDate(d, monthFirst)
	if !ok {
		return time.Time{}, false, false
	}
	if clock == "" {
		return day, false, true
	}
	for _, layout := range clocks {
		if c, err := time.Parse(layout, clock); err == nil {
			return time.Date(day.Year(), day.Month(), day.Day(), c.Hour(), c.Minute(), c.Second(), 0, time.UTC), false, true
		}
	}
	return time.Time{}, false, false
}
