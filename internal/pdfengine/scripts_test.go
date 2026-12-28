package pdfengine

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf16"

	"hearth/internal/pdfengine/pdftest"
)

// scriptTexts are what every text-drawing tool is tried with: Yoruba with
// tones (ẹ́ has no precomposed form), Arabic with dots and hamza, Hebrew,
// Devanagari, Chinese, emoji, and right to left with digits.
var scriptTexts = []struct{ name, text string }{
	{"yoruba", "Adéṣọlá Ọlọ́rùn ẹ́ ṣé"},
	{"arabic", "علي أحمد محمد يوسف شريف"},
	{"hebrew", "שלום עולם"},
	{"devanagari", "नमस्ते किरण"},
	{"chinese", "王芳 合同 签名"},
	{"emoji", "Done 😀 👍🏽"},
	{"rtl-digits", "لاغوس 2026 رقم 15"},
	{"mixed", "سري Ọ̀rọ̀ àṣírí"},
	{"rtl-devanagari", "محمد किरण"},
	{"marks", "Check ✓ 日本 Привет ☐ é"},
}

// TestToolsInEveryScript runs every tool that writes text of its own
// (Add text, a watermark, a header and footer, a redaction's overlay text,
// a new PDF from text, a comb field and a list box) with each script the
// fonts in PDF_FONTS_DIR cover, through the built engine. Each result is
// read by tools that share no code with PdfCraft: poppler (pdftotext) and
// PDFium give the text back exactly, each letter once, and qpdf --check and
// pdfinfo find nothing wrong. Before, each of them refused anything past
// Western European (or drew it as ?). Needs TEST_PDF_ENGINE, TEST_PDF_FONTS
// and the PDF tools image (scripts/pdftools/build.sh).
func TestToolsInEveryScript(t *testing.T) {
	fonts := os.Getenv("TEST_PDF_FONTS")
	if fonts == "" {
		t.Skip("TEST_PDF_FONTS not set (typst/fonts)")
	}
	e := engine(t, func(c *Config) { c.FontsDir = fonts })
	// Every file is made first, then all are read at once (one container
	// for poppler and qpdf, one PDFium): 63 files, read one by one, took
	// longer than the package's 30 minutes on a loaded server.
	type made struct {
		text string
		tool string
		comb bool
	}
	files := map[string][]byte{}
	cases := map[string]made{}
	for _, sc := range scriptTexts {
		for _, tool := range scriptTools(sc.text) {
			name := sc.name + "-" + tool.name
			j := job(t, e)
			steps := append(tool.steps, Step{Tool: "doc_save", Args: map[string]any{"doc": 1, "path": "out.pdf"}})
			if _, err := j.Run(context.Background(), steps); err != nil {
				t.Errorf("%s: %v", name, err)
				continue
			}
			data, err := j.ReadFile("out.pdf")
			if err != nil {
				t.Fatal(err)
			}
			files[name], cases[name] = data, made{sc.text, tool.name, tool.comb}
		}
	}
	read := pdftest.ReadAll(t, files)
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			r := read[name]
			if !r.Clean {
				t.Errorf("not clean in qpdf or pdfinfo:\n%s", r.Strict)
			}
			for reader, got := range map[string]string{"poppler": r.Poppler, "PDFium": r.PDFium} {
				if c.comb {
					if letters(got) != letters(pdfiumView(reader, c.text)) {
						t.Errorf("%s: letters %q, want those of %q", reader, letters(got), c.text)
					}
					continue
				}
				if !readsAs(reader, got, c.text) {
					t.Errorf("%s read %q, want %q in it", reader, got, c.text)
				}
				if c.tool == "redaction" && strings.Contains(got, "Secret") {
					t.Errorf("%s: the redacted text is still there: %q", reader, got)
				}
			}
		})
	}
}

// scriptTool is one tool's steps writing s into document 1.
type scriptTool struct {
	name  string
	steps []Step
	// comb: the letters are in cells apart, so compared as letters.
	comb bool
}

// scriptTools are the tools that write text of their own, each writing s.
func scriptTools(s string) []scriptTool {
	return []scriptTool{
		{"create", []Step{{Tool: "doc_create", Args: map[string]any{"from": "text", "text": s}}}, false},
		{"add_text", []Step{
			{Tool: "doc_create", Args: map[string]any{"from": "blank"}},
			{Tool: "page_add_text", Args: map[string]any{"doc": 1, "page": 1, "at": []float64{72, 300}, "text": s, "size": 14, "width": 400}},
		}, false},
		{"watermark", []Step{
			{Tool: "doc_create", Args: map[string]any{"from": "blank"}},
			{Tool: "doc_watermark", Args: map[string]any{"doc": 1, "text": s, "rotation": 0}},
		}, false},
		{"header", []Step{
			{Tool: "doc_create", Args: map[string]any{"from": "blank"}},
			{Tool: "doc_header_footer", Args: map[string]any{"doc": 1, "header_left": s, "font_size": 12}},
		}, false},
		{"redaction", []Step{
			{Tool: "doc_create", Args: map[string]any{"from": "text", "text": "Secret salary figures"}},
			{Tool: "redact_mark", Args: map[string]any{"doc": 1, "page": 1, "rect": []float64{60, 70, 560, 100}, "overlay": s}},
			{Tool: "redact_apply", Args: map[string]any{"doc": 1}},
		}, false},
		{"list", []Step{
			{Tool: "doc_create", Args: map[string]any{"from": "blank"}},
			{Tool: "form_add_field", Args: map[string]any{"doc": 1, "page": 1, "type": "list", "name": "l", "rect": []float64{72, 100, 472, 140}, "options": []string{s}}},
			{Tool: "form_fill", Args: map[string]any{"doc": 1, "values": map[string]any{"l": s}}},
			{Tool: "doc_flatten", Args: map[string]any{"doc": 1}},
		}, false},
		{"comb", []Step{
			{Tool: "doc_create", Args: map[string]any{"from": "blank"}},
			{Tool: "form_add_field", Args: map[string]any{"doc": 1, "page": 1, "type": "text", "name": "c", "rect": []float64{72, 100, 540, 130}}},
			{Tool: "form_set_props", Args: map[string]any{"doc": 1, "field": "c", "max_length": len([]rune(s)), "flags": map[string]any{"comb": true}}},
			{Tool: "form_fill", Args: map[string]any{"doc": 1, "values": map[string]any{"c": s}}},
			{Tool: "doc_flatten", Args: map[string]any{"doc": 1}},
		}, true},
	}
}

// TestFormFilledAfterSigningKeepsItsSignature: a field filled in Yoruba
// and in Arabic with digits on a signed file is an incremental update a
// signature allows, and the signature stays valid in PdfCraft and pyHanko.
// (Add text changes a page's content, which breaks a signature in any
// script; Hearth asks before such a change, breaks_signatures.)
func TestFormFilledAfterSigningKeepsItsSignature(t *testing.T) {
	fonts := os.Getenv("TEST_PDF_FONTS")
	if fonts == "" {
		t.Skip("TEST_PDF_FONTS not set (typst/fonts)")
	}
	e := engine(t, func(c *Config) { c.FontsDir = fonts })
	pki := pdftest.New(t)
	for _, value := range []string{"Adéṣọlá Ọlọ́rùn ẹ́", "لاغوس 2026 رقم 15"} {
		j := job(t, e)
		_ = j.PutBytes("id.p12", pki.Identity(t, "Ada Signer", "ada@example.org", "pw"))
		_ = j.PutBytes("ca.pem", pki.CAPEM())
		rep, err := j.Run(context.Background(), []Step{
			{Tool: "doc_create", Args: map[string]any{"from": "text", "text": "Agreement\nThe parties agree."}},
			{Tool: "form_add_field", Args: map[string]any{"doc": 1, "page": 1, "type": "text", "name": "name", "rect": []float64{72, 300, 400, 330}}},
			{Tool: "doc_save", Args: map[string]any{"doc": 1, "path": "doc.pdf"}},
			{Tool: "hearth_sign", Args: map[string]any{"path": "doc.pdf", "out": "signed.pdf", "id": "id.p12", "password": "pw", "tsa": pki.TSAURL}},
			{Tool: "doc_open", Args: map[string]any{"path": "signed.pdf"}},
			{Tool: "form_fill", Args: map[string]any{"doc": 2, "values": map[string]any{"name": value}}},
			{Tool: "doc_save", Args: map[string]any{"doc": 2, "path": "signed.pdf", "full": false}},
			{Tool: "doc_open", Args: map[string]any{"path": "signed.pdf"}},
			{Tool: "sign_trust", Args: map[string]any{"paths": []string{"ca.pem"}}},
			{Tool: "sign_list", Args: map[string]any{"doc": 3}},
		})
		if err != nil {
			t.Fatalf("%s: %v", value, err)
		}
		var list struct {
			Signatures []struct {
				Status string `json:"status"`
			} `json:"signatures"`
		}
		if err := rep.First(9, &list); err != nil {
			t.Fatal(err)
		}
		if len(list.Signatures) != 1 || list.Signatures[0].Status != "valid" {
			t.Fatalf("%s: after filling: %+v", value, list)
		}
		data, _ := j.ReadFile("signed.pdf")
		if out, ok := pdftest.PyHankoTrusting(t, [][]byte{pki.CAPEM()}, data, false); !ok {
			t.Fatalf("%s: pyHanko refused the signature after filling:\n%s", value, out)
		}
		if out, ok := pdftest.StrictParse(t, data); !ok {
			t.Fatalf("%s: not clean:\n%s", value, out)
		}
	}
}

// readsAs reports whether a reader's text holds want, each letter once and
// in order. PDFium's must hold it as typed. poppler puts a right-to-left
// line, and the numbers inside it, between direction marks (U+202A to
// U+202E) and moves a space around such an embedding ("2026رقم 15" for
// "2026 رقم 15"), as it does for any PDF: for poppler the marks are left
// out and the letters compared without the spaces.
func readsAs(reader, got, want string) bool {
	want = pdfiumView(reader, want)
	if strings.Contains(spaced(got), want) {
		return true
	}
	bare := func(s string) string {
		return strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) || r >= 0x202A && r <= 0x202E || r >= 0x2066 && r <= 0x2069 {
				return -1
			}
			return r
		}, s)
	}
	if reader == "poppler" && strings.Contains(bare(got), bare(want)) {
		return true
	}
	// A paragraph that starts right to left but holds a left-to-right word
	// ("سري Ọ̀rọ̀ àṣírí") is read by both from its left edge, as drawn:
	// each word must then be there whole, each letter once.
	for _, w := range strings.Fields(want) {
		if !strings.Contains(bare(got), bare(w)) {
			return false
		}
	}
	return len([]rune(bare(got))) == len([]rune(bare(want)))
}

// pdfiumView is want as the PDFium binding (go-pdfium's GetPageText)
// returns it: each half of a character past U+FFFF as U+FFFD (PDFium
// itself has the character; todo.md), so an emoji counts once, in place.
func pdfiumView(reader, want string) string {
	if reader == "poppler" {
		return want
	}
	var b strings.Builder
	for _, r := range want {
		if r > 0xFFFF {
			b.WriteString("\uFFFD\uFFFD")
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// spaced is s with every run of white space one space, as readers put
// line ends and gaps.
func spaced(s string) string { return strings.Join(strings.Fields(s), " ") }

// letters is the letters, marks and digits of s, sorted: what a reader
// gives back of text set apart in cells, whatever the order and spacing.
func letters(s string) string {
	var r []rune
	for _, c := range s {
		if unicode.IsLetter(c) || unicode.IsMark(c) || unicode.IsDigit(c) || unicode.Is(unicode.So, c) || unicode.Is(unicode.Sk, c) {
			r = append(r, c)
		}
	}
	slices.Sort(r)
	return string(r)
}

// typedPDF is a page as pdf.js saves it with a text box and a field that
// hold text its standard fonts have no letters for: neither is drawn, and
// the form asks every program to draw its fields itself.
func typedPDF(text string) []byte {
	var hex strings.Builder
	for _, u := range utf16.Encode([]rune(text)) {
		fmt.Fprintf(&hex, "%04X", u)
	}
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R /AcroForm << /Fields [5 0 R] /DR << /Font << /Helv 6 0 R >> >> /DA (/Helv 12 Tf 0 g) /NeedAppearances true >> >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 /MediaBox [0 0 595 842] >>",
		"<< /Type /Page /Parent 2 0 R /Resources << >> /Annots [4 0 R 5 0 R] >>",
		"<< /Type /Annot /Subtype /FreeText /Rect [72 700 520 720] /F 4 /Border [0 0 0] /Rotate 0 /DA (/Helv 12 Tf 0 g) /Contents <FEFF" + hex.String() + "> >>",
		"<< /Type /Annot /Subtype /Widget /FT /Tx /T (name) /Rect [72 600 520 624] /F 4 /P 3 0 R /MK << >> /DA (/Helv 12 Tf 0 g) /V <FEFF" + hex.String() + "> >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>",
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n")
	var at []int
	for i, o := range objs {
		at = append(at, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, n := range at {
		fmt.Fprintf(&b, "%010d 00000 n \n", n)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}

// TestTypedTextIsDrawn: a text box and a field pdf.js stored without
// drawing them are drawn with embedded fonts, as an addition to the file,
// so Poppler shows both in full (it drew them in Helvetica, without the
// letters Helvetica lacks). A letter no font here has is named, and takes
// none of the others with it.
func TestTypedTextIsDrawn(t *testing.T) {
	fonts := os.Getenv("TEST_PDF_FONTS")
	if fonts == "" {
		t.Skip("TEST_PDF_FONTS not set (typst/fonts)")
	}
	e := engine(t, func(c *Config) { c.FontsDir = fonts })
	files := map[string][]byte{}
	texts := []string{"plain ক text"}
	for _, sc := range scriptTexts {
		texts = append(texts, sc.text)
	}
	for _, text := range texts {
		j := job(t, e)
		in := typedPDF(text)
		if err := j.PutBytes("in.pdf", in); err != nil {
			t.Fatal(err)
		}
		rep, err := j.Run(context.Background(), []Step{
			{Tool: "doc_open", Args: map[string]any{"path": "in.pdf"}},
			{Tool: "doc_draw_typed", Args: map[string]any{"doc": 1, "flag_new": true}},
			{Tool: "doc_save", Args: map[string]any{"doc": 1, "path": "out.pdf", "full": false}},
		})
		if err != nil {
			t.Fatalf("%s: %v", text, err)
		}
		var drawn struct {
			Drawn   int    `json:"drawn"`
			Missing string `json:"missing"`
		}
		missing := ""
		if strings.Contains(text, "ক") {
			missing = "ক"
		}
		if err := rep.First(1, &drawn); err != nil || drawn.Drawn != 2 || drawn.Missing != missing {
			t.Errorf("%s: %+v, %v", text, drawn, err)
		}
		out, err := j.ReadFile("out.pdf")
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.HasPrefix(out, in) {
			t.Errorf("%s: the file was written anew", text)
		}
		if len(out)-len(in) > 200<<10 {
			t.Errorf("%s: %d KB added", text, (len(out)-len(in))>>10)
		}
		files[text] = out
	}
	for text, r := range pdftest.ReadAll(t, files) {
		if !r.Clean {
			t.Errorf("%s: not clean in qpdf or pdfinfo:\n%s", text, r.Strict)
		}
		// The box's words, then as many of the field's (Poppler may put a
		// word of either on a row of its own).
		words := strings.Fields(r.Poppler)
		half := len(words) / 2
		for where, got := range map[string]string{"text box": strings.Join(words[:half], " "), "field": strings.Join(words[half:], " ")} {
			if !readsAs("poppler", got, text) {
				t.Errorf("%s: Poppler read %q in the %s", text, got, where)
			}
		}
	}
}
