package pdfengine

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// A folder with one real face (Inter, from typst/fonts), a file that is
// not a font and a font in a folder below: only the face is listed, with
// its names and hash, and only its hash opens a file.
func TestServerFontsListOnlyTopLevelFaces(t *testing.T) {
	inter, err := os.ReadFile("../../typst/fonts/Inter-Regular.ttf")
	if err != nil {
		t.Skip("typst/fonts/Inter-Regular.ttf not here:", err)
	}
	dir := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(filepath.Join(dir, "Inter-Regular.ttf"), inter, 0o644))
	must(os.WriteFile(filepath.Join(dir, "broken.ttf"), []byte("not a font"), 0o644))
	must(os.MkdirAll(filepath.Join(dir, "deeper"), 0o755))
	must(os.WriteFile(filepath.Join(dir, "deeper", "Inter.ttf"), inter, 0o644))
	e := &Engine{cfg: Config{ServerFontsDir: dir}, serverFonts: &serverFonts{}}
	list := e.ServerFonts()
	if len(list) != 1 {
		t.Fatalf("listed %d faces, want 1: %+v", len(list), list)
	}
	sum := sha256.Sum256(inter)
	f := list[0]
	if f.Family != "Inter" || f.Style != "Regular" || f.SHA256 != hex.EncodeToString(sum[:]) || f.Size != int64(len(inter)) {
		t.Fatalf("listed %+v", f)
	}
	r, _, err := e.OpenServerFont(f.SHA256)
	must(err)
	got, _ := io.ReadAll(r)
	r.Close()
	if len(got) != len(inter) {
		t.Fatalf("served %d bytes, want %d", len(got), len(inter))
	}
	if _, _, err := e.OpenServerFont(hex.EncodeToString(make([]byte, 32))); err != ErrNoServerFont {
		t.Fatalf("an unknown hash: %v, want ErrNoServerFont", err)
	}
	var off *Engine
	if off.ServerFonts() != nil {
		t.Fatal("an engine that is off lists fonts")
	}
}

// With TEST_PDF_SERVER_FONTS naming the server's Office core fonts, the
// faces Word's PDFs name are there with the names the engine matches.
func TestServerFontsCoreFonts(t *testing.T) {
	dir := os.Getenv("TEST_PDF_SERVER_FONTS")
	if dir == "" {
		t.Skip("set TEST_PDF_SERVER_FONTS to the Office core fonts folder")
	}
	e := &Engine{cfg: Config{ServerFontsDir: dir}, serverFonts: &serverFonts{}}
	want := map[string]bool{"Georgia/Regular/Georgia": false, "Georgia/Bold/Georgia-Bold": false, "Times New Roman/Regular/TimesNewRomanPSMT": false, "Arial/Regular/ArialMT": false}
	for _, f := range e.ServerFonts() {
		k := f.Family + "/" + f.Style + "/" + f.PostScript
		if _, ok := want[k]; ok {
			want[k] = true
		}
	}
	for k, seen := range want {
		if !seen {
			t.Errorf("%s not listed", k)
		}
	}
}
