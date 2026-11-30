package typst

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// The fonts' families as this reader names them are the ones typst's own
// reader gives (web/src/screens/files/typst/fonts.json, written by
// typst.ts's get_font_info): the font choice (FontsFor,
// FontsForDocument) matches families by these names.
func TestFamilyNamesAreTypsts(t *testing.T) {
	data, err := os.ReadFile("../../web/src/screens/files/typst/fonts.json")
	if err != nil {
		t.Fatal(err)
	}
	var list []struct {
		File string
		Font struct {
			Info []struct{ Family string }
		}
	}
	if err := json.Unmarshal(data, &list); err != nil {
		t.Fatal(err)
	}
	fonts, err := loadFonts("../../typst/fonts")
	if err != nil {
		t.Fatal(err)
	}
	ours := map[string]string{}
	for _, f := range fonts {
		ours[f.name] = f.family
	}
	for _, f := range list {
		if want := strings.ToLower(f.Font.Info[0].Family); ours[f.File] != want {
			t.Errorf("%s: family %q, typst says %q", f.File, ours[f.File], want)
		}
	}
}
