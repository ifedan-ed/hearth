package theming

import (
	"strings"
	"testing"
)

// The default palette is what web/src/styles.css draws without a theme
// stylesheet; this test holds the two together.
func TestDefaultPalette(t *testing.T) {
	p := PaletteOf(DefaultPrimary)
	want := Palette{Brand: "#0082c9", BrandText: "#ffffff", Accent: "#006da9", AccentHover: "#006095", AccentText: "#ffffff",
		AccentSoft: "#e6f3fa", AccentSoftHover: "#d1e9f5", AccentSoftText: "#002a40",
		DarkAccent: "#2e99d3", DarkAccentHover: "#4da8da", DarkAccentText: "#000000",
		DarkAccentSoft: "#002a40", DarkAccentSoftHover: "#003754", DarkSoftText: "#d1e9f5"}
	if p != want {
		t.Fatalf("default palette changed: update web/src/styles.css and this test\n got %+v", p)
	}
}

// Text on the accent, and the dark accent as text on dark surfaces, pass
// WCAG AA for any primary.
func TestAccentReadable(t *testing.T) {
	for _, c := range []string{"#0082c9", "#ffff00", "#ffffff", "#000000", "#c2410c", "#7fdbff", "#2ecc40"} {
		p := PaletteOf(c)
		a, _ := parseHex(p.Accent)
		d, _ := parseHex(p.DarkAccent)
		light, _ := parseHex("#ebebeb")
		surface, _ := parseHex("#292929")
		if contrast(a, white) < 4.5 || contrast(a, light) < 4.5 || contrast(d, black) < 4.5 || contrast(d, surface) < 4.5 {
			t.Errorf("%s: accent %s (%.2f) dark %s (%.2f)", c, p.Accent, contrast(a, white), p.DarkAccent, contrast(d, black))
		}
	}
}

func TestCSSOnlyWhenChanged(t *testing.T) {
	e := Effective{Primary: DefaultPrimary, Background: Background{Kind: "default", Color: DefaultPrimary}}
	if CSS(e) != "" {
		t.Fatal("the default theme needs no stylesheet")
	}
	e.Primary = "#2ecc40"
	css := CSS(e)
	if !strings.Contains(css, "--brand:#2ecc40") || !strings.Contains(css, "data-theme='dark'") || strings.Contains(css, "--page:") {
		t.Fatalf("css: %s", css)
	}
	e.Background = Background{Kind: "image", Color: "#000000", URL: ImagePath("background", "abc")}
	if !strings.Contains(CSS(e), `url("/api/v1/theming/images/background?v=abc")`) {
		t.Fatalf("background: %s", CSS(e))
	}
	// The admins' background colour reaches the signed-out pages' designs
	// with a picture (what it stands on until it has loaded) and with a
	// colour (the ground itself), and not with Hearth's own background.
	if !strings.Contains(CSS(e), "--signin-ground:#000000;") {
		t.Fatalf("ground under a picture: %s", CSS(e))
	}
	e.Background = Background{Kind: "color", Color: "#102030"}
	if !strings.Contains(CSS(e), "--signin-ground:#102030;") {
		t.Fatalf("ground colour: %s", CSS(e))
	}
	e.Background = Background{Kind: "default", Color: "#102030"}
	if strings.Contains(CSS(e), "--signin-ground") {
		t.Fatalf("a ground without a background of the admins': %s", CSS(e))
	}
}

func TestValidColor(t *testing.T) {
	for s, ok := range map[string]bool{"#0082c9": true, "#0082C9": false, "0082c9": false, "#fff": false, "#0082c9;}": false} {
		if ValidColor(s) != ok {
			t.Errorf("%q", s)
		}
	}
}

// The default ramp is the one docs/design-system.md lists, brand10 to
// brand160, with the primary itself at brand80.
func TestDefaultRamp(t *testing.T) {
	p, _ := parseHex(DefaultPrimary)
	got := RampOf(p).Hex()
	if got[7] != DefaultPrimary {
		t.Fatalf("brand80 is %s, not the primary", got[7])
	}
	want := [16]string{"#001a28", "#002a40", "#003754", "#004469", "#005381", "#006399", "#0072b1", "#0082c9",
		"#1f91cf", "#3da0d6", "#5cafdc", "#75bce2", "#8fc8e7", "#add7ee", "#d1e9f5", "#e6f3fa"}
	if got != want {
		t.Fatalf("default ramp changed: update docs/design-system.md and this test\n got %q", got)
	}
}
