package typst

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// fontFolder is a document's folder with fonts of the person's own.
type fontFolder struct {
	*folder
	fonts []string
}

func (f fontFolder) Fonts(context.Context) ([]string, error) { return f.fonts, nil }

// A person's own font in the document's folder (or its fonts folder) is
// used, as on typst.app; without it the family is unknown; a font file
// outside the folder is never read.
func TestOwnFontsInTheFolder(t *testing.T) {
	e := engine(t, nil)
	font, err := os.ReadFile("testdata/NotoSerifHebrew-Regular.ttf")
	if err != nil {
		t.Fatal(err)
	}
	doc := "#set text(font: \"Noto Serif Hebrew\")\nשלום"
	with := fontFolder{folder: &folder{files: map[string]string{"main.typ": doc, "fonts/Hebrew.ttf": string(font)}}, fonts: []string{"fonts/Hebrew.ttf", "../outside.ttf"}}
	res, err := e.Compile(context.Background(), with, "main.typ")
	if err != nil {
		t.Fatal(err)
	}
	if fonts := pdfFonts(t, res.PDF); !bytes.Contains(fonts, []byte("NotoSerifHebrew")) {
		t.Fatalf("the person's font was not used: %s", fonts)
	}
	for _, a := range with.asked {
		if a == "../outside.ttf" {
			t.Fatal("a font outside the folder was asked for")
		}
	}
	res, err = e.Compile(context.Background(), &folder{files: map[string]string{"main.typ": doc}}, "main.typ")
	if err != nil {
		t.Fatal(err)
	}
	if fonts := pdfFonts(t, res.PDF); bytes.Contains(fonts, []byte("NotoSerifHebrew")) {
		t.Fatal("a font that is not there was used")
	}
}

// pdfFonts lists a PDF's fonts (poppler's pdffonts), or skips.
func pdfFonts(t *testing.T, pdf []byte) []byte {
	if _, err := exec.LookPath("pdffonts"); err != nil {
		t.Skip("pdffonts not installed")
	}
	p := filepath.Join(t.TempDir(), "x.pdf")
	_ = os.WriteFile(p, pdf, 0o644)
	out, _ := exec.Command("pdffonts", p).Output()
	return out
}

// Fonts for everyone: an admin's font is checked, kept and used by any
// document; a file that is not a font and odd names are refused; removed,
// it is gone.
func TestSharedFonts(t *testing.T) {
	dir := t.TempDir()
	e := engine(t, func(c *Config) { c.SharedFonts = dir })
	font, _ := os.ReadFile("testdata/NotoSerifHebrew-Regular.ttf")
	if err := e.AddSharedFont("Hebrew.ttf", font); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"../x.ttf", ".h.ttf", "a/b.ttf", "x.txt"} {
		if err := e.AddSharedFont(bad, font); err == nil {
			t.Fatalf("%q taken", bad)
		}
	}
	if err := e.AddSharedFont("fake.ttf", []byte("not a font")); err == nil {
		t.Fatal("a file that is not a font was taken")
	}
	if got := e.SharedFonts(); len(got) != 1 || got[0] != "Hebrew.ttf" {
		t.Fatalf("shared %v", got)
	}
	res, err := e.Compile(context.Background(), &folder{files: map[string]string{"main.typ": "#set text(font: \"Noto Serif Hebrew\")\nשלום"}}, "main.typ")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(pdfFonts(t, res.PDF), []byte("NotoSerifHebrew")) {
		t.Fatal("the font for everyone was not used")
	}
	if err := e.RemoveSharedFont("Hebrew.ttf"); err != nil || len(e.SharedFonts()) != 0 {
		t.Fatalf("remove: %v %v", err, e.SharedFonts())
	}
}

// A font collection (.ttc, .otc) is read by its first font: here one made
// of a single font, whose tables' places count from the file's start.
func TestReadFontCollection(t *testing.T) {
	font, err := os.ReadFile("testdata/NotoSerifHebrew-Regular.ttf")
	if err != nil {
		t.Fatal(err)
	}
	const head = 16
	ttc := append([]byte("ttcf\x00\x01\x00\x00\x00\x00\x00\x01\x00\x00\x00\x10"), font...)
	for i := range int(binary.BigEndian.Uint16(font[4:6])) {
		at := ttc[head+12+16*i+8:]
		binary.BigEndian.PutUint32(at, binary.BigEndian.Uint32(at)+head)
	}
	p := filepath.Join(t.TempDir(), "Hebrew.ttc")
	if err := os.WriteFile(p, ttc, 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := readFont(p)
	if err != nil || f.family != "noto serif hebrew" {
		t.Fatalf("%q %v", f.family, err)
	}
}
