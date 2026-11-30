package typst

import (
	"context"
	"regexp"
	"strings"
	"testing"
)

// Markdown's text is data: whatever Typst would read as code, markup or
// math is escaped, so a Markdown file cannot run anything.
func TestMarkdownTextIsNeverCode(t *testing.T) {
	src := "# Title #read(\"/etc/passwd\")\n\nCosts $5 and $6, see <ref> @cite, *a* _b_ // not a comment\n\n" +
		"A line\n2024. was a year\n\n= not a heading\n\n[link](javascript:alert(1)) and [web](https://example.com)\n\n<script>alert(1)</script>\n"
	out := MarkdownToTypst([]byte(src), nil)
	body := out[len(markdownStyle):]
	for _, raw := range []string{"#read(", "$5", "<ref>", "@cite", "// not", "2024.", "= not", "javascript:"} {
		// Unescaped: not preceded by a backslash.
		if regexp.MustCompile(`(^|[^\\])` + regexp.QuoteMeta(raw)).MatchString(body) {
			t.Errorf("%q came through unescaped:\n%s", raw, body)
		}
	}
	// Raw HTML is shown as text, inside a string.
	if !strings.Contains(body, `#raw(block: true, lang: "html", "<script>alert(1)</script>")`) {
		t.Errorf("raw HTML is not plain text:\n%s", body)
	}
	if !strings.Contains(body, `#link("https://example.com")`) {
		t.Errorf("the web link is missing:\n%s", body)
	}
}

// Every construct the viewer shows compiles, pictures from the folder
// included and ones outside it left out.
func TestMarkdownCompiles(t *testing.T) {
	e := engine(t, nil)
	md := "# Guide\n\n**Bold**, *em*, ~~gone~~, `code`, a [link](https://example.com).\n\n- [x] done\n- [ ] open\n  1. nested\n\n" +
		"| a | b |\n|:--|--:|\n| 1 | 2 |\n\n```sh\necho hi\n```\n\n> quoted\n\n---\n\n![pic](img/dot.png) ![out](../x.png) ![web](https://x/y.png)\n"
	doc := MarkdownToTypst([]byte(md), func(ref string) string { return Clean("guide.md", ref) })
	res, err := e.Compile(context.Background(), &folder{files: map[string]string{"main.typ": doc, "img/dot.png": png1}}, "main.typ")
	if err != nil {
		t.Fatalf("%v\n%s", err, doc[len(markdownStyle):])
	}
	if res.Staged != 2 {
		t.Errorf("staged %d files, want the document and its picture", res.Staged)
	}
}
