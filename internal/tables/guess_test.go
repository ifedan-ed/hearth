package tables

import (
	"testing"
	"time"

	"hearth/internal/sheets"
)

// Numbers as people write them: groups of thousands either way, signs,
// accounting brackets, currency signs; codes with leading zeros, phone
// numbers and words are not numbers.
func TestParseNumber(t *testing.T) {
	for _, c := range []struct {
		in    string
		comma bool
		want  float64
		cur   string
		ok    bool
	}{
		{"12", false, 12, "", true}, {"-3.25", false, -3.25, "", true}, {"+7", false, 7, "", true},
		{"1,234,567.5", false, 1234567.5, "", true}, {"1 234", false, 1234, "", true}, {"1.234.567,5", true, 1234567.5, "", true},
		{"12,5", true, 12.5, "", true}, {"(42.10)", false, -42.1, "", true}, {"$1,200", false, 1200, "$", true},
		{"₦ 5,000.00", false, 5000, "₦", true}, {"12 €", false, 12, "€", true}, {"$-5", false, -5, "$", true},
		{"1.5E+3", false, 1500, "", true}, {"0.5", false, 0.5, "", true}, {"0", false, 0, "", true},
		{"12,5", false, 0, "", false}, {"1,23", false, 0, "", false}, {"007", false, 0, "", false},
		{"08031234567", false, 0, "", false}, {"12%", false, 0, "", false}, {"abc", false, 0, "", false},
		{"Inf", false, 0, "", false}, {"0x1p-2", false, 0, "", false}, {"-", false, 0, "", false}, {"1.2.3", false, 0, "", false},
	} {
		f, cur, ok := parseNumber(c.in, c.comma)
		if ok != c.ok || (ok && (f != c.want || cur != c.cur)) {
			t.Errorf("parseNumber(%q, %v) = %v %q %v, want %v %q %v", c.in, c.comma, f, cur, ok, c.want, c.cur, c.ok)
		}
	}
}

// Dates and times in the shapes spreadsheets and people write: ISO, day
// or month first, two-digit years, month names, clocks with seconds or
// AM/PM, RFC 3339 with its zone; 31 February is no date.
func TestParseDates(t *testing.T) {
	for in, want := range map[string]string{"2026-03-04": "2026-03-04", "2026/3/4": "2026-03-04", "04/03/2026": "2026-03-04",
		"4.3.26": "2026-03-04", "4 Mar 2026": "2026-03-04", "March 4, 2026": "2026-03-04", "04-Mar-26": "2026-03-04", "1/1/99": "1999-01-01"} {
		d, ok := parseDate(in, false)
		if !ok || d.Format("2006-01-02") != want {
			t.Errorf("parseDate(%q) = %v %v, want %s", in, d, ok, want)
		}
	}
	if d, ok := parseDate("03/04/2026", true); !ok || d.Format("2006-01-02") != "2026-03-04" {
		t.Errorf("month first: %v", d)
	}
	for _, bad := range []string{"31/02/2026", "2026-13-01", "tomorrow", "12", "1/2"} {
		if _, ok := parseDate(bad, false); ok {
			t.Errorf("parseDate(%q) took it", bad)
		}
	}
	for in, want := range map[string]string{"2026-11-20 09:30": "2026-11-20T09:30:00", "2026-11-20T09:30:15": "2026-11-20T09:30:15",
		"20/11/2026 9:30 PM": "2026-11-20T21:30:00", "20/11/2026": "2026-11-20T00:00:00"} {
		tm, zoned, ok := parseDateTime(in, false)
		if !ok || zoned || tm.Format("2006-01-02T15:04:05") != want {
			t.Errorf("parseDateTime(%q) = %v %v %v, want %s", in, tm, zoned, ok, want)
		}
	}
	if tm, zoned, ok := parseDateTime("2026-11-20T09:30:00+01:00", false); !ok || !zoned || tm.UTC().Hour() != 8 {
		t.Errorf("RFC 3339: %v %v %v", tm, zoned, ok)
	}
	if _, _, ok := parseDateTime("2026-11-20 25:00", false); ok {
		t.Error("hour 25 taken")
	}
}

// guessOf guesses a column from its texts.
func guessOf(comma bool, vals ...string) Guess {
	g := &guesser{}
	for _, v := range vals {
		g.add(sheets.Cell{Text: v}, comma)
	}
	return g.guess()
}

// Each kind is guessed only when every value fits it; an empty value says
// nothing; dates settle their order from a part over 12; repeated values
// make a choice; typed workbook cells are their kinds.
func TestGuessKinds(t *testing.T) {
	for _, c := range []struct {
		name string
		vals []string
		want string
	}{
		{"yes/no", []string{"Yes", "no", "", "TRUE", "y"}, "boolean"},
		{"0 and 1 are numbers", []string{"0", "1", "1"}, "number"},
		{"numbers", []string{"12", "1,234.5", "", "-3"}, "number"},
		{"currency", []string{"$12", "$1,200.50", "$0"}, "currency"},
		{"mixed signs are numbers", []string{"$12", "€3"}, "number"},
		{"codes keep their zeros", []string{"0123", "4567"}, "text"},
		{"long numbers keep their digits", []string{"1234567890123456789", "42"}, "text"},
		{"long fractions are numbers", []string{"3.3000000000000003", "1.5E+20"}, "number"},
		{"dates", []string{"2026-03-04", "04/03/2026", "13/01/2026"}, "date"},
		{"dates and times", []string{"2026-03-04", "2026-03-04 10:15"}, "datetime"},
		{"day and month both over 12 somewhere", []string{"13/01/2026", "01/13/2026"}, "text"},
		{"links", []string{"https://example.org/a", "http://example.net"}, "url"},
		{"emails", []string{"ada@example.org", "ben@example.net"}, "email"},
		{"a choice", []string{"Open", "Closed", "Open", "Open", "Closed", "Done"}, "choice"},
		{"too few repeats for a choice", []string{"Oak", "Pine", "Ash"}, "text"},
		{"long text", []string{"short", "a\nsecond line"}, "note"},
		{"nothing", []string{"", " "}, "text"},
	} {
		if got := guessOf(false, c.vals...); got.Kind != c.want {
			t.Errorf("%s: %q guessed %s, want %s", c.name, c.vals, got.Kind, c.want)
		}
	}
	if g := guessOf(false, "03/04/2026", "12/25/2026"); g.Kind != "date" || !g.MonthFirst {
		t.Errorf("month first from 12/25: %+v", g)
	}
	if g := guessOf(false, "Open", "Closed", "Open", "Closed"); len(g.Choices) != 2 || g.Choices[0] != "Open" {
		t.Errorf("choices in the order first seen: %+v", g)
	}
	if g := guessOf(true, "1,5", "2.000,25"); g.Kind != "number" {
		t.Errorf("decimal comma: %+v", g)
	}
	if g := guessOf(false, "₦1,000", "₦250"); g.Currency != "NGN" {
		t.Errorf("naira: %+v", g)
	}
	g := &guesser{}
	g.add(sheets.Cell{Kind: sheets.Number, Num: 3}, false)
	g.add(sheets.Cell{Kind: sheets.Number, Num: 4.5}, false)
	if g.guess().Kind != "number" {
		t.Errorf("typed numbers: %+v", g.guess())
	}
	g = &guesser{}
	g.add(sheets.Cell{Kind: sheets.Date, Time: time.Now()}, false)
	g.add(sheets.Cell{Kind: sheets.DateTime, Time: time.Now()}, false)
	if g.guess().Kind != "datetime" {
		t.Errorf("a date beside a date and time: %+v", g.guess())
	}
}

// Reading a cell as a kind: what fits is its value as the column takes
// it; what does not is told; a time with no zone is the reader's.
func TestReadCells(t *testing.T) {
	lagos, _ := time.LoadLocation("Africa/Lagos")
	o := readOpts{loc: lagos, choices: []string{"Open", "Closed"}}
	for _, c := range []struct {
		cell sheets.Cell
		kind string
		want any
		ok   bool
	}{
		{sheets.Cell{Text: "1,234.5"}, "number", 1234.5, true},
		{sheets.Cell{Kind: sheets.Number, Num: 7}, "number", 7.0, true},
		{sheets.Cell{Text: "seven"}, "number", nil, false},
		{sheets.Cell{Text: "open"}, "choice", "Open", true},
		{sheets.Cell{Text: "OPEN 2"}, "choice", "OPEN 2", true},
		{sheets.Cell{Text: "Yes"}, "boolean", true, true},
		{sheets.Cell{Text: "0"}, "boolean", false, true},
		{sheets.Cell{Kind: sheets.Number, Num: 2}, "boolean", nil, false},
		{sheets.Cell{Text: "04/03/2026"}, "date", "2026-03-04", true},
		{sheets.Cell{Kind: sheets.Date, Time: time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC)}, "date", "2026-03-04", true},
		{sheets.Cell{Text: "2026-11-20 09:30"}, "datetime", "2026-11-20T08:30:00Z", true},
		{sheets.Cell{Kind: sheets.DateTime, Time: time.Date(2026, 11, 20, 9, 30, 0, 0, time.UTC)}, "datetime", "2026-11-20T08:30:00Z", true},
		{sheets.Cell{Text: "2026-11-20T09:30:00Z"}, "datetime", "2026-11-20T09:30:00Z", true},
		{sheets.Cell{Kind: sheets.Number, Num: 12.5}, "text", "12.5", true},
		{sheets.Cell{Kind: sheets.Bool, Bool: true}, "text", "Yes", true},
		{sheets.Cell{Text: "  "}, "number", nil, true},
	} {
		got, ok := read(c.cell, c.kind, o)
		if ok != c.ok || got != c.want {
			t.Errorf("read(%+v, %s) = %v %v, want %v %v", c.cell, c.kind, got, ok, c.want, c.ok)
		}
	}
	got, _ := read(sheets.Cell{Text: "Red, Blue ,, Green"}, "multichoice", o)
	if l, _ := got.([]any); len(l) != 3 || l[1] != "Blue" {
		t.Errorf("multiple choice: %v", got)
	}
	for _, c := range []sheets.Cell{{Text: "hello"}, {Kind: sheets.Number, Num: -2.5}, {Kind: sheets.Bool, Bool: true},
		{Kind: sheets.Date, Time: time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC)}, {Kind: sheets.DateTime, Time: time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)}, {}} {
		if back := decodeCell(encodeCells([]sheets.Cell{c, {Text: "x"}})[0]); back.Kind != c.Kind || cellString(back) != cellString(c) {
			t.Errorf("staged %+v came back %+v", c, back)
		}
	}
}
