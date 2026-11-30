package pdfops

import (
	"context"
	"encoding/json"
	"errors"
	"os"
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
	ctx := context.Background()
	for _, spec := range strings.Split(os.Getenv("BLOCK_GUARD_CASES"), ";") {
		f := strings.Split(spec, "|")
		if len(f) != 4 {
			t.Fatalf("case %q: page|paragraph|old|new", spec)
		}
		page, _ := strconv.Atoi(f[0])
		para, _ := strconv.Atoi(f[1])
		j, err := e.NewJob()
		if err != nil {
			t.Fatal(err)
		}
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
		var before string
		for _, p := range list.Paragraphs {
			if p.Paragraph == para {
				before = p.EditorText
			}
		}
		// The editor's text: wrapped rows joined with a space.
		joined := strings.Join(strings.Fields(strings.ReplaceAll(before, "-\n", "")), " ")
		text := strings.Replace(joined, f[2], f[3], 1)
		if text == joined {
			t.Fatalf("case %q: %q is not in the paragraph", spec, f[2])
		}
		steps, checks, err := editSteps([]PDFOp{{Op: "edit_block", Page: page, Paragraph: para, Before: before, Text: text}}, "guard", nil)
		if err != nil {
			t.Fatal(err)
		}
		rep, err = run(ctx, j, steps...)
		if err == nil {
			err = blockRefusal(rep, checks)
		}
		j.Close()
		if err != nil {
			t.Errorf("case %q: %v", spec, err)
		}
	}
}
