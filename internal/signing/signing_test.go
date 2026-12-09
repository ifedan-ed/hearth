package signing

import (
	"bytes"
	"image"
	"image/png"
	"testing"
)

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
