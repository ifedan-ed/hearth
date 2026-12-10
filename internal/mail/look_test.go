package mail

import "testing"

// TestReadable: every theme colour gives a header and button whose text
// reads at 4.5:1; a colour that already does is kept.
func TestReadable(t *testing.T) {
	for _, c := range []string{"#0070ad", "#ffffff", "#000000", "#2f9e44", "#e8590c", "#868e96", "#7048e8", "#fab005", "nonsense"} {
		bg, fg := Readable(c)
		if Contrast(bg, fg) < 4.5 {
			t.Errorf("%s: %s on %s reads at %.2f", c, fg, bg, Contrast(bg, fg))
		}
	}
	if bg, _ := Readable("#000000"); bg != "#000000" {
		t.Errorf("black changed to %s", bg)
	}
}
