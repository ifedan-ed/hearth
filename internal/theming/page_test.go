package theming

import (
	"context"
	"strings"
	"testing"
)

// The public pages follow the instance's colour and name, in the app's
// neutral colours, and read as the app's do.
func TestPageLook(t *testing.T) {
	def := Looks(nil).Of(context.Background())
	if def.Name != "Hearth" || !strings.Contains(def.CSS, "--bg: #f5f5f5") || !strings.Contains(def.CSS, "--accent:"+PaletteOf(DefaultPrimary).Accent) || strings.Contains(def.CSS, "/*") {
		t.Fatalf("the default look: %+v", def)
	}
	for _, primary := range []string{"#2ecc40", "#ffff00", "#000000"} {
		got, p := LookOf(Effective{Name: "Cloud", Primary: primary}), PaletteOf(primary)
		if got.Name != "Cloud" || !strings.Contains(got.CSS, "--accent:"+p.Accent) || !strings.Contains(got.CSS, "--accent:"+p.DarkAccent) {
			t.Fatalf("%s: %+v", primary, got)
		}
		// A free day of the booking calendar, and a link on the page.
		for _, pair := range [][2]string{{p.AccentSoftText, p.AccentSoft}, {p.DarkSoftText, p.DarkAccentSoft}, {p.Accent, "#f5f5f5"}, {p.DarkAccent, "#141414"}} {
			a, _ := parseHex(pair[0])
			b, _ := parseHex(pair[1])
			if contrast(a, b) < 4.5 {
				t.Errorf("%s: %s on %s reads at %.1f", primary, pair[0], pair[1], contrast(a, b))
			}
		}
	}
}
