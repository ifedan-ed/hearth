package pdfengine

import (
	"os"
	"path/filepath"
	"strings"
)

// SignatureFonts are the files in Config.FontsDir the engine draws text
// beyond Western European with (a visible signature, form values, added
// text, watermarks, headers and footers, redaction labels, a new PDF from
// text; named for the first of them), in the order it
// looks for a character in them (pdf/src/main.rs, FACES: the same list,
// held there by TestSignatureFontsMatchEngine). They are Typst's bundled
// fonts (typst/fonts), so one set of files serves both.
var SignatureFonts = []string{
	"Inter-Regular.ttf",
	"IBMPlexSansArabic-Regular.ttf",
	"NotoSansArabic-Regular.ttf",
	"NotoSansHebrew-Regular.ttf",
	"NotoSansDevanagari-Regular.ttf",
	"NotoSansCJKsc-Regular.otf",
	"NotoEmoji.ttf",
	"NotoSansSymbols2-Regular.ttf",
}

// CountFaces is how many .ttf and .otf files the top of dir holds (the
// engine reads no deeper), for the warning at start when
// PDF_SERVER_FONTS_DIR is set but empty or wrong.
func CountFaces(dir string) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		switch strings.ToLower(filepath.Ext(e.Name())) {
		case ".ttf", ".otf":
			n++
		}
	}
	return n
}

// MissingFonts lists the SignatureFonts that dir lacks (all of them when
// dir is empty), for the warning at start.
func MissingFonts(dir string) []string {
	var missing []string
	for _, f := range SignatureFonts {
		if dir == "" {
			missing = append(missing, f)
			continue
		}
		if st, err := os.Stat(filepath.Join(dir, f)); err != nil || !st.Mode().IsRegular() {
			missing = append(missing, f)
		}
	}
	return missing
}
