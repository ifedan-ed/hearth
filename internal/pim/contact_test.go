package pim

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

const appleCard = "BEGIN:VCARD\r\nVERSION:3.0\r\nPRODID:-//Apple Inc.//iPhone OS 18.0//EN\r\nN:Hopper;Grace;Brewster;Rear Adm.;\r\nFN:Grace Hopper\r\n" +
	"ORG:US Navy;Computing\r\nitem1.TEL;type=CELL;type=pref:+1 555 0100\r\nitem1.X-ABLabel:_$!<Mobile>!$_\r\nEMAIL;type=INTERNET;type=WORK:grace@navy.example\r\n" +
	"X-SOCIALPROFILE;type=twitter:x-apple:grace\r\nNOTE:Wrote the first compiler\\, A-0\\; loved nanoseconds.\\nSecond line\r\nCATEGORIES:Pioneers,Navy\r\n" +
	"BDAY;value=date:1906-12-09\r\nUID:grace-1\r\nEND:VCARD\r\n"

func mustCard(t *testing.T, s string) *vCardLines {
	t.Helper()
	cs, err := parseVRaw([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return cs[0]
}

// Folded lines are joined in every form programs write them, the encoding's
// name itself folded, and a large picture in the shortest lines in no time.
func TestUnfold(t *testing.T) {
	for in, want := range map[string]string{
		"":                          "",
		"A:1\r\n B:2\r\n\tc\nD:3\n": "A:1B:2c|D:3|",
		" x\ny":                     " x|y",
		"N;ENCODING=QUOTED-PRINTABLE:a=\n b=\n\nM:1=\n2":     "N;ENCODING=QUOTED-PRINTABLE:a b|M:1=|2",
		"N;ENCODING=QUOTED-\n printable:a==\n\nb\nM:2":       "N;ENCODING=QUOTED-printable:ab|M:2",
		"N:QUOTED-PRINTABLE=\nM;QUOTED-PRINTABLE=\n:x=\ny=3": "N:QUOTED-PRINTABLE=|M;QUOTED-PRINTABLE:xy=3",
	} {
		if got := strings.Join(unfold([]byte(in)), "|"); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	began := time.Now()
	if got := unfold([]byte("PHOTO:" + strings.Repeat("\n abcd", 2_000_000))); len(got) != 1 || len(got[0]) != 6+8_000_000 {
		t.Fatalf("%d lines", len(got))
	}
	if took := time.Since(began); took > 20*time.Second {
		t.Errorf("took %s", took)
	}
}

// A card read into the model has every field, escapes undone.
func TestContactRead(t *testing.T) {
	m := contactOf(mustCard(t, appleCard))
	if m.FN != "Grace Hopper" || m.Name.Given != "Grace" || m.Name.Prefix != "Rear Adm." || m.Org != "US Navy" || m.Department != "Computing" {
		t.Fatalf("%+v", m)
	}
	if m.Note != "Wrote the first compiler, A-0; loved nanoseconds.\nSecond line" {
		t.Fatalf("note %q", m.Note)
	}
	if len(m.Phones) != 1 || m.Phones[0].Type != "mobile" || len(m.Emails) != 1 || m.Emails[0].Type != "work" {
		t.Fatalf("%+v %+v", m.Phones, m.Emails)
	}
	if strings.Join(m.Groups, "|") != "Pioneers|Navy" || m.Birthday != "1906-12-09" {
		t.Fatalf("%v %s", m.Groups, m.Birthday)
	}
}

// Editing one field rewrites only that field: Apple's labels, social
// profiles and the phone's parameters stay as they were.
func TestContactEditKeepsTheRest(t *testing.T) {
	c := mustCard(t, appleCard)
	m := contactOf(c)
	m.Title = "Admiral"
	m.Emails = append(m.Emails, Typed{Type: "home", Value: "grace@home.example"})
	m.Groups = []string{"Pioneers", "Navy, Retired"}
	applyContact(c, m)
	out := string(c.encode())
	for _, want := range []string{"item1.TEL;type=CELL;type=pref:+1 555 0100", "item1.X-ABLabel:_$!<Mobile>!$_", "X-SOCIALPROFILE;type=twitter:x-apple:grace",
		"EMAIL;type=INTERNET;type=WORK:grace@navy.example", "EMAIL;TYPE=HOME:grace@home.example", "TITLE:Admiral", `CATEGORIES:Pioneers,Navy\, Retired`,
		`NOTE:Wrote the first compiler\, A-0\; loved nanoseconds.\nSecond line`} {
		if !strings.Contains(unfoldString(out), want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	// And it reads back the same.
	back := contactOf(mustCard(t, out))
	if back.Title != "Admiral" || len(back.Emails) != 2 || strings.Join(back.Groups, "|") != "Pioneers|Navy, Retired" || back.Note != m.Note {
		t.Fatalf("%+v", back)
	}
}

func unfoldString(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n ", ""), "\r\n", "\n")
}

// Long lines (a photo) are folded at 75 octets, never inside a character.
func TestFolding(t *testing.T) {
	c := newCardLines("u")
	c.setText("NOTE", strings.Repeat("Grüße ", 40))
	for _, line := range strings.Split(string(c.encode()), "\r\n") {
		if len(line) > 75 {
			t.Fatalf("a line of %d octets", len(line))
		}
		if !utf8.ValidString(line) {
			t.Fatalf("a character cut in two: %q", line)
		}
	}
	if contactOf(mustCard(t, string(c.encode()))).Note != strings.Repeat("Grüße ", 40) {
		t.Fatal("did not read back")
	}
}

// vCard 2.1, as old Android phones export it: bare types, quoted-printable.
func TestUpgrade21(t *testing.T) {
	c := mustCard(t, "BEGIN:VCARD\r\nVERSION:2.1\r\nN;CHARSET=UTF-8;ENCODING=QUOTED-PRINTABLE:M=C3=BCller;J=C3=BCrgen;;;\r\n"+
		"TEL;CELL;PREF:0151 234\r\nNOTE;ENCODING=QUOTED-PRINTABLE:line one=0D=0A=\r\nline two\r\nEND:VCARD\r\n")
	c.upgrade21()
	m := contactOf(c)
	if c.version() != "3.0" || m.Name.Family != "Müller" || m.Name.Given != "Jürgen" || m.Phones[0].Type != "mobile" || m.Note != "line one\nline two" {
		t.Fatalf("%+v %q", m, m.Note)
	}
}

func TestPhotoBothVersions(t *testing.T) {
	jpeg := []byte{0xff, 0xd8, 0xff, 0xe0, 1, 2, 3}
	for _, v := range []string{"3.0", "4.0"} {
		c := newCardLines("u")
		c.set("VERSION", []vLine{{Name: "VERSION", Value: v}})
		setPhoto(c, jpeg)
		back := mustCard(t, string(c.encode()))
		if string(photoBytes(back)) != string(jpeg) {
			t.Fatalf("%s: photo did not survive", v)
		}
	}
}

func TestMergeLines(t *testing.T) {
	a := mustCard(t, "BEGIN:VCARD\r\nVERSION:4.0\r\nUID:a\r\nFN:Ada Lovelace\r\nTEL:+44 20 7946 0001\r\nEMAIL:ada@example.org\r\nCATEGORIES:Maths\r\nNOTE:Countess\r\nEND:VCARD\r\n")
	b := mustCard(t, "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:b\r\nFN:A. Lovelace\r\nTEL:020 7946 0001\r\nEMAIL:ADA@example.org\r\nEMAIL:ada@analytical.example\r\n"+
		"CATEGORIES:Engines\r\nNOTE:Wrote the first program\r\nBDAY:1815-12-10\r\nX-FOO:bar\r\nEND:VCARD\r\n")
	mergeInto(a, b)
	m := contactOf(a)
	if m.FN != "Ada Lovelace" || len(m.Phones) != 1 || len(m.Emails) != 2 || strings.Join(m.Groups, ",") != "Maths,Engines" ||
		m.Note != "Countess\n\nWrote the first program" || m.Birthday != "1815-12-10" || a.first("X-FOO") == nil {
		t.Fatalf("%+v", m)
	}
}

func TestSimilarNames(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"Grace Hopper", "Hopper Grace", true}, {"Jonathan Smith", "Jonathon Smith", true}, {"Ann", "Anna", false}, {"Bob Lee", "Rob Lee", true}, {"Ada", "Eva", false}} {
		if got := similarNames(foldKey(c.a), foldKey(c.b)); got != c.want {
			t.Errorf("%s / %s: %v", c.a, c.b, got)
		}
	}
	if phoneKey("+49 (151) 234-56789") != phoneKey("0151 23456789") {
		t.Error("phone keys differ")
	}
}
