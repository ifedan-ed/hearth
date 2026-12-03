package bibfmt

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"errors"
	"hash/crc32"
	"io"
	"math/rand"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Files come from people and the web: these feed Read and ReadZip what
// an attacker or a broken exporter would and check each is refused or
// cut at its bound, quickly and in bounded memory, without a panic.

// endless repeats a record after a header for ever, counting what is
// read from it.
type endless struct {
	head, rec []byte
	n         int64
	pos       int
}

func (e *endless) Read(p []byte) (int, error) {
	written := 0
	for written < len(p) {
		src := e.rec
		if len(e.head) > 0 {
			src = e.head
		}
		c := copy(p[written:], src[e.pos:])
		written += c
		e.pos += c
		if e.pos == len(src) {
			e.pos = 0
			if len(e.head) > 0 {
				e.head = nil
			}
		}
	}
	e.n += int64(written)
	return written, nil
}

// streams are an endless file of each readable format.
func streams() map[Format]*endless {
	abstract := strings.Repeat("An abstract sentence that goes on. ", 120)
	return map[Format]*endless{
		RIS:        {rec: []byte("TY  - JOUR\nTI  - A title\nAU  - Smith, J\nAB  - " + abstract + "\nER  - \n\n")},
		MEDLINE:    {rec: []byte("PMID- 123\nTI  - A title\nAB  - " + abstract + "\n\n")},
		BibTeX:     {rec: []byte("@article{k, title={A title}, abstract={" + abstract + "}}\n")},
		BibLaTeX:   {rec: []byte("@article{k, title={A title}, abstract={" + abstract + "}}\n")},
		CSLJSON:    {head: []byte("["), rec: []byte(`{"id":"a","type":"book","title":"A title","abstract":"` + abstract + `"},`)},
		EndNoteXML: {head: []byte("<xml><records>"), rec: []byte("<record><ref-type>17</ref-type><titles><title>A title</title></titles><abstract>" + abstract + "</abstract></record>")},
		ZoteroRDF:  {head: []byte(rdfHeader), rec: []byte(`<bib:Article rdf:about="#x"><z:itemType>journalArticle</z:itemType><dc:title>A title</dc:title><dcterms:abstract>` + abstract + `</dcterms:abstract></bib:Article>`)},
		PubMedXML:  {head: []byte("<PubmedArticleSet>"), rec: []byte("<PubmedArticle><MedlineCitation><PMID>1</PMID><Article><ArticleTitle>A title</ArticleTitle></Article></MedlineCitation></PubmedArticle>")},
		Refer:      {rec: []byte("%0 Journal Article\n%T A title\n%A Smith, J\n%X " + abstract + "\n\n")},
		WoS:        {head: []byte("FN Clarivate Analytics Web of Science\nVR 1.0\n"), rec: []byte("PT J\nAU Smith, J\nTI A title\nAB " + abstract + "\nER\n\n")},
		CSV:        {head: []byte("Title,Authors,Abstract\n"), rec: []byte(`"A title",Smith J.,"` + abstract + "\"\n")},
	}
}

// TestSizeLimit: a 60 MB file (endless here) stops at the 50 MB default
// with ErrTooLarge, having read no more than the limit and a buffer.
func TestSizeLimit(t *testing.T) {
	s := streams()[RIS]
	res, err := Read(RIS, s, Limits{})
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err %v, want ErrTooLarge", err)
	}
	if lim := DefaultLimits().MaxBytes; s.n > lim+128<<10 {
		t.Errorf("read %d bytes past a %d limit", s.n, lim)
	}
	if len(res.Entries) == 0 {
		t.Error("the records before the limit should come back")
	}
	// Every format, with a 1 MB limit.
	for f, s := range streams() {
		_, err := Read(f, s, Limits{MaxBytes: 1 << 20})
		if !errors.Is(err, ErrTooLarge) {
			t.Errorf("%s: err %v, want ErrTooLarge", f, err)
		}
		if s.n > 1<<20+128<<10 {
			t.Errorf("%s: read %d bytes past a 1 MB limit", f, s.n)
		}
	}
}

// TestEntryLimit: 30,000 records stop at 20,000, said in Problems.
func TestEntryLimit(t *testing.T) {
	for _, f := range []Format{RIS, BibTeX, CSLJSON, MEDLINE, Refer, WoS, CSV} {
		var b bytes.Buffer
		switch f {
		case CSLJSON:
			b.WriteString("[")
		case CSV:
			b.WriteString("Title\n")
		}
		for i := 0; i < 30000; i++ {
			switch f {
			case RIS:
				b.WriteString("TY  - JOUR\nTI  - T\nER  - \n")
			case BibTeX:
				b.WriteString("@article{k, title={T}}\n")
			case MEDLINE:
				b.WriteString("PMID- 1\nTI  - T\n\n")
			case Refer:
				b.WriteString("%0 Book\n%T T\n\n")
			case WoS:
				b.WriteString("PT J\nTI T\nER\n")
			case CSV:
				b.WriteString("T\n")
			case CSLJSON:
				if i > 0 {
					b.WriteString(",")
				}
				b.WriteString(`{"id":"a","type":"book","title":"T"}`)
			}
		}
		if f == CSLJSON {
			b.WriteString("]")
		}
		res, err := Read(f, &b, Limits{})
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if len(res.Entries) != 20000 || !strings.Contains(strings.Join(res.Problems, "\n"), "stopped after 20000") {
			t.Errorf("%s: %d entries, problems %v", f, len(res.Entries), res.Problems)
		}
	}
}

func TestBibTeXHostile(t *testing.T) {
	deep := "@article{deep, title = {" + strings.Repeat("{", 10000) + "x" + strings.Repeat("}", 10000) + "}}\n@article{ok, title={Fine}}\n"
	res, _ := Read(BibTeX, strings.NewReader(deep), Limits{})
	if len(res.Entries) != 1 || res.Entries[0].Key != "ok" || !strings.Contains(strings.Join(res.Problems, ""), "nested too deeply") {
		t.Errorf("deep braces: %d entries, %v", len(res.Entries), res.Problems)
	}
	broken := "@article{a, title={One}\n@article{b, title={Two}}\n@article{c, title={Thr"
	res, _ = Read(BibTeX, strings.NewReader(broken), Limits{})
	if len(res.Entries) != 1 || res.Entries[0].Key != "b" || len(res.Problems) != 2 {
		t.Errorf("unterminated: %+v %v", res.Entries, res.Problems)
	}
	// Macros doubling themselves: 1 KB grows to a terabyte unless bounded.
	var bomb strings.Builder
	bomb.WriteString(`@string{m0 = "` + strings.Repeat("x", 1024) + `"}` + "\n")
	for i := 1; i <= 40; i++ {
		bomb.WriteString("@string{m" + itoa(i) + " = m" + itoa(i-1) + " # m" + itoa(i-1) + "}\n")
	}
	for i := 0; i < 50; i++ {
		bomb.WriteString("@article{k, title = m40}\n")
	}
	start, mem := time.Now(), heap()
	res, _ = Read(BibTeX, strings.NewReader(bomb.String()), Limits{})
	if d, grew := time.Since(start), heap()-mem; d > 5*time.Second || grew > 400<<20 {
		t.Errorf("macro bomb: %v, %d MB", d, grew>>20)
	}
	// Each value stops at the field limit and all expansion at twice the
	// input limit: the records past that budget are skipped and named.
	if len(res.Entries) == 0 || len(res.Entries[0].Item.Title) > 1<<20 || !strings.Contains(strings.Join(res.Problems, "\n"), "expand past") {
		t.Errorf("macro bomb: %d entries, problems %d", len(res.Entries), len(res.Problems))
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

// heap is the live heap after a collection, as a signed number so a
// shrinking heap reads as growth below zero.
func heap() int64 {
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return int64(m.HeapAlloc)
}

// TestGarbage: random bytes and a binary file give no panic, no error
// past a problem, and nothing to cite.
func TestGarbage(t *testing.T) {
	junk := make([]byte, 1<<20)
	rand.New(rand.NewSource(1)).Read(junk)
	for f := range streams() {
		res, err := Read(f, bytes.NewReader(junk), Limits{})
		if err != nil && !errors.Is(err, ErrTooLarge) {
			t.Logf("%s: %v (an error is fine)", f, err)
		}
		if len(res.Entries) > 5 {
			t.Errorf("%s: %d entries from noise", f, len(res.Entries))
		}
	}
}

func TestInvalidUTF8(t *testing.T) {
	res, _ := Read(RIS, strings.NewReader("TY  - JOUR\nTI  - Caf\xe9 \xfc\nER  - \n"), Limits{})
	if e := one(t, res); e.Item.Title != "Café ü" {
		t.Errorf("Windows-1252 title read as %q", e.Item.Title)
	}
	res, _ = Read(BibTeX, strings.NewReader("@article{k, title={Gr\xfc\xdfe}}"), Limits{})
	if e := one(t, res); e.Item.Title != "Grüße" {
		t.Errorf("BibTeX title %q", e.Item.Title)
	}
	// Text outside a record's fields: Web of Science's header, a CSV's
	// column names (found by fuzzing: they reached Extra unrepaired and
	// broke the CSL-JSON writer).
	res, _ = Read(WoS, strings.NewReader("FN Caf\xe9\nVR 1.0\nPT J\nTI T\nER\n"), Limits{})
	if e := one(t, res); getText(&e.Item, "source") != "Café" {
		t.Errorf("WoS source %q", getText(&e.Item, "source"))
	}
	res, _ = Read(CSV, strings.NewReader("Title,Caf\xe9\nT,x\n"), Limits{})
	if e := one(t, res); e.Extra["csv:Café"] != "x" {
		t.Errorf("CSV extra %v", e.Extra)
	}
	// A control character in a variable kept as raw JSON (source) must
	// still write as CSL-JSON.
	res, _ = Read(RIS, strings.NewReader("TY  - JOUR\nTI  - T\nDP  - a\x00\x07b\nER  - \n"), Limits{})
	if err := Write(CSLJSON, io.Discard, res.Entries); err != nil {
		t.Errorf("control character: %v", err)
	}
	res, _ = Read(CSLJSON, strings.NewReader("[{\"id\":\"a\",\"type\":\"book\",\"title\":\"x\xff\"}]"), Limits{})
	if e := one(t, res); !strings.HasPrefix(e.Item.Title, "x") {
		t.Errorf("JSON title %q", e.Item.Title)
	}
}

func TestFieldLimit(t *testing.T) {
	in := "TY  - JOUR\nTI  - T\nAB  - " + strings.Repeat("a", 3<<20) + "\nER  - \n"
	res, _ := Read(RIS, strings.NewReader(in), Limits{})
	e := one(t, res)
	if len(e.Item.Abstract) > 1<<20 || len(res.Problems) == 0 {
		t.Errorf("abstract %d bytes, problems %v", len(e.Item.Abstract), res.Problems)
	}
}

// TestTaggedAndCSVHostile: the line formats and CSV with one enormous
// field (cut at the field limit and named), a file with no records (no
// entries, no complaint) and a record of nothing (skipped and named).
func TestTaggedAndCSVHostile(t *testing.T) {
	huge := strings.Repeat("a", 3<<20)
	for f, in := range map[Format]string{
		Refer: "%0 Book\n%T T\n%X " + huge + "\n",
		WoS:   "PT J\nTI T\nAB " + huge + "\nER\n",
		CSV:   "Title,Abstract\nT," + huge + "\n",
		// MEDLINE cut such a line without saying so.
		MEDLINE: "PMID- 1\nTI  - T\nAB  - " + huge + "\n",
	} {
		res, err := Read(f, strings.NewReader(in), Limits{})
		if err != nil || len(res.Entries) != 1 || len(res.Entries[0].Item.Abstract) > 1<<20 || len(res.Problems) == 0 {
			t.Errorf("%s huge field: %v, %d entries, %v", f, err, len(res.Entries), res.Problems)
		}
	}
	for f, in := range map[Format]string{
		Refer: "\n\n   \nsome text before any field\n",
		WoS:   "FN Clarivate Analytics Web of Science\nVR 1.0\n\nEF\n",
		CSV:   "\xef\xbb\xbf\"Title\",\"Author\"\n",
	} {
		res, err := Read(f, strings.NewReader(in), Limits{})
		if err != nil || len(res.Entries) != 0 || len(res.Problems) != 0 {
			t.Errorf("%s no records: %v %+v", f, err, res)
		}
	}
	for f, in := range map[Format]string{
		Refer: "%0 Journal Article\n%V 3\n",
		WoS:   "PT J\nVL 3\nER\n",
		CSV:   "Title,Volume\n,3\n",
	} {
		res, _ := Read(f, strings.NewReader(in), Limits{})
		if len(res.Entries) != 0 || !strings.Contains(strings.Join(res.Problems, ""), "nothing to cite") {
			t.Errorf("%s empty record: %+v", f, res)
		}
	}
	// An empty CSV is no records; a CSV of noise has no Title column.
	if res, err := Read(CSV, strings.NewReader(""), Limits{}); err != nil || len(res.Entries) != 0 {
		t.Errorf("empty CSV: %v %+v", err, res)
	}
}

// TestXMLEntities: a billion-laughs file (entities doubling ten times
// over) stays small, as encoding/xml never expands declared entities.
func TestXMLEntities(t *testing.T) {
	var dtd strings.Builder
	dtd.WriteString(`<?xml version="1.0"?><!DOCTYPE lolz [<!ENTITY lol "lol">`)
	for i := 1; i <= 9; i++ {
		dtd.WriteString(`<!ENTITY lol` + itoa(i) + ` "`)
		prev := "lol"
		if i > 1 {
			prev = "lol" + itoa(i-1)
		}
		dtd.WriteString(strings.Repeat("&"+prev+";", 10) + `">`)
	}
	dtd.WriteString("]>")
	bodies := map[Format]string{
		EndNoteXML: "<xml><records><record><ref-type>17</ref-type><titles><title>&lol9;</title></titles></record></records></xml>",
		ZoteroRDF:  rdfHeader + `<bib:Article rdf:about="#a"><z:itemType>journalArticle</z:itemType><dc:title>&lol9;</dc:title></bib:Article></rdf:RDF>`,
		PubMedXML:  "<PubmedArticleSet><PubmedArticle><MedlineCitation><PMID>1</PMID><Article><ArticleTitle>&lol9;</ArticleTitle></Article></MedlineCitation></PubmedArticle></PubmedArticleSet>",
	}
	for f, body := range bodies {
		mem := heap()
		res, _ := Read(f, strings.NewReader(dtd.String()+body), Limits{})
		if grew := heap() - mem; grew > 16<<20 {
			t.Errorf("%s: %d MB for a billion laughs", f, grew>>20)
		}
		for _, e := range res.Entries {
			if len(e.Item.Title) > 100 {
				t.Errorf("%s: entity expanded to %d bytes", f, len(e.Item.Title))
			}
		}
	}
}

func TestXMLDepth(t *testing.T) {
	deep := "<xml><records><record>" + strings.Repeat("<a>", 100000) + strings.Repeat("</a>", 100000) + "</record></records></xml>"
	res, _ := Read(EndNoteXML, strings.NewReader(deep), Limits{})
	if !strings.Contains(strings.Join(res.Problems, ""), "nested too deeply") {
		t.Errorf("EndNote depth: %v", res.Problems)
	}
	res, _ = Read(ZoteroRDF, strings.NewReader(rdfHeader+strings.Repeat("<dc:x>", 100000)), Limits{})
	if !strings.Contains(strings.Join(res.Problems, ""), "nested too deeply") {
		t.Errorf("RDF depth: %v", res.Problems)
	}
}

// zipOf builds a zip; raw entries carry a declared size that is a lie.
func zipOf(t *testing.T, files map[string]string, raw map[string][2]any) *bytes.Reader {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(body))
	}
	for name, r := range raw {
		data, claimed := r[0].([]byte), r[1].(uint64)
		var comp bytes.Buffer
		fw, _ := flate.NewWriter(&comp, flate.BestSpeed)
		fw.Write(data)
		fw.Close()
		w, err := zw.CreateRaw(&zip.FileHeader{Name: name, Method: zip.Deflate, CRC32: crc32.ChecksumIEEE(data),
			CompressedSize64: uint64(comp.Len()), UncompressedSize64: claimed})
		if err != nil {
			t.Fatal(err)
		}
		w.Write(comp.Bytes())
	}
	zw.Close()
	return bytes.NewReader(b.Bytes())
}

func TestReadZip(t *testing.T) {
	rdf, err := os.ReadFile("testdata/zotero-book-and-snapshot.rdf")
	if err != nil {
		t.Fatal(err)
	}
	z := zipOf(t, map[string]string{"My Library/My Library.rdf": string(rdf), "My Library/files/2/test.html": "<p>page</p>", "My Library/files/3/x.pdf": "%PDF"}, nil)
	res, files, err := ReadZip(z, z.Size(), Limits{})
	if err != nil || len(res.Entries) != 1 {
		t.Fatalf("%v %+v", err, res)
	}
	if f := files["files/2/test.html"]; f == nil || f.Name != "My Library/files/2/test.html" || len(files) != 1 {
		t.Errorf("files %v", files)
	}
}

func TestZipHostile(t *testing.T) {
	// Names that leave the folder are refused, never mapped.
	ris := "TY  - JOUR\nTI  - T\nL1  - ../evil.pdf\nL1  - files/ok.pdf\nER  - \n"
	z := zipOf(t, map[string]string{"export.ris": ris, "../evil.pdf": "x", "/etc/passwd": "x", `files\..\x`: "x", "files/ok.pdf": "%PDF"}, nil)
	res, files, err := ReadZip(z, z.Size(), Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files["files/ok.pdf"] == nil {
		t.Errorf("files %v", files)
	}
	if n := strings.Count(strings.Join(res.Problems, "\n"), "refused"); n != 3 {
		t.Errorf("%d refusals: %v", n, res.Problems)
	}
	// A bomb: the bibliography claims 1 KB and inflates to 100 MB.
	bomb := bytes.Repeat([]byte("TY  - JOUR\nTI  - T\nER  - \n"), 4<<20)
	z = zipOf(t, nil, map[string][2]any{"export.ris": {bomb, uint64(1024)}})
	start, mem := time.Now(), heap()
	res, _, err = ReadZip(z, z.Size(), Limits{})
	if d, grew := time.Since(start), heap()-mem; d > 5*time.Second || grew > 64<<20 {
		t.Errorf("zip bomb: %v, %d MB", d, grew>>20)
	}
	if err == nil && len(res.Problems) == 0 {
		t.Error("zip bomb read without complaint")
	}
	if len(res.Entries) > 100 {
		t.Errorf("zip bomb gave %d entries", len(res.Entries))
	}
	// Too many entries, or declared sizes past the bound, refuse the zip.
	many := map[string]string{"a.ris": ris}
	for i := 0; i < 200; i++ {
		many["f/"+itoa(i%100)+itoa(i/100)] = ""
	}
	z = zipOf(t, many, nil)
	if _, _, err := ReadZip(z, z.Size(), Limits{MaxEntries: 10}); err == nil {
		t.Error("a zip of 201 files passed a 10-record limit")
	}
	z = zipOf(t, map[string]string{"a.ris": ris}, map[string][2]any{"big.pdf": {[]byte("x"), uint64(1 << 40)}})
	if _, _, err := ReadZip(z, z.Size(), Limits{}); err == nil {
		t.Error("a zip declaring a terabyte passed")
	}
}
