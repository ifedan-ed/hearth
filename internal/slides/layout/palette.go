package layout

import (
	"hearth/internal/slides/fonts"
	"hearth/internal/slides/spec"
	"strings"
)

// palette is one theme's look: its colours (six hex digits), its type,
// and the few choices of shape that tell themes apart. Every slide kind is
// laid out the same way in every theme; a theme changes how it looks, not
// where things are, so a layout that fits fits in all of them.
//
// "hearth" is Hearth's own calm default, drawn in the organisation's
// accent (hearthPalette). The next six are another app' themes
// (deck-themes.json: Clinical Blue, Teaching Amber, Case File, Swiss Grid,
// Signal, Grand Rounds Night); the last three are the looks another app's
// video dialog named.
//
// Origin: another app's deckrender (palette.go), commit b099d1e50, same
// owner; the hearth theme is Hearth's.
type palette struct {
	paper, ink, muted, rule string
	accent, accentAlt       string
	tint, tintAlt           string
	head, body              fonts.Family
	// dark is a theme whose paper is dark: text is moved towards the
	// paper's opposite when it must be made legible.
	dark bool
	// cover is the title and section slides' ground: "paper", "accent" or
	// "tint".
	cover string
	// heading is how a slide's heading is set off: "rule" (a short accent
	// rule under it), "bar" (an accent bar beside it) or "band" (a filled
	// band behind it).
	heading string
	// radius is a card's corner, in points (0 is square).
	radius float64
	// outline draws cards as an ink outline on the paper instead of a
	// tinted fill (the whiteboard's marker look).
	outline bool
}

var palettes = map[string]palette{
	"clinical": {
		paper: "FFFFFF", ink: "1F2937", muted: "4B5563", rule: "E5E7EB",
		accent: "2563EB", accentAlt: "D97706", tint: "EFF6FF", tintAlt: "FEF3C7",
		head: fonts.Sans, body: fonts.Sans, cover: "paper", heading: "rule", radius: 6,
	},
	"amber": {
		paper: "FFFFFF", ink: "1C1917", muted: "57534E", rule: "EDE9E4",
		accent: "B45309", accentAlt: "2563EB", tint: "FEF3C7", tintAlt: "EFF6FF",
		head: fonts.Sans, body: fonts.Sans, cover: "tint", heading: "bar", radius: 6,
	},
	"teal": {
		paper: "FFFFFF", ink: "134E4A", muted: "4B5563", rule: "E3EDEB",
		accent: "0F766E", accentAlt: "B45309", tint: "CCFBF1", tintAlt: "FEF3C7",
		head: fonts.Sans, body: fonts.Sans, cover: "paper", heading: "rule", radius: 4,
	},
	"swiss": {
		paper: "FFFFFF", ink: "0F172A", muted: "475569", rule: "E2E8F0",
		accent: "334155", accentAlt: "64748B", tint: "F1F5F9", tintAlt: "E2E8F0",
		head: fonts.Sans, body: fonts.Sans, cover: "paper", heading: "rule", radius: 0,
	},
	"signal": {
		paper: "FFFFFF", ink: "000000", muted: "27272A", rule: "A1A1AA",
		accent: "B91C1C", accentAlt: "111827", tint: "FEE2E2", tintAlt: "F3F4F6",
		head: fonts.Sans, body: fonts.Sans, cover: "accent", heading: "band", radius: 0,
	},
	"night": {
		paper: "0F1B33", ink: "F1F5F9", muted: "B8C4D8", rule: "33476E",
		accent: "7DB3FF", accentAlt: "F2B866", tint: "1A2A4C", tintAlt: "2B2A44",
		head: fonts.Serif, body: fonts.Sans, dark: true, cover: "paper", heading: "bar", radius: 6,
	},
	"classic": {
		paper: "FBF8F2", ink: "14213D", muted: "4A5568", rule: "E6DFD3",
		accent: "2F5DA8", accentAlt: "A0522D", tint: "EEF2FA", tintAlt: "F6EBDD",
		head: fonts.Serif, body: fonts.Sans, cover: "paper", heading: "rule", radius: 4,
	},
	"whiteboard": {
		paper: "FFFFFF", ink: "1A1A1A", muted: "404040", rule: "D4D4D4",
		accent: "1D4ED8", accentAlt: "C81E1E", tint: "FFFFFF", tintAlt: "FFFFFF",
		head: fonts.Sans, body: fonts.Sans, cover: "paper", heading: "rule", radius: 10, outline: true,
	},
	"playful": {
		paper: "FFFBF6", ink: "2E2A3B", muted: "5F586C", rule: "E9E1D6",
		accent: "D9503E", accentAlt: "15806F", tint: "FFE3D8", tintAlt: "D5F2E7",
		head: fonts.Sans, body: fonts.Sans, cover: "tint", heading: "rule", radius: 16,
	},
}

// defaultAccent is Hearth's own primary colour (theming.DefaultPrimary),
// the hearth theme's accent when a caller gives none (a test, a draft
// drawn before Theming is read).
const defaultAccent = "0082C9"

// hearthPalette is the calm default: a white page, near-black slate text,
// neutral cards and one accent, the organisation's. Cards are neutral so
// any accent sits well on them; the accent is deepened for text only as
// far as contrast needs (legible), so a light organisation colour still
// reads. Its second accent is the slate ink's mid tone, so a chart or a
// comparison never brings in a hue the organisation did not choose.
func hearthPalette(accent string) palette {
	if !isHex(accent) {
		accent = defaultAccent
	}
	return palette{
		paper: "FFFFFF", ink: "1E293B", muted: "475569", rule: "E2E8F0",
		accent: accent, accentAlt: "475569", tint: "F1F5F9", tintAlt: "F8FAFC",
		head: fonts.Sans, body: fonts.Sans, cover: "paper", heading: "rule", radius: 8,
	}
}

// paletteOf is a theme's palette in look.
func paletteOf(theme string, look Look) (palette, bool) {
	if theme == spec.DefaultTheme {
		return hearthPalette(strings.ToUpper(strings.TrimPrefix(look.Accent, "#"))), true
	}
	p, ok := palettes[theme]
	return p, ok
}

// isHex reports whether s is six hex digits.
func isHex(s string) bool {
	if len(s) != 6 {
		return false
	}
	for _, r := range s {
		if !strings.ContainsRune("0123456789ABCDEFabcdef", r) {
			return false
		}
	}
	return true
}

// Colours are a theme's colours, six hex digits each, as something drawn
// elsewhere and placed on its slides takes them (a figure from
// figures-go, drawn in the presentation's look).
type Colours struct {
	Paper, Ink, Muted, Accent, AccentAlt, Tint, TintAlt string
	Dark                                                bool
	// Rule is the theme's hairline colour; Radius a card's corner in
	// points; Outline draws cards as ink outlines (whiteboard);
	// SerifHeadings sets headings in the serif (an infographic drawn in
	// the theme, internal/slides/poster, takes all four).
	Rule          string
	Radius        float64
	Outline       bool
	SerifHeadings bool
}

// ColoursOf is theme's colours in look; false for a theme nothing draws.
func ColoursOf(theme string, look Look) (Colours, bool) {
	p, ok := paletteOf(theme, look)
	if !ok {
		return Colours{}, false
	}
	return Colours{Paper: p.paper, Ink: p.ink, Muted: p.muted, Accent: p.accent, AccentAlt: p.accentAlt, Tint: p.tint, TintAlt: p.tintAlt, Dark: p.dark,
		Rule: p.rule, Radius: p.radius, Outline: p.outline, SerifHeadings: p.head.IsSerif()}, true
}
