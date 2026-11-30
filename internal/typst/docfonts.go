package typst

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// Choosing the fonts for a person's document (docs/typst-v2.md, "Fonts
// per export"). typst reads every font in its folder before it compiles
// (about a millisecond a file, ten for the Chinese font), so an export
// lets it see only the bundled files its document could be set in, as
// the signing records do (FontsFor), and the PDF must be the very one
// all the fonts would give. A document's text is not known before it
// compiles (it can compute text), so the choice is made from everything
// the compile is given, and is all of the fonts whenever that cannot
// be sure:
//
//   - kept always: typst's default families (Libertinus Serif for text,
//     New Computer Modern Math, DejaVu Sans Mono for raw text);
//   - kept: every bundled family named anywhere in the document's files
//     (sources, data, SVG pictures), whole;
//   - kept: for every character in those files (and every \u{...}
//     escape) that some face of a kept family lacks, the fonts typst's
//     fallback could pick for it. typst picks, among the fonts that have
//     it, those most like the font in use (the same monospace and serif
//     flags, the most words of its family name, the shortest name), and
//     among those by style, stretch and weight; the font in use is a
//     face of a kept family, so for each of those faces the whole group
//     of most alike fonts is kept, whatever style is asked for. A kept
//     family that lacks the hyphen means all fonts (typst's hyphen falls
//     back without a font to be like);
//   - characters typst makes itself are counted as present: quotes
//     (from "; other languages' when a language is set), dashes, ellipsis and spaces (from
//     shorthands), the minus and prime of math, footnote marks
//     (numbering "*"), and the other case of every letter (upper(),
//     smallcaps);
//   - math (a "$") and symbols or emoji by name (sym, emoji, also when
//     imported from those modules) bring every character of every name
//     the files write, with all its variants (codex.go, from typst's own
//     list), and in math the letters, shorthands and marks math makes;
//   - all fonts, when the document imports packages (their text is
//     theirs), builds characters from numbers (str.from-unicode) or
//     cannot be read as text;
//   - and after the compile, if typst could not find a family it was
//     asked for that the folder has (a name the document built at run
//     time), the document is compiled again with all fonts.
//
// scripts/test-typst-docs.sh holds this to typst's whole documentation:
// every example's PDF with the chosen fonts is the same, byte for byte
// but for times, as with all of them (TestDocsExamples).

// typesetChars are characters typst sets from what is written: smart
// quotes in every language, the shorthands' dashes, ellipsis and spaces,
// math's minus and primes, numbering("*")'s marks, the soft hyphen.
const typesetChars = "‘’“”\u00a0\u202f\u2009\u200b–—…−′″‴*†‡§¶‖\u00ad"

// langQuotes are the quotes of other languages, typeset from " when a
// document sets a language (text(lang: ...)).
const langQuotes = "‚„«»‹›「」『』"

// mathMade are the characters math makes from what is written beside
// names: the letters bb(), cal(), frak(), sans(), mono() and bold and
// italic give (the Mathematical Alphanumeric Symbols block, the
// Letterlike Symbols in its gaps, dotless i and j), the shorthands'
// characters (->, =>, !=, <=, ..., ', [| and the rest), what sqrt, abs,
// norm, floor, ceil and the braces draw, and the combining accents.
var mathMade = func() string {
	var b strings.Builder
	for _, rg := range [][2]rune{{0x1D400, 0x1D7FF}, {0x2100, 0x214F}, {0x0300, 0x036F}, {0x20D0, 0x20FF}} {
		for r := rg[0]; r <= rg[1]; r++ {
			b.WriteRune(r)
		}
	}
	b.WriteString("ıȷ→⟶↦⟼⇒⟹↔⟷⇔⟺←⟵⇐⟸≤≥≠≔⩴≕…⋯∗′″‴−⟦⟧‖∣≪≫⋘⋙∼√∛∜⌊⌋⌈⌉⏞⏟⎴⎵⏜⏝⏠⏡⟨⟩{}()[]|")
	return b.String()
}()

// identRe finds the words of Typst source that may name a symbol.
var identRe = regexp.MustCompile(`[A-Za-z][A-Za-z0-9]*`)

// defaultFamilies are typst 0.14's own defaults.
var defaultFamilies = []string{"libertinus serif", "new computer modern math", "dejavu sans mono"}

// escapeRe finds \u{...} escapes in Typst source.
var escapeRe = regexp.MustCompile(`\\u\{([0-9a-fA-F]{1,6})\}`)

// FontsForDocument names the bundled font files a document can need,
// given the text of every file the compile was given; nil means all.
func (e *Engine) FontsForDocument(texts []string) []string {
	// A set of fonts is a bit each in one word (below): past 64 fonts,
	// all of them.
	if e == nil || len(e.fonts) > 64 {
		return nil
	}
	var all strings.Builder
	for _, t := range texts {
		all.WriteString(t)
		all.WriteByte('\n')
		for _, m := range escapeRe.FindAllStringSubmatch(t, -1) {
			if r, err := strconv.ParseUint(m[1], 16, 32); err == nil {
				all.WriteRune(rune(r))
			}
		}
	}
	text := all.String()
	lower := strings.ToLower(text)
	if strings.Contains(lower, "from-unicode") || strings.Contains(text, "@preview/") || strings.Contains(text, "@local/") {
		return nil
	}
	keep := map[string]bool{}
	for _, f := range defaultFamilies {
		keep[f] = true
	}
	for fam := range e.families {
		if strings.Contains(lower, fam) {
			keep[fam] = true
		}
	}
	base := make([]string, 0, len(keep))
	for f := range keep {
		base = append(base, f)
	}
	// covered says whether every face of every kept family has unit:
	// then typst never looks beyond them for it.
	covered := func(unit []rune) bool {
		for _, fam := range base {
			if all, _ := familyHas(e.families[fam], unit); !all {
				return false
			}
		}
		return true
	}
	// Characters typst makes from what is written.
	var made strings.Builder
	made.WriteString(typesetChars)
	if strings.Contains(text, "lang") || strings.Contains(text, "region") {
		made.WriteString(langQuotes)
	}
	for _, r := range text {
		for _, c := range [...]rune{unicode.ToUpper(r), unicode.ToLower(r), unicode.ToTitle(r)} {
			if c != r {
				made.WriteRune(c)
			}
		}
	}
	text += "\n" + made.String()
	// The faces typst can be "like" when it falls back: those of the kept
	// families, by their place in e.fonts.
	var likes []int
	var baseKey []string
	for i, f := range e.fonts {
		if keep[f.family] {
			if f.typstFamily == "" || !f.has.contains('-') {
				return nil
			}
			likes = append(likes, i)
			baseKey = append(baseKey, f.name)
		}
	}
	files := e.fallbacks(text, likes, covered)
	// Characters made from names: every variant of each symbol or emoji
	// name the files write (an ordinary word that is also a name only
	// keeps more), and in math the letters, shorthands and marks math
	// makes. Their answer is kept per set of kept families and names.
	var named strings.Builder
	var names []string
	if strings.Contains(text, "$") || strings.Contains(text, "sym") || strings.Contains(text, "emoji") {
		seenName := map[string]bool{}
		for _, w := range identRe.FindAllString(text, -1) {
			if c, ok := codexNames[w]; ok && !seenName[w] {
				seenName[w] = true
				names = append(names, w)
				named.WriteString(c)
			}
		}
	}
	if strings.Contains(text, "$") {
		named.WriteString(mathMade)
		names = append(names, "$")
	}
	if named.Len() > 0 {
		sort.Strings(names)
		key := strings.Join(baseKey, ",") + "|" + strings.Join(names, ",")
		v, ok := e.namedFonts.Load(key)
		if !ok {
			v, _ = e.namedFonts.LoadOrStore(key, e.fallbacks(named.String(), likes, covered))
		}
		for i, b := range v.([]bool) {
			files[i] = files[i] || b
		}
	}
	var out []string
	for i, f := range e.fonts {
		if keep[f.family] || files[i] {
			out = append(out, f.name)
		}
	}
	if len(out) == len(e.fonts) {
		return nil
	}
	return out
}

func hasAll(f fontFile, unit []rune) bool {
	for _, r := range unit {
		if !f.has.contains(r) {
			return false
		}
	}
	return true
}

// likeness is the first part of typst's key for a fallback font (its
// FontBook::find_best_variant): a different monospace flag, a different
// serif flag, fewer words shared with the family in use, a longer family
// name; smaller is more alike.
type likeness struct {
	mono, serif bool
	shared      int
	length      int
}

func (a likeness) less(b likeness) bool {
	switch {
	case a.mono != b.mono:
		return !a.mono
	case a.serif != b.serif:
		return !a.serif
	case a.shared != b.shared:
		return a.shared > b.shared
	}
	return a.length < b.length
}

// likenesses is, for every pair of bundled fonts, how alike the second
// is to the first as typst's fallback ranks it, worked out once.
func (e *Engine) likenesses() [][]likeness {
	e.alikeOnce.Do(func() {
		words := make([][]string, len(e.fonts))
		for i, f := range e.fonts {
			words[i] = strings.FieldsFunc(f.typstFamily, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
		}
		e.alike = make([][]likeness, len(e.fonts))
		for l, like := range e.fonts {
			e.alike[l] = make([]likeness, len(e.fonts))
			for i, f := range e.fonts {
				n := 0
				for n < len(words[i]) && n < len(words[l]) && words[i][n] == words[l][n] {
					n++
				}
				e.alike[l][i] = likeness{f.mono != like.mono, f.serif != like.serif, n, len(f.typstFamily)}
			}
		}
	})
	return e.alike
}

// fallbacks marks, by their place in e.fonts, the fonts typst's fallback
// could pick for the characters of text that covered says the kept
// families may lack, with a face of likes in use.
func (e *Engine) fallbacks(text string, likes []int, covered func([]rune) bool) []bool {
	alike := e.likenesses()
	files := make([]bool, len(e.fonts))
	// Characters had by the same fonts get the same answer: each set of
	// fonts (a bit each; at most 64 fonts) is decided once.
	decided := map[uint64]bool{}
	var seen unitSeen
	forUnits(text, &seen, func(unit []rune) bool {
		if covered(unit) {
			return true
		}
		var mask uint64
		for i, f := range e.fonts {
			if hasAll(f, unit) {
				mask |= 1 << i
			}
		}
		if decided[mask] {
			return true
		}
		decided[mask] = true
		for _, l := range likes {
			var best likeness
			found := false
			for i := range e.fonts {
				if mask&(1<<i) != 0 && (!found || alike[l][i].less(best)) {
					best, found = alike[l][i], true
				}
			}
			for i := range e.fonts {
				if mask&(1<<i) != 0 && !best.less(alike[l][i]) {
					files[i] = true
				}
			}
		}
		return true
	})
	return files
}
