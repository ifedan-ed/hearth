package extract

import "testing"

// TestTidyLineEndHyphen: PDFium's mark for a hyphen it took off at a
// line's end (\x02) is taken out, so the word is whole for the index.
func TestTidyLineEndHyphen(t *testing.T) {
	if got := tidy("iron\x02fortified for\x02mula  \r\n\n\n\nnext"); got != "ironfortified formula\n\nnext" {
		t.Fatalf("%q", got)
	}
}
