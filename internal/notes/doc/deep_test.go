package doc

import (
	"strings"
	"testing"
	"time"
)

// A page of nothing but nested quotes or lists is read in no time, and
// its line is kept whole (as source, deeper than maxDepth).
func TestDeepNesting(t *testing.T) {
	for name, src := range map[string]string{
		"quotes": strings.Repeat(">", 100_000) + " a\n",
		"lists":  strings.Repeat("- ", 100_000) + "a\n",
		"both":   strings.Repeat("> - ", 50_000) + "a\n\nlast\n",
	} {
		done := make(chan *Node, 1)
		go func() { done <- ParseMarkdown([]byte(src)) }()
		select {
		case d := <-done:
			if line, _, _ := strings.Cut(src, "\n"); !strings.Contains(Markdown(d), line) {
				t.Errorf("%s: the line is not kept whole", name)
			}
		case <-time.After(20 * time.Second):
			t.Errorf("%s: still reading", name)
		}
	}
}
