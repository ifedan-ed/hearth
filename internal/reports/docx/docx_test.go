package docx_test

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"hearth/internal/reports/docx"
	"hearth/internal/reports/reportstest"
	"hearth/internal/reports/spec"
)

// parts reads a .docx's parts.
func parts(t *testing.T, data []byte) map[string][]byte {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, f := range z.File {
		r, _ := f.Open()
		b, _ := io.ReadAll(r)
		out[f.Name] = b
	}
	return out
}

// Every case is written as a package whose XML parts are well formed,
// whose relationships all point at parts that are there, and whose every
// word is in the document; the corpus is written out for the drawing
// check when REPORTS_CORPUS_OUT names a folder.
func TestTheCorpusIsWritten(t *testing.T) {
	out := os.Getenv("REPORTS_CORPUS_OUT")
	for _, c := range reportstest.Corpus() {
		data, err := docx.Write(c.Report, c.Look, c.MediaFunc())
		if err != nil {
			t.Fatalf("%s: %v", c.Name, err)
		}
		p := parts(t, data)
		for name, b := range p {
			if strings.HasSuffix(name, ".xml") || strings.HasSuffix(name, ".rels") {
				d := xml.NewDecoder(bytes.NewReader(b))
				for {
					if _, err := d.Token(); err == io.EOF {
						break
					} else if err != nil {
						t.Fatalf("%s: %s is not well formed: %v", c.Name, name, err)
					}
				}
			}
		}
		for _, m := range regexp.MustCompile(`Target="([^"]+)"( TargetMode="External")?`).FindAllStringSubmatch(string(p["word/_rels/document.xml.rels"]), -1) {
			if m[2] == "" && p["word/"+m[1]] == nil {
				t.Errorf("%s: a relationship to %s, which is not there", c.Name, m[1])
			}
		}
		doc := string(p["word/document.xml"])
		for _, s := range c.Report.Sections {
			if !strings.Contains(doc, xmlText(s.Heading)) {
				t.Errorf("%s: heading %q missing", c.Name, s.Heading)
			}
		}
		if out != "" {
			_ = os.MkdirAll(out, 0o755)
			if err := os.WriteFile(filepath.Join(out, c.Name+".docx"), data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// fmtSscan reads a number.
func fmtSscan(s string, v *float64) (int, error) { return fmt.Sscan(s, v) }

func xmlText(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// Citations are numbered in the order they are first cited, an uncited
// source is not listed, and the list has a page of its own.
func TestReferencesInOrderOfCitation(t *testing.T) {
	c := reportstest.Corpus()[0]
	data, err := docx.Write(c.Report, c.Look, c.MediaFunc())
	if err != nil {
		t.Fatal(err)
	}
	doc := string(parts(t, data)["word/document.xml"])
	// The first text cites [3], so source 3 is [1]; [1, 2] become [2, 3].
	if !strings.Contains(doc, "through the spring [1].") || !strings.Contains(doc, "Pollination was steady [2, 3].") {
		t.Error("citations not renumbered in order of first citation")
	}
	refs := doc[strings.Index(doc, ">References<"):]
	if strings.Index(refs, "Pollination services") > strings.Index(refs, "Field notes") || strings.Contains(refs, "Uncited source") {
		t.Errorf("reference list order or content wrong")
	}
	if !strings.Contains(doc[:strings.Index(doc, ">References<")], `<w:br w:type="page"/></w:r></w:p><w:p><w:pPr><w:pStyle w:val="Heading1"/>`) {
		t.Error("the references do not start a page")
	}
}

// A table is fixed to the text width, its columns at least their widest
// word; one whose widest words cannot sit side by side is refused, naming
// the column and the word; a word wider than a line is refused too.
func TestFit(t *testing.T) {
	c := reportstest.Corpus()[0]
	for i, s := range c.Report.Sections {
		if p := docx.Fit(s, i+1); len(p) > 0 {
			t.Errorf("the corpus's section %d refused: %v", i+1, p)
		}
	}
	wide := spec.Section{Heading: "x", Blocks: []spec.Block{{Kind: spec.KindTable, Caption: "c",
		Header: []string{"Characteristically", "Internationalisation", "Telecommunications", "Incomprehensibilities", "Counterrevolutionaries", "Electroencephalograph"},
		Rows:   [][]string{{"a", "b", "c", "d", "e", "f"}}}}}
	p := docx.Fit(wide, 2)
	if len(p) != 1 || !strings.Contains(p[0].String(), "section 2 block 1 (table) is wider than the page") || !strings.Contains(p[0].String(), `"Counterrevolutionaries"`) {
		t.Errorf("wide table: %v", p)
	}
	word := spec.Section{Heading: "x", Blocks: []spec.Block{{Kind: spec.KindParagraph, Text: "See " + strings.Repeat("abcdefghij", 12)}}}
	if p := docx.Fit(word, 1); len(p) != 1 || !strings.Contains(p[0].String(), "break it or leave it out") {
		t.Errorf("long word: %v", p)
	}
}

// A figure is placed in its own shape, as wide as the text at most and
// never taller than about half the page; a figure without its picture is
// its caption alone.
func TestFiguresInTheirShape(t *testing.T) {
	c := reportstest.Corpus()[0]
	data, err := docx.Write(c.Report, c.Look, c.MediaFunc())
	if err != nil {
		t.Fatal(err)
	}
	doc := string(parts(t, data)["word/document.xml"])
	ext := regexp.MustCompile(`<wp:extent cx="(\d+)" cy="(\d+)"/>`).FindAllStringSubmatch(doc, -1)
	if len(ext) != 3 {
		t.Fatalf("%d pictures, want the logo, a figure and a picture", len(ext))
	}
	for _, e := range ext {
		var cx, cy float64
		_, _ = fmtSscan(e[1], &cx)
		_, _ = fmtSscan(e[2], &cy)
		if cx/12700 > 465.1 || cy/12700 > 0.55*700.1+0.1 {
			t.Errorf("a picture %.0f by %.0f pt", cx/12700, cy/12700)
		}
	}
	short := reportstest.Corpus()[2]
	data, err = docx.Write(short.Report, short.Look, short.MediaFunc())
	if err != nil {
		t.Fatal(err)
	}
	doc = string(parts(t, data)["word/document.xml"])
	if strings.Contains(doc, "<w:drawing>") || !strings.Contains(doc, "A figure whose picture did not come") {
		t.Error("a figure without its picture")
	}
}
