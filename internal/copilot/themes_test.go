package copilot

import "testing"

// A theme the model passes is kept only when the person's question
// names it, by its id or its name, as a word (live, the model chose
// "amber" for bees unasked).
func TestNamesTheme(t *testing.T) {
	for _, c := range []struct {
		q, theme string
		want     bool
	}{
		{"Make a presentation about bees", "amber", false},
		{"Make a presentation about bees in the Amber theme", "amber", true},
		{"slides on the night sky, dark style", "night", true},
		{"slides on nightingales", "night", false},
		{"a deck on classical music", "classic", false},
		{"a deck on music, classic look", "classic", true},
		{"make it playful", "playful", true},
	} {
		if got := namesTheme(c.q, c.theme); got != c.want {
			t.Errorf("%q, %s: %v", c.q, c.theme, got)
		}
	}
}
