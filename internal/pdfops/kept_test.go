package pdfops

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"image/png"
	"io"
	"regexp"
	"slices"
	"strings"
	"testing"

	"hearth/internal/fault"
	"hearth/internal/ocrengine"
	"hearth/internal/pdfengine"
	"hearth/internal/pdfengine/pdftest"
)

// What stays in a file that was to be gone from it, and what goes that
// was to stay: made files, read back as bytes and by the engine.

const helvetica = "<</Type/Font/Subtype/Type1/BaseFont/Helvetica/Encoding/WinAnsiEncoding>>"

// onePage is a PDF of one page drawing content (font /F1, object 4), with
// more in its catalog and on the page; objects follow from 6 on.
func onePage(catalog, page, content string, objects ...string) []byte {
	return rawPDF(append([]string{"<</Type/Catalog/Pages 2 0 R" + catalog + ">>", "<</Type/Pages/Kids[3 0 R]/Count 1>>",
		"<</Type/Page/Parent 2 0 R/MediaBox[0 0 612 792]/Resources<</Font<</F1 4 0 R>>/Properties<</L 6 0 R>>>>/Contents 5 0 R" + page + ">>",
		helvetica, stream("", content)}, objects...)...)
}

var streamStart = regexp.MustCompile(`stream\r?\n`)

// inside is a PDF's bytes, its packed streams unpacked after them.
func inside(pdf []byte) string {
	out := bytes.NewBuffer(slices.Clone(pdf))
	for _, m := range streamStart.FindAllIndex(pdf, -1) {
		if zr, err := zlib.NewReader(bytes.NewReader(pdf[m[1]:])); err == nil {
			_, _ = io.Copy(out, io.LimitReader(zr, 32<<20))
		}
	}
	return out.String()
}

func keptJob(t *testing.T, e *pdfengine.Engine, in []byte) *pdfengine.Job {
	t.Helper()
	j, err := e.NewJob()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = j.Close() })
	if err := j.PutBytes("in.pdf", in); err != nil {
		t.Fatal(err)
	}
	return j
}

// edited is in after ops, as Edit saves them.
func edited(t *testing.T, e *pdfengine.Engine, in []byte, ops ...PDFOp) []byte {
	t.Helper()
	j := keptJob(t, e, in)
	steps, _, err := editSteps(ops, "ann", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run(context.Background(), j, steps...); err != nil {
		t.Fatal(err)
	}
	out, err := j.ReadFile("out.pdf")
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRedactionTellsWhatItLeaves(t *testing.T) {
	e := limitsEngine(t)
	said := "BT /F1 12 Tf 72 700 Td (Name Zebra kept) Tj ET"
	redact := func(in []byte, r PDFRedaction) (PDFRedacted, string, error) {
		j := keptJob(t, e, in)
		out, name, err := redactJob(context.Background(), j, r)
		if err != nil {
			return out, "", err
		}
		b, err := j.ReadFile(name)
		return out, inside(b), err
	}
	word := PDFRedaction{Find: []string{"zebra"}}

	// The page's thumbnail shows it as it was.
	thumb := stream("/Width 9/Height 1/BitsPerComponent 8/ColorSpace/DeviceGray", "THUMBNAIL")
	_, left, err := redact(onePage("", "/Thumb 6 0 R", said, thumb), word)
	if err != nil || strings.Contains(left, "THUMBNAIL") || strings.Contains(left, "Zebra") {
		t.Errorf("a thumbnail stays: %v", err)
	}

	// A field's value with no drawn appearance: viewers show it.
	field := "<</Type/Annot/Subtype/Widget/FT/Tx/T(owner)/V(Ms Zebra)/Rect[72 600 200 620]/P 3 0 R/DA(/Helv 12 Tf 0 g)>>"
	form := onePage("/AcroForm<</Fields[6 0 R]/NeedAppearances true/DA(/Helv 12 Tf 0 g)/DR<</Font<</Helv 4 0 R>>>>>>", "/Annots[6 0 R]", said, field)
	_, left, err = redact(form, word)
	if f, ok := fault.As(err); err == nil && strings.Contains(left, "Zebra") || err != nil && (!ok || f.Code != "redaction_incomplete" || !strings.Contains(f.Message, "owner")) {
		t.Errorf("a word in a field was left without a word: %v", err)
	}

	// Nor one a pattern names: the address on the page goes, the one in the
	// field is told, never passed over. A field with nothing of the kind
	// stops nothing.
	wrote := "BT /F1 12 Tf 72 700 Td (Write to ann@example.org) Tj ET"
	email := PDFRedaction{Patterns: []string{"email"}}
	for value, stops := range map[string]bool{"sam@example.org": true, "Ms Zebra": false} {
		in := onePage("/AcroForm<</Fields[6 0 R]/NeedAppearances true/DA(/Helv 12 Tf 0 g)/DR<</Font<</Helv 4 0 R>>>>>>", "/Annots[6 0 R]", wrote, strings.Replace(field, "Ms Zebra", value, 1))
		_, left, err := redact(in, email)
		if !stops {
			if err != nil || strings.Contains(left, "ann@example.org") {
				t.Errorf("a field without an address: %v", err)
			}
			continue
		}
		if f, ok := fault.As(err); err == nil && strings.Contains(left, value) || err != nil && (!ok || f.Code != "redaction_incomplete" || !strings.Contains(f.Message, "fields")) {
			t.Errorf("an address in a field was left without a word: %v", err)
		}
	}

	// A comment elsewhere that says it too, with hidden information removed.
	comment := onePage("", "/Annots[6 0 R]", said, "<</Type/Annot/Subtype/Text/Rect[10 10 30 30]/Contents(Zebra again)/P 3 0 R>>")
	box := PDFRedaction{Marks: []PDFMark{{Page: 1, Rect: [4]float64{60, 75, 400, 100}}}, Sanitize: true}
	out, left, err := redact(comment, box)
	if err != nil || strings.Contains(left, "Zebra again") && !strings.Contains(strings.Join(out.Warnings, " "), "Comment") && !strings.Contains(strings.Join(out.Warnings, " "), "comment") {
		t.Errorf("a comment that says it is not told: %v, %q", err, out.Warnings)
	}

	// A layer switched off is not searched.
	layers := onePage("/OCProperties<</OCGs[6 0 R]/D<</OFF[6 0 R]/Order[6 0 R]>>>>", "", said+" /OC /L BDC BT /F1 12 Tf 72 500 Td (Zebra hidden) Tj ET EMC", "<</Type/OCG/Name(Off)>>")
	out, left, err = redact(layers, word)
	if err != nil || strings.Contains(left, "Zebra hidden") && !strings.Contains(strings.Join(out.Warnings, " "), "hidden layers") {
		t.Errorf("a hidden layer is not told: %v, %q", err, out.Warnings)
	}
}

// What occurs nowhere stops neither the preview nor the removal of the
// rest; only nothing at all to remove is refused.
func TestWhatIsAbsentStopsNoRedaction(t *testing.T) {
	e := limitsEngine(t)
	ctx := context.Background()
	in := onePage("", "", "BT /F1 12 Tf 72 700 Td (Write to ann@example.org today) Tj ET", "<<>>")
	found, err := preview(ctx, keptJob(t, e, in), PDFRedaction{Find: []string{"today"}, Patterns: []string{"phone", "email"}})
	if err != nil || len(found) != 3 || found[0].Count != 1 || found[1].Count != 0 || found[2].Count != 1 || !slices.Equal(found[2].Pages, []int{1}) {
		t.Errorf("preview: %+v, %v", found, err)
	}
	box := []PDFMark{{Page: 1, Rect: [4]float64{60, 75, 400, 100}}}
	for name, r := range map[string]PDFRedaction{
		"a pattern and one that is absent": {Patterns: []string{"phone", "email"}},
		"a box and an absent word":         {Marks: box, Find: []string{"zebra"}},
	} {
		j := keptJob(t, e, in)
		_, file, err := redactJob(ctx, j, r)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if b, err := j.ReadFile(file); err != nil || strings.Contains(inside(b), "ann@example.org") {
			t.Errorf("%s: the address is still there (%v)", name, err)
		}
	}
	_, _, err = redactJob(ctx, keptJob(t, e, in), PDFRedaction{Find: []string{"zebra"}, Patterns: []string{"phone"}})
	if f, ok := fault.As(err); !ok || f.Code != "nothing_matched" {
		t.Errorf("nothing to remove: %v", err)
	}
}

// halfReader cannot read the pages named, and finds nothing on the rest.
type halfReader struct {
	page int
	bad  map[int]bool
}

func (*halfReader) Choose() (ocrengine.Model, string) { return ocrengine.Small, "" }
func (*halfReader) Placed() bool                      { return true }
func (h *halfReader) Read(_ context.Context, _ ocrengine.Model, pics []ocrengine.Picture) ([]ocrengine.Page, error) {
	out := make([]ocrengine.Page, len(pics))
	for i, p := range pics {
		h.page++
		if h.bad[h.page] {
			out[i].Err = errors.New("unreadable")
			continue
		}
		c, err := png.DecodeConfig(bytes.NewReader(p.Data))
		if err != nil {
			return nil, err
		}
		out[i].Width, out[i].Height = c.Width, c.Height
	}
	return out, nil
}

// Pages the reader could not read are counted apart from those without
// text, and a run that read none has failed.
func TestUnreadPagesAreCounted(t *testing.T) {
	e := limitsEngine(t)
	in := sheet(3, 300, "0 0 50 50 re f")
	r, err := recogniseJob(context.Background(), keptJob(t, e, in), &halfReader{bad: map[int]bool{2: true}}, ocrengine.Small, true, nil)
	if err != nil || r.pages != 2 || r.unread != 1 || r.written {
		t.Errorf("one page of three: %+v, %v", r, err)
	}
	_, err = recogniseJob(context.Background(), keptJob(t, e, in), &halfReader{bad: map[int]bool{1: true, 2: true, 3: true}}, ocrengine.Small, true, nil)
	if !errors.Is(err, errUnread) {
		t.Errorf("no page read: %v", err)
	}
}

// Pages taken out (Delete, and so Extract and Split) take their words
// with them, those of a tagged file's structure too.
func TestDeletedPagesLeaveNoWords(t *testing.T) {
	e := limitsEngine(t)
	in := rawPDF("<</Type/Catalog/Pages 2 0 R/MarkInfo<</Marked true>>/StructTreeRoot 8 0 R>>", "<</Type/Pages/Kids[3 0 R 4 0 R]/Count 2/MediaBox[0 0 612 792]>>",
		"<</Type/Page/Parent 2 0 R/Contents 5 0 R/Resources<</Font<</F1 7 0 R>>>>/StructParents 0>>", "<</Type/Page/Parent 2 0 R/Contents 6 0 R/Resources<</Font<</F1 7 0 R>>>>/StructParents 1>>",
		stream("", "/P <</MCID 0>> BDC BT /F1 12 Tf 72 700 Td (first words) Tj ET EMC"), stream("", "/P <</MCID 0>> BDC BT /F1 12 Tf 72 700 Td (second words) Tj ET EMC"), helvetica,
		"<</Type/StructTreeRoot/K[9 0 R 10 0 R]/ParentTree<</Nums[0[9 0 R]1[10 0 R]]>>>>",
		"<</Type/StructElem/S/P/P 8 0 R/Pg 3 0 R/K 0/ActualText(first said)>>", "<</Type/StructElem/S/Figure/P 8 0 R/Pg 4 0 R/K 0/Alt(second said)>>")
	j := keptJob(t, e, in)
	names, err := partSteps(context.Background(), j, 2, [][]int{{1}, {2}})
	if err != nil {
		t.Fatal(err)
	}
	for i, n := range names {
		b, err := j.ReadFile(n)
		if err != nil {
			t.Fatal(err)
		}
		own, other := "first", "second"
		if i == 1 {
			own, other = other, own
		}
		if s := inside(b); strings.Contains(s, other+" ") || !strings.Contains(s, own+" words") || !strings.Contains(s, own+" said") {
			t.Errorf("%s: words of the other page, or its own gone", n)
		}
	}
}

// Each place of a field moves on its own, and the field keeps its value:
// a chosen radio button, a text shown twice.
func TestAFieldsPlacesMove(t *testing.T) {
	e := limitsEngine(t)
	places := func(pdf []byte, name string) (string, [][4]float64) {
		j := keptJob(t, e, pdf)
		rep, err := run(context.Background(), j, step("doc_open", map[string]any{"path": "in.pdf"}), step("form_fields", map[string]any{"doc": 1}))
		if err != nil {
			t.Fatal(err)
		}
		var form struct {
			Fields []struct {
				Name    string `json:"name"`
				Value   any    `json:"value"`
				Widgets []struct {
					Rect [4]float64 `json:"rect"`
				} `json:"widgets"`
			} `json:"fields"`
		}
		if err := rep.First(1, &form); err != nil {
			t.Fatal(err)
		}
		for _, f := range form.Fields {
			if f.Name == name {
				var at [][4]float64
				for _, w := range f.Widgets {
					at = append(at, w.Rect)
				}
				return fmt.Sprint(f.Value), at
			}
		}
		t.Fatalf("no field %q", name)
		return "", nil
	}
	near := func(a, b [4]float64) bool { return sameBox(a, b, 0.6) }

	twice := onePage("/AcroForm<</Fields[6 0 R]/DA(/Helv 12 Tf 0 g)/DR<</Font<</Helv 4 0 R>>>>>>", "/Annots[7 0 R 8 0 R]", "BT ET", "<</FT/Tx/T(town)/V(Ikeja)/Kids[7 0 R 8 0 R]>>",
		"<</Type/Annot/Subtype/Widget/Parent 6 0 R/Rect[72 692 200 712]/P 3 0 R/DA(/Helv 12 Tf 0 g)>>", "<</Type/Annot/Subtype/Widget/Parent 6 0 R/Rect[72 392 200 412]/P 3 0 R/DA(/Helv 12 Tf 0 g)>>")
	to := [4]float64{300, 500, 428, 520}
	value, at := places(edited(t, e, twice, PDFOp{Op: "field_props", Field: "town", Widget: 2, Rect: to[:]}), "town")
	if value != "Ikeja" || len(at) != 2 || !near(at[0], [4]float64{72, 80, 200, 100}) || !near(at[1], to) {
		t.Errorf("a text shown twice: %q at %v", value, at)
	}

	group := edited(t, e, onePage("", "", "BT ET"), PDFOp{Op: "add_field", Page: 1, Type: "radio", Name: "size", Rect: []float64{100, 100, 114, 114}, Export: "S"},
		PDFOp{Op: "add_field", Page: 1, Type: "radio", Group: "size", Rect: []float64{100, 130, 114, 144}, Export: "L"})
	j := keptJob(t, e, group)
	if err := fillJob(context.Background(), j, map[string]any{"size": "S"}); err != nil {
		t.Fatal(err)
	}
	chosen, err := j.ReadFile("out.pdf")
	if err != nil {
		t.Fatal(err)
	}
	to = [4]float64{200, 100, 214, 114}
	value, at = places(edited(t, e, chosen, PDFOp{Op: "field_props", Field: "size", Widget: 1, Rect: to[:]}), "size")
	if value != "S" || len(at) != 2 || !near(at[0], to) || !near(at[1], [4]float64{100, 130, 114, 144}) {
		t.Errorf("a chosen radio button: %q at %v", value, at)
	}
}

// A page the engine has no memory for is said to be too large, as when it
// notices in time, never a fault of the server.
func TestOutOfMemoryIsSaid(t *testing.T) {
	e := limitsEngine(t)
	j := keptJob(t, e, onePage("", "", strings.Repeat("0 0 612 792 re f ", 500_000), "<<>>"))
	_, err := run(context.Background(), j, step("doc_open", map[string]any{"path": "in.pdf"}),
		pdfengine.Step{Tool: "page_render", Args: map[string]any{"doc": 1, "page": 1, "dpi": 100}, Out: "p.png"})
	if err != nil && !errors.Is(err, pdfengine.ErrOutOfMemory) {
		t.Fatal(err)
	}
}

// A signed PDF is not taken apart, and the person is told why in words.
func TestPartsOfASignedPDF(t *testing.T) {
	e := limitsEngine(t)
	j := keptJob(t, e, onePage("", "", "BT /F1 12 Tf 72 700 Td (Agreed) Tj ET", "<<>>"))
	if err := j.PutBytes("id.p12", pdftest.New(t).Identity(t, "Ann", "ann@example.org", "pw")); err != nil {
		t.Fatal(err)
	}
	if _, err := run(context.Background(), j, step("hearth_sign", map[string]any{"path": "in.pdf", "out": "signed.pdf", "id": "id.p12", "password": "pw"})); err != nil {
		t.Fatal(err)
	}
	signed, err := j.ReadFile("signed.pdf")
	if err != nil {
		t.Fatal(err)
	}
	_, err = partSteps(context.Background(), keptJob(t, e, signed), 1, [][]int{{1}})
	if f, ok := fault.As(err); !ok || f.Code != "signed" {
		t.Fatalf("err = %v", err)
	}
}
