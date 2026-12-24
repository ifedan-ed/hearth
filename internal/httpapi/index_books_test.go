package httpapi_test

import (
	"archive/zip"
	"bytes"
	"net/url"
	"strings"
	"testing"
)

// TestIndexBookPlace: words inside an EPUB are found with the chapter they
// are in, by its title, and a link that opens the book at the passage;
// the book found by its name alone has no such link to follow.
func TestIndexBookPlace(t *testing.T) {
	e, _, _ := indexEnv(t)
	e.user("alice", false, "user")
	al := e.client()
	must(t, al.signin("alice", pw), 200)
	page := func(body string) string {
		return `<html xmlns="http://www.w3.org/1999/xhtml"><body>` + body + `</body></html>`
	}
	filler := strings.Repeat("<p>The harbour was quiet and the boats lay still on the grey water.</p>", 80)
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, f := range [][2]string{
		{"mimetype", "application/epub+zip"},
		{"META-INF/container.xml", `<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="p.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`},
		{"p.opf", `<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf" version="3.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>Sea tales</dc:title></metadata>
<manifest><item id="a" href="a.xhtml" media-type="application/xhtml+xml"/><item id="b" href="b.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="a"/><itemref idref="b"/></spine></package>`},
		{"a.xhtml", page("<h1>The Calm</h1>" + filler)},
		{"b.xhtml", page("<h1>CHAPTER II</h1><h2>The Storm</h2>" + filler + "<p>At midnight the kestrels tore the lantern from the mast.</p>" + filler)},
	} {
		w, err := z.Create(f[0])
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(f[1]))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	must(t, al.putBytes("/Books/Sea tales.epub", b.Bytes()), 200)
	settle(t, e)

	r := search(t, al, "kestrels lantern")
	if p := hitPaths(r); len(p) != 1 {
		t.Fatalf("hits: %s", r.raw)
	}
	h := r.body["hits"].([]any)[0].(map[string]any)
	p := h["passages"].([]any)[0].(map[string]any)
	if p["chapter"] != 2.0 || p["title"] != "CHAPTER II The Storm" {
		t.Errorf("chapter: %s", r.raw)
	}
	link, _ := p["link"].(string)
	u, err := url.Parse(link)
	if err != nil || u.Path != "/reader/"+h["ref"].(string) || u.Query().Get("chapter") != "1" ||
		u.Query().Get("q") != "kestrels lantern" || !strings.Contains(u.Query().Get("near"), "midnight the kestrels tore the lantern from") {
		t.Errorf("link: %q", link)
	}
	if h["link"] != "/files/all/Books/Sea%20tales.epub" {
		t.Errorf("the book's own link: %v", h["link"])
	}
}
