package names

import (
	"strings"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	for _, n := range []string{"plain.txt", `a:b*c?d"e<f>g|h`, "日本語?.txt", " already"} {
		enc := Encode(n)
		if strings.ContainsAny(enc, Forbidden) {
			t.Errorf("%q encoded as %q keeps a forbidden character", n, enc)
		}
		if n != " already" {
			if got := Decode(enc); got != n {
				t.Errorf("%q -> %q -> %q", n, enc, got)
			}
		}
	}
}
