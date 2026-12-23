package savedpages

import (
	"net/netip"
	"strings"
	"testing"
)

func TestClean(t *testing.T) {
	const at = "https://site.example/a/page"
	for _, c := range []struct{ name, in, want string }{
		{"kept", `<h1 id=x class=y>Title</h1><p style="color:red">One <em>two</em></p>`, `<h1>Title</h1><p>One <em>two</em></p>`},
		{"links made whole", `<p><a href="../b?x=1&y=2" onclick="f()">b</a></p>`, `<p><a href="https://site.example/b?x=1&amp;y=2" target="_blank" rel="noopener noreferrer">b</a></p>`},
		{"links that act", `<p><a href="javascript:f()">a</a><a href=" JAVASCRIPT:f()">b</a><a href="data:text/html,x">c</a><a href="#top">d</a><a href="mailto:a@b.example">e</a></p>`,
			`<p>abcd<a href="mailto:a@b.example" target="_blank" rel="noopener noreferrer">e</a></p>`},
		{"unwrapped", `<section><span>text</span></section>`, `text`},
		{"left out whole", `<p>a</p><script>b</script><style>c</style><iframe>d</iframe><svg><text>e</text></svg><form><button>f</button></form><img src="https://t.example/p" alt="g"><p>h</p>`, `<p>a</p><p>h</p>`},
		{"cells", `<table><tr><td colspan="2" rowspan="x" width="9">a</td></tr></table>`, `<table><tbody><tr><td colspan="2">a</td></tr></tbody></table>`},
		{"text stays text", `<p>1 &lt; 2 &amp;&amp; <b>x</b></p>`, `<p>1 &lt; 2 &amp;&amp; <b>x</b></p>`},
		{"no words", `<div><p> </p><img src=x></div>`, ``},
	} {
		if got := clean(c.in, at); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
	}
	// Deeper than any page: the words are kept, the nesting is not. Deeper
	// than the parser goes there is no clean HTML, and the plain text is shown.
	nested := func(n int) string {
		return clean(strings.Repeat("<blockquote>", n)+"end"+strings.Repeat("</blockquote>", n), at)
	}
	if deep := nested(300); !strings.Contains(deep, "end") || strings.Count(deep, "<blockquote>") > maxDepth+1 {
		t.Fatalf("a deep page: %d quotes", strings.Count(deep, "<blockquote>"))
	}
	if deep := nested(5000); deep != "" {
		t.Fatalf("a page past the parser's depth: %.80s", deep)
	}
}

func TestWebAddress(t *testing.T) {
	for in, want := range map[string]string{
		"https://example.org/a?b=1": "https://example.org/a?b=1", " example.org/page ": "https://example.org/page", "http://8.8.8.8/x": "http://8.8.8.8/x",
	} {
		if got, err := webAddress(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, in := range []string{"", "ftp://example.org", "javascript:alert(1)", "https://", "https://user:pw@example.org", "https://localhost/x", "http://hearth-postgres:5432",
		"http://127.0.0.1/", "http://10.0.0.5", "http://[::1]/", "http://" + netip.AddrFrom4([4]byte{100, 100, 100, 100}).String() + "/", "http://127.1/", "http://0x7f.0.0.1/", "http://2130706433/", "http://nas.local/", "https://a b.example/"} {
		if got, err := webAddress(in); err == nil {
			t.Errorf("%q was taken as %q", in, got)
		}
	}
}

func TestClip(t *testing.T) {
	if got := clip("ab\x00c\xffé", 100); got != "abc�é" {
		t.Fatalf("%q", got)
	}
	if got := clip("aé", 2); got != "a" {
		t.Fatalf("half a character: %q", got)
	}
}
