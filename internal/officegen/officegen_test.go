package officegen

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"hearth/internal/extract"
	"hearth/internal/officerepair"
)

// sample holds every kind of Markdown the writers handle, and text that
// would be markup if it were not escaped.
const sample = "# Ward report\n\nA summary for the **morning** meeting, with a [link](https://example.org/a?b=1&c=2) and `code`.\n\n" +
	"## Patients\n\n- Ada, bed 4\n- Ben, bed 7\n  - nested note\n- [x] rounds done\n\n1. first\n2. second\n\n" +
	"> A quote <w:p/> & \"more\"\n\n```\nline one\nline two\n```\n\n" +
	"## Doses\n\n| Drug | Dose mg | Code |\n| --- | ---: | --- |\n| Amoxicillin | 250 | 007 |\n| Paracetamol | 1,000.5 | A1 |\n\n" +
	"### Later\n\nText after a table, with ~~struck~~ words and a control \x01 character.\n\n---\n\nThe end.\n"

// parts reads a made file's parts, checking each XML part is well
// formed.
func parts(t *testing.T, data []byte) map[string]string {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range z.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(rc)
		rc.Close()
		out[f.Name] = string(b)
		if strings.HasSuffix(f.Name, ".xml") || strings.HasSuffix(f.Name, ".rels") {
			d := xml.NewDecoder(bytes.NewReader(b))
			for {
				if _, err := d.Token(); err == io.EOF {
					break
				} else if err != nil {
					t.Fatalf("%s is not well formed: %v", f.Name, err)
				}
			}
		}
	}
	return out
}

// text is what Hearth's own extractor (search, the Copilot) reads from
// the file.
func readBack(t *testing.T, name string, data []byte) string {
	t.Helper()
	s, err := extract.New(nil).Text(context.Background(), name, "", data)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return s
}

// keep writes the files to .work when OFFICEGEN_OUT names a folder, to
// open them in an office program by hand.
func keep(t *testing.T, name string, data []byte) {
	if dir := os.Getenv("OFFICEGEN_OUT"); dir != "" {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDocx(t *testing.T) {
	data, err := Make("docx", "Ward report", []byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	keep(t, "sample.docx", data)
	p := parts(t, data)
	doc := p["word/document.xml"]
	for _, want := range []string{`<w:pStyle w:val="Heading2"/>`, `<w:pStyle w:val="Heading3"/>`,
		`<w:numId w:val="1"/>`, `<w:ilvl w:val="1"/>`, `<w:tblHeader/>`, `<w:pStyle w:val="Quote"/>`, `<w:pStyle w:val="Code"/>`,
		`<w:hyperlink r:id="rIdLink1">`, `A quote &lt;w:p/&gt; &amp;`, `&#34;more&#34;`, `<w:strike/>`} {
		if !strings.Contains(doc, want) {
			t.Errorf("document.xml lacks %s", want)
		}
	}
	if strings.Contains(doc, "\x01") {
		t.Error("a control character was written")
	}
	if !strings.Contains(p["word/_rels/document.xml.rels"], `Target="https://example.org/a?b=1&amp;c=2" TargetMode="External"`) {
		t.Errorf("link relationship: %s", p["word/_rels/document.xml.rels"])
	}
	// The second list (numbered) has an instance of its own, so it starts at 1.
	if !strings.Contains(p["word/numbering.xml"], `<w:num w:numId="3"><w:abstractNumId w:val="1"/>`) {
		t.Errorf("numbering: %s", p["word/numbering.xml"])
	}
	got := readBack(t, "a.docx", data)
	for _, want := range []string{"Ward report", "Patients", "Ada, bed 4", "nested note", "☒ rounds done", "Amoxicillin", "line two", "The end."} {
		if !strings.Contains(got, want) {
			t.Errorf("the text read back lacks %q:\n%s", want, got)
		}
	}
}

func TestXlsx(t *testing.T) {
	md := sample + "\n## Doses\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n| no heading |\n|---|\n| x |\n"
	data, err := Make("xlsx", "Doses", []byte(md))
	if err != nil {
		t.Fatal(err)
	}
	keep(t, "sample.xlsx", data)
	p := parts(t, data)
	if !strings.Contains(p["xl/workbook.xml"], `<sheet name="Doses" sheetId="1"`) || !strings.Contains(p["xl/workbook.xml"], `<sheet name="Doses (2)"`) ||
		!strings.Contains(p["xl/workbook.xml"], `<sheet name="Table 3"`) {
		t.Errorf("sheet names: %s", p["xl/workbook.xml"])
	}
	s := p["xl/worksheets/sheet1.xml"]
	for _, want := range []string{`<c r="B2"><v>250</v></c>`, `<c r="B3"><v>1000.5</v></c>`, `<c r="C2" t="inlineStr"><is><t xml:space="preserve">007</t>`,
		`<c r="A1" s="1" t="inlineStr">`, `state="frozen"`} {
		if !strings.Contains(s, want) {
			t.Errorf("sheet1 lacks %s:\n%s", want, s)
		}
	}
	got := readBack(t, "a.xlsx", data)
	if !strings.Contains(got, "Amoxicillin") || !strings.Contains(got, "Paracetamol") {
		t.Errorf("the text read back: %s", got)
	}
	if _, err := Make("xlsx", "x", []byte("# Only words\n\nNo table here.")); !errors.Is(err, ErrNoTable) {
		t.Fatalf("no table: %v", err)
	}
}

func TestPptx(t *testing.T) {
	long := "\n## Many\n\n" + strings.Repeat("- point\n", 14)
	data, err := Make("pptx", "Ward report", []byte(sample+long))
	if err != nil {
		t.Fatal(err)
	}
	keep(t, "sample.pptx", data)
	p := parts(t, data)
	// The title slide (its H1 not repeated), Patients, Doses (its table
	// on a slide of its own), Later (a level 3 heading is a slide too),
	// Many over two.
	want := []string{"Ward report", "Patients", "Doses", "Later", "Many", "Many (continued)"}
	for i, title := range want {
		s := p["ppt/slides/slide"+itoa(i+1)+".xml"]
		if !strings.Contains(s, "<a:t>"+title+"</a:t>") {
			t.Errorf("slide %d is not %q: %s", i+1, title, s)
		}
	}
	if _, ok := p["ppt/slides/slide7.xml"]; ok {
		t.Error("a slide too many")
	}
	if _, ok := p["ppt/notesSlides/notesSlide1.xml"]; ok {
		t.Error("the blank's notes are still there")
	}
	if !strings.Contains(p["ppt/slides/slide1.xml"], "A summary for the morning meeting") {
		t.Errorf("subtitle: %s", p["ppt/slides/slide1.xml"])
	}
	if !strings.Contains(p["ppt/slides/slide2.xml"], `<a:pPr lvl="1"/>`) {
		t.Error("the nested bullet is not a level in")
	}
	// A numbered list is numbered, from its start.
	if !strings.Contains(p["ppt/slides/slide2.xml"], `<a:buAutoNum type="arabicPeriod" startAt="2"/>`) {
		t.Errorf("the numbered list is not numbered: %s", p["ppt/slides/slide2.xml"])
	}
	// The table is a table: its header bold, every cell its own.
	tbl := p["ppt/slides/slide3.xml"]
	if strings.Count(tbl, "<a:tr ") != 3 || strings.Count(tbl, "<a:gridCol ") != 3 || !strings.Contains(tbl, `<a:rPr lang="en-GB" sz="1800" b="1" dirty="0"/><a:t>Drug</a:t>`) ||
		!strings.Contains(tbl, "<a:t>Amoxicillin</a:t>") || strings.Contains(tbl, "  |  ") {
		t.Errorf("the table: %s", tbl)
	}
	for name, x := range p {
		if strings.HasPrefix(x, "\ufeff") {
			t.Errorf("%s opens with a byte order mark", name)
		}
	}
	if strings.Count(p["ppt/presentation.xml"], "<p:sldId ") != 6 || strings.Count(p["[Content_Types].xml"], "/ppt/slides/slide") != 6 ||
		strings.Contains(p["[Content_Types].xml"], "notesSlide") || strings.Count(p["ppt/_rels/presentation.xml.rels"], "relationships/slide\"") != 6 {
		t.Errorf("the package's lists:\n%s\n%s", p["ppt/presentation.xml"], p["[Content_Types].xml"])
	}
	got := readBack(t, "a.pptx", data)
	for _, want := range []string{"Ward report", "Ada, bed 4", "Amoxicillin", "Text after a table"} {
		if !strings.Contains(got, want) {
			t.Errorf("the text read back lacks %q:\n%s", want, got)
		}
	}
}

// TestRepairCheckFindsNoDamage: every file made here, and every blank a
// new file starts from, passes Hearth's own repair check as intact ("No
// damage found"); a byte order mark in a part once made a new
// presentation look damaged.
func TestRepairCheckFindsNoDamage(t *testing.T) {
	md := sample + "\n## Many\n\n" + strings.Repeat("- point\n", 14)
	for _, ext := range []string{"docx", "xlsx", "pptx"} {
		data, err := Make(ext, "Ward report", []byte(md))
		if err != nil {
			t.Fatal(err)
		}
		_, rep, err := officerepair.Repair(context.Background(), data, officerepair.Options{Name: "a." + ext})
		if err != nil || !rep.Intact {
			t.Errorf("%s: intact %v, %v, %+v", ext, rep.Intact, err, rep.Steps)
		}
		// The blank every new file of the kind in Files starts from, too:
		// Repair once called every new document and workbook damaged (a
		// relationship to a webSettings part the blank does not have; a
		// sheet's print settings pointing at a relationship it does not
		// have), and the blanks were mended.
		f, err := Blank(ext)
		if err != nil {
			t.Fatal(err)
		}
		blank, _ := io.ReadAll(f)
		f.Close()
		if _, rep, err := officerepair.Repair(context.Background(), blank, officerepair.Options{Name: "new." + ext}); err != nil || !rep.Intact {
			t.Errorf("the blank %s: intact %v, %v, %+v", ext, rep.Intact, err, rep.Steps)
		}
	}
}

// TestPptxNoEmptySubtitle: a text that opens with a heading and goes
// straight on to the next gets a title slide without a subtitle box (the
// editor would show its prompt).
func TestPptxNoEmptySubtitle(t *testing.T) {
	data, err := Make("pptx", "Fruits", []byte("# Three fruits\n\n## Apples\n\nRed.\n"))
	if err != nil {
		t.Fatal(err)
	}
	if s := parts(t, data)["ppt/slides/slide1.xml"]; strings.Contains(s, "subTitle") {
		t.Fatalf("an empty subtitle box: %s", s)
	}
}

func TestRefusals(t *testing.T) {
	if _, err := Make("odt", "x", []byte("a")); !errors.Is(err, ErrFormat) {
		t.Fatalf("format: %v", err)
	}
	if _, err := Make("docx", "x", make([]byte, MaxMarkdown+1)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("size: %v", err)
	}
}

func itoa(i int) string { return string(rune('0' + i)) }

// optimism is the deck Maintainer asked the Copilot for (2026-11-27): one
// "#" heading, a bold tagline, and bullets with bold leads, em dashes
// and long text.
const optimism = "# Optimism\n\n**Expecting good outcomes — and working toward them**\n\n" +
	"- **What it is:** a hopeful view of the future, not blind positivity — optimism pairs a positive outlook with realistic action\n" +
	"- **Why it matters:** linked to better wellbeing, stronger resilience under stress, and more persistent problem-solving\n" +
	"- **How it shows up:** explaining setbacks as temporary and specific rather than permanent and pervasive, and expecting effort to pay off\n" +
	"- **How to build it:** practise noticing what went well, reframe setbacks, set small achievable goals, and spend time with hopeful people\n"

// slideTitles are a deck's slide titles in order, and its parts.
func slideTitles(t *testing.T, data []byte) ([]string, map[string]string) {
	t.Helper()
	p := parts(t, data)
	var out []string
	for i := 1; ; i++ {
		s, ok := p["ppt/slides/slide"+strconv.Itoa(i)+".xml"]
		if !ok {
			break
		}
		m := regexp.MustCompile(`name="Title 1".*?<a:t>([^<]*)</a:t>`).FindStringSubmatch(s)
		if m == nil {
			t.Fatalf("slide %d has no title: %s", i, s)
		}
		out = append(out, m[1])
	}
	if n := strings.Count(p["ppt/presentation.xml"], "<p:sldId "); n != len(out) {
		t.Fatalf("%d slides listed, %d made", n, len(out))
	}
	return out, p
}

// TestPptxSingleHeading: a deck with one "#" heading and the rest body is
// a title slide (heading and tagline) and its points on a slide that
// fits: nothing runs off the bottom, nothing is lost, the runs are whole.
func TestPptxSingleHeading(t *testing.T) {
	data, err := Make("pptx", "Optimism", []byte(optimism))
	if err != nil {
		t.Fatal(err)
	}
	keep(t, "optimism.pptx", data)
	titles, p := slideTitles(t, data)
	if !reflect.DeepEqual(titles, []string{"Optimism", "Optimism"}) {
		t.Fatalf("slides %q", titles)
	}
	first, second := p["ppt/slides/slide1.xml"], p["ppt/slides/slide2.xml"]
	if !strings.Contains(first, `type="subTitle"`) || !strings.Contains(first, "<a:t>Expecting good outcomes — and working toward them</a:t>") {
		t.Errorf("the tagline is not the subtitle: %s", first)
	}
	for _, want := range []string{"What it is:", "Why it matters:", "How it shows up:", "How to build it:", "<a:t> a hopeful view of the future, not blind positivity — optimism pairs a positive outlook with realistic action</a:t>"} {
		if !strings.Contains(second, want) {
			t.Errorf("slide 2 lacks %q", want)
		}
	}
	if !regexp.MustCompile(`<a:normAutofit( fontScale="(100000|92500|85000)")?/>`).MatchString(second) {
		t.Errorf("the body is not fitted: %s", second)
	}
	if _, ok := p["docProps/thumbnail.jpeg"]; ok || strings.Contains(p["_rels/.rels"], "thumbnail") {
		t.Error("the blank's thumbnail is still there")
	}
}

// TestPptxOverflowSplits: a long list under one heading goes over as many
// slides as it needs, each fitting at full size, evenly filled, every
// point kept once, in order; a sub-point stays with its point.
func TestPptxOverflowSplits(t *testing.T) {
	var md strings.Builder
	md.WriteString("# Habits\n\n")
	for i := range 20 {
		fmt.Fprintf(&md, "- **Point %d:** a sentence long enough to wrap once or twice on a slide — with an em dash and <angle> & ampersand text\n", i)
		if i == 9 {
			md.WriteString("  - a sub-point of point 9\n")
		}
	}
	md.WriteString("\nNotes: say why these matter.\n")
	data, err := Make("pptx", "Habits", []byte(md.String()))
	if err != nil {
		t.Fatal(err)
	}
	keep(t, "habits.pptx", data)
	titles, p := slideTitles(t, data)
	if len(titles) < 4 || titles[1] != "Habits" || titles[2] != "Habits (continued)" {
		t.Fatalf("slides %q", titles)
	}
	var all strings.Builder
	for i := 2; i <= len(titles); i++ {
		s := p["ppt/slides/slide"+strconv.Itoa(i)+".xml"]
		if strings.Contains(s, "fontScale") {
			t.Errorf("slide %d is shrunk rather than split", i)
		}
		if strings.Contains(s, "<a:t>a sub-point of point 9</a:t>") && !strings.Contains(s, "<a:t>Point 9:</a:t>") {
			t.Errorf("the sub-point was parted from its point on slide %d", i)
		}
		all.WriteString(s)
	}
	text := all.String()
	last := -1
	for i := range 20 {
		at := strings.Index(text, fmt.Sprintf("<a:t>Point %d:</a:t>", i))
		if at < 0 || strings.Count(text, fmt.Sprintf("<a:t>Point %d:</a:t>", i)) != 1 || at < last {
			t.Fatalf("point %d missing, twice or out of order", i)
		}
		last = at
	}
	if !strings.Contains(text, "&lt;angle&gt; &amp; ampersand") {
		t.Error("the text is not escaped")
	}
	// Even: no slide holds fewer than half the points of the fullest.
	counts := []int{}
	for i := 2; i <= len(titles); i++ {
		counts = append(counts, strings.Count(p["ppt/slides/slide"+strconv.Itoa(i)+".xml"], "<a:t>Point "))
	}
	if slices.Min(counts)*2 < slices.Max(counts) {
		t.Errorf("uneven slides: %v", counts)
	}
	// The notes are the first part's speaker notes, not slide text.
	if strings.Contains(text, "say why these matter") || !strings.Contains(p["ppt/notesSlides/notesSlide2.xml"], "<a:t>say why these matter.</a:t>") ||
		!strings.Contains(p["ppt/slides/_rels/slide2.xml.rels"], "notesSlide2.xml") || !strings.Contains(p["[Content_Types].xml"], "/ppt/notesSlides/notesSlide2.xml") {
		t.Errorf("the notes: %s", p["ppt/notesSlides/notesSlide2.xml"])
	}
	if _, rep, err := officerepair.Repair(context.Background(), data, officerepair.Options{Name: "a.pptx"}); err != nil || !rep.Intact {
		t.Errorf("not intact: %v %+v", err, rep.Steps)
	}
}

// TestPptxHeadings: "##" and "###" headings each start a slide; a
// heading with only headings under it is a section slide; a paragraph
// too tall for one slide is cut between words and goes on.
func TestPptxHeadings(t *testing.T) {
	long := strings.Repeat("A long sentence that goes on — with **bold** words — to fill a slide twice over. ", 30)
	md := "# Review\n\nTeam Atlas\n\n## Results\n\n### Revenue\n\n- Up 12 %\n\n> Speaker notes: name the renewals.\n\n### Costs\n\n" + long + "\n\n## Questions\n"
	data, err := Make("pptx", "ignored name", []byte(md))
	if err != nil {
		t.Fatal(err)
	}
	keep(t, "review.pptx", data)
	titles, p := slideTitles(t, data)
	want := []string{"Review", "Results", "Revenue", "Costs", "Costs (continued)"}
	if len(titles) < len(want)+1 || !reflect.DeepEqual(titles[:len(want)], want) || titles[len(titles)-1] != "Questions" {
		t.Fatalf("slides %q", titles)
	}
	for _, i := range []int{2, len(titles)} {
		if !strings.Contains(p["ppt/slides/_rels/slide"+strconv.Itoa(i)+".xml.rels"], "slideLayout3.xml") {
			t.Errorf("slide %d is not a section slide", i)
		}
	}
	if !strings.Contains(p["ppt/notesSlides/notesSlide3.xml"], "name the renewals.") {
		t.Error("the quoted notes are lost")
	}
	// Every sentence kept once, across the cuts (the bodies joined).
	var text strings.Builder
	for i := 1; i <= len(titles); i++ {
		for j, m := range regexp.MustCompile(`<a:t>([^<]*)</a:t>`).FindAllStringSubmatch(p["ppt/slides/slide"+strconv.Itoa(i)+".xml"], -1) {
			if j == 0 {
				continue // the title
			}
			text.WriteString(m[1])
		}
	}
	if c := strings.Count(text.String(), "fill a slide twice over."); c != 30 {
		t.Errorf("the long paragraph's sentences: %d of 30", c)
	}
	if !strings.Contains(p["ppt/slides/slide1.xml"], "<a:t>Team Atlas</a:t>") {
		t.Error("no subtitle")
	}
}

// TestPptxLongTable: a table whose rows wrap goes on over slides by its
// rows' measured height, the header on each.
func TestPptxLongTable(t *testing.T) {
	md := "# T\n\n## Drugs\n\n| Drug | Note |\n| --- | --- |\n" + strings.Repeat("| Amoxicillin | "+strings.Repeat("a long note that wraps in its cell ", 4)+"|\n", 12)
	data, err := Make("pptx", "T", []byte(md))
	if err != nil {
		t.Fatal(err)
	}
	titles, p := slideTitles(t, data)
	if len(titles) < 4 || titles[2] != "Drugs (continued)" {
		t.Fatalf("slides %q", titles)
	}
	rows := 0
	for i := 2; i <= len(titles); i++ {
		s := p["ppt/slides/slide"+strconv.Itoa(i)+".xml"]
		if !strings.Contains(s, "<a:t>Drug</a:t>") {
			t.Errorf("slide %d has no header row", i)
		}
		rows += strings.Count(s, "<a:t>Amoxicillin</a:t>")
	}
	if rows != 12 {
		t.Errorf("%d of 12 rows", rows)
	}
}

// TestFitMeasure: the measure agrees with how text wraps: a line of 40
// average letters at 28 pt is one line, the Optimism points are about
// three lines each at full size, and a body that fits takes no shrinking.
func TestFitMeasure(t *testing.T) {
	short := slidePara{bullet: true, ss: []span{{text: strings.Repeat("abcd ", 8)}}}
	if h := paraHeight(short, 1); h > 10+28*lineGap+0.1 {
		t.Errorf("a short line measures %.1f pt", h)
	}
	if !fits([]slidePara{short, short, short}, 1) {
		t.Error("three short lines do not fit")
	}
	s := fit(slide{title: "x", body: []slidePara{short}})
	if len(s) != 1 || s[0].scale != 100000 {
		t.Errorf("fit %+v", s)
	}
}

// TestDecksInEngine checks the office engine's reading of the decks the
// tests above made (scripts/test-officegen-engine.sh converts them with
// x2t and names the folder in OFFICEGEN_ENGINE): every deck became a PDF
// with a page for every slide. Skipped without the folder.
func TestDecksInEngine(t *testing.T) {
	dir := os.Getenv("OFFICEGEN_ENGINE")
	if dir == "" {
		t.Skip("OFFICEGEN_ENGINE unset: run scripts/test-officegen-engine.sh")
	}
	decks, _ := filepath.Glob(filepath.Join(dir, "decks", "*.pptx"))
	if len(decks) < 4 {
		t.Fatalf("only %d decks", len(decks))
	}
	for _, d := range decks {
		data, err := os.ReadFile(d)
		if err != nil {
			t.Fatal(err)
		}
		slides := strings.Count(parts(t, data)["ppt/presentation.xml"], "<p:sldId ")
		name := strings.TrimSuffix(filepath.Base(d), ".pptx")
		info, err := exec.Command("pdfinfo", filepath.Join(dir, "pdf", name+".pdf")).Output()
		if err != nil {
			t.Errorf("%s: the engine made no PDF: %v", name, err)
			continue
		}
		m := regexp.MustCompile(`(?m)^Pages:\s+(\d+)`).FindSubmatch(info)
		if m == nil || string(m[1]) != strconv.Itoa(slides) {
			t.Errorf("%s: %d slides, the engine's PDF %q pages", name, slides, m)
			continue
		}
		t.Logf("engine %s: %d slides, %d pages", name, slides, slides)
	}
}

// BenchmarkPptx: a deck of a long list, measured and split.
func BenchmarkPptx(b *testing.B) {
	md := []byte("# Habits\n\n" + strings.Repeat("- **Point:** a sentence long enough to wrap once or twice on a slide — with an em dash\n", 20))
	for b.Loop() {
		if _, err := Make("pptx", "Habits", md); err != nil {
			b.Fatal(err)
		}
	}
}

// A table of more cells than a document may have (internal/mdtable) is
// written as the text it was, in every format.
func TestTooManyCells(t *testing.T) {
	md := strings.Repeat("a|", 2000) + "\n" + strings.Repeat("-|", 2000) + "\n" + strings.Repeat("row\n", 2000)
	data, err := Make("docx", "Wide", []byte(md))
	if err != nil {
		t.Fatal(err)
	}
	if doc := parts(t, data)["word/document.xml"]; strings.Contains(doc, "<w:tbl>") || !strings.Contains(doc, "row") {
		t.Errorf("a table of four million cells was made, or its words are gone")
	}
	if _, err := Make("xlsx", "Wide", []byte(md)); !errors.Is(err, ErrNoTable) {
		t.Errorf("xlsx: %v", err)
	}
}

// A table with more columns than a slide has room for is still made, and
// ends.
func TestPptxManyColumns(t *testing.T) {
	for _, cols := range []int{54, 55, 200} {
		md := "# Wide\n\n" + strings.Repeat("| word ", cols) + "|\n" + strings.Repeat("| --- ", cols) + "|\n" + strings.Repeat("| text ", cols) + "|\n"
		done := make(chan error, 1)
		go func() {
			_, err := Make("pptx", "Wide", []byte(md))
			done <- err
		}()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("%d columns: %v", cols, err)
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("%d columns: not ended", cols)
		}
	}
}

// A numbered list begins at the number it was written with, at the level it
// stands at.
func TestDocxListStarts(t *testing.T) {
	data, err := Make("docx", "Steps", []byte("1. First\n\nWords.\n\n2. Second\n\n- a\n\n  4. inner\n"))
	if err != nil {
		t.Fatal(err)
	}
	n := parts(t, data)["word/numbering.xml"]
	for i, want := range []string{`w:val="1"/><w:lvlOverride w:ilvl="0"><w:startOverride w:val="1"/>`, `w:val="1"/><w:lvlOverride w:ilvl="0"><w:startOverride w:val="2"/>`,
		`w:val="0"/><w:lvlOverride w:ilvl="0"><w:startOverride w:val="1"/>`, `w:val="1"/><w:lvlOverride w:ilvl="1"><w:startOverride w:val="4"/>`} {
		if want = fmt.Sprintf(`<w:num w:numId="%d"><w:abstractNumId `, i+1) + want; !strings.Contains(n, want) {
			t.Errorf("numbering lacks %s: %s", want, n)
		}
	}
}

// "Note:" is a remark on the slide; "Notes:" and "Speaker notes:" are the
// speaker's.
func TestPptxNoteIsNoSpeakerNote(t *testing.T) {
	for lead, notes := range map[string]bool{"Note": false, "Notes": true, "Speaker notes": true, "Speaker note": true} {
		if notesLead.MatchString(lead+": the figures are estimates.") != notes {
			t.Errorf("%s: want a speaker's %v", lead, notes)
		}
	}
}
