package pdfops

import (
	"errors"
	"io"
	"math"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"
)

func TestSplitParts(t *testing.T) {
	cases := []struct {
		n    int
		how  PDFSplit
		want [][]int
	}{
		{5, PDFSplit{Every: 2}, [][]int{{1, 2}, {3, 4}, {5}}},
		{5, PDFSplit{Before: []int{4, 2, 9}}, [][]int{{1}, {2, 3}, {4, 5}}},
		{5, PDFSplit{Ranges: [][2]int{{2, 3}, {5, 5}}}, [][]int{{2, 3}, {5}}},
		{5, PDFSplit{Every: 5}, [][]int{{1, 2, 3, 4, 5}}},
		{5, PDFSplit{Every: math.MaxInt}, [][]int{{1, 2, 3, 4, 5}}},
	}
	for _, c := range cases {
		got, err := splitParts(c.n, c.how)
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("splitParts(%d, %+v) = %v, %v; want %v", c.n, c.how, got, err, c.want)
		}
	}
	if _, err := splitParts(5, PDFSplit{Ranges: [][2]int{{3, 2}}}); err == nil {
		t.Error("a backwards range was accepted")
	}
	if got, err := splitParts(5, PDFSplit{Ranges: [][2]int{{1, 100_000}}}); err == nil {
		t.Errorf("a range past the last page made a list of %d pages", len(got[0]))
	}
	whole := make([][2]int, maxParts)
	for i := range whole {
		whole[i] = [2]int{1, 25_000}
	}
	if _, err := splitParts(25_000, PDFSplit{Ranges: whole}); err == nil {
		t.Error("a thousand copies of 25,000 pages were accepted")
	}
	if _, err := splitParts(5, PDFSplit{}); err != ErrNoChange {
		t.Errorf("no split: %v", err)
	}
}

func TestExtractName(t *testing.T) {
	if got := extractName("Scan.pdf", []int{1, 2, 3, 7}); got != "Scan (pages 1-3, 7).pdf" {
		t.Error(got)
	}
	var odd []int
	for p := 1; p < 130; p += 2 {
		odd = append(odd, p)
	}
	if got := extractName("Scan.pdf", odd); got != "Scan (65 pages).pdf" {
		t.Error(got)
	}
}

func TestOtherPages(t *testing.T) {
	got, err := otherPages(5, []int{2, 4})
	if err != nil || !reflect.DeepEqual(got, []int{1, 3, 5}) {
		t.Fatalf("otherPages = %v, %v", got, err)
	}
	if _, err := otherPages(5, []int{6}); err == nil {
		t.Fatal("page 6 of 5 was accepted")
	}
}

func TestMissingGlyphs(t *testing.T) {
	chars, ok := missingGlyphs("step 2 (text_edit): missing glyphs: Žž (the line's font has no glyph for them; Helvetica would stand in)")
	if !ok || chars != "“Žž”" {
		t.Fatalf("missingGlyphs = %q, %v", chars, ok)
	}
	if _, ok := missingGlyphs("line 9 is out of range"); ok {
		t.Fatal("an ordinary refusal read as missing glyphs")
	}
}

// A run set in a similar face without the person's agreement is refused
// naming its letters, each once (a Yoruba run's ẹ́ is ẹ and its tone).
func TestRunLetters(t *testing.T) {
	if got := runLetters("Ọlọ́ ẹ́ẹ́ ọ"); got != "Ọlọ\u0301ẹ" {
		t.Fatalf("runLetters = %q", got)
	}
	step, err := opStep(0, PDFOp{Op: "edit_block", Page: 1, Paragraph: 1, Text: "Ẹ́ṣé",
		Ranges: []PDFTextRange{{Range: []int{0, 5}, Font: "helvetica", Bold: true}}}, "", nil)
	if err == nil || !strings.Contains(err.Error(), "Ẹ") {
		t.Fatalf("a similar face without agreement: %v %v", step, err)
	}
}

// Words are found wherever a stream's pieces part, and not where they only
// begin.
func TestContains(t *testing.T) {
	const words = "/NeedAppearances true"
	for _, at := range []int{0, 1, 64<<10 - 21, 64<<10 - 5, 64 << 10, 200_000} {
		text := strings.Repeat("x", at) + words
		for name, r := range map[string]io.Reader{"whole": strings.NewReader(text), "a byte at a time": iotest.OneByteReader(strings.NewReader(text))} {
			if ok, err := contains(r, words); !ok || err != nil {
				t.Errorf("%s, at %d: %v %v", name, at, ok, err)
			}
		}
		if ok, err := contains(strings.NewReader(text[:len(text)-1]), words); ok || err != nil {
			t.Errorf("cut short at %d: %v %v", at, ok, err)
		}
	}
}

func TestNewFindings(t *testing.T) {
	var before, after audit
	before.Findings = append(before.Findings, struct {
		Kind    string `json:"kind"`
		Page    int    `json:"page"`
		Covered string `json:"covered_text"`
	}{"covered-text", 6, "Figure 5"})
	after.Findings = append(after.Findings, before.Findings[0])
	if n := newFindings(before, after); n != 0 {
		t.Fatalf("a finding the original had counted: %d", n)
	}
	after.Findings = append(after.Findings, before.Findings[0])
	if n := newFindings(before, after); n != 1 {
		t.Fatalf("a second, new finding: %d", n)
	}
}

func TestEditStepsSaveIncrementally(t *testing.T) {
	steps, _, err := editSteps([]PDFOp{{Op: "rotate", Pages: []int{1}, Degrees: 90}}, "ada", nil)
	if err != nil {
		t.Fatal(err)
	}
	last := steps[len(steps)-1]
	if last.Tool != "doc_save" || last.Args["full"] != false {
		t.Fatalf("the edit is not saved as an update: %+v", last)
	}
	if steps[1].Tool != "sign_list" {
		t.Fatalf("step 2 is %s, not the signature list signedRefusal reads", steps[1].Tool)
	}
	if !onlyComments([]PDFOp{{Op: "note"}}) || onlyComments([]PDFOp{{Op: "note"}, {Op: "rotate"}}) {
		t.Fatal("onlyComments")
	}
}

// The Edit mode's changes as the engine gets them: a picture added with no
// box (the engine sizes and centres it), moved, resized or cropped with
// the box it takes, and new text set like the text near it.
func TestEditModeSteps(t *testing.T) {
	picture := func(int, PDFOp, stageKind) (string, error) { return "file0.png", nil }
	one := func(op PDFOp) (map[string]any, error) {
		st, err := opStep(0, op, "ada", picture)
		return st.Args, err
	}
	a, err := one(PDFOp{Op: "add_image", Page: 1, File: 7})
	if err != nil || a["rect"] != nil || a["path"] != "file0.png" {
		t.Fatalf("add_image without a box: %v %v", a, err)
	}
	for _, action := range []string{"move", "crop"} {
		if _, err := one(PDFOp{Op: "image", Page: 1, Image: 2, Action: action}); err == nil {
			t.Fatalf("%s without a box was taken", action)
		}
		if _, err := one(PDFOp{Op: "image", Page: 1, Image: 2, Action: action, Rect: []float64{10, 10, 5, 20}}); err == nil {
			t.Fatalf("%s with an empty box was taken", action)
		}
		a, err := one(PDFOp{Op: "image", Page: 1, Image: 2, Action: action, Rect: []float64{10, 10, 50, 40}})
		if err != nil || a["action"] != action || len(a["rect"].([]float64)) != 4 {
			t.Fatalf("%s: %v %v", action, a, err)
		}
	}
	if a, err := one(PDFOp{Op: "image", Page: 1, Image: 2, Action: "remove_crop"}); err != nil || a["action"] != "remove_crop" {
		t.Fatalf("remove_crop: %v %v", a, err)
	}
	a, err = one(PDFOp{Op: "add_text", Page: 1, Point: []float64{80, 500}, Text: "Plot 12", Size: 10.5, Font: "times", Italic: true, Color: "#330000", Width: 400})
	if err != nil || a["font"] != "times" || a["italic"] != true || a["bold"] != nil || a["color"] != "#330000" || a["width"] != 400.0 || a["size"] != 10.5 {
		t.Fatalf("add_text set like its neighbours: %v %v", a, err)
	}
}

func TestCompressStandardIsLossless(t *testing.T) {
	a := compressSteps("standard")[2].Args
	for _, k := range []string{"color", "gray", "mono"} {
		m, _ := a[k].(map[string]any)
		if m["downsample"] != false || m["compression"] != "retain" {
			t.Fatalf("%s pictures are changed: %v", k, a[k])
		}
	}
	if _, ok := compressSteps("mobile")[2].Args["color"]; ok {
		t.Fatal("mobile keeps its own picture settings")
	}
}

// Whether an edit only added to the file is told a piece at a time, at
// every place the pieces may end.
func TestPrefixed(t *testing.T) {
	long := strings.Repeat("0123456789abcdef", 40<<10) // over two pieces
	for _, c := range []struct {
		name, a, b string
		want       bool
	}{
		{"added to", long, long + "more", true},
		{"the same", long, long, true},
		{"empty", "", "x", true},
		{"shorter", long, long[:len(long)-1], false},
		{"changed at its end", long, long[:len(long)-1] + "!more", false},
		{"changed at its start", long, "!" + long[1:] + "more", false},
	} {
		n, ok, err := prefixed(strings.NewReader(c.a), strings.NewReader(c.b))
		if err != nil || ok != c.want || (ok && n != int64(len(c.a))) {
			t.Errorf("%s: %d, %v, %v; want %v", c.name, n, ok, err, c.want)
		}
	}
}

// A file over the limit is refused, never written without its end.
func TestAtMostRefusesRatherThanCuts(t *testing.T) {
	if b, err := io.ReadAll(atMost(strings.NewReader("12345"), 5)); err != nil || string(b) != "12345" {
		t.Fatalf("at the limit: %q, %v", b, err)
	}
	if _, err := io.ReadAll(atMost(strings.NewReader("123456"), 5)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over the limit: %v", err)
	}
}
