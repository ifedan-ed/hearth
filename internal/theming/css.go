package theming

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// Palette is every colour the web app's tokens take from the primary
// colour, for light and dark (web/src/styles.css names them): Fluent 2's
// brand aliases, picked from the colour's ramp (ramp.go). Text on the
// accent always passes WCAG AA (4.5:1): the primary is darkened (light) or
// lightened (dark) just enough, so a pale primary still gives readable
// buttons. The accent is also text (links, counts) on the page's
// surfaces, so it is darkened (lightened) until it reads on the darkest
// light surface (#ebebeb, the selected row's grey) and the lightest dark
// one (#292929, the dark surface) as well.
type Palette struct {
	Brand, BrandText                                  string
	Accent, AccentHover, AccentText                   string
	AccentSoft, AccentSoftHover, AccentSoftText       string
	DarkAccent, DarkAccentHover, DarkAccentText       string
	DarkAccentSoft, DarkAccentSoftHover, DarkSoftText string
}

// PaletteOf derives the palette from a primary colour (#rrggbb). The
// accents are the colour made readable (Fluent's brand80 in light and
// brand100 in dark are readable by design for Fluent's blue; for any
// colour they have to be found); the pale and deep tints are ramp steps,
// as Fluent's colorBrandBackground2 (brand160 light, brand20 dark) and
// its hover.
func PaletteOf(primary string) Palette {
	p, ok := parseHex(primary)
	if !ok {
		p, _ = parseHex(DefaultPrimary)
	}
	ramp := RampOf(p)
	lightSurface, _ := parseHex("#ebebeb")
	readableInLight := func(c rgb) bool { return contrast(c, white) >= 4.5 && contrast(c, lightSurface) >= 4.5 }
	darkSurface, _ := parseHex("#292929")
	readableInDark := func(c rgb) bool { return contrast(c, black) >= 4.5 && contrast(c, darkSurface) >= 4.5 }
	// The header: the primary itself, with white text when it reads
	// (3:1, as icons and the app's name are large), else black.
	brandText := white
	if contrast(p, white) < 3 {
		brandText = black
	}
	accent := toward(p, black, readableInLight)
	dark := toward(p, white, readableInDark)
	return Palette{
		Brand: p.hex(), BrandText: brandText.hex(),
		Accent: accent.hex(), AccentHover: accent.mix(black, 0.12).hex(), AccentText: "#ffffff",
		AccentSoft: ramp.Step(160).hex(), AccentSoftHover: ramp.Step(150).hex(), AccentSoftText: ramp.Step(20).hex(),
		DarkAccent: dark.hex(), DarkAccentHover: dark.mix(white, 0.15).hex(), DarkAccentText: "#000000",
		DarkAccentSoft: ramp.Step(20).hex(), DarkAccentSoftHover: ramp.Step(30).hex(), DarkSoftText: ramp.Step(150).hex(),
	}
}

// CSS is the theme stylesheet for an effective theme: only the tokens
// that differ from the defaults built into web/src/styles.css. It is ""
// for the defaults, so a default instance links no extra stylesheet.
func CSS(e Effective) string {
	if e.Primary == DefaultPrimary && e.pageIsDefault() {
		return ""
	}
	pal := PaletteOf(e.Primary)
	var b strings.Builder
	light := fmt.Sprintf("--brand:%s;--brand-text:%s;--accent:%s;--accent-hover:%s;--accent-text:%s;--accent-soft:%s;--accent-soft-hover:%s;--accent-soft-text:%s;--page-text:%s;",
		pal.Brand, pal.BrandText, pal.Accent, pal.AccentHover, pal.AccentText, pal.AccentSoft, pal.AccentSoftHover, pal.AccentSoftText, e.pageText())
	if page := e.pageCSS(); page != "" {
		light += "--page:" + page + ";"
	}
	if !e.pageIsDefault() {
		// The admins' background colour, for the signed-out pages'
		// designs (web/src/screens/signin): the ground a colour is drawn
		// as, and what a picture stands on until it has loaded.
		light += "--signin-ground:" + e.Background.Color + ";"
	}
	dark := fmt.Sprintf("--accent:%s;--accent-hover:%s;--accent-text:%s;--accent-soft:%s;--accent-soft-hover:%s;--accent-soft-text:%s;",
		pal.DarkAccent, pal.DarkAccentHover, pal.DarkAccentText, pal.DarkAccentSoft, pal.DarkAccentSoftHover, pal.DarkSoftText)
	// The same selectors as styles.css's dark blocks, so these win by
	// coming later with equal specificity.
	fmt.Fprintf(&b, ":root{%s}\n", light)
	fmt.Fprintf(&b, "@media (prefers-color-scheme: dark){:root:not([data-theme='light']):not([data-theme='light-contrast']){%s}}\n", dark)
	fmt.Fprintf(&b, ":root[data-theme='dark'],:root[data-theme='dark-contrast']{%s}\n", dark)
	return b.String()
}

// CSSVersion names a stylesheet's content, for its cache-busting URL.
func CSSVersion(css string) string {
	h := sha256.Sum256([]byte(css))
	return hex.EncodeToString(h[:6])
}

func (e Effective) pageIsDefault() bool {
	return e.Background.Kind == "default"
}

// pageCSS is the page's background as a CSS value; "" for the default
// gradient, which the stylesheet makes from --brand itself.
func (e Effective) pageCSS() string {
	if e.pageIsDefault() {
		return ""
	}
	if e.Background.Kind == "image" {
		// The URL is Hearth's own path with a hex version: nothing to escape.
		return fmt.Sprintf("url(%q) center/cover no-repeat %s", e.Background.URL, e.Background.Color)
	}
	return e.Background.Color
}

// pageText is the colour of text straight on the page (the dashboard's
// greeting, the sign-in page's name): white on a picture or a dark colour.
func (e Effective) pageText() string {
	c, ok := parseHex(e.Background.Color)
	if e.Background.Kind != "color" || !ok || contrast(c, white) >= 3 {
		return "#ffffff"
	}
	return "#000000"
}
