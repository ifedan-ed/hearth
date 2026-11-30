package ocrengine_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"hearth/internal/ocrengine"
	"hearth/internal/ocrengine/ocrtest"
)

// The quality check (decisions.md, "Text recognition on PP-OCR"): a few
// public-domain scans with known text (testdata/quality/samples.json
// names each one's source, licence and SHA-256) are read by the real
// helper with both models, and each sample's character error rate,
// reading order included, may not rise above its ceiling in
// samples.json. The ceilings are the figures measured when the helper
// came in, plus half a point for the processor's rounding; a better
// measurement lowers one, nothing raises one to let a change through.

// sample is one entry of samples.json.
type sample struct {
	Image   string             `json:"image"`
	Text    string             `json:"text"`
	SHA256  string             `json:"sha256"`
	Source  string             `json:"source"`
	Licence string             `json:"licence"`
	Ceiling map[string]float64 `json:"ceiling"` // per model, percent
}

// memoryBudgetMB is each model's memory budget for a page, measured
// 1171 and 693 MB on the two-column page (2026-11-28).
var memoryBudgetMB = map[ocrengine.Model]int64{ocrengine.Small: 1400, ocrengine.Tiny: 900}

func TestQualityHoldsOnKnownScans(t *testing.T) {
	e := ocrtest.Engine(t)
	dir := filepath.Join("testdata", "quality")
	raw, err := os.ReadFile(filepath.Join(dir, "samples.json"))
	if err != nil {
		t.Fatal(err)
	}
	var samples []sample
	if err := json.Unmarshal(raw, &samples); err != nil {
		t.Fatal(err)
	}
	for _, model := range []ocrengine.Model{ocrengine.Small, ocrengine.Tiny} {
		var pics []ocrengine.Picture
		for _, s := range samples {
			data, err := os.ReadFile(filepath.Join(dir, s.Image))
			if err != nil {
				t.Fatal(err)
			}
			if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != s.SHA256 {
				t.Fatalf("%s is not the recorded file", s.Image)
			}
			pics = append(pics, ocrengine.Picture{Data: data, Ext: "jpg"})
		}
		pages, err := e.Read(context.Background(), model, pics)
		if err != nil {
			t.Fatal(err)
		}
		for i, s := range samples {
			want, err := os.ReadFile(filepath.Join(dir, s.Text))
			if err != nil {
				t.Fatal(err)
			}
			if pages[i].Err != nil {
				t.Fatalf("%s: %v", s.Image, pages[i].Err)
			}
			cer := 100 * charErrors(pages[i].Text(), string(want))
			t.Logf("%s, %s: CER %.2f %% (ceiling %.2f), %d ms, peak %d MB, %s", s.Image, model, cer, s.Ceiling[string(model)],
				pages[i].Ms, pages[i].PeakKB>>10, pages[i].Sandbox)
			if c, ok := s.Ceiling[string(model)]; !ok || cer > c {
				t.Errorf("%s read by %s: CER %.2f %% over its ceiling %.2f %%", s.Image, model, cer, c)
			}
			// The memory budget (docs/performance.md, "Text recognition on
			// PP-OCR"): the helper's peak after each page, the pages read
			// in one process as Recognise text reads them.
			if peak, budget := pages[i].PeakKB>>10, memoryBudgetMB[model]; peak > budget {
				t.Errorf("%s read by %s: peak %d MB over its budget %d MB", s.Image, model, peak, budget)
			}
			if pages[i].Sandbox != "seccomp+landlock" {
				t.Errorf("%s: the helper was not confined: %q", s.Image, pages[i].Sandbox)
			}
		}
	}
}

// broken is a word broken at a line's end: the reference has it whole.
var broken = regexp.MustCompile(`(\pL)-\n(\pL)`)

// normal is text as compared: words broken at a line's end joined, case
// and runs of white space ignored.
func normal(s string) []rune {
	s = broken.ReplaceAllString(s, "$1$2")
	return []rune(strings.ToLower(strings.Join(strings.Fields(s), " ")))
}

// charErrors is the character error rate of got against want: the edits
// (insertions, deletions, substitutions) over want's length.
func charErrors(got, want string) float64 {
	a, b := normal(got), normal(want)
	if len(b) == 0 {
		return float64(len(a))
	}
	prev, cur := make([]int, len(b)+1), make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			sub := prev[j-1]
			if a[i-1] != b[j-1] {
				sub++
			}
			cur[j] = min(sub, prev[j]+1, cur[j-1]+1)
		}
		prev, cur = cur, prev
	}
	return float64(prev[len(b)]) / float64(len(b))
}

func TestCharErrors(t *testing.T) {
	if c := charErrors("Mossa-\nmedes  is", "mossamedes is"); c != 0 {
		t.Fatalf("a broken word or spacing counted: %v", c)
	}
	if c := charErrors("abcd", "abce"); c != 0.25 {
		t.Fatalf("one in four: %v", c)
	}
}

// The helper reads in order, says which model read each picture and how
// it was confined, and a picture it cannot decode is that page's error
// alone.
func TestHelperReadsPictures(t *testing.T) {
	e := ocrtest.Engine(t)
	good, err := os.ReadFile(filepath.Join("testdata", "quality", "letter.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	pages, err := e.Read(context.Background(), ocrengine.Tiny, []ocrengine.Picture{{Data: []byte("not a picture"), Ext: "png"}, {Data: good, Ext: "jpg"}})
	if err != nil {
		t.Fatal(err)
	}
	if pages[0].Err == nil || pages[1].Err != nil || pages[1].Model != ocrengine.Tiny {
		t.Fatalf("%+v", pages)
	}
	if txt := pages[1].Text(); !strings.Contains(txt, "Hogarth") || strings.Index(txt, "EDITORIAL") > strings.Index(txt, "Hogarth") {
		t.Fatalf("text: %q", txt)
	}
	if pages[1].Width != 1920 || pages[1].Height != 680 || pages[1].PeakKB == 0 {
		t.Fatalf("size and memory: %+v", pages[1])
	}
	if _, err := e.Read(context.Background(), "medium", []ocrengine.Picture{{Data: good}}); err == nil {
		t.Fatal("an unknown model was asked for")
	}
}
