package pim

import (
	"strings"
	"testing"
)

// Saving a contact changes what was changed: a second note, title or
// nickname line stays, a list of nicknames stays a list, and a line end of
// any kind in a field leaves the card readable.
func TestContactEditKeepsSecondLines(t *testing.T) {
	c := mustCard(t, "BEGIN:VCARD\r\nVERSION:4.0\r\nUID:u\r\nFN:Ada\r\nNICKNAME:Addy,Countess\r\nTITLE:Writer\r\nTITLE:Mathematician\r\nNOTE:First\r\nNOTE:Second\r\nEND:VCARD\r\n")
	m := contactOf(c)
	m.Note = "One\rtwo"
	applyContact(c, m)
	out := string(c.encode())
	for _, want := range []string{"NICKNAME:Addy,Countess\r\n", "TITLE:Writer\r\nTITLE:Mathematician\r\n", `NOTE:One\ntwo` + "\r\nNOTE:Second\r\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	m = contactOf(mustCard(t, out))
	m.Nickname, m.Note = "Addy,Countess,Enchantress", ""
	applyContact(c, m)
	if out = string(c.encode()); !strings.Contains(out, "NICKNAME:Addy,Countess,Enchantress\r\n") || strings.Contains(out, "NOTE") {
		t.Errorf("after the second change:\n%s", out)
	}
}

// A number taken over from another card keeps its label, though the target
// has the same label on a number of its own; the label of a number the
// target already has is not taken.
func TestMergeKeepsLabels(t *testing.T) {
	head := "BEGIN:VCARD\r\nVERSION:3.0\r\nFN:Ada\r\nN:;Ada;;;\r\n"
	target := mustCard(t, head+"UID:a\r\nitem1.TEL:+1 555 0100\r\nitem1.X-ABLabel:Boat\r\nEND:VCARD\r\n")
	mergeInto(target, mustCard(t, head+"UID:b\r\nitem1.TEL:+1 555 0199\r\nitem1.X-ABLabel:Boat\r\nitem2.TEL:+1 555 0100\r\nitem2.X-ABLabel:Old boat\r\nEND:VCARD\r\n"))
	label := map[string]string{}
	for _, l := range target.get("X-ABLABEL") {
		label[l.Group] = l.Value
	}
	tels := target.get("TEL")
	if len(tels) != 2 || len(label) != 2 {
		t.Fatalf("%d numbers, labels %v:\n%s", len(tels), label, target.encode())
	}
	for _, l := range tels {
		if label[l.Group] != "Boat" {
			t.Errorf("%s has the label %q", l.Value, label[l.Group])
		}
	}
}
