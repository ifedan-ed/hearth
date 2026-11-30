package typst

import (
	"context"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// The record's font lists (internal/signing/typst/common.typ).
var testLists = [][]string{
	{"Inter", "IBM Plex Sans Arabic", "Noto Sans Arabic", "Noto Sans Hebrew", "Noto Sans Devanagari", "Noto Sans CJK SC", "Noto Emoji"},
	{"DejaVu Sans Mono", "Noto Sans CJK SC", "Noto Emoji"},
}

// The families of the record's lists are named as typst names them, and
// so is every bundled family (families.json, from typst's own reader). A
// family not known by its name makes FontsFor choose all fonts: never
// fewer than typst would use.
func TestFontFamiliesAsTypstNamesThem(t *testing.T) {
	e := engine(t, nil)
	out, err := exec.Command(e.cfg.Path, "fonts", "--font-path", e.cfg.Fonts, "--ignore-system-fonts", "--ignore-embedded-fonts").Output()
	if err != nil {
		t.Fatal(err)
	}
	typst := map[string]bool{}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		typst[strings.ToLower(l)] = true
	}
	for _, l := range testLists {
		for _, fam := range l {
			if f := strings.ToLower(fam); !typst[f] || len(e.families[f]) == 0 {
				t.Errorf("%q: typst has it %v, read here %v", fam, typst[f], len(e.families[f]) > 0)
			}
		}
	}
	for f := range typst {
		if len(e.families[f]) == 0 {
			t.Errorf("typst's family %q is not known here by that name", f)
		}
	}
	if e.FontsFor(FontUse{Families: []string{"No Such Sans"}, Texts: []string{"x"}}) != nil {
		t.Error("a family not known by that name did not bring all fonts")
	}
}

// uses is the record's two font lists with text set in each: names in
// the sans list, hashes in the mono one.
func uses(texts ...string) []FontUse {
	return []FontUse{{Families: testLists[0], Texts: texts}, {Families: testLists[1], Texts: []string{"0123456789abcdef"}}}
}

// Each script brings its own fonts and no others; a character no listed
// font has brings all of them (typst would search them all).
func TestFontsForPicksByCharacters(t *testing.T) {
	e := engine(t, nil)
	latin := []string{"DejaVuSansMono-Bold.ttf", "DejaVuSansMono-BoldOblique.ttf", "DejaVuSansMono-Oblique.ttf", "DejaVuSansMono.ttf", "Inter-Bold.ttf", "Inter-Italic.ttf", "Inter-Regular.ttf", "Inter-SemiBold.ttf"}
	for _, c := range []struct {
		text string
		more []string
		all  bool
	}{
		{"Ann Smith, Adébáyọ̀ Ọláolúwa, Ελένη, Сергей 0123456789abcdef", nil, false},
		{"أحمد بن علي", []string{"IBMPlexSansArabic-Regular.ttf", "IBMPlexSansArabic-SemiBold.ttf"}, false},
		{"张伟 김민준", []string{"NotoSansCJKsc-Bold.otf", "NotoSansCJKsc-Regular.otf"}, false},
		{"שלום", []string{"NotoSansHebrew-Bold.ttf", "NotoSansHebrew-Regular.ttf"}, false},
		{"देवनागरी", []string{"NotoSansDevanagari-Bold.ttf", "NotoSansDevanagari-Regular.ttf"}, false},
		{"ሰላም", nil, true},
	} {
		got := e.FontsFor(uses(c.text)...)
		if c.all {
			if got != nil {
				t.Errorf("%q: %q, want all", c.text, got)
			}
			continue
		}
		want := append(slices.Clone(latin), c.more...)
		slices.Sort(want)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%q: %q, want %q", c.text, got, want)
		}
	}
}

// A compile with the chosen fonts makes the same PDF as with all of
// them, byte for byte but for its times and the identifiers made from them, in every script, and
// typst says nothing about the fonts it could not read.
func TestChosenFontsMakeTheSamePDF(t *testing.T) {
	e := engine(t, nil)
	for _, name := range []string{"Ann Smith", "Adébáyọ̀ Ọláolúwa", "أحمد بن علي", "محمد 2026 علي 42", "张伟 김민준 さくら", "שלום עליכם",
		"देवनागरी नाम", "Emoji 🙂👩🏽‍⚖️", "Ελένη Сергей"} {
		src := &folder{files: map[string]string{"main.typ": `#set text(font: ("Inter", "IBM Plex Sans Arabic", "Noto Sans Arabic", "Noto Sans Hebrew", "Noto Sans Devanagari", "Noto Sans CJK SC", "Noto Emoji"))
= Record
#text(weight: "semibold", json("d.json").name) and #json("d.json").name
#text(font: ("DejaVu Sans Mono", "Noto Sans CJK SC", "Noto Emoji"), "c02c0b965e023abee808f2b548d8d5193a8b5229be6f3121a6f16e2d41a449b3")
`, "d.json": `{"name": "` + name + `"}`}}
		chosen := e.FontsFor(uses("Record and", name)...)
		if chosen == nil {
			t.Fatalf("%q: all fonts chosen", name)
		}
		all, err := e.CompileWith(context.Background(), src, "main.typ", Options{Standards: []string{"a-3u"}})
		if err != nil {
			t.Fatal(err)
		}
		some, err := e.CompileWith(context.Background(), src, "main.typ", Options{Standards: []string{"a-3u"}, Fonts: chosen})
		if err != nil {
			t.Fatalf("%q with %q: %v", name, chosen, err)
		}
		// typst says which listed families it did not find, and nothing
		// about the font files it could not read.
		for _, w := range some.Warnings {
			if !strings.HasPrefix(w.Message, "unknown font family: ") {
				t.Errorf("%q: warning %v", name, w)
			}
		}
		a, b := Timeless(all.PDF), Timeless(some.PDF)
		if string(a) != string(b) {
			t.Errorf("%q: the PDF with fonts %q differs from the one with all fonts", name, chosen)
		}
	}
}

// A font name outside the bundled folder is refused before any compile.
func TestChosenFontsAreBundled(t *testing.T) {
	e := engine(t, nil)
	src := &folder{files: map[string]string{"main.typ": "x"}}
	for _, bad := range []string{"../secret", "/etc/passwd", "Missing.ttf", ""} {
		if _, err := e.CompileWith(context.Background(), src, "main.typ", Options{Fonts: []string{bad}}); err == nil {
			t.Errorf("font %q accepted", bad)
		}
	}
}
