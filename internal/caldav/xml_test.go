package caldav

import (
	"strings"
	"testing"
	"time"
)

// Text a comment cuts into pieces is read whole, and in a time that goes
// with its length.
func TestParseTextInPieces(t *testing.T) {
	const n = 250_000
	start := time.Now()
	root, err := parse(strings.NewReader("<a>" + strings.Repeat("y", 1<<20) + "<b>in</b>" + strings.Repeat("<!---->x", n) + "</a>"))
	if err != nil {
		t.Fatal(err)
	}
	if len(root.text) != 1<<20+n || root.children[0].text != "in" {
		t.Errorf("read %d bytes, %q", len(root.text), root.children[0].text)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("it took %s", took)
	}
}
