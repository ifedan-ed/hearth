package reader

import (
	"archive/zip"
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
	"unicode/utf16"
)

// makeEPUB zips files into a book. A file named "!stored-big" is written
// as a highly compressible entry of that many bytes (the zip-bomb test).
func makeEPUB(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	// mimetype first, stored, as the format asks.
	w, _ := z.CreateHeader(&zip.FileHeader{Name: "mimetype", Method: zip.Store})
	_, _ = w.Write([]byte("application/epub+zip"))
	for name, body := range files {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(body))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

const containerXML = `<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
<rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`

// book3 is a small EPUB 3 book: a nav document, two chapters, a picture.
func book3(t *testing.T, ch1 string) *Book {
	t.Helper()
	data := makeEPUB(t, map[string]string{
		"META-INF/container.xml": containerXML,
		"OEBPS/content.opf": `<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf" version="3.0">
<metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title> The  Test Book </dc:title><dc:creator>Ann Author</dc:creator><dc:language>en</dc:language></metadata>
<manifest>
 <item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>
 <item id="c1" href="text/ch1.xhtml" media-type="application/xhtml+xml"/>
 <item id="c2" href="text/ch2.xhtml" media-type="application/xhtml+xml"/>
 <item id="pic" href="images/pic.png" media-type="image/png"/>
</manifest>
<spine><itemref idref="c1"/><itemref idref="c2"/><itemref idref="missing"/></spine></package>`,
		"OEBPS/nav.xhtml": `<?xml version="1.0"?><html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops"><body>
<nav epub:type="landmarks"><ol><li><a href="text/ch2.xhtml">Wrong list</a></li></ol></nav>
<nav epub:type="toc"><h1>Contents</h1><ol>
 <li><a href="text/ch1.xhtml">Chapter  One</a><ol><li><a href="text/ch1.xhtml#part2">Part two</a></li></ol></li>
 <li><span>Section heading</span><ol><li><a href="text/ch2.xhtml">Chapter Two</a></li></ol></li>
</ol></nav></body></html>`,
		"OEBPS/text/ch1.xhtml": ch1,
		"OEBPS/text/ch2.xhtml": `<html xmlns="http://www.w3.org/1999/xhtml"><body><p>Second.</p></body></html>`,
		"OEBPS/images/pic.png": "\x89PNG fake",
	})
	b, err := Open(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestOpenEPUB3(t *testing.T) {
	b := book3(t, `<html xmlns="http://www.w3.org/1999/xhtml"><body><p>One.</p></body></html>`)
	if b.Title != "The Test Book" || b.Author != "Ann Author" || b.Language != "en" {
		t.Fatalf("metadata %q %q %q", b.Title, b.Author, b.Language)
	}
	// The spine item that is not in the manifest is skipped.
	if len(b.Chapters) != 2 || b.Chapters[0].Title != "Chapter One" || b.Chapters[1].Title != "Chapter Two" {
		t.Fatalf("chapters %+v", b.Chapters)
	}
	// The landmarks nav is not the contents; a heading without a link
	// gives way to its children.
	if len(b.TOC) != 2 || b.TOC[0].Children[0].Fragment != "r-part2" || b.TOC[1].Title != "Chapter Two" || b.TOC[1].Chapter != 1 {
		t.Fatalf("toc %+v", b.TOC)
	}
}

func TestOpenEPUB2WithNCX(t *testing.T) {
	data := makeEPUB(t, map[string]string{
		"META-INF/container.xml": containerXML,
		"OEBPS/content.opf": `<package xmlns="http://www.idpf.org/2007/opf" version="2.0"><metadata><title>Old</title></metadata>
<manifest><item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/><item id="a" href="a.html" media-type="application/xhtml+xml"/></manifest>
<spine toc="ncx"><itemref idref="a"/></spine></package>`,
		"OEBPS/toc.ncx": `<ncx><navMap><navPoint><navLabel><text>Start</text></navLabel><content src="a.html#top"/>
<navPoint><navLabel><text>Inner</text></navLabel><content src="a.html#in"/></navPoint></navPoint>
<navPoint><navLabel><text>Elsewhere</text></navLabel><content src="http://example.org/"/></navPoint></navMap></ncx>`,
		"OEBPS/a.html": `<html><body><p id="top">Hi&nbsp;there</p></body></html>`,
	})
	b, err := Open(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if b.Title != "Old" || len(b.TOC) != 1 || b.TOC[0].Fragment != "r-top" || b.TOC[0].Children[0].Title != "Inner" {
		t.Fatalf("%q %+v", b.Title, b.TOC)
	}
	html, err := b.Chapter(0, func(p string) string { return "/res/" + p })
	if err != nil || !strings.Contains(html, `<p id="r-top">Hi`+"\u00a0"+`there</p>`) {
		t.Fatalf("%q %v", html, err)
	}
}

func TestSanitiseChapter(t *testing.T) {
	ch1 := `<?xml version="1.0" encoding="utf-8"?>
<!DOCTYPE html>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops" xmlns:xlink="http://www.w3.org/1999/xlink">
<head><title>Title text</title><style>body{color:red}</style><script>alert(1)</script><link rel="stylesheet" href="x.css"/></head>
<body onload="alert(2)">
<h1 id="part1" class="x" style="color:red" epub:type="title">Heading</h1>
<p onclick="alert(3)">A <a href="javascript:alert(4)">bad link</a>, <a href="ch2.xhtml">next</a>,
 <a href="#part2">here</a>, <a href="https://example.org/a?b=1&amp;c=2">web</a>, <a href="data:text/html,x">data</a>,
 <a href="../images/pic.png">picture page</a>.</p>
<img src="../images/pic.png" alt="A pic" width="100" height="50%"/>
<img src="https://tracker.example/x.png" alt="remote"/>
<img src="data:image/png;base64,AAAA"/>
<svg xmlns="http://www.w3.org/2000/svg"><image xlink:href="../images/pic.png"/><text>svg words</text><script>alert(5)</script></svg>
<form action="https://evil.example"><input name="q"/><p>inside form</p></form>
<iframe src="https://evil.example"></iframe>
<object data="x.swf"><p>fallback</p></object>
<unknown-tag id="u">kept text</unknown-tag>
<p id="part2">Part <b>two</b> &lt;script&gt;</p>
<table><tr><td colspan="2" onmouseover="x">cell</td><td colspan="abc">c2</td></tr></table>
</body></html>`
	b := book3(t, ch1)
	html, err := b.Chapter(0, func(p string) string { return "/api/res?path=" + p })
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"alert", "<script", "<style", "onclick", "onload", "javascript:", "data:", "Title text", "tracker.example",
		"evil.example", "<form", "<input", "<iframe", "<object", "fallback", "svg words", "class=", "epub:", "x.css", "colspan=\"abc\""} {
		if strings.Contains(html, bad) {
			t.Errorf("sanitised chapter still has %q:\n%s", bad, html)
		}
	}
	for _, good := range []string{
		`<h1 id="r-part1">Heading</h1>`,
		`<a href="#" data-chapter="1">next</a>`,
		`<a href="#r-part2" data-chapter="0">here</a>`,
		`<a href="https://example.org/a?b=1&amp;c=2" target="_blank" rel="noopener noreferrer">web</a>`,
		`<a>bad link</a>`, `<a>picture page</a>`,
		`<img src="/api/res?path=OEBPS/images/pic.png" alt="A pic" width="100">`,
		`[remote]`,
		`<p>inside form</p>`,
		`kept text`,
		`<p id="r-part2">Part <b>two</b> &lt;script&gt;</p>`,
		`<td colspan="2">cell</td>`,
	} {
		if !strings.Contains(html, good) {
			t.Errorf("sanitised chapter lacks %q:\n%s", good, html)
		}
	}
	// The svg's picture became a plain one.
	if strings.Count(html, `src="/api/res?path=OEBPS/images/pic.png"`) != 2 {
		t.Errorf("svg image not kept:\n%s", html)
	}
	// Resources: only what the manifest lists.
	if _, media, err := b.Resource("OEBPS/images/pic.png"); err != nil || media != "image/png" {
		t.Fatal(media, err)
	}
	if _, _, err := b.Resource("META-INF/container.xml"); err == nil {
		t.Fatal("a file outside the manifest was served")
	}
}

// A chapter is read to its end whatever its markup: a bare "<", dashes in
// a comment, tags left open, closed twice or whole (<title/>) end nothing
// early, and nothing that acts comes through by them.
func TestUntidyChapters(t *testing.T) {
	for name, c := range map[string]struct{ in, want string }{
		"a bare <":            {`<body><p>if a < b then</p><p>last</p></body>`, `<p>if a &lt; b then</p><p>last</p>`},
		"dashes in a comment": {`<body><p>one</p><!-- a -- b --><p>last</p></body>`, `<p>one</p><p>last</p>`},
		"closed twice":        {`<body><p>one</p></p></div><p>last</p></body>`, `<p>one</p><p>last</p>`},
		"left open":           {`<body><div><i>one</div><p>last</p></body>`, `<div><i>one</i></div><p>last</p>`},
		"whole title, script": {`<html><head><title/><script src="x.js"/></head><body><p>last</p></body></html>`, `<p>last</p>`},
		"empty, not closed":   {`<html><head><meta charset="utf-8"><link href="x.css"></head><body><p>a<br>b</br><input>c</p></body></html>`, `<p>a<br>bc</p>`},
		"script left raw":     {`<body><script>if (a<b) x("<p>no</p>")</script><p>last</p></body>`, `<p>last</p>`},
		"an anchor, CDATA":    {`<body><a id="n1"/><p><![CDATA[x < y]]></p></body>`, `<a id="r-n1"></a><p>x &lt; y</p>`},
		"no body":             {`<p>one</p></p><p>last</p>`, `<p>one</p><p>last</p>`},
	} {
		got, err := book3(t, c.in).Chapter(0, func(string) string { return "" })
		if err != nil || got != c.want {
			t.Errorf("%s: %q (%v), want %q", name, got, err, c.want)
		}
	}
}

// A chapter that is not in UTF-8 is read in the charset it declares, and
// bytes that are no text at all give nothing.
func TestChapterCharsets(t *testing.T) {
	page := func(head, text string) string {
		return head + "<html><body><p>" + text + "</p><p>end</p></body></html>"
	}
	wide := "\xff\xfe"
	for _, c := range utf16.Encode([]rune(page(`<?xml version="1.0" encoding="utf-16"?>`, "Café “Ω”"))) {
		wide += string([]byte{byte(c), byte(c >> 8)})
	}
	for name, c := range map[string]struct{ in, want string }{
		"windows-1252":  {page(`<?xml version="1.0" encoding="windows-1252"?>`, "Caf\xe9 \x93now\x94"), "<p>Café “now”</p><p>end</p>"},
		"iso-8859-2":    {page(`<?xml version='1.0' encoding='ISO-8859-2'?>`, "\xb1"), "<p>ą</p><p>end</p>"},
		"by its meta":   {`<html><head><meta charset="windows-1251"/></head><body><p>` + "\xcc\xe8\xf0" + `</p></body></html>`, "<p>Мир</p>"},
		"utf-16":        {wide, "<p>Café “Ω”</p><p>end</p>"},
		"a wrong byte":  {page(`<?xml version="1.0" encoding="utf-8"?>`, "a\xffb"), "<p>a\uFFFDb</p><p>end</p>"},
		"not text":      {"\x8f\x00\x9c<p>\xe1\x00", ""},
		"utf-8, though": {page(`<?xml version="1.0" encoding="iso-8859-1"?>`, "é"), "<p>é</p><p>end</p>"},
	} {
		got, err := book3(t, c.in).Chapter(0, func(string) string { return "" })
		if err != nil || got != c.want {
			t.Errorf("%s: %q (%v), want %q", name, got, err, c.want)
		}
	}
}

// A contents line may carry its number or its words in a <span> inside the
// link.
func TestContentsWithSpans(t *testing.T) {
	files := map[string]string{
		"META-INF/container.xml": containerXML,
		"OEBPS/content.opf": `<package><manifest><item id="nav" href="nav.xhtml" properties="nav" media-type="application/xhtml+xml"/>
<item id="a" href="a.xhtml" media-type="application/xhtml+xml"/><item id="b" href="b.xhtml" media-type="application/xhtml+xml"/></manifest>
<spine><itemref idref="a"/><itemref idref="b"/></spine></package>`,
		"OEBPS/nav.xhtml": `<html><body><nav epub:type="toc"><ol><li><a href="a.xhtml"><span>1</span> Introduction</a></li>
<li><span>Part <span>two</span></span><ol><li><a href="b.xhtml#x"><span><span>2</span> Method</span></a></li></ol></li></ol></nav></body></html>`,
		"OEBPS/a.xhtml": `<html><body><p>a</p></body></html>`,
		"OEBPS/b.xhtml": `<html><body><p>b</p></body></html>`,
	}
	data := makeEPUB(t, files)
	b, err := Open(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if len(b.TOC) != 2 || b.TOC[0].Title != "1 Introduction" || b.TOC[1].Title != "2 Method" || b.TOC[1].Chapter != 1 || b.TOC[1].Fragment != "r-x" {
		t.Fatalf("contents %+v", b.TOC)
	}
	if b.Chapters[0].Title != "1 Introduction" || b.Chapters[1].Title != "2 Method" {
		t.Errorf("chapters %+v", b.Chapters)
	}
}

// Contents nested deeper than any book's keep every entry, those below the
// last level kept at that level.
func TestContentsLevels(t *testing.T) {
	const nested = 300
	data := makeEPUB(t, map[string]string{
		"META-INF/container.xml": containerXML,
		"OEBPS/content.opf": `<package><manifest><item id="nav" href="nav.xhtml" properties="nav" media-type="application/xhtml+xml"/>
<item id="a" href="a.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="a"/></spine></package>`,
		"OEBPS/nav.xhtml": `<html><body><nav epub:type="toc">` + strings.Repeat(`<ol><li><a href="a.xhtml">In</a>`, nested) +
			strings.Repeat(`</li></ol>`, nested-1) + `</li><li><a href="a.xhtml">Last</a></li></ol></nav></body></html>`,
		"OEBPS/a.xhtml": `<html><body><p>a</p></body></html>`,
	})
	b, err := Open(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	entries, deepest := 0, 0
	var walk func([]TOCEntry, int)
	walk = func(es []TOCEntry, depth int) {
		for _, e := range es {
			entries, deepest = entries+1, max(deepest, depth)
			walk(e.Children, depth+1)
		}
	}
	walk(b.TOC, 0)
	if entries != nested+1 || deepest != tocLevels || len(b.TOC) != 2 || b.TOC[1].Title != "Last" {
		t.Fatalf("%d entries, the deepest at %d; at the top %d", entries, deepest, len(b.TOC))
	}
}

func TestHostileBooks(t *testing.T) {
	// Not a zip, no container, a container pointing nowhere.
	for name, data := range map[string][]byte{
		"not a zip":    []byte("hello"),
		"no container": makeEPUB(t, map[string]string{"x.txt": "x"}),
		"no package":   makeEPUB(t, map[string]string{"META-INF/container.xml": containerXML}),
	} {
		if _, err := Open(bytes.NewReader(data), int64(len(data))); !errors.Is(err, ErrNotEPUB) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Path traversal: references climbing out of the zip resolve to
	// nothing, and names with ".." are only keys.
	data := makeEPUB(t, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="../../etc/content.opf"/></rootfiles></container>`,
		"etc/content.opf": `<package><manifest><item id="a" href="../../../../a.xhtml" media-type="application/xhtml+xml"/>
<item id="p" href="/../../etc/passwd" media-type="text/plain"/></manifest><spine><itemref idref="a"/></spine></package>`,
		"a.xhtml": `<html><body><p>top</p><img src="../../../../etc/passwd"/></body></html>`,
	})
	b, err := Open(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if html, _ := b.Chapter(0, func(p string) string { return "/r/" + p }); strings.Contains(html, "<img") {
		t.Fatalf("a picture outside the manifest was linked: %s", html)
	}
	// A zip bomb: a chapter whose real size passes the limit (whatever
	// the directory claims) is refused, not unpacked.
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for name, body := range map[string]string{
		"META-INF/container.xml": containerXML,
		"OEBPS/content.opf":      `<package><manifest><item id="a" href="a.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="a"/></spine></package>`,
	} {
		w, _ := z.Create(name)
		_, _ = w.Write([]byte(body))
	}
	w, _ := z.Create("OEBPS/a.xhtml")
	chunk := bytes.Repeat([]byte("a"), 1<<20)
	for range maxPart>>20 + 1 {
		_, _ = w.Write(chunk)
	}
	_ = z.Close()
	if buf.Len() > 1<<20 {
		t.Fatalf("the bomb is %d bytes compressed", buf.Len())
	}
	b, err = Open(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Chapter(0, func(string) string { return "" }); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("bomb chapter: %v", err)
	}
	if _, err := Open(bytes.NewReader(nil), MaxBook+1); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("a book over the limit: %v", err)
	}
}

// TestSampleBooks opens real public-domain EPUBs when they are at hand
// (READER_SAMPLES: a folder with moby-dick.epub and
// childrens-literature.epub from IDPF's epub3-samples) and sanitises every
// chapter.
func TestSampleBooks(t *testing.T) {
	dir := os.Getenv("READER_SAMPLES")
	if dir == "" {
		t.Skip("READER_SAMPLES not set")
	}
	for _, name := range []string{"moby-dick.epub", "childrens-literature.epub"} {
		data, err := os.ReadFile(dir + "/" + name)
		if err != nil {
			t.Fatal(err)
		}
		b, err := Open(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(name, err)
		}
		if b.Title == "" || len(b.TOC) == 0 {
			t.Fatalf("%s: %q, %d entries", name, b.Title, len(b.TOC))
		}
		total := 0
		for i := range b.Chapters {
			html, err := b.Chapter(i, func(p string) string { return "/r?p=" + p })
			if err != nil {
				t.Fatal(name, i, err)
			}
			total += len(html)
		}
		t.Logf("%s: %q by %q, %d chapters, %d TOC entries, %d bytes of HTML", name, b.Title, b.Author, len(b.Chapters), len(b.TOC), total)
	}
}
