package appointments

// Phone numbers as bookers type them, kept in international form
// (E.123: "+234 801 234 5678"), so the number can be called from
// anywhere. A number that starts with + (or 00) says its own country and
// is taken as it is; otherwise the country chosen beside the field says
// it, and the digit people dial first inside their country (the 0 of
// 0801...) is left out. Checked here only, against two small tables:
// no lookup service hears of anyone's number.

import (
	_ "embed"
	"sort"
	"strconv"
	"strings"

	"hearth/internal/fault"
)

//go:embed countries.txt
var countriesTxt string

//go:embed zones.txt
var zonesTxt string

// country is one choice of the phone field's country list.
type country struct {
	Code, Dial, Name string
	// min and max national digits; 0: not known here.
	min, max int
}

// Label is how the list names it: "Nigeria (+234)".
func (c country) Label() string { return c.Name + " (+" + c.Dial + ")" }

var (
	countries []country
	byCode    = map[string]country{}
	// dials is every calling code, longest first.
	dials []string
	// zoneCountry is a time zone's country.
	zoneCountry = map[string]string{}
)

func init() {
	seen := map[string]bool{}
	for line := range strings.Lines(countriesTxt) {
		f := strings.Split(strings.TrimSpace(line), "|")
		if len(f) != 4 {
			continue
		}
		c := country{Code: f[0], Dial: f[1], Name: f[3]}
		low, high, ranged := strings.Cut(f[2], "-")
		c.min, _ = strconv.Atoi(low)
		c.max = c.min
		if ranged {
			c.max, _ = strconv.Atoi(high)
		}
		countries = append(countries, c)
		byCode[c.Code] = c
		if !seen[c.Dial] {
			seen[c.Dial] = true
			dials = append(dials, c.Dial)
		}
	}
	sort.SliceStable(dials, func(i, j int) bool { return len(dials[i]) > len(dials[j]) })
	for line := range strings.Lines(zonesTxt) {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] == "#" {
			continue
		}
		for _, z := range f[1:] {
			zoneCountry[z] = f[0]
		}
	}
}

var (
	errPhone        = fault.Invalid("phone", "Enter a phone number with area or country code")
	errPhoneCountry = fault.Invalid("phone", "Choose the country of the number, or start it with + and the country code")
)

// zeroKept are the countries whose numbers keep their first 0 abroad.
const zeroKept = " IT SM VA CG CI BF BJ NE "

// parsePhone reads a number as typed, with the country chosen beside it
// ("" for none), and gives its international form.
func parsePhone(typed, chosen string) (string, error) {
	typed = strings.TrimSpace(typed)
	if typed == "" || len(typed) > 40 {
		return "", errPhone
	}
	if strings.HasPrefix(typed, "(+") {
		typed = strings.Replace(typed[1:], ")", "", 1)
	}
	// "+44 (0)20 7946 0000": the 0 in brackets is for callers inside.
	plus := strings.HasPrefix(typed, "+")
	if plus {
		typed = strings.Replace(typed, "(0)", "", 1)
	}
	var b strings.Builder
	for i, c := range typed {
		switch {
		case c >= '0' && c <= '9':
			b.WriteRune(c)
		case i == 0 && c == '+', strings.ContainsRune(" ()-./\u00a0\u2010\u2011\u2013", c):
		default:
			return "", errPhone
		}
	}
	digits := b.String()
	c, picked := byCode[chosen]
	switch {
	case plus:
	case strings.HasPrefix(digits, "00"):
		digits, plus = digits[2:], true
	case picked && c.Dial == "1" && strings.HasPrefix(digits, "011"):
		digits, plus = digits[3:], true
	case !picked:
		return "", errPhoneCountry
	}
	if !plus {
		digits = c.Dial + c.national(digits)
	}
	return international(digits)
}

// national is a number as dialled inside c without what is dialled first
// there. One written with its country code but no + is understood too,
// when it is too long to be a number of c without it.
func (c country) national(d string) string {
	if rest, ok := strings.CutPrefix(d, c.Dial); ok && c.max > 0 && len(d) > c.max && len(rest) >= c.min && len(rest) <= c.max {
		return rest
	}
	switch c.Code {
	case "RU", "KZ":
		if len(d) == 11 {
			return strings.TrimPrefix(d, "8")
		}
		return d
	case "BY":
		if len(d) == 11 {
			return strings.TrimPrefix(d, "80")
		}
		return d
	case "HU":
		return strings.TrimPrefix(d, "06")
	}
	if strings.Contains(zeroKept, " "+c.Code+" ") {
		return d
	}
	return strings.TrimPrefix(d, "0")
}

// international writes a whole number's digits (the country code first)
// as +CC and groups, or refuses what cannot be a number.
func international(digits string) (string, error) {
	dial := ""
	for _, d := range dials {
		if strings.HasPrefix(digits, d) {
			dial = d
			break
		}
	}
	n := digits[len(dial):]
	if dial == "" || len(n) < 4 || len(digits) < 7 || len(digits) > 15 {
		return "", errPhone
	}
	if dial == "1" && (n[0] < '2' || len(n) != 10 || n[3] < '2') {
		return "", errPhone
	}
	// The lengths known for the countries of this code (Russia and
	// Kazakhstan share theirs); one without a length takes any.
	fits, known := false, true
	for _, c := range countries {
		if c.Dial != dial {
			continue
		}
		known = known && c.max > 0
		fits = fits || len(n) >= c.min && len(n) <= c.max
	}
	if known && !fits {
		return "", errPhone
	}
	out := "+" + dial
	if dial == "1" {
		return out + " " + n[:3] + " " + n[3:6] + " " + n[6:], nil
	}
	// Threes, the last group three or four, as long numbers are read.
	for len(n) > 4 && len(n) != 8 {
		out, n = out+" "+n[:3], n[3:]
	}
	if len(n) == 8 {
		return out + " " + n[:4] + " " + n[4:], nil
	}
	return out + " " + n, nil
}

// telURL is a number as a tel: address.
func telURL(phone string) string {
	return "tel:" + strings.Map(func(r rune) rune {
		if r == '+' || r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, phone)
}
