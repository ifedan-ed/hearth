package pdfops

// The detection corpus (docs/decisions.md, "Detecting places to sign or
// fill"): public forms with hand-made labels of where the places to sign
// and fill really are (internal/pdfdetect/testdata/corpus.json), the
// analysis run on each, and precision and recall per kind held to the
// floors recorded in docs/decisions.md. Two scans are made during the run
// from labelled pages (drawn as pictures at 150 dpi with paper grain and
// a slight tilt), so text recognition is measured on labels too. A file
// with unread scanned pages goes as it does on the server: Recognise
// text first (the recognition helper, TEST_OCR_HELPER), then the
// analysis of the version with the text layer.
//
// The ordinary run uses the three committed files; DETECT_CORPUS=full
// (scripts/test-pdf-detect.sh) downloads the rest and holds the full
// floors. DETECT_OUT writes the report there; DETECT_CORPUS_DIR keeps
// the corpus somewhere other than .work/detect-corpus.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"hearth/internal/confined/jailtest"
	"hearth/internal/ocrengine"
	"hearth/internal/ocrengine/ocrtest"
	"hearth/internal/pdfdetect"
	"hearth/internal/pdfengine"
	"hearth/internal/pdfops/fidelity"
)

// labelled is a corpus file with its labels.
type labelled struct {
	fidelity.Entry
	// CommittedFrom: where a committed file was downloaded from.
	CommittedFrom string  `json:"committed_from,omitempty"`
	Places        []place `json:"places"`
}

type place struct {
	Page int            `json:"page"`
	Kind string         `json:"kind"`
	Box  pdfdetect.Rect `json:"box"`
}

// floors are the precision and recall each kind must keep (all kinds
// together under "all"), as recorded in docs/decisions.md; quick for the
// committed files alone.
var floors = map[string]map[string][2]float64{
	"full":  {"all": {0.95, 0.8}, "signature": {0.9, 0.8}, "date": {0.95, 0.75}, "name": {0.9, 0.9}},
	"quick": {"all": {0.75, 0.9}},
}

func TestDetectCorpus(t *testing.T) {
	enginePath := os.Getenv("TEST_PDF_ENGINE")
	if enginePath == "" {
		t.Skip("TEST_PDF_ENGINE not set (scripts/build-pdf-engine.sh)")
	}
	mode := "quick"
	if os.Getenv("DETECT_CORPUS") == "full" {
		mode = "full"
	}
	raw, err := os.ReadFile("../pdfdetect/testdata/corpus.json")
	if err != nil {
		t.Fatal(err)
	}
	var all []labelled
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatal(err)
	}
	var chosen []labelled
	var entries []fidelity.Entry
	for _, e := range all {
		if mode == "full" || e.CommittedFrom != "" {
			chosen = append(chosen, e)
			entries = append(entries, e.Entry)
		}
	}
	root, _ := filepath.Abs("../..")
	dir := filepath.Join(root, ".work", "detect-corpus")
	// DETECT_CORPUS_DIR (scripts/test-pdf-detect.sh --corpus): a folder
	// holding files whose source refuses the machine.
	if d := os.Getenv("DETECT_CORPUS_DIR"); d != "" {
		dir = d
	}
	if err := fidelity.Fetch(context.Background(), dir, "../pdfdetect/testdata", entries); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(root, ".work", "detect-jobs")
	_ = os.MkdirAll(work, 0o755)
	eng, err := pdfengine.New(pdfengine.Config{Path: enginePath, Limiter: jailtest.Program(t), Workers: 2, Timeout: 5 * time.Minute, MemoryMB: 1536, WorkDir: work})
	if err != nil {
		t.Fatal(err)
	}
	// The recognition helper Recognise text reads scans with (nil: none;
	// scans then stay unread and the full floors cannot be held).
	var ocr *ocrengine.Engine
	if h, _ := ocrtest.Paths(); h != "" {
		ocr = ocrtest.Engine(t)
	}
	var sc scores
	var report strings.Builder
	var pages int
	var took time.Duration
	analyse := func(name string, data []byte, places []place) {
		j, err := eng.NewJob()
		if err != nil {
			t.Fatal(err)
		}
		defer j.Close()
		if err := j.PutBytes("in.pdf", data); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		res, err := AnalyseJob(context.Background(), j)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		el := time.Since(start)
		if len(res.Unread) > 0 && ocr != nil {
			// Recognise text, then the analysis of its new version; only
			// the analysis is timed (the recognition is a job of its own).
			r, err := recogniseJob(context.Background(), j, ocr, ocrengine.Small, false, nil)
			if err != nil {
				t.Fatalf("%s: recognise: %v", name, err)
			}
			if r.written {
				layered, err := j.ReadFile("out.pdf")
				if err != nil {
					t.Fatal(err)
				}
				// The new version in a job of its own, as the server
				// analyses it.
				j2, err := eng.NewJob()
				if err != nil {
					t.Fatal(err)
				}
				defer j2.Close()
				if err := j2.PutBytes("in.pdf", layered); err != nil {
					t.Fatal(err)
				}
				start = time.Now()
				if res, err = AnalyseJob(context.Background(), j2); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				el = time.Since(start)
			}
		}
		read := len(pagesToRead(res.Pages))
		pages += read
		took += el
		tp, fp, fn := sc.add(res.Suggestions, places)
		fmt.Fprintf(&report, "| %s | %d | %d | %d | %d | %d | %.0f |\n", name, res.Pages, len(places), tp, fp, fn, float64(el.Milliseconds())/float64(max(1, read)))
	}
	report.WriteString("| file | pages | labelled | found | wrong | missed | ms a page |\n|---|---|---|---|---|---|---|\n")
	for _, e := range chosen {
		data, err := os.ReadFile(filepath.Join(dir, e.Name))
		if err != nil {
			t.Fatal(err)
		}
		analyse(e.Name, data, e.Places)
	}
	// Scans made from labelled pages: the same labels, read by OCR.
	if mode == "full" && ocr != nil {
		for _, s := range []struct {
			name string
			page int
		}{{"fw4.pdf", 1}, {"cia-foia-cert-identity.pdf", 1}} {
			e := find(chosen, s.name)
			data, err := os.ReadFile(filepath.Join(dir, s.name))
			if err != nil {
				t.Fatal(err)
			}
			scan := makeScan(t, eng, data, s.page)
			var ps []place
			for _, p := range e.Places {
				if p.Page == s.page {
					ps = append(ps, place{Page: 1, Kind: p.Kind, Box: p.Box})
				}
			}
			analyse("scan of "+s.name, scan, ps)
		}
	}
	report.WriteString("\n| kind | labelled | found | wrong | missed | precision | recall |\n|---|---|---|---|---|---|---|\n")
	for _, k := range sc.kinds() {
		c := sc.by[k]
		fmt.Fprintf(&report, "| %s | %d | %d | %d | %d | %.2f | %.2f |\n", k, c.tp+c.fn, c.tp, c.fp, c.fn, c.precision(), c.recall())
	}
	fmt.Fprintf(&report, "\nAnalysis: %d pages read in %v, %.0f ms a page.\n", pages, took.Round(time.Millisecond), float64(took.Milliseconds())/float64(max(1, pages)))
	t.Log("\n" + report.String())
	if out := os.Getenv("DETECT_OUT"); out != "" {
		_ = os.MkdirAll(out, 0o755)
		_ = os.WriteFile(filepath.Join(out, "detect-report.md"), []byte(report.String()), 0o644)
	}
	for k, f := range floors[mode] {
		c := sc.by[k]
		if c.precision() < f[0] || c.recall() < f[1] {
			t.Errorf("%s: precision %.2f, recall %.2f; the floor is %.2f, %.2f", k, c.precision(), c.recall(), f[0], f[1])
		}
	}
}

func find(es []labelled, name string) labelled {
	for _, e := range es {
		if e.Name == name {
			return e
		}
	}
	return labelled{}
}

// count is one kind's tally.
type count struct{ tp, fp, fn int }

func (c count) precision() float64 {
	if c.tp+c.fp == 0 {
		return 1
	}
	return float64(c.tp) / float64(c.tp+c.fp)
}

func (c count) recall() float64 {
	if c.tp+c.fn == 0 {
		return 1
	}
	return float64(c.tp) / float64(c.tp+c.fn)
}

// scores tallies by kind and in all.
type scores struct{ by map[string]count }

func (s *scores) kinds() []string {
	var ks []string
	for k := range s.by {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

func (s *scores) bump(kind string, f func(*count)) {
	if s.by == nil {
		s.by = map[string]count{}
	}
	for _, k := range []string{kind, "all"} {
		c := s.by[k]
		f(&c)
		s.by[k] = c
	}
}

// add matches suggestions with labels: one label each, of the same kind
// on the same page, overlapping by at least 30 % of the smaller box (the
// label is the place a person would write in; a suggestion is right when
// writing in it lands there).
func (s *scores) add(got []pdfdetect.DetectedSuggestion, want []place) (tp, fp, fn int) {
	used := make([]bool, len(want))
	for _, g := range got {
		hit := -1
		for i, w := range want {
			if !used[i] && w.Page == g.Page && w.Kind == g.Kind && overlapSmaller(g.Box, w.Box) >= 0.3 {
				hit = i
				break
			}
		}
		if hit >= 0 {
			used[hit] = true
			tp++
			s.bump(g.Kind, func(c *count) { c.tp++ })
		} else {
			fp++
			s.bump(g.Kind, func(c *count) { c.fp++ })
		}
	}
	for i, w := range want {
		if !used[i] {
			fn++
			s.bump(w.Kind, func(c *count) { c.fn++ })
		}
	}
	return tp, fp, fn
}

func overlapSmaller(a, b pdfdetect.Rect) float64 {
	w := math.Min(a[2], b[2]) - math.Max(a[0], b[0])
	h := math.Min(a[3], b[3]) - math.Max(a[1], b[1])
	if w <= 0 || h <= 0 {
		return 0
	}
	small := math.Min((a[2]-a[0])*(a[3]-a[1]), (b[2]-b[0])*(b[3]-b[1]))
	return w * h / small
}

// makeScan draws one page as a scan would come: 150 dpi, grey paper with
// grain, a slight darkening, saved as JPEG in an image-only PDF.
func makeScan(t *testing.T, eng *pdfengine.Engine, pdf []byte, page int) []byte {
	t.Helper()
	j, err := eng.NewJob()
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	if err := j.PutBytes("in.pdf", pdf); err != nil {
		t.Fatal(err)
	}
	if _, err := j.Run(context.Background(), []pdfengine.Step{{Tool: "doc_open", Args: map[string]any{"path": "in.pdf"}},
		{Tool: "page_render", Args: map[string]any{"doc": 1, "page": page, "dpi": 150}, Out: "p.png"}}); err != nil {
		t.Fatal(err)
	}
	raw, err := j.ReadFile("p.png")
	if err != nil {
		t.Fatal(err)
	}
	src, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	b := src.Bounds()
	g := image.NewGray(b)
	rng := rand.New(rand.NewPCG(1, 2))
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			v := float64(color.GrayModel.Convert(src.At(x, y)).(color.Gray).Y)
			v = v*0.88 + 10 + rng.NormFloat64()*6
			g.SetGray(x, y, color.Gray{uint8(math.Max(0, math.Min(255, v)))})
		}
	}
	var jp bytes.Buffer
	if err := jpeg.Encode(&jp, g, &jpeg.Options{Quality: 70}); err != nil {
		t.Fatal(err)
	}
	return imagePDF(jp.Bytes(), b.Dx(), b.Dy(), float64(b.Dx())*72/150, float64(b.Dy())*72/150)
}

// imagePDF is a one-page PDF showing a greyscale JPEG over the whole page.
func imagePDF(jpg []byte, w, h int, pw, ph float64) []byte {
	var out bytes.Buffer
	var offs []int
	obj := func(body string, stream []byte) {
		offs = append(offs, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n%s", len(offs), body)
		if stream != nil {
			out.WriteString("\nstream\n")
			out.Write(stream)
			out.WriteString("\nendstream")
		}
		out.WriteString("\nendobj\n")
	}
	content := fmt.Sprintf("q %.2f 0 0 %.2f 0 0 cm /Im0 Do Q", pw, ph)
	out.WriteString("%PDF-1.4\n")
	obj("<< /Type /Catalog /Pages 2 0 R >>", nil)
	obj("<< /Type /Pages /Kids [3 0 R] /Count 1 >>", nil)
	obj(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %.2f %.2f] /Resources << /XObject << /Im0 4 0 R >> >> /Contents 5 0 R >>", pw, ph), nil)
	obj(fmt.Sprintf("<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /DCTDecode /Length %d >>", w, h, len(jpg)), jpg)
	obj(fmt.Sprintf("<< /Length %d >>", len(content)), []byte(content))
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(offs)+1)
	for _, o := range offs {
		fmt.Fprintf(&out, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offs)+1, xref)
	return out.Bytes()
}
