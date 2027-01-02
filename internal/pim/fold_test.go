package pim

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

// A long value that is not UTF-8 is folded like any other, and reads back
// as it was.
func TestFoldNotUTF8(t *testing.T) {
	// Without an end the folding would fill the memory before the test's
	// own time limit.
	defer time.AfterFunc(5*time.Second, func() { panic("the folding does not end") }).Stop()
	for _, v := range []string{strings.Repeat("\x80", 300), strings.Repeat("é", 20) + strings.Repeat("\xbf", 100) + "end"} {
		var b bytes.Buffer
		writeFolded(&b, v)
		for _, l := range strings.Split(b.String(), "\r\n") {
			if len(l) > 75 {
				t.Errorf("a line of %d", len(l))
			}
		}
		if got := strings.TrimSuffix(strings.ReplaceAll(b.String(), "\r\n ", ""), "\r\n"); got != v {
			t.Errorf("%q became %q", v, got)
		}
	}
}
