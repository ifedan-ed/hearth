package pim

import (
	"strings"
	"testing"
)

// An iPhone writes a birthday without a year as one in 1604, and says so.
func TestBirthdayWithoutAYear(t *testing.T) {
	c := mustCard(t, "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:u\r\nN:;Ann;;;\r\nFN:Ann\r\nBDAY;X-APPLE-OMIT-YEAR=1604:1604-06-15\r\nEND:VCARD\r\n")
	m := contactOf(c)
	if m.Birthday != "--06-15" {
		t.Fatalf("birthday %q", m.Birthday)
	}
	m.Note = "Met in June"
	applyContact(c, m)
	if out := string(c.encode()); !strings.Contains(out, "BDAY;X-APPLE-OMIT-YEAR=1604:1604-06-15") {
		t.Fatalf("the birthday changed:\n%s", out)
	}
	m.Birthday = "1990-06-15"
	applyContact(c, m)
	if got := contactOf(mustCard(t, string(c.encode()))).Birthday; got != "1990-06-15" {
		t.Fatalf("a new birthday reads back as %q", got)
	}
}

// What the form cannot show whole stays as it is when something else is
// edited.
func TestContactEditKeepsUnreadable(t *testing.T) {
	c := mustCard(t, "BEGIN:VCARD\r\nVERSION:4.0\r\nUID:u\r\nFN:Ann\r\nBDAY;VALUE=text:circa 1800\r\nORG:Navy;Computing;Laboratory\r\nEND:VCARD\r\n")
	m := contactOf(c)
	m.Note = "New"
	applyContact(c, m)
	for _, want := range []string{"BDAY;VALUE=text:circa 1800", "ORG:Navy;Computing;Laboratory"} {
		if out := string(c.encode()); !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
}

// A file from a Windows program starts with a byte order mark.
func TestVCardWithByteOrderMark(t *testing.T) {
	if _, err := parseVRaw([]byte("\ufeffBEGIN:VCARD\r\nVERSION:3.0\r\nFN:Ann\r\nEND:VCARD\r\n")); err != nil {
		t.Fatal(err)
	}
}
