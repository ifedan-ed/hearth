package httpapi_test

import (
	"bytes"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"hearth/internal/testpdf"
)

// textPDF is a PDF of pages of plain text (Helvetica, a line per string),
// enough of it that the index reads it as text, not a scan.
func textPDF(pages [][]string) []byte {
	var objs []string
	kids := make([]string, len(pages))
	for i := range pages {
		kids[i] = fmt.Sprintf("%d 0 R", 4+i*2)
	}
	objs = append(objs, "<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids ["+strings.Join(kids, " ")+fmt.Sprintf("] /Count %d >>", len(pages)),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	for i, lines := range pages {
		var body strings.Builder
		for j, l := range lines {
			fmt.Fprintf(&body, "BT /F1 11 Tf 50 %d Td (%s) Tj ET\n", 780-j*14, l)
		}
		objs = append(objs, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", 5+i*2),
			fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", body.Len(), body.String()))
	}
	var out strings.Builder
	out.WriteString("%PDF-1.7\n")
	offs := make([]int, len(objs))
	for i, o := range objs {
		offs[i] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	x := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&out, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, x)
	return []byte(out.String())
}

// TestReaderFind: searching inside a book finds every place in order
// with where it is; inside a PDF through the content index, page by page,
// once the index has read it; someone who cannot read the file gets
// nothing, not even whether the words are in it.
func TestReaderFind(t *testing.T) {
	e, _, _ := indexEnv(t)
	e.user("dan", false, "user")
	e.user("eve", false, "user")
	d, ev := e.client(), e.client()
	must(t, d.signin("dan", pw), 200)
	must(t, ev.signin("eve", pw), 200)
	book := upload(t, d, "/book.epub", string(readerBook(t)))
	filler := "Scheduling shared laboratory instruments by hand leaves many of them idle for long stretches."
	pdfID := upload(t, d, "/doc.pdf", string(textPDF([][]string{
		{"The first page.", filler, filler, filler},
		{"The second page holds the white whale.", filler, filler, filler},
		{"The third page.", filler, filler, "And the White Whale again."},
	})))
	find := func(c *client, id int64, q string, status int) resp {
		return must(t, c.do("GET", "/api/v1/reader/"+itoa(id)+"/find?q="+url.QueryEscape(q), nil), status)
	}

	got := find(d, book, "DARK night", 200)
	found := got.body["found"].([]any)
	if got.body["state"] != "ready" || len(found) != 1 {
		t.Fatalf("book: %s", got.raw)
	}
	f := found[0].(map[string]any)
	if f["chapter"].(float64) != 0 || !strings.HasPrefix(f["text"].(string), "One It was a dark night.") {
		t.Errorf("book place: %s", got.raw)
	}
	if n := find(d, book, "the end", 200).body["found"].([]any); len(n) != 1 || n[0].(map[string]any)["chapter"].(float64) != 1 {
		t.Errorf("chapter two: %v", n)
	}

	// The index reads the PDF in its lane: asked until it has (a fixed
	// wait for the lane to be empty failed on a loaded machine).
	ready := func(id int64, q string) resp {
		deadline := time.Now().Add(2 * time.Minute)
		for {
			r := find(d, id, q, 200)
			if r.body["state"] == "ready" || time.Now().After(deadline) {
				return r
			}
			time.Sleep(500 * time.Millisecond)
		}
	}
	got = ready(pdfID, "white whale")
	if got.body["state"] != "ready" {
		t.Fatalf("pdf: %s", got.raw)
	}
	found = got.body["found"].([]any)
	if len(found) != 2 || found[0].(map[string]any)["page"].(float64) != 2 || found[1].(map[string]any)["page"].(float64) != 3 {
		t.Errorf("pdf places: %s", got.raw)
	}

	// A long PDF: every page is read for words (the meaning search reads
	// the first 200), so a word on page 240 is found there.
	long := make([][]string, 250)
	for i := range long {
		long[i] = []string{fmt.Sprintf("Page %d of the long book.", i+1), filler, filler}
	}
	long[239] = append(long[239], "The narwhal appears only here.")
	longID := upload(t, d, "/long.pdf", string(textPDF(long)))
	got = ready(longID, "narwhal")
	found = got.body["found"].([]any)
	if got.body["state"] != "ready" || len(found) != 1 || found[0].(map[string]any)["page"].(float64) != 240 {
		t.Errorf("long pdf: %s", got.raw)
	}

	// Not hers: as if it were not there.
	find(ev, book, "dark", 404)
	find(ev, pdfID, "page", 404)
	find(d, book, " ", 400)
}

// TestReaderFindInALargePDF: a PDF over the 40 MB a file is read whole
// to (60 MB here, 300 pages each with a picture) is indexed on every
// page, read where Files keeps it (files.OpenEntry, page by page), and
// searched inside like any other.
func TestReaderFindInALargePDF(t *testing.T) {
	if testing.Short() {
		t.Skip("uploads a 60 MB file")
	}
	e, _, _ := indexEnv(t)
	e.user("dan", false, "user")
	d := e.client()
	must(t, d.signin("dan", pw), 200)
	var b bytes.Buffer
	if _, err := testpdf.WriteBook(&b, 300, 100, map[int]string{1: "The marmoset opens it.", 299: "A pangolin near the end."}, 200_000); err != nil {
		t.Fatal(err)
	}
	if b.Len() <= 40<<20 {
		t.Fatalf("the book is only %d bytes", b.Len())
	}
	id := upload(t, d, "/big.pdf", b.String())
	b.Reset()
	deadline := time.Now().Add(3 * time.Minute)
	var got resp
	for {
		got = must(t, d.do("GET", "/api/v1/reader/"+itoa(id)+"/find?q=pangolin", nil), 200)
		// "none" until the index's job has made its row, "waiting" while
		// it reads.
		if st := got.body["state"]; st != "none" && st != "waiting" || time.Now().After(deadline) {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	found, _ := got.body["found"].([]any)
	if got.body["state"] != "ready" || len(found) != 1 || found[0].(map[string]any)["page"].(float64) != 299 {
		t.Fatalf("large pdf: %s", got.raw)
	}
}

// TestReaderLibrarySearch: Library's search finds words in the text of
// one's books and PDFs through the content index (EPUBs read for it by
// the reader's own text of them, each chapter numbered), each with the
// place to open: a PDF's page, a book's chapter. Other files are not
// listed, and someone who cannot read a book gets nothing from it.
func TestReaderLibrarySearch(t *testing.T) {
	e, _, _ := indexEnv(t)
	e.user("dan", false, "user")
	e.user("eve", false, "user")
	d, ev := e.client(), e.client()
	must(t, d.signin("dan", pw), 200)
	must(t, ev.signin("eve", pw), 200)
	book := upload(t, d, "/book.epub", string(readerBook(t)))
	filler := "Scheduling shared laboratory instruments by hand leaves many of them idle for long stretches."
	pdfID := upload(t, d, "/doc.pdf", string(textPDF([][]string{
		{"The first page.", filler, filler, filler},
		{"The second page holds the white whale.", filler, filler, filler},
	})))
	upload(t, d, "/notes.txt", "A note about the white whale, not a book.")
	search := func(c *client, q string) resp {
		return must(t, c.do("GET", "/api/v1/reader/library/search?q="+url.QueryEscape(q), nil), 200)
	}
	// The index reads both in its lane: asked until it has.
	until := func(q string, n int) resp {
		deadline := time.Now().Add(2 * time.Minute)
		for {
			r := search(d, q)
			if len(r.body["hits"].([]any)) >= n || time.Now().After(deadline) {
				return r
			}
			time.Sleep(500 * time.Millisecond)
		}
	}
	got := until("white whale", 1)
	hits := got.body["hits"].([]any)
	if got.body["state"] != "ready" || len(hits) != 1 {
		t.Fatalf("pdf: %s", got.raw)
	}
	h := hits[0].(map[string]any)
	place := h["places"].([]any)[0].(map[string]any)
	if h["file"].(float64) != float64(pdfID) || h["kind"] != "pdf" || place["page"].(float64) != 2 || !strings.Contains(place["text"].(string), "white whale") {
		t.Errorf("pdf hit: %s", got.raw)
	}
	got = until("the end", 1)
	hits = got.body["hits"].([]any)
	if len(hits) != 1 {
		t.Fatalf("book: %s", got.raw)
	}
	h = hits[0].(map[string]any)
	if h["file"].(float64) != float64(book) || h["kind"] != "epub" || h["places"].([]any)[0].(map[string]any)["chapter"].(float64) != 1 {
		t.Errorf("book hit: %s", got.raw)
	}
	// Not hers.
	if n := len(search(ev, "white whale").body["hits"].([]any)); n != 0 {
		t.Errorf("eve sees %d", n)
	}
	must(t, d.do("GET", "/api/v1/reader/library/search?q=+", nil), 400)
}
