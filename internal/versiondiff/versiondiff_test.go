package versiondiff

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"hearth/internal/extract"
)

// zipOf builds an office file from its parts.
func zipOf(t *testing.T, parts map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for name, body := range parts {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// docx is a Word document of these paragraphs.
func docx(t *testing.T, paras ...string) []byte {
	var b strings.Builder
	for _, p := range paras {
		fmt.Fprintf(&b, `<w:p><w:r><w:t xml:space="preserve">%s</w:t></w:r></w:p>`, p)
	}
	return zipOf(t, map[string]string{"word/document.xml": `<w:document xmlns:w="w"><w:body>` + b.String() + `</w:body></w:document>`})
}

// pptx is a presentation, one slide per text.
func pptx(t *testing.T, slides ...string) []byte {
	parts := map[string]string{}
	for i, s := range slides {
		parts[fmt.Sprintf("ppt/slides/slide%d.xml", i+1)] = `<p:sld xmlns:p="p" xmlns:a="a"><a:p><a:r><a:t>` + s + `</a:t></a:r></a:p></p:sld>`
	}
	return zipOf(t, parts)
}

// xlsx is a workbook with one sheet, "Budget", of these cells (ref to
// value; a value starting "=" is a formula whose value is 0).
func xlsx(t *testing.T, cells map[string]string) []byte {
	var b strings.Builder
	for ref, v := range cells {
		if f, ok := strings.CutPrefix(v, "="); ok {
			fmt.Fprintf(&b, `<c r="%s"><f>%s</f><v>0</v></c>`, ref, f)
		} else {
			fmt.Fprintf(&b, `<c r="%s" t="inlineStr"><is><t>%s</t></is></c>`, ref, v)
		}
	}
	return zipOf(t, map[string]string{
		"xl/workbook.xml":            `<workbook xmlns:r="r"><sheets><sheet name="Budget" sheetId="1" r:id="rId1"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<Relationships><Relationship Id="rId1" Target="worksheets/sheet1.xml"/></Relationships>`,
		"xl/worksheets/sheet1.xml":   `<worksheet><sheetData><row r="1">` + b.String() + `</row></sheetData></worksheet>`,
	})
}

func compare(t *testing.T, name string, a, b []byte) Comparison {
	t.Helper()
	r, err := New(extract.New(nil)).Compare(context.Background(), name, "", a, b)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// TestDocumentRedline: an edited paragraph is one changed line with the
// words removed and added marked; a new paragraph is added; unchanged
// ones far away are counted, not shown.
func TestDocumentRedline(t *testing.T) {
	var before, after []string
	for i := range 10 {
		before = append(before, fmt.Sprintf("Paragraph %d stays as it was.", i))
	}
	after = append(after, before...)
	after[5] = "Paragraph 5 stays as it is now."
	after = append(after, "A closing line.")
	r := compare(t, "report.docx", docx(t, before...), docx(t, after...))
	if r.Kind != KindDocument || r.Changed != 1 || r.Added != 1 || r.Removed != 0 {
		t.Fatalf("counts: %+v", r)
	}
	if len(r.Hunks) != 2 || r.Hunks[0].Skipped != 4 {
		t.Fatalf("hunks: %+v", r.Hunks)
	}
	var changed *DiffLine
	for i, l := range r.Hunks[0].Lines {
		if l.Kind == "changed" {
			changed = &r.Hunks[0].Lines[i]
		}
	}
	if changed == nil || changed.A != 0 {
		t.Fatalf("no changed paragraph, or numbered: %+v", r.Hunks[0])
	}
	var removed, added string
	for _, p := range changed.Parts {
		switch p.Kind {
		case "removed":
			removed += p.Text
		case "added":
			added += p.Text
		}
	}
	if removed != "wasit" && removed != "was" || !strings.Contains(added, "is") || !strings.Contains(added, "now") {
		t.Fatalf("words: %+v", changed.Parts)
	}
}

// TestSlidesSection: a slide put in at the start does not show the later
// slides as changed (the headings are not compared), and each line says
// which slide it is on.
func TestSlidesSection(t *testing.T) {
	r := compare(t, "talk.pptx", pptx(t, "Intro", "Results"), pptx(t, "Agenda", "Intro", "Results"))
	if r.Added != 1 || r.Removed != 0 || r.Changed != 0 {
		t.Fatalf("counts: %+v", r)
	}
	l := r.Hunks[0].Lines[0]
	if l.Kind != "added" || l.Text != "Agenda" || l.Section != "Slide 1" {
		t.Fatalf("line: %+v", l)
	}
}

// TestCells: a changed value, a changed formula, a new cell and a
// cleared one, in reading order.
func TestCells(t *testing.T) {
	a := xlsx(t, map[string]string{"A1": "Rent", "B1": "900", "C1": "=SUM(B1)", "D1": "gone"})
	b := xlsx(t, map[string]string{"A1": "Rent", "B1": "950", "C1": "=SUM(B1:B2)", "E1": "new"})
	r := compare(t, "budget.xlsx", a, b)
	if r.Kind != KindCells || r.Changed != 2 || r.Added != 1 || r.Removed != 1 {
		t.Fatalf("counts: %+v", r)
	}
	var got []string
	for _, c := range r.Cells {
		got = append(got, c.Kind+" "+c.Sheet+"!"+c.Ref+" "+c.Before+c.BeforeFormula+">"+c.After+c.AfterFormula)
	}
	want := "changed Budget!B1 900>950|changed Budget!C1 0SUM(B1)>0SUM(B1:B2)|removed Budget!D1 gone>|added Budget!E1 >new"
	if strings.Join(got, "|") != want {
		t.Fatalf("cells:\n%s\nwant\n%s", strings.Join(got, "|"), want)
	}
}

// TestTextLines: text files keep their line numbers, three lines of
// context, and a line rewritten beyond recognition shows as removed and
// added.
func TestTextLines(t *testing.T) {
	a := "one\ntwo\nthree\nfour\nfive\nsix\nseven\neight\n"
	b := "one\ntwo\nthree\nfour\nFIVE point five\nsix\nseven\neight\n"
	r := compare(t, "notes.txt", []byte(a), []byte(b))
	if r.Kind != KindLines || r.Added != 1 || r.Removed != 1 {
		t.Fatalf("counts: %+v", r)
	}
	h := r.Hunks[0]
	if h.Skipped != 1 || h.Lines[0].A != 2 || r.Tail != 0 {
		t.Fatalf("context: %+v tail %d", h, r.Tail)
	}
	r = compare(t, "notes.txt", []byte("same\n"), []byte("same\n"))
	if r.Added+r.Removed+r.Changed != 0 || len(r.Hunks) != 0 || r.Tail != 1 {
		t.Fatalf("equal: %+v", r)
	}
}

// TestCut: past maxShown lines the answer stops and says so.
func TestCut(t *testing.T) {
	var a, b strings.Builder
	for i := range maxShown + 50 {
		fmt.Fprintf(&a, "old %d\n", i)
		fmt.Fprintf(&b, "new line number %d, rewritten whole\n", i)
	}
	r := compare(t, "big.txt", []byte(a.String()), []byte(b.String()))
	if !r.Cut || r.Removed != maxShown+50 {
		t.Fatalf("cut %v removed %d", r.Cut, r.Removed)
	}
	// One run longer than what is shown: its first lines are there.
	if len(r.Hunks) != 1 || len(r.Hunks[0].Lines) != maxShown || r.Hunks[0].Lines[0].Text != "old 0" {
		t.Fatalf("%d hunks shown", len(r.Hunks))
	}
}

// TestLongLine: words are not marked in a very long line (data on one
// line); it shows removed and added, whole.
func TestLongLine(t *testing.T) {
	a := strings.Repeat(`{"n":1},`, maxWordLine/8+1)
	r := compare(t, "data.json", []byte(a+"1"), []byte(a+"2"))
	if r.Added != 1 || r.Removed != 1 || r.Changed != 0 || r.Hunks[0].Lines[1].Text != a+"2" {
		t.Fatalf("added %d removed %d changed %d", r.Added, r.Removed, r.Changed)
	}
}

// TestWordRoom: each pair of lines marked uses up the comparison's room,
// and with none left a pair is not marked.
func TestWordRoom(t *testing.T) {
	room := 10
	parts, ok := words("one two three", "one two four", &room)
	if !ok || len(parts) != 3 || parts[0] != (DiffPart{Kind: "same", Text: "one two "}) || parts[2].Text != "four" {
		t.Fatalf("parts %+v", parts)
	}
	if _, ok := words("one two three", "one two four", &room); ok || room > 0 {
		t.Fatalf("marked with no room left (%d)", room)
	}
}

// TestStopsWithTheRequest: a comparison nobody waits for any more ends.
func TestStopsWithTheRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := New(extract.New(nil)).Compare(ctx, "a.txt", "", []byte("one\n"), []byte("two\n")); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
}

// TestUnsupported: a picture has nothing to compare.
// A file of very many short lines is refused on either side, however small
// it is in bytes; one at the limit is compared.
func TestTooManyLines(t *testing.T) {
	c := New(extract.New(nil))
	for _, end := range []string{"\n", "\r\n", "\r"} {
		full := []byte(strings.Repeat(end, maxLines))
		over := append(bytes.Clone(full), end...)
		for _, sides := range [][2][]byte{{over, []byte("a")}, {[]byte("a"), over}} {
			if _, err := c.Compare(context.Background(), "a.txt", "text/plain", sides[0], sides[1]); !errors.Is(err, ErrTooLarge) {
				t.Errorf("%q: %v, want too large", end, err)
			}
		}
		if _, err := c.Compare(context.Background(), "a.txt", "text/plain", full, full); err != nil {
			t.Errorf("%q at the limit: %v", end, err)
		}
	}
	over := docx(t, slices.Repeat([]string{"a"}, maxLines+1)...)
	if _, err := c.Compare(context.Background(), "a.docx", "", over, docx(t, "a")); !errors.Is(err, ErrTooLarge) {
		t.Errorf("a document: %v, want too large", err)
	}
}

func TestUnsupported(t *testing.T) {
	if _, err := New(extract.New(nil)).Compare(context.Background(), "a.png", "image/png", nil, nil); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("err %v", err)
	}
}

// TestTokens: words, spaces and each punctuation mark apart.
func TestTokens(t *testing.T) {
	if got := strings.Join(tokens("Hello, wörld  42!"), "|"); got != "Hello|,| |wörld|  |42|!" {
		t.Fatal(got)
	}
}

// TestPDFRefused: PDFs are the PDF engine's to compare.
func TestPDFRefused(t *testing.T) {
	c := New(extract.New(nil))
	if c.Supported("a.pdf", "application/pdf") {
		t.Fatal("pdf supported")
	}
	if _, err := c.Compare(context.Background(), "a.pdf", "application/pdf", nil, nil); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("err %v", err)
	}
}
