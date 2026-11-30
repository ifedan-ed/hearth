package preview

import (
	"archive/zip"
	"bytes"
	"context"
	"testing"
)

// epubWith is a small EPUB whose package names cover.jpg as its cover
// (EPUB 2's meta or EPUB 3's cover-image), or no cover.
func epubWith(t *testing.T, cover []byte, epub3 bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	put := func(name, body string) {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(body))
	}
	put("mimetype", "application/epub+zip")
	put("META-INF/container.xml", `<?xml version="1.0"?><container xmlns="urn:oasis:names:tc:opendocument:xmlns:container" version="1.0"><rootfiles><rootfile full-path="OPS/book.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`)
	meta, props := `<meta name="cover" content="pic"/>`, ""
	if epub3 {
		meta, props = "", ` properties="cover-image"`
	}
	if cover == nil {
		meta, props = "", ""
	}
	put("OPS/book.opf", `<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf" version="3.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>T</dc:title>`+meta+`</metadata>
<manifest><item id="c1" href="c1.xhtml" media-type="application/xhtml+xml"/><item id="pic" href="cover.jpg" media-type="image/jpeg"`+props+`/></manifest><spine><itemref idref="c1"/></spine></package>`)
	put("OPS/c1.xhtml", `<html xmlns="http://www.w3.org/1999/xhtml"><body><p>Text.</p></body></html>`)
	if cover != nil {
		put("OPS/cover.jpg", string(cover))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestEPUBCover: a book's thumbnail is its cover, scaled, whichever way
// the package names it; a book without one has none.
func TestEPUBCover(t *testing.T) {
	g := withImages(t)
	ctx := context.Background()
	jpg := encodeJPEG(t, halves(400, 600))
	for _, epub3 := range []bool{false, true} {
		data, _, err := g.Generate(ctx, "application/epub+zip", BytesSource(epubWith(t, jpg, epub3)), 100, 100)
		if err != nil {
			t.Fatalf("epub3 %v: %v", epub3, err)
		}
		if b := decode(t, data).Bounds(); b.Dy() != 100 || b.Dx() > 70 {
			t.Errorf("epub3 %v: %v", epub3, b)
		}
	}
	if _, _, err := g.Generate(ctx, "application/epub+zip", BytesSource(epubWith(t, nil, false)), 100, 100); err != ErrUnsupported {
		t.Errorf("no cover: %v", err)
	}
}
