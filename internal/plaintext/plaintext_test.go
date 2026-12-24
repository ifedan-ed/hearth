package plaintext

import (
	"encoding/json"
	"os"
	"testing"
)

// TestOf: a text without its Markdown marks, held to the cases the web's
// plainText is held to (testdata/plaintext.json).
func TestOf(t *testing.T) {
	raw, err := os.ReadFile("testdata/plaintext.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct{ Text, Plain string }
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases) == 0 {
		t.Fatalf("cases: %v", err)
	}
	for _, c := range cases {
		if got := Of(c.Text); got != c.Plain {
			t.Errorf("Of(%q) = %q, want %q", c.Text, got, c.Plain)
		}
	}
}

// TestLine: a comment as a history quotes it, never empty.
func TestLine(t *testing.T) {
	for text, want := range map[string]string{
		"**Order** the [seeds](https://x.org/a)\n- basil\n> soon": "Order the seeds basil soon",
		"2 * 3 * 4 and snake_case":                                "2 * 3 * 4 and snake_case",
		"---":                                                     "---",
	} {
		if got := Line(text); got != want {
			t.Errorf("Line(%q) = %q, want %q", text, got, want)
		}
	}
}

// TestTyped: what a form sends, fit to keep.
func TestTyped(t *testing.T) {
	for text, want := range map[string]string{
		"one\r\ntwo\rthree\n": "one\ntwo\nthree\n", "Sa\x00m": "Sam", "Sam\xff": "Sam", "a\tb\x1b": "a\tb", "Zoë Ọlá 山田": "Zoë Ọlá 山田",
	} {
		if got := Typed(text); got != want {
			t.Errorf("Typed(%q) = %q, want %q", text, got, want)
		}
	}
}
