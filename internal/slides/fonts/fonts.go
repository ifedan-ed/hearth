// Package fonts holds the two typefaces every slide is measured and drawn
// in, and measures text in them.
//
// A presentation names Calibri and Cambria, which PowerPoint and Google
// Slides have everywhere; Carlito and Caladea are their metric-compatible
// open twins (SIL OFL 1.1, their copyright and licence files beside them
// in files/), which LibreOffice and Hearth Office both have and put in for
// those names. So one measurement holds for every program a deck opens
// in: text sized here to its box fits that box in PowerPoint, in Hearth
// Office and in LibreOffice, and in the still pictures package draw makes
// from these very outlines.
//
// Origin: another app's deckrender (fonts.go), commit b099d1e50, same owner;
// Hearth's own from then on. Changed: a package of its own (layout
// measures, draw outlines), and glyph outlines for drawing text as paths.
package fonts

import (
	"embed"
	"fmt"
	"io/fs"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"golang.org/x/image/font"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

//go:embed files/*.ttf files/*.txt files/*.copyright
var files embed.FS

// Face is one family and style.
type Face struct {
	// Family is the name a deck's run names (what PowerPoint looks up);
	// File is the open twin measured and drawn here.
	Family string
	File   string
	Bold   bool
	Italic bool
}

// The faces.
var (
	SansRegular  = Face{"Calibri", "Carlito-Regular.ttf", false, false}
	SansBold     = Face{"Calibri", "Carlito-Bold.ttf", true, false}
	SansItalic   = Face{"Calibri", "Carlito-Italic.ttf", false, true}
	SerifRegular = Face{"Cambria", "Caladea-Regular.ttf", false, false}
	SerifBold    = Face{"Cambria", "Caladea-Bold.ttf", true, false}
	SerifItalic  = Face{"Cambria", "Caladea-Italic.ttf", false, true}
)

// Family is a regular, a bold and an italic of one typeface.
type Family struct{ Regular, Bold, Italic Face }

// The two families.
var (
	Sans  = Family{SansRegular, SansBold, SansItalic}
	Serif = Family{SerifRegular, SerifBold, SerifItalic}
)

// Style is the family's face for a run's style. Bold wins over italic:
// a slide never sets both.
func (f Family) Style(bold, italic bool) Face {
	switch {
	case bold:
		return f.Bold
	case italic:
		return f.Italic
	}
	return f.Regular
}

// Headed is the face for headings: a sans heading is bold, a serif one
// regular (a serif's own contrast carries it).
func (f Family) Headed() Family {
	if f.Regular.Family == SansRegular.Family {
		return Family{Regular: f.Bold, Bold: f.Bold, Italic: f.Italic}
	}
	return f
}

// Slanted is the family with its italic as the regular face: a quote.
func (f Family) Slanted() Family {
	return Family{Regular: f.Italic, Bold: f.Bold, Italic: f.Italic}
}

// IsSerif reports whether the family is the serif one.
func (f Family) IsSerif() bool { return f.Regular.Family == SerifRegular.Family }

// OpenName is the family a program finds in the font files themselves
// (the open twin's own name: Carlito or Caladea).
func (f Face) OpenName() string {
	if f.Family == SerifRegular.Family {
		return "Caladea"
	}
	return "Carlito"
}

// metrics is what layout and drawing need of a face, in ems: each
// character's advance, the line height and where the baseline sits, and
// the glyph outlines, all loaded once per process.
type metrics struct {
	font *sfnt.Font
	upem float64
	// ascent is the baseline's distance below a line's top, and line the
	// distance between baselines, as LibreOffice and PowerPoint set a
	// single-spaced line of this font (its hhea ascender plus descender;
	// neither adds the line gap, which is zero in both families).
	ascent, line float64
	mu           sync.Mutex
	advances     map[rune]float64
	outlines     map[rune]outline
	buffer       sfnt.Buffer
}

var (
	loaded   = map[string]*metrics{}
	loadedMu sync.Mutex
)

// metricsOf loads a face once per process.
func metricsOf(face Face) *metrics {
	loadedMu.Lock()
	defer loadedMu.Unlock()
	if m, ok := loaded[face.File]; ok {
		return m
	}
	data, err := files.ReadFile("files/" + face.File)
	if err != nil {
		// The files are embedded: a missing one is a broken build.
		panic(fmt.Sprintf("fonts: embedded font %s: %v", face.File, err))
	}
	f, err := sfnt.Parse(data)
	if err != nil {
		panic(fmt.Sprintf("fonts: embedded font %s: %v", face.File, err))
	}
	m := &metrics{font: f, upem: float64(f.UnitsPerEm()), advances: map[rune]float64{}, outlines: map[rune]outline{}}
	fm, err := f.Metrics(&m.buffer, m.ppem(), font.HintingNone)
	if err != nil {
		panic(fmt.Sprintf("fonts: embedded font %s metrics: %v", face.File, err))
	}
	m.ascent = float64(fm.Ascent) / 64 / m.upem
	m.line = float64(fm.Ascent+fm.Descent) / 64 / m.upem
	loaded[face.File] = m
	return m
}

// ppem asks sfnt for values in font units (one pixel per unit).
func (m *metrics) ppem() fixed.Int26_6 { return fixed.Int26_6(m.font.UnitsPerEm()) << 6 }

// advance is a character's width in ems. A character the font lacks is
// counted as a full em: wider than any Latin letter, so text in a script
// the face does not cover is given room rather than overflowing (the
// viewer's own font for that script draws it).
func (m *metrics) advance(r rune) float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if w, ok := m.advances[r]; ok {
		return w
	}
	w := 1.0
	if index, err := m.font.GlyphIndex(&m.buffer, r); err == nil && index != 0 {
		if a, err := m.font.GlyphAdvance(&m.buffer, index, m.ppem(), font.HintingNone); err == nil {
			w = float64(a) / 64 / m.upem
		}
	}
	m.advances[r] = w
	return w
}

// Width is a string's width in points at size.
func Width(face Face, text string, size float64) float64 {
	m := metricsOf(face)
	total := 0.0
	for _, r := range text {
		total += m.advance(r)
	}
	return total * size
}

// Advance is one character's width in ems.
func Advance(face Face, r rune) float64 { return metricsOf(face).advance(r) }

// Metrics is a face's line height and baseline, in ems: a line of text
// at size is line*size tall, its baseline ascent*size below the line's
// top.
func Metrics(face Face) (line, ascent float64) {
	m := metricsOf(face)
	return m.line, m.ascent
}

// outline is one glyph as SVG path data, in thousandths of an em with y
// growing downwards from the baseline; ok is false for a character the
// font has no glyph for.
type outline struct {
	path string
	ok   bool
}

// Outline is a character's glyph as SVG path data in thousandths of an em
// (y down, the origin on the baseline at the glyph's left), and whether
// the face has the character at all. A space has a glyph with no path.
//
// Drawing text as its outlines is what makes a slide's still picture the
// same everywhere: it needs no font on the viewer's device, and every
// glyph sits where layout measured it.
func Outline(face Face, r rune) (string, bool) {
	m := metricsOf(face)
	m.mu.Lock()
	defer m.mu.Unlock()
	if o, ok := m.outlines[r]; ok {
		return o.path, o.ok
	}
	o := m.load(r)
	m.outlines[r] = o
	return o.path, o.ok
}

// load reads one glyph's outline from the font (the caller holds mu).
func (m *metrics) load(r rune) outline {
	index, err := m.font.GlyphIndex(&m.buffer, r)
	if err != nil || index == 0 {
		return outline{}
	}
	segments, err := m.font.LoadGlyph(&m.buffer, index, m.ppem(), nil)
	if err != nil {
		return outline{}
	}
	scale := 1000 / m.upem / 64
	num := func(v fixed.Int26_6) string {
		return strconv.FormatFloat(float64(v)*scale, 'f', -1, 32)
	}
	pt := func(p fixed.Point26_6) string { return num(p.X) + " " + num(p.Y) }
	var b strings.Builder
	for _, s := range segments {
		switch s.Op {
		case sfnt.SegmentOpMoveTo:
			if b.Len() > 0 {
				b.WriteString("Z")
			}
			b.WriteString("M" + pt(s.Args[0]))
		case sfnt.SegmentOpLineTo:
			b.WriteString("L" + pt(s.Args[0]))
		case sfnt.SegmentOpQuadTo:
			b.WriteString("Q" + pt(s.Args[0]) + " " + pt(s.Args[1]))
		case sfnt.SegmentOpCubeTo:
			b.WriteString("C" + pt(s.Args[0]) + " " + pt(s.Args[1]) + " " + pt(s.Args[2]))
		}
	}
	if b.Len() > 0 {
		b.WriteString("Z")
	}
	return outline{path: b.String(), ok: true}
}

// Files is the font files and their licences, for a program that reads
// fonts from a folder.
func Files() fs.FS {
	sub, err := fs.Sub(files, "files")
	if err != nil {
		panic(err)
	}
	return sub
}

// unspaced are the scripts written without spaces between words.
var unspaced = []*unicode.RangeTable{unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Thai}

// BreaksBetween says whether a line may break between two characters of
// which one is of a script written without spaces: Chinese and Japanese
// after any character, but before no closing mark or small letter and after
// no opening one (UAX #14, class ID). Thai breaks between words, which takes
// a dictionary; here it breaks between letters, keeping each with its vowel
// and tone signs.
func BreaksBetween(r, next rune) bool {
	if !unicode.In(r, unspaced...) && !unicode.In(next, unspaced...) {
		return false
	}
	switch {
	case unicode.In(next, unicode.M, unicode.Pe, unicode.Pf, unicode.Po, unicode.Pd), strings.ContainsRune("ーぁぃぅぇぉっゃゅょゎァィゥェォッャュョヮヵヶ々ะาำๅๆฯ", next):
		return false
	case unicode.In(r, unicode.Ps, unicode.Pi), strings.ContainsRune("\"'เแโใไ", r):
		return false
	}
	return true
}
