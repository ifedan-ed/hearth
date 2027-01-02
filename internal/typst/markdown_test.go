package typst

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"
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

// Text right after code, emphasis or a link is text, not its arguments or a
// field of it.
func TestMarkdownTextAfterAnExpression(t *testing.T) {
	for src, want := range map[string]string{
		"`foo`(bar)":                       `#raw("foo");(bar)`,
		"**Note**(see below)":              `#strong[Note];(see below)`,
		"*a*.b":                            `#emph[a];.b`,
		"~~a~~[b]":                         `#strike[a];\[b\]`,
		"`config`.json":                    `#raw("config");.json`,
		"[w](https://example.com).com (x)": `#link("https://example.com")[w];.com (x)`,
		"![p](p.png)(x)":                   `#box(image("/p.png", width: 100%));(x)`,
	} {
		out := MarkdownToTypst([]byte(src), func(ref string) string { return ref })
		if got := strings.TrimSpace(out[len(markdownStyle):]); got != want {
			t.Errorf("%s: %s, want %s", src, got, want)
		}
	}
}

// The text is the file's: escapes and character references read as they
// stand for, a list item's second line stays in it, a number that opens a
// heading or an item begins no list, and strings hold spaces and joined
// characters as they are.
func TestMarkdownTextIsTheFiles(t *testing.T) {
	for src, want := range map[string]string{
		`5 \* 3, a\_b`:                   `5 \* 3, a\_b`,
		`\#x &amp; &lt;b&gt; \&amp;`:     `\#x & \<b\> &amp;`,
		"a&nbsp;b":                       "a\u00a0b",
		"- one\n  two\n- three":          "- one two\n- three",
		"- one  \n  two":                 `- one \ two`,
		"# 1. Start":                     `#heading(level: 1)[1\. Start]`,
		`- 1\. x`:                        `- 1\. x`,
		"`a\u00a0👩\u200d💻\\\"`":          `#raw("a` + "\u00a0👩\u200d💻" + `\\\"")` + ";",
		"`a\x1bb`":                       `#raw("a\u{1b}b");`,
		"![s](<at 9.41\u202fAM.png>)":    `#box(image("/at 9.41` + "\u202f" + `AM.png", width: 100%));`,
		`[w](https://e.com/?a&amp;b\_c)`: `#link("https://e.com/?a&b_c")[w];`,
	} {
		out := MarkdownToTypst([]byte(src), func(ref string) string { return ref })
		if got := strings.TrimSpace(out[len(markdownStyle):]); got != want {
			t.Errorf("%q: %q, want %q", src, got, want)
		}
	}
}

// A picture that cannot be had is named in its place.
func TestMarkdownPictureLeftOut(t *testing.T) {
	out := MarkdownToTypst([]byte("![The *boat*](gone.png) and ![](data:image/png;base64,AAAA)"), func(string) string { return "" })
	if got, want := strings.TrimSpace(out[len(markdownStyle):]), `[Picture left out: The #emph[boat];] and [Picture left out]`; got != want {
		t.Errorf("%s, want %s", got, want)
	}
}

// Lists, quotes and emphasis inside each other without end are written in
// good time, at a size like the file's, with their words: they used up the
// server's memory or stack.
func TestMarkdownNestedWithoutEnd(t *testing.T) {
	deep := strings.Repeat("*a ", 400_000) + strings.Repeat("b* ", 400_000)
	for name, src := range map[string]string{
		"lists":    strings.Repeat("- ", 50_000) + "last\n",
		"numbers":  strings.Repeat("1. ", 50_000) + "last\n",
		"quotes":   strings.Repeat(">", 1_000_000) + " last\n",
		"both":     strings.Repeat("> - ", 50_000) + "last\n",
		"emphasis": deep + "last\n",
		"heading":  "# " + deep + "last\n",
		"table":    "| " + deep + "last |\n| --- |\n",
		"link":     "[" + deep + "last](https://example.org)\n",
	} {
		done := make(chan string, 1)
		go func() { done <- MarkdownToTypst([]byte(src), nil) }()
		select {
		case out := <-done:
			if !strings.Contains(out, "last") || len(out) > 4*len(src)+100_000 {
				t.Errorf("%s: %d bytes written of %d", name, len(out), len(src))
			}
		case <-time.After(30 * time.Second):
			t.Errorf("%s: still writing", name)
		}
	}
	// What people write is as it was.
	out := MarkdownToTypst([]byte("- a\n  - b\n    - ***c** d*\n"), nil)
	if got := strings.TrimSpace(out[len(markdownStyle):]); got != "- a\n  - b\n    - #emph[#strong[c]; d];" {
		t.Errorf("%q", got)
	}
}

// Every construct the viewer shows compiles, pictures from the folder
// included and ones outside it left out.
func TestMarkdownCompiles(t *testing.T) {
	e := engine(t, nil)
	md := "# Guide\n\n**Bold**, *em*, ~~gone~~, `code`, a [link](https://example.com).\n\n- [x] done\n- [ ] open\n  1. nested\n\n" +
		"| a | b |\n|:--|--:|\n| 1 | 2 |\n\n```sh\necho hi\n```\n\n`foo`(bar) **Note**(see below) *a*.b `config`.json ~~x~~[y] `a\u00a0\u200d\x1bb`\n\n# 1. Start\n\n> quoted\n\n---\n\n![pic](img/dot.png) ![out](../x.png) ![web](https://x/y.png)\n"
	doc := MarkdownToTypst([]byte(md), func(ref string) string { return Clean("guide.md", ref) })
	res, err := e.Compile(context.Background(), &folder{files: map[string]string{"main.typ": doc, "img/dot.png": png1}}, "main.typ")
	if err != nil {
		t.Fatalf("%v\n%s", err, doc[len(markdownStyle):])
	}
	if res.Staged != 2 {
		t.Errorf("staged %d files, want the document and its picture", res.Staged)
	}
}
