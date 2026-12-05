package pdfops

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"hearth/internal/confined/jailtest"
	"hearth/internal/pdfengine"
)

// gline is a listed line at [x0, top, x1, bottom].
func gline(n int, text string, x0, top, x1, bottom float64) listedLine {
	return listedLine{Line: n, Text: text, Rect: [4]float64{x0, top, x1, bottom}}
}

func TestBlockGuardJudges(t *testing.T) {
	block := []listedLine{gline(1, "No part of this ", 79, 135, 431, 144), gline(2, "mechanical, including photo", 70, 145, 424, 154)}
	below := gline(3, "This book and the", 79, 185, 435, 194)
	beside := gline(4, "Second column", 440, 135, 600, 144)
	others := []listedLine{below, beside}
	typed := "No part of this mechanical, incl photo"
	for _, c := range []struct {
		name    string
		after   []listedLine
		text    string
		refused bool
	}{
		{"saved as typed, rows moved inside the block", []listedLine{gline(9, "No part of this mechanical,", 90, 135, 420, 144), gline(10, "incl photo", 70, 145, 200, 154), below, beside}, typed, false},
		{"a word lost", []listedLine{gline(9, "No part of this mechanical, photo", 79, 135, 420, 144), below, beside}, typed, true},
		{"the text below moved", []listedLine{gline(9, "No part of this mechanical, incl photo", 79, 135, 420, 144), gline(3, "This book and the", 79, 195, 435, 204), beside}, typed, true},
		{"a row over the next column", []listedLine{gline(9, "No part of this mechanical, incl photo", 79, 135, 460, 144), below, beside}, typed, true},
		{"grown down into the text below (the person's choice)", []listedLine{gline(9, "No part of this", 79, 135, 420, 144), gline(10, "mechanical,", 70, 145, 300, 154), gline(11, "incl photo", 70, 185, 200, 194), below, beside}, typed, false},
		{"a ligature reads back as its letters", []listedLine{gline(9, "Classiﬁed", 79, 135, 200, 144), below, beside}, "Classified", false},
		{"an indent mark left out reads back as typed", []listedLine{gline(9, "b.A crisis", 79, 135, 200, 144), below, beside}, "\t b.\t\u0007A crisis", false},
	} {
		err := judgeBlock(block, others, c.after, c.text)
		if refused := errors.Is(err, ErrLayoutChanged); refused != c.refused {
			t.Errorf("%s: refused %v, want %v", c.name, refused, c.refused)
		}
	}
}

// TestBlockGuardFrame: the guard judges in the block's reading frame. The
// boxes are a paragraph of four rows and its neighbours on a page shown
// turned a quarter (web/e2e/fixtures/book-pages.pdf, page 3, as the
// engine lists it), and the same turned to every other quarter.
func TestBlockGuardFrame(t *testing.T) {
	above := gline(2, "work has been asserted", 667.74, 40, 675.82, 252.48)
	block := []listedLine{
		gline(3, "No part of this publication may be", 657.74, 48.5, 665.82, 266.08),
		gline(4, "in any form or by any means,", 647.74, 40, 655.82, 233.5),
		gline(5, "including photocopying, recording,", 637.74, 40, 645.82, 262.46),
		gline(6, "and retrieval system.", 627.74, 40, 635.82, 255.54),
	}
	below := gline(7, "This book and the contributions", 617.74, 48.5, 625.82, 249.23)
	saved := slices.Clone(block)
	saved[3] = gline(6, "and retrieval system.e", 627.74, 40, 635.82, 259.38)
	typed := "No part of this publication may be in any form or by any means, including photocopying, recording, and retrieval system.e"
	// q quarters on from the page as listed (a quarter, so frame 1).
	for q := range 4 {
		on := func(ls ...listedLine) []listedLine { return turnedLines(ls, (4-q)%4) }
		want := (1 + q) % 4
		old, others, after := on(block...), on(above, below), on(append([]listedLine{above, below}, saved...)...)
		got := readingFrame(old, [][]listedLine{on(above), old, on(below)})
		if got != want {
			t.Errorf("turned %d more quarters: frame %d, want %d", q, got, want)
		}
		if err := judgeBlock(turnedLines(old, got), turnedLines(others, got), turnedLines(after, got), typed); err != nil {
			t.Errorf("turned %d more quarters: a good save refused: %v", q, err)
		}
		// A block of one line takes the way the page's paragraphs read.
		if got := readingFrame(on(above), [][]listedLine{on(above), old, on(below)}); got != want {
			t.Errorf("turned %d more quarters: a one-line block's frame %d, want %d", q, got, want)
		}
		// A word lost is refused in every frame.
		lost := on(append([]listedLine{above, below}, block[0], block[1], block[2])...)
		if err := judgeBlock(turnedLines(old, got), turnedLines(others, got), turnedLines(lost, got), typed); !errors.Is(err, ErrLayoutChanged) {
			t.Errorf("turned %d more quarters: a lost row was let through", q)
		}
	}
}

// BenchmarkBlockGuardFrame is what finding the reading frame adds to a
// block's save: a page of 60 paragraphs of four rows, turned a quarter.
func BenchmarkBlockGuardFrame(b *testing.B) {
	var page [][]listedLine
	for p := range 60 {
		var rows []listedLine
		for r := range 4 {
			x := 700 - float64(p*4+r)*10
			rows = append(rows, gline(p*4+r+1, "a row of the paragraph", x, 40, x+8, 260))
		}
		page = append(page, rows)
	}
	for b.Loop() {
		q := readingFrame(page[30], page)
		_ = turnedLines(slices.Concat(page...), q)
	}
}

// TestBlockGuardOnFile runs block edits through the engine and the guard
// on a local file (never committed: a copy of a real book is only used
// where its owner allowed it). BLOCK_GUARD_CASES is a list of
// page|paragraph|old|new, ";"-separated: each must save.
//
//	TEST_PDF_ENGINE=pdf/bin/hearth-pdf BLOCK_GUARD_FILE=book.pdf \
//	BLOCK_GUARD_CASES='5|4|including|incl' go test ./internal/pdfops -run TestBlockGuardOnFile
func TestBlockGuardOnFile(t *testing.T) {
	path, file := os.Getenv("TEST_PDF_ENGINE"), os.Getenv("BLOCK_GUARD_FILE")
	if path == "" || file == "" {
		t.Skip("TEST_PDF_ENGINE and BLOCK_GUARD_FILE not set")
	}
	e, err := pdfengine.New(pdfengine.Config{Path: path, Limiter: jailtest.Program(t), Workers: 1, Timeout: 5 * time.Minute, MemoryMB: 4096, WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range strings.Split(os.Getenv("BLOCK_GUARD_CASES"), ";") {
		f := strings.Split(spec, "|")
		if len(f) != 4 {
			t.Fatalf("case %q: page|paragraph|old|new", spec)
		}
		page, _ := strconv.Atoi(f[0])
		para, _ := strconv.Atoi(f[1])
		err := guardedEdit(t, e, data, page, func(p listedParagraph) bool { return p.Paragraph == para }, func(joined string) string { return strings.Replace(joined, f[2], f[3], 1) })
		if err != nil {
			t.Errorf("case %q: %v", spec, err)
		}
	}
}

// guardedEdit runs one block edit of data's page through the engine and
// the guard, as a save does: the block is the paragraph is picks, its new
// text what change makes of the editor's text (wrapped rows joined with a
// space). It returns the refusal, if the edit was refused.
func guardedEdit(t *testing.T, e *pdfengine.Engine, data []byte, page int, is func(listedParagraph) bool, change func(string) string) error {
	t.Helper()
	ctx := context.Background()
	j, err := e.NewJob()
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	if err := j.PutBytes("in.pdf", data); err != nil {
		t.Fatal(err)
	}
	rep, err := run(ctx, j, step("doc_open", map[string]any{"path": "in.pdf"}), step("text_paragraphs", map[string]any{"doc": 1, "page": page}))
	if err != nil {
		t.Fatal(err)
	}
	var list struct {
		Paragraphs []listedParagraph `json:"paragraphs"`
	}
	_ = json.Unmarshal(rep.Steps[1].Result[0], &list)
	para, before := 0, ""
	for _, p := range list.Paragraphs {
		if is(p) {
			para, before = p.Paragraph, p.EditorText
			break
		}
	}
	if para == 0 {
		t.Fatalf("page %d: no such paragraph", page)
	}
	joined := strings.Join(strings.Fields(strings.ReplaceAll(before, "-\n", "")), " ")
	text := change(joined)
	if text == joined {
		t.Fatalf("page %d, paragraph %d: the change changes nothing", page, para)
	}
	steps, checks, err := editSteps([]PDFOp{{Op: "edit_block", Page: page, Paragraph: para, Before: before, Text: text}}, "guard", nil)
	if err != nil {
		t.Fatal(err)
	}
	rep, err = run(ctx, j, steps...)
	if err != nil {
		return err
	}
	if err := blockRefusal(rep, checks); err != nil {
		// What the guard compared, for whoever reads the failure.
		for _, c := range checks {
			before, _ := lineList(rep, c.guard.linesBefore)
			after, _ := lineList(rep, c.guard.linesAfter)
			t.Logf("page %d lines before: %+v", page, before)
			t.Logf("page %d lines after: %+v", page, after)
		}
		return err
	}
	return nil
}

// TestBlockGuardOnBookPages saves a paragraph of several rows on each of
// a printed book's pages (web/e2e/fixtures/book-pages.pdf: odd and even
// pages cropped inside a media box off the origin, a page shown turned a
// quarter, one turned three quarters and cropped): the guard, which
// reads boxes on the page as shown, lets a good rewrite through on every
// one of them.
func TestBlockGuardOnBookPages(t *testing.T) {
	path := os.Getenv("TEST_PDF_ENGINE")
	if path == "" {
		t.Skip("TEST_PDF_ENGINE not set")
	}
	e, err := pdfengine.New(pdfengine.Config{Path: path, Limiter: jailtest.Program(t), Workers: 1, Timeout: 5 * time.Minute, MemoryMB: 4096, WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("../../web/e2e/fixtures/book-pages.pdf")
	if err != nil {
		t.Fatal(err)
	}
	for page := 1; page <= 4; page++ {
		is := func(p listedParagraph) bool { return strings.HasPrefix(p.EditorText, "No part of this publication") }
		if err := guardedEdit(t, e, data, page, is, func(joined string) string { return joined + "e" }); err != nil {
			t.Errorf("page %d: %v", page, err)
		}
	}
}
