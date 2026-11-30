package pdfops

import (
	"reflect"
	"testing"
)

// The page and document tools as the engine gets them: the right tool,
// the arguments it reads, and plain refusals of what makes no sense.
func TestMoreSteps(t *testing.T) {
	var staged stageKind = -1
	other := func(_ int, _ PDFOp, k stageKind) (string, error) { staged = k; return "file0.bin", nil }
	one := func(op PDFOp) (string, map[string]any, error) {
		st, err := opStep(0, op, "ada", other)
		return st.Tool, st.Args, err
	}
	tool, a, err := one(PDFOp{Op: "watermark", Pages: []int{2}, Mark: &PDFStamp{Text: "DRAFT", Degrees: 30}})
	if err != nil || tool != "doc_watermark" || a["text"] != "DRAFT" || a["opacity"] != 0.5 || a["rotation"] != 30.0 || !reflect.DeepEqual(a["pages"], []int{2}) {
		t.Fatalf("text watermark: %s %v %v", tool, a, err)
	}
	_, a, err = one(PDFOp{Op: "watermark", File: 9, Mark: &PDFStamp{Opacity: 0.2, Scale: 0.3}})
	if err != nil || a["file"] != "file0.bin" || staged != asPicture || a["scale"] != 0.3 || a["text"] != nil {
		t.Fatalf("picture watermark: %v %v (staged %d)", a, err, staged)
	}
	if _, _, err := one(PDFOp{Op: "watermark", Mark: &PDFStamp{Text: "  "}}); err == nil {
		t.Fatal("an empty watermark was taken")
	}
	tool, a, err = one(PDFOp{Op: "header_footer", Pages: []int{2, 3}, Mark: &PDFStamp{Footer: [3]string{"", "<<1>>", ""}, Start: 2, Font: "times"}})
	if err != nil || tool != "doc_header_footer" || a["footer_center"] != "<<1>>" || a["start_number"] != 2 || a["font"] != "Times" || a["header_left"] != nil {
		t.Fatalf("page numbers: %s %v %v", tool, a, err)
	}
	if _, _, err := one(PDFOp{Op: "header_footer", Mark: &PDFStamp{}}); err == nil {
		t.Fatal("an empty header was taken")
	}
	tool, a, err = one(PDFOp{Op: "crop", Pages: []int{1}, Rect: []float64{10, 10, 300, 400}})
	if err != nil || tool != "page_set_box" || a["rect"] == nil {
		t.Fatalf("crop: %s %v %v", tool, a, err)
	}
	if _, a, err = one(PDFOp{Op: "crop"}); err != nil || a["rect"] != nil {
		t.Fatalf("crop reset: %v %v", a, err)
	}
	if _, _, err := one(PDFOp{Op: "crop", Rect: []float64{0, 0, 5, 5}}); err == nil {
		t.Fatal("a crop of a speck was taken")
	}
	if tool, _, err = one(PDFOp{Op: "reverse"}); err != nil || tool != "page_reverse" {
		t.Fatalf("reverse: %s %v", tool, err)
	}
	if _, _, err := one(PDFOp{Op: "set_info", Name: "My key", Text: "x"}); err == nil {
		t.Fatal("a property name with a space was taken")
	}
	if tool, a, err = one(PDFOp{Op: "set_info", Name: "Title", Text: "Report"}); err != nil || tool != "doc_set_info" || a["value"] != "Report" {
		t.Fatalf("set_info: %s %v %v", tool, a, err)
	}
	tool, a, err = one(PDFOp{Op: "bookmark", Action: "add", Text: " Intro ", Page: 3, Parent: []int{1}})
	if err != nil || tool != "bookmark_add" || a["title"] != "Intro" || a["page"] != 3 || !reflect.DeepEqual(a["parent"], []int{1}) {
		t.Fatalf("bookmark add: %s %v %v", tool, a, err)
	}
	if _, _, err := one(PDFOp{Op: "bookmark", Action: "rename", Text: "x"}); err == nil {
		t.Fatal("a rename without a bookmark was taken")
	}
	tool, a, err = one(PDFOp{Op: "attach", File: 4, Name: "data.csv"})
	if err != nil || tool != "attachment_add" || staged != asAny || a["name"] != "data.csv" {
		t.Fatalf("attach: %s %v %v", tool, a, err)
	}
	tool, a, err = one(PDFOp{Op: "remove", Categories: []string{"comments"}})
	if err != nil || tool != "doc_remove_hidden" || !reflect.DeepEqual(a["categories"], []string{"comments"}) {
		t.Fatalf("remove: %s %v %v", tool, a, err)
	}
	if _, a, _ = one(PDFOp{Op: "remove"}); a["categories"] != nil {
		t.Fatalf("sanitize names categories: %v", a)
	}
	if _, a, err = one(PDFOp{Op: "crop", Margins: []float64{10, 20, 30, 40}}); err != nil || !reflect.DeepEqual(a["margins"], []float64{10, 20, 30, 40}) {
		t.Fatalf("crop by margins: %v %v", a, err)
	}
	if _, _, err := one(PDFOp{Op: "crop", Margins: []float64{1, 2, 3, 4}, Rect: []float64{0, 0, 100, 100}}); err == nil {
		t.Fatal("a box and margins at once were taken")
	}
	tool, a, err = one(PDFOp{Op: "turn", Pages: []int{2}, Angle: -12.5, Shrink: true})
	if err != nil || tool != "page_turn" || a["degrees"] != -12.5 || a["shrink"] != true {
		t.Fatalf("turn: %s %v %v", tool, a, err)
	}
	for _, bad := range []float64{0, 360, -720, 400} {
		if _, _, err := one(PDFOp{Op: "turn", Angle: bad}); err == nil {
			t.Fatalf("a turn by %v was taken", bad)
		}
	}
	tool, a, err = one(PDFOp{Op: "fit", Paper: "letter", Fill: true})
	if err != nil || tool != "page_fit" || a["paper"] != "letter" || a["fill"] != true || a["pages"] != nil {
		t.Fatalf("fit: %s %v %v", tool, a, err)
	}
	if _, _, err := one(PDFOp{Op: "fit", Paper: ""}); err == nil {
		t.Fatal("a fit to no sheet was taken")
	}
	// A box on several pages is one engine step per page.
	steps, _, err := editSteps([]PDFOp{{Op: "crop", Pages: []int{1, 3}, Rect: []float64{10, 10, 300, 400}}}, "ada", other)
	if err != nil || len(steps) != 6 || !reflect.DeepEqual(steps[3].Args["pages"], []int{1}) || !reflect.DeepEqual(steps[4].Args["pages"], []int{3}) {
		t.Fatalf("crop on two pages: %v %v", steps, err)
	}
}
