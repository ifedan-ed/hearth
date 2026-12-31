package signing

import (
	"bytes"
	"image"
	"image/png"
	"testing"
	"time"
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
