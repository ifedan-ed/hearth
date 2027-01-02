package signing

import (
	"bytes"
	"image"
	"image/png"
	"net/mail"
	"strings"
	"testing"
	"time"

	"hearth/internal/files"
	hmail "hearth/internal/mail"
)

// A date field gets the day where the signer is, and UTC's when the page
// says no day or one that is no place's today.
func TestSignedDay(t *testing.T) {
	now := time.Date(2027, 1, 1, 1, 30, 0, 0, time.UTC) // the evening of the 31st in the Americas
	for said, want := range map[string]string{
		"2026-12-31": "2026-12-31", "2027-01-01": "2027-01-01", "2027-01-02": "2027-01-02",
		"": "2027-01-01", "2026-12-30": "2027-01-01", "2027-01-03": "2027-01-01", "31/12/2026": "2027-01-01",
	} {
		if got := signedDay(said, now); got != want {
			t.Errorf("signedDay(%q) = %s, want %s", said, got, want)
		}
	}
}

func TestInitials(t *testing.T) {
	for in, want := range map[string]string{"Jane Q. Example": "JQE", "ann": "A", " élodie  durand ": "ÉD", "": ""} {
		if got := initialsOf(in); got != want {
			t.Errorf("initialsOf(%q) = %q, want %q", in, got, want)
		}
	}
}

// Link tokens are stable per signer (they are mailed again, never
// stored), differ between signers and between keys.
func TestLinkTokens(t *testing.T) {
	a := &Service{d: Deps{MasterKey: bytes.Repeat([]byte{1}, 32)}}
	b := &Service{d: Deps{MasterKey: bytes.Repeat([]byte{2}, 32)}}
	if a.linkToken(7) != a.linkToken(7) || a.linkToken(7) == a.linkToken(8) || a.linkToken(7) == b.linkToken(7) {
		t.Fatal("tokens are not stable per signer and distinct per signer and key")
	}
	if len(a.linkToken(7)) != 43 {
		t.Fatalf("token length %d", len(a.linkToken(7)))
	}
}

func TestCheckPNG(t *testing.T) {
	var ok bytes.Buffer
	_ = png.Encode(&ok, image.NewNRGBA(image.Rect(0, 0, 40, 20)))
	if err := checkPNG(ok.Bytes()); err != nil {
		t.Fatal(err)
	}
	var tiny bytes.Buffer
	_ = png.Encode(&tiny, image.NewNRGBA(image.Rect(0, 0, 2, 2)))
	for name, data := range map[string][]byte{"empty": nil, "svg": []byte("<svg/>"), "tiny": tiny.Bytes(), "truncated": ok.Bytes()[:30]} {
		if checkPNG(data) == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestPageBoxRect(t *testing.T) {
	r := PageBox{Page: 1, X: 10, Y: 20, W: 100, H: 40}.rect()
	if r[0] != 10 || r[1] != 20 || r[2] != 110 || r[3] != 60 {
		t.Fatalf("rect = %v", r)
	}
}

// A field is signed into only when the document has it and it is not
// signed yet; a signature into a field is kept only when every earlier
// signature stays as it was: none gone, newly disallowed or newly
// invalid. An earlier signature already broken before is not this
// signature's doing.
func TestSignFieldChecks(t *testing.T) {
	before := map[string]sigField{
		"Landlord": {Signed: true, Status: "valid", Modification: "none"},
		"Old":      {Signed: true, Status: "invalid", Modification: "disallowed"},
		"Tenant":   {},
		"Witness":  {Picture: true},
	}
	if err := unsignedField(before, "Tenant"); err != nil {
		t.Errorf("an empty field: %v", err)
	}
	if err := unsignedField(before, "Landlord"); err != ErrFieldSigned {
		t.Errorf("a signed field: %v", err)
	}
	if err := unsignedField(before, "Witness"); err != ErrFieldSigned {
		t.Errorf("a field signed by hand: %v", err)
	}
	if err := unsignedField(before, "Nope"); err != ErrNoSignatureField {
		t.Errorf("no such field: %v", err)
	}
	kept := map[string]sigField{
		"Landlord": {Signed: true, Status: "valid", Modification: "allowed"},
		"Old":      {Signed: true, Status: "invalid", Modification: "disallowed"},
		"Tenant":   {Signed: true, Status: "valid", Modification: "none"},
	}
	if err := brokenEarlier(before, kept); err != nil {
		t.Errorf("changes the earlier signature allows: %v", err)
	}
	for name, after := range map[string]sigField{
		"disallowed": {Signed: true, Status: "valid", Modification: "disallowed"},
		"invalid":    {Signed: true, Status: "invalid", Modification: "allowed"},
		"unsigned":   {},
	} {
		now := map[string]sigField{"Landlord": after, "Old": kept["Old"], "Tenant": kept["Tenant"]}
		if err := brokenEarlier(before, now); err != ErrFieldLocked {
			t.Errorf("the earlier signature %s: %v", name, err)
		}
	}
	if err := brokenEarlier(before, map[string]sigField{"Old": kept["Old"]}); err != ErrFieldLocked {
		t.Errorf("the earlier signature gone: %v", err)
	}
}

// A copy's file name is one Files takes whatever the request is called,
// with a number after it too.
func TestCopyName(t *testing.T) {
	const suffix = " (signing certificate).pdf"
	for name, want := range map[string]string{
		"Lease": "Lease" + suffix, "Team/Lease 2026\\27\n": "Team-Lease 2026-27-" + suffix,
	} {
		if got := copyName(name, suffix); got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
	got := copyName(strings.Repeat("ж", 125), suffix)
	if !files.ValidName(strings.TrimSuffix(got, ".pdf")+" 999.pdf") || !strings.HasSuffix(got, "ж"+suffix) {
		t.Errorf("a long name: %d bytes, %q", len(got), got)
	}
}

// The copies mailed have names a mail takes, whatever the request is called.
func TestMailedName(t *testing.T) {
	const suffix = " (signed).pdf"
	for name, want := range map[string]string{`Lease for "The Barn"`: "Lease for 'The Barn'" + suffix, "a\\b\nc": "a-b-c" + suffix} {
		got := mailedName(name, suffix)
		if got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
		if _, err := hmail.Compose(mail.Address{Address: "hearth@example.org"}, &mail.Address{Address: "ann@example.org"},
			hmail.Message{Subject: "Completed", Text: "x", Attachments: []hmail.Attachment{{Name: got, Type: "application/pdf"}}}); err != nil {
			t.Errorf("%q: %v", got, err)
		}
	}
}

// An address is partly hidden by characters, not bytes.
func TestMaskEmail(t *testing.T) {
	for a, want := range map[string]string{"jane@example.org": "j***@example.org", "é@example.org": "é***@example.org", "@x": "@x"} {
		if got := maskEmail(a); got != want {
			t.Errorf("%q: %q, want %q", a, got, want)
		}
	}
}

// Numbers no file has, stated as a signature's place, are no signature.
func TestLastTimestampOddRanges(t *testing.T) {
	for _, r := range []string{
		"9223372036854775807 9223372036854775807 40 1", "9223372036854775807 0 40 1", "9223372036854775806 0 40 1",
		"99999999999999999999 99999999999999999999 40 1", "0 40 41 1", "0 1 9223372036854775807 1", "0 0 0 0",
	} {
		if ts, err := lastTimestamp([]byte("%PDF-1.7 /ByteRange [" + r + "]" + strings.Repeat(" ", 60))); ts != nil || err == nil {
			t.Errorf("%s: %v, %v", r, ts, err)
		}
	}
}
