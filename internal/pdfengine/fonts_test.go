package pdfengine

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
)

// The engine's own list (pdf/src/main.rs, FACES) is the one Hearth
// checks at start: the same files in the same order.
func TestSignatureFontsMatchEngine(t *testing.T) {
	src, err := os.ReadFile("../../pdf/src/main.rs")
	if err != nil {
		t.Fatal(err)
	}
	block := regexp.MustCompile(`(?s)const FACES: \[&str; \d+\] = \[(.*?)\];`).FindSubmatch(src)
	if block == nil {
		t.Fatal("no FACES in pdf/src/main.rs")
	}
	var names []string
	for _, m := range regexp.MustCompile(`"([^"]+)"`).FindAllSubmatch(block[1], -1) {
		names = append(names, string(m[1]))
	}
	if !slices.Equal(names, SignatureFonts) {
		t.Fatalf("engine %v, Hearth %v", names, SignatureFonts)
	}
}

func TestMissingFonts(t *testing.T) {
	if got := MissingFonts(""); !slices.Equal(got, SignatureFonts) {
		t.Fatalf("no folder: %v", got)
	}
	dir := t.TempDir()
	for _, f := range SignatureFonts[:2] {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got := MissingFonts(dir); !slices.Equal(got, SignatureFonts[2:]) {
		t.Fatalf("missing %v", got)
	}
}

// CountFaces counts the font files the engine would read (the top of the
// folder, .ttf and .otf in any case) and nothing else, and a missing
// folder as none, so the warning at start is right either way.
func TestCountFaces(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"georgia.ttf", "Times.TTF", "Inter.otf", "notes.txt", "fonts.ttc"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "deeper"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "deeper", "arial.ttf"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if n := CountFaces(dir); n != 3 {
		t.Fatalf("CountFaces = %d, want 3 (georgia.ttf, Times.TTF, Inter.otf)", n)
	}
	if n := CountFaces(filepath.Join(dir, "absent")); n != 0 {
		t.Fatalf("CountFaces of a missing folder = %d, want 0", n)
	}
}
