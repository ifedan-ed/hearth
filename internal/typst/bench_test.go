package typst

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"hearth/internal/testenv/budget"
)

// pagesDoc is a document of n A4 pages of running text, headings and a
// formula each: the export budgets' input.
func pagesDoc(n int) string {
	var b strings.Builder
	b.WriteString("#set page(paper: \"a4\")\n#set text(font: \"Libertinus Serif\", size: 11pt)\n#set heading(numbering: \"1.\")\n")
	for i := range n {
		fmt.Fprintf(&b, "= Section %d\n#lorem(420)\n$ integral_0^1 x^%d dif x = 1/%d $\n#pagebreak(weak: true)\n", i+1, i+1, i+2)
	}
	return b.String()
}

// The export budgets (docs/performance.md, "Typst documents"): the whole
// export of 1, 20 and 200 pages through the confined compiler, from the
// document's files to the PDF's bytes. Held by the median of a series.
func TestExportSpeedBudgets(t *testing.T) {
	e := engine(t, func(c *Config) { c.Threads = 2; c.MemoryMB = 1536; c.Timeout = time.Minute })
	for _, c := range []struct {
		pages int
		max   time.Duration
		runs  int
	}{{1, 300 * time.Millisecond, 7}, {20, 800 * time.Millisecond, 5}, {200, 5 * time.Second, 3}} {
		src := &folder{files: map[string]string{"main.typ": pagesDoc(c.pages)}}
		var got int
		budget.Hold(t, fmt.Sprintf("export of %d pages", c.pages), c.max, c.runs, "", 0, func() {
			res, err := e.Compile(context.Background(), src, "main.typ")
			if err != nil {
				t.Fatal(err)
			}
			got = res.Pages
		})
		if got != c.pages {
			t.Fatalf("%d pages made, want %d", got, c.pages)
		}
	}
}
