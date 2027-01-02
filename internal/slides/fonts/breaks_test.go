package fonts

import (
	"strings"
	"testing"
)

func TestBreaksBetween(t *testing.T) {
	for text, want := range map[string]string{
		"光合作用，叶子":    "光|合|作|用，|叶|子",
		"「はい」とカード":   "「は|い」|と|カー|ド",
		"约42%的leaf光": "约|42%|的|leaf|光",
		"ไทยน้ำ":     "ไท|ย|น้ำ",
		"plain word": "plain word",
	} {
		var b strings.Builder
		runes := []rune(text)
		for i, r := range runes {
			b.WriteRune(r)
			if i+1 < len(runes) && BreaksBetween(r, runes[i+1]) {
				b.WriteByte('|')
			}
		}
		if b.String() != want {
			t.Errorf("%s: %s, want %s", text, b.String(), want)
		}
	}
}
