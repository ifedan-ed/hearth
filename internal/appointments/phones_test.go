package appointments

import (
	"strings"
	"testing"
)

func TestParsePhone(t *testing.T) {
	for _, tt := range []struct{ typed, country, want string }{
		// With its own country, whatever the list says.
		{"+1 202 555 0142", "", "+1 202 555 0142"},
		{"+2348012345678", "GB", "+234 801 234 5678"},
		{"+44 (0)20 7946 0000", "", "+44 207 946 0000"},
		{"(+44) 20 7946 0000", "", "+44 207 946 0000"},
		{"0049 30 901820", "NG", "+49 3090 1820"},
		{"011 44 20 7946 0000", "US", "+44 207 946 0000"},
		{" +33\u00a01\u00a023\u00a045\u00a067\u00a089 ", "", "+33 123 456 789"},
		// As dialled inside the country chosen.
		{"0801 234 5678", "NG", "+234 801 234 5678"},
		{"020 7946 0000", "GB", "+44 207 946 0000"},
		{"(202) 555-0142", "US", "+1 202 555 0142"},
		{"1-202-555-0142", "CA", "+1 202 555 0142"},
		{"8 912 345-67-89", "RU", "+7 912 345 6789"},
		{"06 1 234 5678", "HU", "+36 1234 5678"},
		// These keep their first 0.
		{"06 698 12345", "IT", "+39 066 981 2345"},
		{"07 01 02 03 04", "CI", "+225 070 102 0304"},
		// The code typed without its +.
		{"234 801 234 5678", "NG", "+234 801 234 5678"},
		// Brazil's area 55 is not its code.
		{"55 99999 8888", "BR", "+55 559 9999 8888"},
	} {
		got, err := parsePhone(tt.typed, tt.country)
		if err != nil || got != tt.want {
			t.Errorf("%q in %q: %q, %v; want %q", tt.typed, tt.country, got, err, tt.want)
		}
	}
	for _, bad := range [][2]string{
		{"", "GB"}, {"call me", "GB"}, {"0801 234 5678", ""}, {"0801 234 5678", "XX"}, {"+999 123 4567", ""}, {"+44", ""},
		{"+1 102 555 0142", ""}, {"+1 202 555 01", ""}, {"0801 234", "NG"}, {"+44 20 7946 0000 0000 00", ""}, {"++442079460000", ""},
		{"12345\n6789", "GB"}, {"06 12 34 56", "FR"}, {"020 7946 00", "GB"}, {strings.Repeat("1", 41), "GB"},
	} {
		if got, err := parsePhone(bad[0], bad[1]); err == nil {
			t.Errorf("%q in %q taken as %q", bad[0], bad[1], got)
		}
	}
	if got := telURL("+44 207 946 0000"); got != "tel:+442079460000" {
		t.Error(got)
	}
}

// The tables: every country once with a code, and every zone's country
// one of them.
func TestPhoneTables(t *testing.T) {
	if len(countries) < 230 || len(byCode) != len(countries) || len(zoneCountry) < 400 {
		t.Fatalf("%d countries, %d codes, %d zones", len(countries), len(byCode), len(zoneCountry))
	}
	for _, c := range countries {
		if len(c.Code) != 2 || c.Dial == "" || c.Name == "" || c.max < c.min {
			t.Errorf("%+v", c)
		}
	}
	// Countries that share a code know their lengths together or not at
	// all: one without would let any length through for the others.
	for _, c := range countries {
		for _, d := range countries {
			if c.Dial == d.Dial && (c.max == 0) != (d.max == 0) {
				t.Errorf("%s has a length and %s, also +%s, has none", c.Name, d.Name, c.Dial)
			}
		}
	}
	for z, c := range zoneCountry {
		if _, ok := byCode[c]; !ok {
			t.Errorf("%s is in %s, which has no calling code", z, c)
		}
	}
	for z, want := range map[string]string{"Africa/Lagos": "NG", "Asia/Calcutta": "IN", "Asia/Kolkata": "IN", "Europe/Oslo": "NO", "Europe/Kiev": "UA"} {
		if zoneCountry[z] != want {
			t.Errorf("%s: %q", z, zoneCountry[z])
		}
	}
}
