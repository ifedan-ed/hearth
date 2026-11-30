package typst

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

// The exports typst makes itself (docs/typst-v2.md, step 5), through the
// same jail: PNG and SVG a page each, in page order, and HTML (typst's
// experimental export); anything else is refused.
func TestExportsTypstMakes(t *testing.T) {
	e := engine(t, nil)
	src := &folder{files: map[string]string{"main.typ": "= One\nFirst page 🙂.\n#pagebreak()\n= Two\nSecond page, $x^2$.\n"}}
	for _, c := range []struct {
		format string
		files  int
		magic  string
	}{{"png", 2, "\x89PNG"}, {"svg", 2, "<svg"}, {"html", 1, "<!DOCTYPE html>"}} {
		res, err := e.CompileWith(context.Background(), src, "main.typ", Options{Format: c.format, PPI: 72})
		if err != nil {
			t.Fatalf("%s: %v", c.format, err)
		}
		if len(res.Files) != c.files {
			t.Fatalf("%s: %d files", c.format, len(res.Files))
		}
		for _, f := range res.Files {
			if !bytes.Contains(f.Data[:min(len(f.Data), 200)], []byte(c.magic)) {
				t.Fatalf("%s: %s starts %q", c.format, f.Name, f.Data[:min(len(f.Data), 40)])
			}
		}
		if c.format == "html" && !strings.Contains(string(res.Files[0].Data), "Second page") {
			t.Fatal("html without the text")
		}
	}
	if _, err := e.CompileWith(context.Background(), src, "main.typ", Options{Format: "docx"}); err == nil {
		t.Fatal("a format typst does not make was taken")
	}
}
