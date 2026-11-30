package docx_test

import (
	"context"
	"encoding/xml"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hearth/internal/reports/docx"
	"hearth/internal/reports/reportstest"
	"hearth/internal/slides/layoutcheck"
)

// The corpus drawn by both office programs (scripts/test-reports.sh starts
// them, as scripts/test-slides.sh does for presentations: TEST_GOTENBERG_URL
// for LibreOffice, TEST_HEARTH_OFFICE_X2T and TEST_HEARTH_OFFICE_WORK for
// Hearth Office's own converter): every word on the page inside the
// margins (nothing runs off a page or out of a table), every heading and
// table cell drawn, the references on a page after the text. TEST_REPORTS_OUT
// keeps each .docx and PDF for a person to look at.
func TestTheCorpusIsDrawnInsideThePage(t *testing.T) {
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext is not installed here")
	}
	programs := map[string]layoutcheck.Converter{}
	if url := os.Getenv("TEST_GOTENBERG_URL"); url != "" {
		programs["libreoffice"] = layoutcheck.Gotenberg(url, "docx")
	}
	if c := os.Getenv("TEST_HEARTH_OFFICE_X2T"); c != "" {
		programs["hearth-office"] = layoutcheck.X2T(c, os.Getenv("TEST_HEARTH_OFFICE_WORK"), "docx")
	}
	if len(programs) == 0 {
		t.Skip("neither TEST_GOTENBERG_URL nor TEST_HEARTH_OFFICE_X2T is set (scripts/test-reports.sh)")
	}
	out := os.Getenv("TEST_REPORTS_OUT")
	for _, c := range reportstest.Corpus() {
		data, err := docx.Write(c.Report, c.Look, c.MediaFunc())
		if err != nil {
			t.Fatal(err)
		}
		for program, convert := range programs {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			pdf, err := convert(ctx, "report-"+c.Name, data)
			cancel()
			if err != nil {
				t.Fatalf("%s %s: %v", c.Name, program, err)
			}
			dir := t.TempDir()
			if out != "" {
				dir = filepath.Join(out, program)
				_ = os.MkdirAll(dir, 0o755)
				_ = os.WriteFile(filepath.Join(dir, c.Name+".docx"), data, 0o644)
			}
			file := filepath.Join(dir, c.Name+".pdf")
			if err := os.WriteFile(file, pdf, 0o644); err != nil {
				t.Fatal(err)
			}
			pages := drawnWords(t, file)
			var all strings.Builder
			for i, p := range pages {
				for _, w := range p.Words {
					all.WriteString(w.Text + " ")
					// A word is inside the page's margins (a point of
					// rounding either side).
					if w.XMin < 64 || w.XMax > p.Width-64 || w.YMax > p.Height-30 {
						t.Errorf("%s %s page %d: %q at x %.0f to %.0f, y to %.0f: outside the margins", c.Name, program, i+1, w.Text, w.XMin, w.XMax, w.YMax)
					}
				}
			}
			text := all.String()
			for _, s := range c.Report.Sections {
				if !strings.Contains(text, strings.Fields(s.Heading)[0]) {
					t.Errorf("%s %s: heading %q not drawn", c.Name, program, s.Heading)
				}
			}
			if len(c.Report.Sources) > 0 {
				if !strings.Contains(text, "References") {
					t.Errorf("%s %s: no references", c.Name, program)
				}
			}
			// Every word of every table drawn whole: a column narrower than
			// its widest word breaks it inside.
			drawn := map[string]bool{}
			for _, w := range strings.Fields(text) {
				drawn[strings.Trim(w, ",.()[]")] = true
			}
			for _, s := range c.Report.Sections {
				for _, b := range s.Blocks {
					for _, cells := range append([][]string{b.Header}, b.Rows...) {
						for _, cell := range cells {
							for _, w := range strings.Fields(cell) {
								if w = strings.Trim(w, ",.()[]"); len(w) > 3 && !drawn[w] {
									t.Errorf("%s %s: the table word %q not drawn whole", c.Name, program, w)
								}
							}
						}
					}
				}
			}
			if len(pages) < 2 {
				t.Errorf("%s %s: %d pages; the title page stands alone", c.Name, program, len(pages))
			}
		}
	}
}

// drawnPage is a page of a PDF as pdftotext -bbox reads it.
type drawnPage struct {
	Width  float64 `xml:"width,attr"`
	Height float64 `xml:"height,attr"`
	Words  []struct {
		XMin float64 `xml:"xMin,attr"`
		YMin float64 `xml:"yMin,attr"`
		XMax float64 `xml:"xMax,attr"`
		YMax float64 `xml:"yMax,attr"`
		Text string  `xml:",chardata"`
	} `xml:"word"`
}

// drawnWords are the words of a PDF with their boxes, page by page.
func drawnWords(t *testing.T, pdf string) []drawnPage {
	t.Helper()
	raw, err := exec.Command("pdftotext", "-bbox", pdf, "-").Output()
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Pages []drawnPage `xml:"body>doc>page"`
	}
	d := xml.NewDecoder(strings.NewReader(string(raw)))
	d.Strict = false
	d.AutoClose = xml.HTMLAutoClose
	d.Entity = xml.HTMLEntity
	if err := d.Decode(&doc); err != nil {
		t.Fatal(err)
	}
	return doc.Pages
}
